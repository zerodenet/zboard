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
  principal_key?: string
  principal?: string
  user?: string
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
  params: { limit?: number; mac?: string } = {},
  signal?: AbortSignal,
): Promise<NodeFlowsSnapshot> {
  try {
    const query = new URLSearchParams()
    if (params.limit) query.set('limit', String(params.limit))
    if (params.mac) query.set('mac', params.mac)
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
