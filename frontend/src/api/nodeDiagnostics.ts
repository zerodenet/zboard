import axios from 'axios'
import { API_BASE, getAuthToken } from './client'
import { normalizeApiErrorPayload } from '../utils/apiError'
import type { ControlLinkConnectOptions, ControlLinkSnapshot, NodeRoutePolicy } from '../utils/zeroRoutePolicy'

export type NodeDiagnosticStatus = 'healthy' | 'error' | 'skipped'
export type NodeDiagnosticReason =
  | 'ssh_unavailable'
  | 'zero_unavailable'
  | 'listener_unavailable'
  | 'config_invalid'
  | 'publish_pending'
  | 'not_checked'
  | string

export interface NodeDiagnosticProtocol {
  name: string
  protocol: string
  status: NodeDiagnosticStatus
  reason?: NodeDiagnosticReason
}

export interface NodeDiagnosticSnapshot {
  node_id: number
  source?: 'ssh' | 'connector' | 'control_link'
  status: NodeDiagnosticStatus
  checks: {
    ssh: NodeDiagnosticStatus
    zero: NodeDiagnosticStatus
  }
  control_link?: ControlLinkSnapshot | null
  protocols: NodeDiagnosticProtocol[]
}

export interface TraceRouteParams {
  host?: string
  domain?: string
  ip?: string
  port?: number
  network?: 'tcp' | 'udp' | ''
  inbound?: string
  sni?: string
  source_ip?: string
  source_port?: number
  source_mac?: string
  app_protocol?: string
  process_name?: string
  process_path?: string
  process_uid?: number
  user?: string
  principal?: string
  resolved_ips?: string[]
}

export interface TraceRouteResult {
  route_mode?: string
  action?: string
  outbound?: string
  matched_rule_index?: number | null
  matched_rule?: unknown
  bypassed?: boolean | null
  reason?: string
  raw?: Record<string, unknown>
}

export interface TraceRouteResponse {
  node_id: number
  source: 'control_link' | 'ssh_control_socket' | string
  result: TraceRouteResult
}

export interface FlowSource {
  ip?: string
  port?: number
  mac?: string
  process_name?: string
  process_path?: string
  process_uid?: number | null
}

export interface FlowDestination {
  host?: string
  domain?: string
  ip?: string
  port?: number
}

export interface FlowTraffic {
  bytes_up: number
  bytes_down: number
}

export interface FlowAuth {
  scheme?: string
  principal_key?: string
  principal?: string
  user?: string
}

export type FlowIdentityStatus =
  | 'resolved'
  | 'unauthenticated_forward'
  | 'kernel_unreported'
  | 'credential_unmatched'
  | 'ambiguous'
  | 'revoked'
  | 'shared'
  | 'unauthorized'

export interface FlowIdentity {
  status: FlowIdentityStatus
  label: string
  reason?: string
  user_id?: number
  account_alias?: string
  subscription_id?: number
  plan_name?: string
  credential_state?: 'active' | 'revoked' | 'rotated' | 'expired' | string
  matched_count?: number
  identifier_hint?: string
}

export interface FlowRouteInfo {
  kind: 'protocol_endpoint' | 'port_forward' | 'network_entry' | 'unknown' | string
  label: string
  inbound_tag?: string
  protocol?: string
  rule_id?: number
  rule_name?: string
  listen_address?: string
  listen_port?: number
  target_address?: string
  target_port?: number
  outbound_label?: string
  rule_missing?: boolean
  landing_node_id?: number
  landing_node_name?: string
  landing_endpoint_id?: number
  landing_endpoint?: string
  landing_missing?: boolean
}

export interface FlowSourceMatch {
  kind: 'known_node' | 'external' | string
  node_id?: number
  node_name?: string
  label: string
  note?: string
}

