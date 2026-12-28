import axios from 'axios'
import { API_BASE, getAuthToken } from './client'
import { normalizeApiErrorPayload } from '../utils/apiError'
import type { ControlLinkConnectOptions, ControlLinkSnapshot, NodeRoutePolicy } from '../utils/zeroRoutePolicy'

export type NodeDiagnosticStatus = 'healthy' | 'degraded' | 'error' | 'unknown' | 'stale' | 'pending' | 'skipped'
export type NodeServiceKind = 'listener' | 'forward' | 'port_forward' | string
export type NodeFaultSegment =
  | 'local_listener'
  | 'admission_capacity'
  | 'external_reachability'
  | 'control_plane'
  | 'publication'
  | 'unknown'
  | ''

export type NodeDiagnosticReason =
  | 'ssh_unavailable'
  | 'zero_unavailable'
  | 'listener_unavailable'
  | 'listener_isolated'
  | 'listener_recovering'
  | 'listener_circuit_open'
  | 'capacity_waiting'
  | 'external_probe_failed'
  | 'legacy_isolated_unknown'
  | 'unverified_legacy_kernel'
  | 'health_timeout'
  | 'control_health_failed'
  | 'incomplete_listener_evidence'
  | 'no_runtime_evidence'
  | 'stale_evidence'
  | 'no_diagnostic_endpoints'
  | 'config_invalid'
  | 'publish_pending'
  | 'not_checked'
  | string

export interface NodeExternalProbeResult {
  status: 'reachable' | 'failed' | 'skipped' | string
  reason?: string
  checked_at?: string | null
  latency_ms?: number | null
  summary?: string
}

export interface NodeExternalProbeSummary {
  attempted: boolean
  status: 'healthy' | 'degraded' | 'skipped' | string
  checked_at?: string | null
  reachable_count: number
  failed_count: number
  skipped_count: number
  summary?: string
  auto_restart_policy?: 'never' | string
}

export interface NodeDiagnosticProtocol {
  name: string
  service_kind?: NodeServiceKind
  protocol: string
  transport?: 'tcp' | 'udp' | 'tcp+udp' | string
  inbound_tag?: string
  landing_name?: string
  landing_protocol?: string
  status: NodeDiagnosticStatus
  reason?: NodeDiagnosticReason
  fault_segment?: NodeFaultSegment
  evidence_source?: string
  checked_at?: string | null
  next_step?: string
  recovery_phase?: string
  capacity_waiting?: boolean
  external_probe?: NodeExternalProbeResult | null
}

export interface NodeRuntimeHealthSummary {
  status: NodeDiagnosticStatus
  reason?: NodeDiagnosticReason
  summary: string
  next_step?: string
  evidence_source?: string
  checked_at?: string | null
  stale?: boolean
  last_anomaly_summary?: string
  last_anomaly_reason?: NodeDiagnosticReason
  last_anomaly_at?: string | null
  control_online: boolean
  forwarding_ready?: boolean | null
  isolated_inbounds?: number
  missing_inbounds?: number
  degraded_reasons?: string[]
  legacy_isolation_without_details?: boolean
  total_count: number
  healthy_count: number
  degraded_count: number
  error_count: number
  pending_count: number
  unknown_count: number
  external_probe?: NodeExternalProbeSummary | null
  routes?: NodeDiagnosticProtocol[]
}

export interface NodeDiagnosticSnapshot {
  node_id: number
  source?: 'ssh' | 'connector' | 'control_link'
  status: NodeDiagnosticStatus
  reason?: NodeDiagnosticReason
  summary?: string
  next_step?: string
  evidence_source?: string
  checked_at?: string | null
  stale?: boolean
  last_anomaly_summary?: string
  last_anomaly_reason?: NodeDiagnosticReason
  last_anomaly_at?: string | null
  forwarding_ready?: boolean | null
  isolated_inbounds?: number
  missing_inbounds?: number
  degraded_reasons?: string[]
  legacy_isolation_without_details?: boolean
  checks: {
    ssh: NodeDiagnosticStatus
    zero: NodeDiagnosticStatus
  }
  control_link?: ControlLinkSnapshot | null
  external_probe?: NodeExternalProbeSummary | null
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

export interface TCPHalfCloseCapabilityStatus {
  status: 'supported' | 'unsupported' | 'unavailable' | string
  supported: boolean
  source: 'control_link' | 'ssh_control_socket' | 'none' | string
  feature: string
  summary: string
}

export interface TCPHalfCloseOutboundOption {
  tag: string
  label: string
  protocol?: string
  source: 'proxy_pool' | 'endpoint_egress' | 'entry_path' | string
  pool_id?: number
  pool_name?: string
  binding?: string
}

export interface NodeTCPHalfCloseOptionsResponse {
  node_id: number
  capability: TCPHalfCloseCapabilityStatus
  outbounds: TCPHalfCloseOutboundOption[]
}

export interface TCPHalfCloseProbeParams {
  target_tag: string
}

export interface TCPHalfCloseStepOutcome {
  status: 'passed' | 'failed' | 'skipped' | string
  latency_ms?: number | null
  bytes_sent: number
  bytes_received: number
  stage?: string
  error_code?: string
  reason?: string
}

export interface TCPHalfCloseSecondStepOutcome {
  status: 'passed' | 'failed' | 'skipped' | string
  latency_ms?: number | null
  bytes_sent: number
  bytes_received: number
  early_response_detected: boolean
  eof_before_response: boolean
  timed_out: boolean
  stage?: string
  error_code?: string
  reason?: string
}

export interface TCPHalfCloseProbeResult {
  operation_id?: string
  core_instance_id?: string
  operation_kind?: string
  protocol?: string
  target_tag: string
  actual_outbound_tag?: string
  probe_target?: string
  verdict: 'passed' | 'failed' | 'inconclusive' | string
  terminal_status?: string
  failure_stage?: string
  error_code?: string
  reason?: string
  control?: TCPHalfCloseStepOutcome | null
  half_close?: TCPHalfCloseSecondStepOutcome | null
  affects_policy_selection: boolean
  affects_outbound_health: boolean
  bypasses_outbound_health_quarantine: boolean
  timeout_ms?: number
  dns_budget_ms?: number
  transport_budget_ms?: number
  deadline_capped?: boolean
  started_at_unix_ms?: number | null
  completed_at_unix_ms?: number | null
  duration_ms?: number | null
}

export interface TCPHalfClosePresentation {
  verdict: 'passed' | 'failed' | 'inconclusive' | string
  verdict_label: string
  tone: 'success' | 'danger' | 'warning' | string
  title: string
  stage_label: string
  summary: string
  next_step?: string
}

export interface NodeTCPHalfCloseProbeResponse {
  node_id: number
  source: 'control_link' | 'ssh_control_socket' | string
  capability_supported: boolean
  checked_at: string
  presentation?: TCPHalfClosePresentation | null
  result: TCPHalfCloseProbeResult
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

export interface RoutePolicyInboundBinding {
  tag: string
  kind: 'protocol_endpoint' | 'network_entry' | 'port_forward' | string
  label: string
  listen: string
  system_egress_kind: 'direct' | 'proxy_pool' | 'custom_egress' | 'forward_target' | string
  system_egress_target: string
  system_egress_label: string
  editable_in_route_policy: boolean
}

export interface RoutePolicyOutboundOption {
  tag: string
  label: string
  source: 'proxy_pool' | 'endpoint_egress' | 'entry_path' | string
  kind: 'outbound' | 'group' | string
  pool_id?: number
  pool_name?: string
}

export interface RoutePolicyProxyPoolOption {
  id: number
  name: string
  default_target: string
  outbounds: Array<{ tag: string; protocol: string; supports_udp: boolean }>
  groups: Array<{ tag: string; type: string; member_count: number }>
}

export interface RoutePolicyPublishStatus {
  state: 'idle' | 'queued' | 'applied' | 'reconciling' | 'failed' | 'disabled' | string
  label: string
  last_published_at?: string | null
  last_error?: string
  applied_config_sha256?: string
  desired_config_sha256?: string
}

export interface RoutePolicyEffectiveSummary {
  evidence_mode: 'live_control_link' | 'config_preview' | string
  evidence_note: string
  default_egress_type: string
  default_egress_label: string
  rule_order_note: string
  dns_relation_note: string
  inbounds: RoutePolicyInboundBinding[]
  available_outbounds: RoutePolicyOutboundOption[]
  available_proxy_pools: RoutePolicyProxyPoolOption[]
  publish_status: RoutePolicyPublishStatus
}

export interface ManagementConnectionChannel {
  channel: 'reverse_control' | 'event_webhook' | 'maintenance_download' | string
  title: string
  initiator: string
  initiator_label: string
  detour_support: 'supported' | 'unsupported' | 'unknown' | 'panel_managed' | string
  detour_policy: 'direct' | 'fixed_proxy' | string
  configured_exit?: string
  effective_exit: string
  effective_exit_state?: 'direct' | 'fixed_proxy' | 'legacy_direct' | 'pending_confirmation' | string
  online?: boolean | null
  phase?: string
  last_success_at?: string | null
  last_error?: string
  note: string
}

export interface NodeManagementConnectionsView {
  channels: ManagementConnectionChannel[]
  reverse_control_detour_known: boolean
  reverse_control_detour_ready: boolean
  ssh_rescue_available: boolean
  ssh_rescue_summary: string
  maintenance_notify_supported: boolean
  kernel_version?: string
}

export interface NodeRoutePolicyResponse {
  node_id: number
  control_link?: ControlLinkConnectOptions | null
  route_policy: NodeRoutePolicy
  publish_queued?: boolean
  effective_summary?: RoutePolicyEffectiveSummary
  management_connections?: NodeManagementConnectionsView
}

export interface RoutePolicyPreviewIssue {
  location: string
  field: string
  message: string
  suggestion?: string
}

export interface RoutePolicyPreviewRule {
  order: number
  source: 'custom' | 'system' | 'default' | string
  name: string
  condition: string
  action: string
  editable: boolean
}

export interface RoutePolicyPreviewResponse {
  valid: boolean
  evidence_mode: 'live_control_link' | 'config_preview' | string
  validation_errors: RoutePolicyPreviewIssue[]
  warnings: string[]
  changes: string[]
  effective_rule_order: RoutePolicyPreviewRule[]
  impact_scope: {
    affects_business_routing: boolean
    affects_management_connection: boolean
    affected_inbounds: string[]
    ssh_rescue_preserved: boolean
  }
}

export interface ManagementConnectionTestStep {
  key: string
  label: string
  status: 'ok' | 'warning' | 'error' | 'skipped' | string
  detail: string
}

export interface ManagementConnectionTestResponse {
  node_id: number
  target: string
  ok: boolean
  tested_at: string
  steps: ManagementConnectionTestStep[]
}

function authHeaders() {
  const token = getAuthToken()
  return token ? { Authorization: `Bearer ${token}` } : undefined
}

export async function runNodeDiagnostics(
  nodeId: number,
  options: { include_external_probe?: boolean } = {},
): Promise<NodeDiagnosticSnapshot> {
  try {
    const response = await axios.post(
      `${API_BASE}/nodes/${nodeId}/diagnostics`,
      options.include_external_probe ? { include_external_probe: true } : {},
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

export async function fetchNodeTCPHalfCloseOptions(
  nodeId: number,
  signal?: AbortSignal,
): Promise<NodeTCPHalfCloseOptionsResponse> {
  try {
    const response = await axios.get(
      `${API_BASE}/nodes/${nodeId}/diagnostics/tcp-half-close/options`,
      { timeout: 15_000, headers: authHeaders(), signal },
    )
    return response.data?.data as NodeTCPHalfCloseOptionsResponse
  } catch (cause: any) {
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data)
    throw cause
  }
}

export async function runNodeTCPHalfCloseProbe(
  nodeId: number,
  params: TCPHalfCloseProbeParams,
): Promise<NodeTCPHalfCloseProbeResponse> {
  try {
    const response = await axios.post(
      `${API_BASE}/nodes/${nodeId}/diagnostics/tcp-half-close`,
      { target_tag: params.target_tag },
      { timeout: 30_000, headers: authHeaders() },
    )
    return response.data?.data as NodeTCPHalfCloseProbeResponse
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

export async function previewNodeRoutePolicy(
  nodeId: number,
  payload: { control_link?: ControlLinkConnectOptions | null; route_policy?: NodeRoutePolicy },
): Promise<RoutePolicyPreviewResponse> {
  try {
    const response = await axios.post(
      `${API_BASE}/nodes/${nodeId}/route-policy/preview`,
      payload,
      { timeout: 20_000, headers: authHeaders() },
    )
    return response.data?.data as RoutePolicyPreviewResponse
  } catch (cause: any) {
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data)
    throw cause
  }
}

export async function testNodeManagementConnection(
  nodeId: number,
  payload: { target: 'reverse_control' | 'event_webhook' | 'ssh_rescue'; control_link?: ControlLinkConnectOptions | null },
): Promise<ManagementConnectionTestResponse> {
  try {
    const response = await axios.post(
      `${API_BASE}/nodes/${nodeId}/management-connection/test`,
      payload,
      { timeout: 20_000, headers: authHeaders() },
    )
    return response.data?.data as ManagementConnectionTestResponse
  } catch (cause: any) {
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data)
    throw cause
  }
}