export interface FlowRecord {
  flow_id: string
  state?: string
  network?: string
  inbound_tag?: string
  outbound_tag?: string
  rule_action?: string
  started_at_unix_ms?: number | null
  updated_at_unix_ms?: number | null
  closed_at_unix_ms?: number | null
  source?: FlowSource | null
  destination?: FlowDestination | null
  traffic?: FlowTraffic | null
  auth?: FlowAuth | null
  identity?: FlowIdentity | null
  route?: FlowRouteInfo | null
  source_match?: FlowSourceMatch | null
}

export interface NodeLANDeviceSummary {
  mac: string
  source_ips: string[]
  process_uids: number[]
  process_names: string[]
  principals: string[]
  active_flow_count: number
  recent_flow_count: number
  bytes_up: number
  bytes_down: number
  total_bytes: number
  last_seen_unix_ms?: number
  policy_actions: string[]
}

export interface NodeFlowsSnapshot {
  partial?: boolean
  node_id: number
  source: 'control_link' | 'ssh_control_socket' | 'event_cache' | string
  captured_at?: string
  active_flows: FlowRecord[]
  recent_flows: FlowRecord[]
  devices: NodeLANDeviceSummary[]
}

export interface NodeRoutePolicyResponse {
  node_id: number
  control_link?: ControlLinkConnectOptions | null
  route_policy: NodeRoutePolicy
  publish_queued?: boolean
}

function authHeaders() {
  const token = getAuthToken()
  return token ? { Authorization: `Bearer ${token}` } : undefined
}

export async function runNodeDiagnostics(nodeId: number): Promise<NodeDiagnosticSnapshot> {
  try {
    const response = await axios.post(
      `${API_BASE}/nodes/${nodeId}/diagnostics`,
      {},
      { timeout: 30_000, headers: authHeaders() },
    )
    return response.data?.data as NodeDiagnosticSnapshot
  } catch (cause: any) {
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data)
    throw cause
  }
}

export async function runNodeTraceRoute(nodeId: number, params: TraceRouteParams): Promise<TraceRouteResponse> {
  try {
    const response = await axios.post(
      `${API_BASE}/nodes/${nodeId}/diagnostics/trace-route`,
      params,
      { timeout: 30_000, headers: authHeaders() },
    )
    return response.data?.data as TraceRouteResponse
  } catch (cause: any) {
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data)
    throw cause
  }
}

export async function fetchNodeFlows(
  nodeId: number,
  params: { limit?: number; mac?: string; inbound?: string; user?: string; subscription_id?: number } = {},
  signal?: AbortSignal,
): Promise<NodeFlowsSnapshot> {
  try {
    const query = new URLSearchParams()
    if (params.limit) query.set('limit', String(params.limit))
    if (params.mac) query.set('mac', params.mac)
    if (params.inbound) query.set('inbound', params.inbound)
    if (params.user) query.set('user', params.user)
    if (params.subscription_id) query.set('subscription_id', String(params.subscription_id))
    const suffix = query.toString() ? `?${query.toString()}` : ''
    const response = await axios.get(
      `${API_BASE}/nodes/${nodeId}/flows${suffix}`,
      { timeout: 20_000, headers: authHeaders(), signal },
    )
    return response.data?.data as NodeFlowsSnapshot
  } catch (cause: any) {
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data)
    throw cause
  }
}

export async function fetchNodeRoutePolicy(nodeId: number, signal?: AbortSignal): Promise<NodeRoutePolicyResponse> {
  try {
    const response = await axios.get(
      `${API_BASE}/nodes/${nodeId}/route-policy`,
      { timeout: 15_000, headers: authHeaders(), signal },
    )
    return response.data?.data as NodeRoutePolicyResponse
  } catch (cause: any) {
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data)
    throw cause
  }
}

export async function updateNodeRoutePolicy(
  nodeId: number,
  payload: { control_link?: ControlLinkConnectOptions | null; route_policy?: NodeRoutePolicy },
): Promise<NodeRoutePolicyResponse> {
  try {
    const response = await axios.put(
      `${API_BASE}/nodes/${nodeId}/route-policy`,
      payload,
      { timeout: 20_000, headers: authHeaders() },
    )
    return response.data?.data as NodeRoutePolicyResponse
  } catch (cause: any) {
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data)
    throw cause
  }
}
