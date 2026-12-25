import axios, { AxiosError } from 'axios'
import { expireAuthSession, isAuthSessionExpired, resetAuthSessionExpired } from '../utils/authSession'
import { normalizeApiErrorPayload } from '../utils/apiError'
import { appendQueryID, type QueryID } from './queryID'
import { requirePageResponse } from './pageResponse'
import type { TicketAttachment } from './files'
import type { EventDelivery, NodeRuntimeHealthSummary } from './nodeDiagnostics'
import type { ControlLinkSnapshot } from '../utils/zeroRoutePolicy'

export const API_BASE = import.meta.env.VITE_API_BASE || '/api/v1'

export function isPublicPluginRequest(config: { method?: string; url?: string; params?: any }) {
 return config.method === 'get' && (config.url === '/plugin-ui/composition' && config.params?.surface === 'public' || config.url === '/plugin-ui/slots' && config.params?.surface === 'public' && config.params?.slot === 'auth.login.methods') || config.method === 'post' && /^\/plugin-ui\/[a-zA-Z0-9._-]+\/identity-start$/.test(config.url || '')
}

const tokenKey = 'zboard.auth.token'
export const MAINTENANCE_STATE_EVENT = 'zboard:maintenance-state'

export const api = axios.create({
  baseURL: API_BASE,
  timeout: 30_000
})

api.interceptors.request.use((cfg) => {
  const loginMethods = isPublicPluginRequest(cfg)
  // Reauthentication only verifies identity. Never queue or replay business calls.
  if (isAuthSessionExpired() && cfg.url !== '/auth/login' && cfg.url !== '/auth/me' && !loginMethods) {
    throw new AxiosError('登录已过期，请重新登录后确认并重试操作。', 'AUTH_SESSION_EXPIRED', cfg)
  }
  const token = localStorage.getItem(tokenKey)
  if (token) {
    cfg.headers = cfg.headers || {}
    cfg.headers.Authorization = `Bearer ${token}`
  }
  return cfg
})

api.interceptors.response.use(
  response => {
    const credential = response.config.headers?.Authorization
    if (!isPublicPluginRequest(response.config) && typeof credential === 'string' && credential.startsWith('Bearer ') && credential !== `Bearer ${getAuthToken()}`) {
      throw new AxiosError('登录身份已变化，请刷新后核对操作结果。', 'AUTH_SESSION_CHANGED', response.config)
    }
    return response
  },
  (cause) => {
    const pluginManagement = /^\/(?:api\/v1\/)?admin\/(?:plugins|plugin-market)(?:\/|\?|$)/.test(cause?.config?.url || '')
    if (cause?.response) cause.response.data = normalizeApiErrorPayload(cause.response.data, pluginManagement ? 'plugin-management' : undefined)
    const token = getAuthToken()
    const config = cause?.config
    // Only the credential used by this request can invalidate the current login.
    // Password confirmations and plugin proofs have their own expiry lifecycle.
    if (cause?.response?.status === 401 && token && config?.headers?.Authorization === `Bearer ${token}` && config.url !== '/auth/login' && !isPublicPluginRequest(config)) {
      if (config.headers['X-Plugin-Session'] || config.url?.startsWith('/account/security/')) {
        verifyAuthSession(token)
      } else {
        expireAuthSession()
      }
    }
		const maintenance = cause?.response?.status === 503 ? cause?.response?.data?.data?.maintenance : null
		if (maintenance && typeof window !== 'undefined') {
			window.dispatchEvent(new CustomEvent(MAINTENANCE_STATE_EVENT, { detail: maintenance }))
		}
    return Promise.reject(cause)
  },
)

let sessionVerification: { token: string; promise: Promise<void> } | undefined
function verifyAuthSession(token: string) {
  if (sessionVerification?.token === token) return
  const promise = api.get('/auth/me').then(() => undefined).catch(() => undefined)
    .finally(() => { if (sessionVerification?.promise === promise) sessionVerification = undefined })
  sessionVerification = { token, promise }
}

export function getAuthToken() {
  return localStorage.getItem(tokenKey) || ''
}

export function setAuthToken(token: string, resetExpiry = true) {
  if (resetExpiry) resetAuthSessionExpired()
  const changed = getAuthToken() !== token
  localStorage.setItem(tokenKey, token)
  if (changed && typeof window !== 'undefined') window.dispatchEvent(new Event('zboard:plugin-ui-identity-changed'))
}

export function clearAuthToken() {
  localStorage.removeItem(tokenKey)
  if (typeof window !== 'undefined') window.dispatchEvent(new Event('zboard:plugin-ui-identity-changed'))
}

function unwrap(response: any) {
  return response.data?.data || null
}

export interface PageMeta {
  offset: number
  limit: number
  total: number
  next_cursor: string | null
  previous_cursor: string | null
}

export interface PageResult<T, A extends Record<string, unknown> = Record<string, unknown>, F extends Record<string, unknown> = Record<string, unknown>> {
  items: T[]
  page: PageMeta
  aggregates: A
  facets: F
  /** @deprecated Use page.total. */
  total: number
  /** @deprecated Use page.offset. */
  offset: number
  /** @deprecated Use page.limit. */
  limit: number
}

export interface ApiRequestOptions {
  signal?: AbortSignal
}

export function normalizePageResult<T, A extends Record<string, unknown> = Record<string, unknown>, F extends Record<string, unknown> = Record<string, unknown>>(
  data: any,
  fallbackOffset = 0,
  fallbackLimit = 50,
): PageResult<T, A, F> {
  const source = data && typeof data === 'object' ? data : {}
  const pageSource = source.page && typeof source.page === 'object' ? source.page : source
  const numberOr = (value: unknown, fallback: number) => {
    const parsed = Number(value)
    return Number.isFinite(parsed) && parsed >= 0 ? parsed : fallback
  }
  const page: PageMeta = {
    offset: numberOr(pageSource.offset, fallbackOffset),
    limit: Math.max(1, numberOr(pageSource.limit, fallbackLimit)),
    total: numberOr(pageSource.total, 0),
    next_cursor: typeof pageSource.next_cursor === 'string' ? pageSource.next_cursor : null,
    previous_cursor: typeof pageSource.previous_cursor === 'string' ? pageSource.previous_cursor : null,
  }
  return {
    items: Array.isArray(source.items) ? source.items : [],
    page,
    aggregates: (source.aggregates && typeof source.aggregates === 'object' ? source.aggregates : {}) as A,
    facets: (source.facets && typeof source.facets === 'object' ? source.facets : {}) as F,
    total: page.total,
    offset: page.offset,
    limit: page.limit,
  }
}

function appendPageParams(query: URLSearchParams, params: { offset?: number; limit?: number; q?: string; sort?: string; direction?: 'asc' | 'desc'; cursor?: string; from?: string; to?: string }) {
	query.set('paged', 'true')
	if (params.offset !== undefined) query.set('offset', String(params.offset))
	if (params.limit !== undefined) query.set('limit', String(params.limit))
	if (params.q) query.set('q', params.q)
	if (params.sort) query.set('sort', params.sort)
	if (params.direction) query.set('direction', params.direction)
	if (params.cursor) query.set('cursor', params.cursor)
	if (params.from) query.set('from', params.from)
	if (params.to) query.set('to', params.to)
}

export interface SetupStatus {
	installed: boolean
	site_name?: string
	site_url?: string
	allow_registration?: boolean
	version: string
}

export interface InstallRequest {
	site_name: string
	site_url: string
	allow_registration: boolean
	admin_email: string
	admin_password: string
}

export async function getSetupStatus(): Promise<SetupStatus> {
	const response = await api.get('/setup/status')
	return unwrap(response)
}

export async function installZboard(body: InstallRequest) {
	const response = await api.post('/setup/install', body)
	return unwrap(response)
}

export async function updateSiteSettings(body: Pick<InstallRequest, 'site_name' | 'site_url' | 'allow_registration'>) {
	const response = await api.put('/admin/settings', body)
	return unwrap(response)
}

export interface SystemConfig {
  default_value?: number
	id: number
	config_key: string
	name: string
	value?: unknown
	value_type: 'string' | 'bool' | 'int' | 'json'
	description: string
	is_public: boolean
	is_secret: boolean
	configured: boolean
	revision: number
	updated_at: string
	input?: {
		control: 'text' | 'textarea' | 'url' | 'email' | 'hostname' | 'password' | 'integer' | 'port' | 'switch' | 'select' | 'json'
		required?: boolean
		min?: number
		max?: number
		step?: number
		max_bytes?: number
		placeholder?: string
		options?: Array<{ label: string; value: string }>
	}
}

export async function fetchSystemConfigs(): Promise<SystemConfig[]> {
	const response = await api.get('/admin/system-configs')
	return unwrap(response) || []
}

export async function fetchPublicSystemConfigs(): Promise<SystemConfig[]> {
	const response = await api.get('/system/configs')
	return unwrap(response) || []
}

export async function updateSystemConfig(key: string, value: unknown, expectedRevision: number): Promise<SystemConfig> {
	const response = await api.put(`/admin/system-configs/${encodeURIComponent(key)}`, {
		value,
		expected_revision: expectedRevision
	})
	return unwrap(response)
}

export type EmailTemplateCategory = 'registration' | 'operational'

export interface EmailTemplate {
	id: number
	name: string
	slug: string
	category: EmailTemplateCategory
	trigger_key?: 'user.registered'
	subject_template: string
	body_template: string
	is_active: boolean
	sort_order: number
	revision: number
	created_at: string
	updated_at: string
}

export interface EmailTemplateWriteRequest {
	name: string
	slug: string
	category: EmailTemplateCategory
	subject_template: string
	body_template: string
	is_active: boolean
	sort_order: number
	expected_revision?: number
}

export interface EmailTemplatePreview {
	subject: string
	body: string
	variables: Record<string, string>
}

export async function fetchEmailTemplates(category?: EmailTemplateCategory): Promise<EmailTemplate[]> {
	const query = category ? `?category=${encodeURIComponent(category)}` : ''
	const response = await api.get(`/admin/email-templates${query}`)
	return unwrap(response) || []
}

export async function createEmailTemplate(payload: EmailTemplateWriteRequest): Promise<EmailTemplate> {
	const response = await api.post('/admin/email-templates', payload)
	return unwrap(response)
}

export async function updateEmailTemplate(id: number, payload: EmailTemplateWriteRequest): Promise<EmailTemplate> {
	const response = await api.put(`/admin/email-templates/${id}`, payload)
	return unwrap(response)
}

export async function deleteEmailTemplate(id: number): Promise<void> {
	await api.delete(`/admin/email-templates/${id}`)
}

export async function previewEmailTemplate(payload: Pick<EmailTemplateWriteRequest, 'category' | 'subject_template' | 'body_template'>): Promise<EmailTemplatePreview> {
	const response = await api.post('/admin/email-templates/preview', payload)
	return unwrap(response)
}

export interface SMTPTestResult {
	mode: 'connection' | 'delivery'
	tls_mode: 'starttls' | 'implicit'
	authenticated: boolean
	recipient?: string
	duration_ms: number
}

export async function testSMTP(mode: 'connection' | 'delivery', recipient?: string): Promise<SMTPTestResult> {
	const response = await api.post('/admin/smtp/test', { mode, ...(recipient ? { recipient } : {}) })
	return unwrap(response)
}

export interface ProtocolKernelCapability {
	supported: boolean
	reason?: string
	minimum_zero_version?: string
}

export interface VersionInfo {
	version: string
	name: string
	zero_kernel_contract: 'legacy' | 'native-local' | 'native-local-mieru'
	zero_local_version?: string
	protocol_capabilities: Record<string, ProtocolKernelCapability>
}

export async function getVersion(): Promise<VersionInfo> {
  const response = await api.get('/version')
  return unwrap(response)
}

export async function me() {
  const response = await api.get('/auth/me')
  return unwrap(response)
}

export async function login(email: string, password: string) {
	const response = await api.post('/auth/login', { email, password })
  return unwrap(response)
}

export interface RegistrationCodeResult {
	sent: boolean
	expires_in: number
	resend_after: number
}

export async function requestRegistrationCode(email: string): Promise<RegistrationCodeResult> {
	const response = await api.post('/auth/register/code', { email })
	return unwrap(response)
}

export async function register(body: { email: string; password: string; verification_code?: string }) {
  const response = await api.post('/auth/register', body)
  return unwrap(response)
}

export async function fetchNodes() {
  const response = await api.get('/nodes')
  return unwrap(response) || []
}

export interface NodeCounterEvidence {
 projection_issue?: string
	known: boolean
	source: string
	latest_source_known: boolean
	stats_source_known: boolean
	latest_reference?: string
	stats_reference?: string
	counter_received_at?: string | null
	latest_occurred_at?: string | null
	latest_received_at?: string | null
	stats_occurred_at?: string | null
	stats_received_at?: string | null
}

export interface NodeTrafficUsage {
	used_bytes: number
	sampled_at: string
	reset_at?: string
}

export interface AdminNodeListItem {
	traffic_usage?: NodeTrafficUsage | null
	observation?: NodeCounterEvidence
	id: number
	name: string
	region: string
	address: string
	status: number
	lifecycle_status: 'active' | 'maintenance' | 'retired' | 'deleting' | 'archived'
 archived_at?: string
	is_enabled: boolean
	kernel_impl?: string
	version?: string
	connector_last_seen_at?: string
	connector_online: boolean
	control_link_online?: boolean
	control_link_connected_at?: string
	control_link_phase?: string
	control_link_version?: string
	control_link_health_updated_at?: string
	maintenance_notify_supported?: boolean
	management_capabilities?: {
		control_link_online: boolean
		maintenance_notify: boolean
		ssh_verified: boolean
		connector_online: boolean
		can_wake_stopped_kernel: boolean
		kernel_driver_supported?: boolean
		kernel_capabilities: {
			supports_control_link: boolean
			supports_maintenance_notify: boolean
			supports_connector: boolean
			supports_hot_config_reload: boolean
			supports_ssh_management: boolean
			requires_control_health: boolean
		}
	}
	ssh_configured: boolean
	ssh_jump_node_id?: number
	ssh_verified_at?: string
	enabled_protocol_count: number
	kernel_state?: NodeKernelState
	event_delivery?: EventDelivery
	runtime_health?: NodeRuntimeHealthSummary | null
	created_at: string
	updated_at: string
}

export interface AdminNodeDetail extends AdminNodeListItem {
	config?: string
	control_link?: ControlLinkSnapshot | null
	control_link_core_instance_id?: string
	control_link_version?: string
	control_link_health_announced?: boolean
	control_link_health_updated_at?: string
	control_link_features?: string[]
	remark: string
	last_seen_at?: string
	last_sync_at?: string
	version: string
	ssh_host: string
	ssh_port: number
	ssh_user: string
	ssh_auth_method: 'password' | 'private_key'
	ssh_privilege_mode: 'none' | 'sudo' | 'su'
	ssh_privilege_password_configured: boolean
	ssh_host_key_fingerprint: string
	node_credential_prefix?: string
	node_credential_revoked_at?: string
	traffic_secret_prefix?: string
	traffic_secret_revoked_at?: string
	uptime_seconds: number
	active_flows: number
	bytes_up: number
	bytes_down: number
}

export async function fetchNodesPage(params: {
	offset?: number
	limit?: number
	q?: string
	nodeId?: number
	sshJumpForNodeId?: number
	region?: string
	lifecycleStatus?: string
	enabled?: boolean
	connectorOnline?: boolean
	kernelStatus?: string
	kernelVersion?: string
	sort?: string
	direction?: 'asc' | 'desc'
} = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminNodeListItem>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.nodeId) query.set('node_id', String(params.nodeId))
	if (params.sshJumpForNodeId) query.set('ssh_jump_for_node_id', String(params.sshJumpForNodeId))
	if (params.region) query.set('region', params.region)
	if (params.lifecycleStatus) query.set('lifecycle_status', params.lifecycleStatus)
	if (params.enabled !== undefined) query.set('enabled', String(params.enabled))
	if (params.connectorOnline !== undefined) query.set('connector_online', String(params.connectorOnline))
	if (params.kernelStatus) query.set('kernel_status', params.kernelStatus)
	if (params.kernelVersion) query.set('kernel_version', params.kernelVersion)
	const response = await api.get(`/nodes?${query}`, { signal: options.signal })
	return normalizePageResult<AdminNodeListItem>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchNode(id: number, options: ApiRequestOptions = {}): Promise<AdminNodeDetail> {
	const response = await api.get(`/nodes/${id}`, { signal: options.signal })
	return unwrap(response)
}

export async function resetNodeTraffic(id: number): Promise<NodeTrafficUsage> {
	return unwrap(await api.post(`/nodes/${id}/traffic/reset`))
}

export type NodeAddressCandidateSource = 'node_address' | 'node_address_dns' | 'ssh_host' | 'ssh_host_dns' | 'ssh_global'

export interface NodeAddressCandidate {
	address: string
	source: NodeAddressCandidateSource
}

export interface NodeAddressCandidates {
	node_id: number
	policy: 'public_only'
	ipv4: NodeAddressCandidate[]
	ipv6: NodeAddressCandidate[]
	recommended_ipv4?: string
	recommended_ipv6?: string
	ssh_probe_status: 'not_configured' | 'not_verified' | 'succeeded' | 'failed'
	warnings?: string[]
}

export async function fetchNodeAddressCandidates(nodeId: number, options: ApiRequestOptions = {}): Promise<NodeAddressCandidates> {
	const response = await api.get(`/admin/nodes/${nodeId}/address-candidates`, { signal: options.signal })
	const result = unwrap(response) as NodeAddressCandidates
	// Older servers serialize empty Go slices as null. Keep the array contract
	// at the API boundary so forms still permit manual address entry.
	return { ...result, ipv4: result.ipv4 ?? [], ipv6: result.ipv6 ?? [] }
}

export interface NodeLoadSnapshot {
	node_id: number
	sampled_at: string
	cpu_core_count: number
	load_average_1: number
	load_average_5: number
	load_average_15: number
	memory_total_bytes: number
	memory_available_bytes: number
	root_total_bytes: number
	root_available_bytes: number
	uptime_seconds: number
	latency_ms: number
}

export async function fetchNodeLoad(id: number, options: ApiRequestOptions = {}): Promise<NodeLoadSnapshot> {
	const response = await api.get(`/nodes/${id}/load`, { signal: options.signal })
	return unwrap(response)
}

export async function createNode(payload: any) {
  const response = await api.post('/nodes', payload)
  return unwrap(response)
}

export async function updateNode(nodeId: number, payload: any) {
  const response = await api.put(`/nodes/${nodeId}`, payload)
  return unwrap(response)
}

export async function deleteNode(nodeId: number) {
  const response = await api.delete(`/nodes/${nodeId}`, { timeout: 510_000 })
  return unwrap(response)
}

export async function testNodeSSH(nodeId: number) {
  const response = await api.post('/nodes/ssh/test', { node_id: nodeId })
  return unwrap(response)
}

export async function updateNodeSSH(nodeId: number, payload: {
  ssh_jump_node_id?: number
  ssh_host: string
  ssh_port: number
  ssh_user: string
  ssh_auth_method: 'password' | 'private_key'
  ssh_privilege_mode: 'none' | 'sudo' | 'su'
  ssh_password?: string
  ssh_private_key?: string
  ssh_private_key_passphrase?: string
  ssh_privilege_password?: string
}) {
  const response = await api.put(`/nodes/${nodeId}/ssh`, payload)
  return unwrap(response)
}

export async function resetNodeSSHHostKey(nodeId: number) {
  const response = await api.post(`/nodes/${nodeId}/ssh/host-key/reset`)
  return unwrap(response)
}

export interface NodeKernelState {
  node_id: number
  status: 'unknown' | 'not_installed' | 'healthy' | 'degraded' | 'failed' | 'rollback_failed' | 'unsupported' | 'publishing' | 'apply_failed' | 'reconciling'
  phase: string
  recommended_action: string
  platform_os: string
  architecture: string
  libc: string
  desired_version: string
  installed_version: string
  desired_sha256: string
  installed_sha256: string
  desired_config_sha256: string
  applied_config_sha256: string
  service_status: string
  control_status: string
  last_error: string
  active_operation_id?: number
  last_detected_at?: string
  last_healthy_at?: string
  created_at?: string
  updated_at?: string
}

export interface NodeKernelOperation {
  id: number
  node_id: number
  operation_type: string
  status: 'running' | 'succeeded' | 'failed' | 'unknown' | 'deferred' | 'reconciling' | 'superseded'
  phase: string
  desired_version: string
  result_summary: string
  error: string
  created_at: string
}

export interface ZeroRelease {
  version: string
  tag: string
  prerelease: boolean
  artifact_url: string
  artifact_sha256: string
  artifact_size: number
}

export interface ZeroReleaseOption {
  version: string
  tag: string
  published_at?: string
  prerelease: boolean
  gnu_available: boolean
  musl_available: boolean
}

export async function fetchNodeKernel(nodeId: number, options: ApiRequestOptions = {}): Promise<{ state: NodeKernelState; operations: NodeKernelOperation[] }> {
  const response = await api.get(`/nodes/${nodeId}/kernel`, { signal: options.signal })
  return unwrap(response)
}

export async function detectNodeKernel(nodeId: number) {
  const response = await api.post(`/nodes/${nodeId}/kernel/detect`)
  return unwrap(response)
}

export async function reconcileNodeKernel(
  nodeId: number,
  options: { version: string; allow_downgrade?: boolean; cached_artifact_sha256?: string },
): Promise<AdminTask> {
  const response = await api.post(`/nodes/${nodeId}/kernel/reconcile`, options)
  return unwrap(response)
}

export async function rollbackNodeKernel(nodeId: number, options: { target_operation_id?: number; idempotency_key?: string } = {}): Promise<AdminTask> {
  const response = await api.post(`/nodes/${nodeId}/kernel/rollback`, options)
  return unwrap(response)
}

export async function reconcileNodeMaintenance(nodeId: number, options: { renotify?: boolean } = {}): Promise<{ operation_id?: number; outcome?: string; message?: string }> {
  const response = await api.post(`/nodes/${nodeId}/kernel/maintenance/reconcile`, options)
  return unwrap(response)
}

export async function acknowledgeNodeMaintenanceRepair(nodeId: number): Promise<{ cleared: boolean; verified_version: string }> {
  const response = await api.post(`/nodes/${nodeId}/kernel/maintenance/acknowledge-repair`, {})
  return unwrap(response)
}

export interface NodeBootstrapTokenView {
  node_id: number
  active: boolean
  token?: string
  token_prefix?: string
  expires_at?: string
  expired?: boolean
  exhausted?: boolean
  max_uses?: number
  used_count?: number
  version?: string
  enable_bbr?: boolean
  control_link?: boolean
  created_at?: string
  panel_url?: string
  script_url?: string
  install_command?: string
  download_command?: string
}

export interface IssueNodeBootstrapTokenRequest {
  ttl_minutes?: number
  max_uses?: number
  version?: string
  enable_bbr?: boolean
  control_link?: boolean
  announce_health_on_connect?: boolean
  connect_timeout_ms?: number
  auto_subscribe_events?: string[]
}

export async function fetchNodeBootstrapToken(nodeId: number, options: ApiRequestOptions = {}): Promise<NodeBootstrapTokenView> {
  const response = await api.get(`/nodes/${nodeId}/bootstrap-token`, { signal: options.signal })
  return unwrap(response)
}

export async function issueNodeBootstrapToken(nodeId: number, payload: IssueNodeBootstrapTokenRequest = {}): Promise<NodeBootstrapTokenView> {
  const response = await api.post(`/nodes/${nodeId}/bootstrap-token`, payload)
  return unwrap(response)
}

export async function revokeNodeBootstrapToken(nodeId: number): Promise<NodeBootstrapTokenView> {
  const response = await api.delete(`/nodes/${nodeId}/bootstrap-token`)
  return unwrap(response)
}

export async function fetchNodeInstallScript(): Promise<string> {
  const response = await api.get('/admin/node-install-script', { responseType: 'text' })
  return typeof response.data === 'string' ? response.data : String(response.data ?? '')
}

export async function fetchLatestZeroRelease(): Promise<ZeroRelease> {
  const response = await api.get('/admin/kernel/releases/latest')
  return unwrap(response)
}

export async function fetchZeroReleases(options: ApiRequestOptions = {}): Promise<ZeroReleaseOption[]> {
  const response = await api.get('/admin/kernel/releases', { signal: options.signal })
  return unwrap(response)
}

export interface KernelReleaseProxyView {
  mode: 'direct' | 'http' | 'socks5' | string
  scheme?: string
  address?: string
  username?: string
  has_password: boolean
  timeout_seconds: number
}

export interface KernelReleaseProxyUpdatePayload {
  mode: 'direct' | 'http' | 'socks5'
  scheme?: string
  address?: string
  username?: string
  password?: string
  clear_password?: boolean
  timeout_seconds?: number
}

export interface KernelReleaseProxyTestResult {
  ok: boolean
  mode: string
  stage: string
  release_tag?: string
  release_count?: number
  manifest_tested?: boolean
  latency_ms: number
  error?: string
}

export interface CachedKernelArtifact {
  version: string
  tag: string
  os: string
  arch: string
  abi: string
  artifact_name: string
  artifact_sha256: string
  binary_name: string
  binary_sha256: string
  git_commit?: string
  trust_source: string
  size: number
  cached_at: string
  last_used_at: string
}

export async function fetchKernelReleaseProxy(options: ApiRequestOptions = {}): Promise<KernelReleaseProxyView> {
  const response = await api.get('/admin/kernel/release-proxy', { signal: options.signal })
  return unwrap(response)
}

export async function updateKernelReleaseProxy(payload: KernelReleaseProxyUpdatePayload): Promise<KernelReleaseProxyView> {
  const response = await api.put('/admin/kernel/release-proxy', payload)
  return unwrap(response)
}

export async function testKernelReleaseProxy(payload: {
  mode?: 'direct' | 'http' | 'socks5'
  scheme?: string
  address?: string
  username?: string
  password?: string
  timeout_seconds?: number
  use_saved?: boolean
} = {}): Promise<KernelReleaseProxyTestResult> {
  const response = await api.post('/admin/kernel/release-proxy/test', payload)
  return unwrap(response)
}

export async function fetchCachedKernelArtifacts(options: ApiRequestOptions = {}): Promise<CachedKernelArtifact[]> {
  const response = await api.get('/admin/kernel/cached-artifacts', { signal: options.signal })
  return unwrap(response)
}

export interface NodeSSHTerminalTicket {
	ticket: string
	expires_at: number
}

export async function createNodeSSHTerminalTicket(nodeId: number): Promise<NodeSSHTerminalTicket> {
	const response = await api.post(`/nodes/${nodeId}/ssh/terminal-ticket`)
	return unwrap(response)
}

export function buildNodeSSHTerminalURL(nodeId: number, ticket: string): string {
	const base = new URL(API_BASE, `${window.location.origin}/`)
	base.protocol = base.protocol === 'https:' ? 'wss:' : 'ws:'
	base.pathname = `${base.pathname.replace(/\/$/, '')}/nodes/${nodeId}/ssh/terminal`
	base.search = ''
	base.searchParams.set('ticket', ticket)
	return base.toString()
}

export async function rotateNodeConnectorCredential(nodeId: number) {
  const response = await api.post(`/nodes/${nodeId}/connector-credential`)
  return unwrap(response)
}

export async function revokeNodeConnectorCredential(nodeId: number) {
  const response = await api.delete(`/nodes/${nodeId}/connector-credential`)
  return unwrap(response)
}

export async function rotateNodeReportCredential(nodeId: number) {
  const response = await api.post(`/nodes/${nodeId}/report-credential`)
  return unwrap(response)
}

export async function revokeNodeReportCredential(nodeId: number) {
  const response = await api.delete(`/nodes/${nodeId}/report-credential`)
  return unwrap(response)
}

export type ProtocolEndpointChangeEffect = 'none' | 'management' | 'billing' | 'delivery' | 'runtime' | 'credential_placement'

export interface ProtocolEndpointNodeGroupMembership {
	node_group_id: number
	name: string
	code: string
	description: string
	is_enabled: boolean
	revision: number
	sort_order: number
}

export interface ProtocolEndpointNodeGroupMembershipChange {
	node_group_id: number
	expected_revision: number
	member: boolean
}

export interface ProtocolEndpointNodeGroupMutationResult {
	added_node_group_ids?: number[]
	removed_node_group_ids?: number[]
	affected_node_ids?: number[]
	publish_status: 'queued' | 'not_required'
	reconcile_tasks?: AdminTask[]
}

export interface ProtocolEndpointMutationTiming {
	validation_ms: number
	transaction_ms: number
	task_enqueue_ms: number
	response_preparation_ms: number
	server_total_ms: number
}

export interface ProtocolEndpointMutationResult {
	protocol_endpoint: Record<string, unknown>
	effect: ProtocolEndpointChangeEffect
	effects: ProtocolEndpointChangeEffect[]
	publish_status: 'queued' | 'not_required'
	affected_node_ids?: number[]
	node_group_memberships: ProtocolEndpointNodeGroupMembership[]
	node_group_membership?: ProtocolEndpointNodeGroupMutationResult
	timing: ProtocolEndpointMutationTiming
}

export async function createProtocolEndpoint(payload: any): Promise<ProtocolEndpointMutationResult> {
  const response = await api.post('/admin/protocol-endpoints', payload)
  return unwrap(response)
}

export interface ProtocolEndpointEgressParseResult {
	protocol: string
	config: Record<string, unknown>
}

export async function parseProtocolEndpointEgress(input: string): Promise<ProtocolEndpointEgressParseResult> {
	const response = await api.post('/admin/protocol-endpoints/egress/parse', { input })
	return unwrap(response)
}

export interface ProtocolEndpointOrderItem {
	id: number
	node_id: number
	name: string
	protocol: string
	egress_protocol?: string
	is_active: boolean
	sort_order: number
}

export interface ProtocolEndpointOrderSnapshot {
	items: ProtocolEndpointOrderItem[]
	version: string
	total: number
}

export interface ProtocolEndpointOrderMutationResult extends ProtocolEndpointOrderSnapshot {
	effect: 'delivery'
	publish_status: 'not_required'
}

export async function fetchProtocolEndpointOrder(): Promise<ProtocolEndpointOrderSnapshot> {
	const response = await api.get('/admin/protocol-endpoints/order')
	return unwrap(response)
}

export async function updateProtocolEndpointOrder(payload: {
	ordered_ids: number[]
	expected_version: string
}): Promise<ProtocolEndpointOrderMutationResult> {
	const response = await api.put('/admin/protocol-endpoints/order', payload)
	return unwrap(response)
}

export interface RealityKeyPair {
	private_key: string
	public_key: string
	short_id: string
}

export async function generateRealityKeyPair(): Promise<RealityKeyPair> {
	const response = await api.post('/admin/protocol-endpoints/reality-keypair')
	return unwrap(response)
}

export interface RealityTemplate extends RealityKeyPair {
	preset: string
	label: string
	server_name: string
	client_fingerprint: string
}

export async function generateRealityTemplate(preset = 'compatible'): Promise<RealityTemplate> {
	const response = await api.post('/admin/protocol-endpoints/reality-template', { preset })
	return unwrap(response)
}

export interface RealityProbeResult {
	server_name: string
	available: boolean
	status: 'available' | 'timeout' | 'certificate' | 'unsupported' | 'unreachable'
	latency_ms: number
}

export interface RealityProbeSnapshot {
	node_id: number
	sampled_at: string
	items: RealityProbeResult[]
}

export async function probeRealityDomains(nodeID: number, domains: string[], signal?: AbortSignal): Promise<RealityProbeSnapshot> {
	const response = await api.post('/admin/protocol-endpoints/reality-probe', { node_id: nodeID, domains }, { signal })
	return unwrap(response)
}

export async function fetchProtocolEndpoints(nodeId?: number, options: ApiRequestOptions = {}) {
	const response = await api.get(nodeId ? `/admin/protocol-endpoints?node_id=${nodeId}` : '/admin/protocol-endpoints', { signal: options.signal })
	return unwrap(response) || []
}

export interface ProtocolEndpointListItem {
 service_kind?: 'listener' | 'forward'
 forward?: NetworkEntry
 node_online?: boolean
 node_enabled?: boolean
 node_last_seen_at?: string
 node_group_memberships?: ProtocolEndpointNodeGroupMembership[]
	id: number
	node_id: number
	node_name: string
	name: string
	protocol: string
	egress_protocol?: string
	egress_proxy_pool_id?: number | null
	egress_pool_selector?: string
	address: string
	listen_address?: string
	port: number
	public_port: number
	parent_protocol_id?: number
	managed_certificate_id?: number
	multiplier_milli: number
	managed_principal_ready: boolean
	mieru_principal_ready: boolean
	kernel_supported: boolean
	kernel_unsupported_reason?: string
	is_active: boolean
	sort_order: number
	usage: {
		active_flows: number
		active_users: number
		active_credentials: number
		last_used_at?: string
		used_bytes_today: number | null
		used_bytes_total: number | null
		traffic_projection_pending?: boolean
		reset_at?: string
	}
	latest_deployment?: Pick<ProtocolDeployment, 'id' | 'status' | 'started_at' | 'finished_at' | 'created_at'> & { has_error: boolean }
	publication?: { status: 'queued' | 'running' | 'failed' | 'deferred' | 'reconciling' | 'suspended' | 'connections_pending'; attempts: number; next_attempt_at: string; has_error: boolean }
	created_at: string
	updated_at: string
}

export interface ProtocolEndpointStatusFacets {
	[key: string]: number
	all: number
	succeeded: number
	queued: number
	running: number
	failed: number
	never: number
}

export async function fetchProtocolEndpointsPage(params: {
	offset?: number
	limit?: number
	q?: string
	nodeId?: number
 groupId?: number
	protocol?: string
	active?: boolean
	deploymentStatus?: string
	includeFacets?: boolean
 serviceKind?: string
	ids?: number[]
	sort?: string
	direction?: 'asc' | 'desc'
} = {}, options: ApiRequestOptions = {}): Promise<PageResult<ProtocolEndpointListItem, Record<string, unknown>, ProtocolEndpointStatusFacets>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.groupId) query.set('node_group_id', String(params.groupId))
	if (params.nodeId) query.set('node_id', String(params.nodeId))
	if (params.protocol) query.set('protocol', params.protocol)
	if (params.active !== undefined) query.set('active', String(params.active))
	if (params.deploymentStatus) query.set('deployment_status', params.deploymentStatus)
	if (params.serviceKind) query.set('service_kind', params.serviceKind)
 if (params.includeFacets) query.set('include_facets', 'true')
	if (params.ids?.length) query.set('ids', params.ids.join(','))
	const response = await api.get(`/admin/protocol-endpoints?${query}`, { signal: options.signal })
	return normalizePageResult<ProtocolEndpointListItem, Record<string, unknown>, ProtocolEndpointStatusFacets>(unwrap(response), params.offset || 0, params.limit || 50)
}

export interface ProtocolEndpointSelectionSnapshot {
	ids: number[]
	total: number
	resolved_at: string
}

export async function fetchProtocolEndpointSelection(params: {
	serviceKind?: 'listener' | 'forward'
	groupId?: number
	q?: string
	nodeId?: number
	protocol?: string
	active?: boolean
	deploymentStatus?: string
} = {}, options: ApiRequestOptions = {}): Promise<ProtocolEndpointSelectionSnapshot> {
	const query = new URLSearchParams()
	if (params.serviceKind) query.set('service_kind', params.serviceKind)
	if (params.groupId) query.set('node_group_id', String(params.groupId))
	if (params.q) query.set('q', params.q)
	if (params.nodeId) query.set('node_id', String(params.nodeId))
	if (params.protocol) query.set('protocol', params.protocol)
	if (params.active !== undefined) query.set('active', String(params.active))
	if (params.deploymentStatus) query.set('deployment_status', params.deploymentStatus)
	const response = await api.get(`/admin/protocol-endpoints/selection?${query}`, { signal: options.signal })
	return unwrap(response)
}

export async function updateProtocolEndpoint(id: number, payload: any): Promise<ProtocolEndpointMutationResult> {
	const response = await api.put(`/admin/protocol-endpoints/${id}`, payload)
	return unwrap(response)
}

export async function deleteProtocolEndpoint(id: number) {
	const response = await api.delete(`/admin/protocol-endpoints/${id}`)
	return unwrap(response)
}

export async function updateProtocolEndpointMultiplier(id: number, multiplierMilli: number) {
	const response = await api.patch(`/admin/protocol-endpoints/${id}/multiplier`, { multiplier_milli: multiplierMilli })
	return unwrap(response)
}

export async function deployProtocolEndpoint(id: number) {
	const response = await api.post(`/admin/protocol-endpoints/${id}/deploy`, undefined, { timeout: 120_000 })
	return unwrap(response)
}

export type ProtocolDeployment = {
  id: number
  protocol_endpoint_id: number
  node_id: number
  config_revision: number
  status: 'running' | 'succeeded' | 'failed' | 'unknown' | 'deferred' | 'reconciling' | 'superseded'
  output?: string
  error?: string
  started_at?: string
  finished_at?: string
  created_at: string
}

export async function fetchProtocolEndpoint(id: number) {
  const response = await api.get(`/admin/protocol-endpoints/${id}`)
  return unwrap(response)
}

export interface ProtocolEndpointUsageReset {
	id: number
	protocol_endpoint_id: number
	actor_user_id: number
	reset_at: string
	period_used_bytes: number
	reason: string
}

export async function fetchProtocolEndpointUsageResets(id: number): Promise<ProtocolEndpointUsageReset[]> {
	const response = await api.get(`/admin/protocol-endpoints/${id}/usage-resets`)
	return unwrap(response) || []
}

export async function resetProtocolEndpointUsage(id: number, reason: string): Promise<ProtocolEndpointUsageReset> {
	const response = await api.post(`/admin/protocol-endpoints/${id}/usage-resets`, { reason })
	return unwrap(response)
}

export interface CertificateOperation {
	id: number
	managed_certificate_id: number
	node_id: number
	operation_type: 'issue' | 'renew'
	status: 'running' | 'succeeded' | 'failed'
	phase: string
	result_summary: string
	error: string
	started_at?: string
	finished_at?: string
	created_at: string
}

export interface ManagedCertificate {
	id: number
	node_id: number
	provider_account_id?: number
	node_name: string
	name: string
	domains: string[]
	contact_email: string
	environment: 'production' | 'staging'
	challenge_type: 'http-01' | 'http-01-webroot' | 'dns-01'
	webroot_path: string
	status: 'pending' | 'issuing' | 'active' | 'renewing' | 'failed' | 'expired' | 'deleting'
	cert_path: string
	key_path: string
	serial_number: string
	fingerprint_sha256: string
	not_before?: string
	not_after?: string
	last_issued_at?: string
	last_renewal_attempt_at?: string
	next_renewal_at?: string
	auto_renew: boolean
	renew_before_days: number
	last_error: string
	revision: number
	usage_count: number
	latest_operation?: CertificateOperation
	created_at: string
	updated_at: string
}

export async function fetchManagedCertificatesPage(params: {
	offset?: number
	limit?: number
	q?: string
	nodeId?: number
	status?: string
} = {}, options: ApiRequestOptions = {}): Promise<PageResult<ManagedCertificate>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.nodeId) query.set('node_id', String(params.nodeId))
	if (params.status) query.set('status', params.status)
	const response = await api.get(`/admin/certificates?${query}`, { signal: options.signal })
	return normalizePageResult<ManagedCertificate>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function createManagedCertificate(payload: {
	node_id: number
	provider_account_id: number
	name: string
	domains: string[]
	contact_email: string
	environment: 'production' | 'staging'
	auto_renew: boolean
	renew_before_days: number
	challenge_type: 'http-01-webroot' | 'dns-01'
	webroot_path: string
}): Promise<ManagedCertificate> {
	const response = await api.post('/admin/certificates', payload)
	return unwrap(response)
}

export async function issueManagedCertificate(id: number): Promise<CertificateOperation> {
	const response = await api.post(`/admin/certificates/${id}/issue`)
	return unwrap(response)
}

export async function renewManagedCertificate(id: number): Promise<CertificateOperation> {
	const response = await api.post(`/admin/certificates/${id}/renew`)
	return unwrap(response)
}

export async function updateManagedCertificateRenewal(id: number, payload: {
	auto_renew: boolean
	renew_before_days: number
	expected_revision: number
}) {
	const response = await api.put(`/admin/certificates/${id}/renewal`, payload)
	return unwrap(response)
}

export async function updateManagedCertificate(id: number, payload: {
	name: string
	contact_email: string
	webroot_path: string
	auto_renew: boolean
	renew_before_days: number
	expected_revision: number
}) {
	return unwrap(await api.put(`/admin/certificates/${id}`, payload))
}

export async function deleteManagedCertificate(id: number) {
	const response = await api.delete(`/admin/certificates/${id}`, { timeout: 510_000 })
	return unwrap(response)
}

export interface ProviderDefinition {
	key: string
	name: string
	capabilities: string[]
}

export interface ProviderAccount {
	id: number
	provider_key: string
	name: string
	capabilities: string[]
	credential_prefix: string
	status: 'pending' | 'active' | 'invalid' | 'disabled'
	last_verified_at?: string
	last_error: string
	revision: number
	usage_count: number
	created_at: string
	updated_at: string
}

export interface ProviderOperation {
	id: number
	provider_account_id: number
	resource_type: string
	resource_id: number
	operation_type: string
	status: 'running' | 'succeeded' | 'failed'
	phase: string
	result_summary: string
	error: string
	created_at: string
}

export interface ManagedDNSRecord {
	id: number
	provider_account_id: number
	provider_name: string
	provider_key: string
	node_id: number
	node_name: string
	domain_name: string
	record_type: 'A' | 'AAAA'
	record_value: string
	provider_zone_id: string
	provider_record_id: string
	ttl: number
	proxied: boolean
	status: 'pending' | 'syncing' | 'active' | 'drifted' | 'failed' | 'deleting'
	public_resolved: boolean
	last_synced_at?: string
	last_public_check_at?: string
	last_error: string
	revision: number
	latest_operation?: ProviderOperation
	created_at: string
	updated_at: string
}

export async function fetchProviderDefinitions(): Promise<ProviderDefinition[]> {
	return unwrap(await api.get('/admin/provider-definitions'))
}

export async function fetchProviderAccounts(): Promise<ProviderAccount[]> {
	return unwrap(await api.get('/admin/provider-accounts'))
}

export async function createProviderAccount(payload: { provider_key: string; name: string; api_token: string }): Promise<ProviderAccount> {
	return unwrap(await api.post('/admin/provider-accounts', payload))
}

export async function deleteProviderAccount(id: number): Promise<{ id: number; deleted: boolean; external_account_retained: boolean }> {
	return unwrap(await api.delete(`/admin/provider-accounts/${id}`))
}

export async function updateProviderAccount(id: number, payload: { name: string; api_token?: string; expected_revision: number }): Promise<ProviderAccount> {
	return unwrap(await api.put(`/admin/provider-accounts/${id}`, payload))
}

export async function verifyProviderAccount(id: number): Promise<ProviderAccount> {
	return unwrap(await api.post(`/admin/provider-accounts/${id}/verify`))
}

export async function fetchManagedDNSRecordsPage(params: { offset?: number; limit?: number; q?: string; status?: string } = {}, options: ApiRequestOptions = {}): Promise<PageResult<ManagedDNSRecord>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.status) query.set('status', params.status)
	return normalizePageResult<ManagedDNSRecord>(unwrap(await api.get(`/admin/dns-records?${query}`, { signal: options.signal })), params.offset || 0, params.limit || 50)
}

export async function createManagedDNSRecord(payload: {
	provider_account_id: number
	node_id: number
	domain_name: string
	records: Array<{ record_type: 'A' | 'AAAA'; record_value: string }>
	ttl: number
	proxied: boolean
	takeover_existing: boolean
}) {
	return unwrap(await api.post('/admin/dns-records', payload))
}

export async function updateManagedDNSRecord(id: number, payload: {
	provider_account_id: number
	node_id: number
	domain_name: string
	record_type: 'A' | 'AAAA'
	record_value: string
	ttl: number
	proxied: boolean
	expected_revision: number
}): Promise<ProviderOperation> {
	return unwrap(await api.put(`/admin/dns-records/${id}`, payload))
}

export async function deleteManagedDNSRecord(id: number): Promise<{ id: number; deleted: boolean; remote_record_deleted: boolean }> {
	return unwrap(await api.delete(`/admin/dns-records/${id}`))
}

export async function syncManagedDNSRecord(id: number, takeover = false): Promise<ProviderOperation> {
	return unwrap(await api.post(`/admin/dns-records/${id}/sync${takeover ? '?takeover=true' : ''}`))
}

export async function fetchProtocolDeployments(params: { nodeId?: number; protocolEndpointId?: number; status?: string; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}) {
  const query = new URLSearchParams()
  if (params.nodeId) query.set('node_id', String(params.nodeId))
  if (params.protocolEndpointId) query.set('protocol_endpoint_id', String(params.protocolEndpointId))
  if (params.status) query.set('status', params.status)
  if (params.offset !== undefined) query.set('offset', String(params.offset))
  if (params.limit !== undefined) query.set('limit', String(params.limit))
  const path = query.toString() ? `/admin/protocol-deployments?${query}` : '/admin/protocol-deployments'
  const response = await api.get(path, { signal: options.signal })
  return normalizePageResult<any>(unwrap(response), 0, params.limit || 50)
}

export async function fetchNodeGroups() {
	const response = await api.get('/admin/node-groups')
	return unwrap(response) || []
}

export interface NodeGroupSummary {
	id: number
	name: string
	code: string
	description: string
	is_enabled: boolean
	revision: number
	protocol_endpoint_count: number
	network_entry_count?: number
	plan_count: number
	created_at: string
	updated_at: string
}

export interface NodeGroupDetail extends NodeGroupSummary {
	network_entry_ids?: number[]
	protocol_endpoint_ids: number[]
}

export interface NodeGroupMutationResponse extends NodeGroupDetail {
	reconcile_task?: AdminTask
}

export async function fetchNodeGroupsPage(params: { offset?: number; limit?: number; q?: string; groupId?: number; enabled?: boolean } = {}, options: ApiRequestOptions = {}): Promise<PageResult<NodeGroupSummary>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.groupId) query.set('group_id', String(params.groupId))
	if (params.enabled !== undefined) query.set('enabled', String(params.enabled))
	const response = await api.get(`/admin/node-groups?${query}`, { signal: options.signal })
	return normalizePageResult<NodeGroupSummary>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchNodeGroupDetail(id: number, options: ApiRequestOptions = {}): Promise<NodeGroupDetail> {
	const response = await api.get(`/admin/node-groups/${id}`, { signal: options.signal })
	return unwrap(response)
}

export async function createNodeGroup(payload: any): Promise<NodeGroupMutationResponse> {
	const response = await api.post('/admin/node-groups', payload)
	return unwrap(response)
}

export async function updateNodeGroup(id: number, payload: any): Promise<NodeGroupMutationResponse> {
	const response = await api.put(`/admin/node-groups/${id}`, payload)
	return unwrap(response)
}

export interface PlanNodeGroupSummary {
  id: number
  name: string
  code: string
  is_enabled: boolean
}

export interface PlanSKU {
  id: number
  plan_id: number
  code: string
  name: string
  sku_type: string
  billing_mode?: 'periodic' | 'one_time'
  entitlement_mode?: 'plan' | 'traffic_addon' | 'traffic_reset'
  renewal_effect: 'none' | 'extend_only' | 'extend_and_add_quota' | 'add_quota_only'
  allowed_operations?: Array<'purchase' | 'renew' | 'change' | 'addon' | 'reset'>
  billing_unit: string
  billing_value: number
  price_cents: number
  currency: string
  grant_traffic_bytes: number
  is_active: boolean
  sort_order: number
  created_at: string
  updated_at: string
}

export interface PlanSalesOption {
  operation: 'purchase' | 'renew' | 'change' | 'addon' | 'reset'
  currency: string
  min_price_cents: number
  max_price_cents: number
}

export interface PlanSummary {
  sales_options?: PlanSalesOption[]
  traffic_bytes: number
  id: number
  name: string
  slug: string
  summary: string
  node_group_id: number
  node_group_ids?: number[]
  node_groups?: PlanNodeGroupSummary[]
  node_group?: PlanNodeGroupSummary
  is_active: boolean
  sort_order: number
  revision: number
  sku_count: number
  active_sku_count: number
  created_at: string
  updated_at: string
}

export interface PlanDetail extends PlanSummary {
  description: string
  traffic_bytes: number
  speed_limit_mbps: number
  max_active_subscriptions: number
  is_renewable: boolean
  device_limit: number
  family_limit: number
  reset_policy: number
  traffic_calc_mode: number
}

export interface PlanCatalogItem extends PlanSummary {
  description?: string
  traffic_bytes: number
  speed_limit_mbps: number
  device_limit: number
  primary_sku?: PlanSKU
}

export async function fetchPlans() {
  const response = await api.get('/plans')
  return unwrap(response) || []
}

export async function fetchPlansWithOptions(params: { includeInactive?: boolean } = {}) {
  const query = new URLSearchParams()
  if (params.includeInactive) {
    query.set('include_inactive', 'true')
  }
  const path = query.toString() ? `/plans?${query}` : '/plans'
  const response = await api.get(path)
  return unwrap(response) || []
}

export async function fetchPlansPage(params: { includeInactive?: boolean; q?: string; active?: boolean; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<PlanSummary>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.includeInactive) query.set('include_inactive', 'true')
  if (params.active !== undefined) query.set('active', String(params.active))
  const response = await api.get(`/plans?${query}`, { signal: options.signal })
  return normalizePageResult<PlanSummary>(unwrap(response), params.offset || 0, params.limit || 50)
}

export type CatalogOperation = 'purchase' | 'renew' | 'change' | 'addon' | 'reset'

export async function fetchPlanCatalogPage(params: { q?: string; offset?: number; limit?: number; operation?: CatalogOperation; planId?: number; excludePlanId?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<PlanCatalogItem>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  query.set('operation', params.operation || 'purchase')
  if (params.planId) query.set('plan_id', String(params.planId))
  if (params.excludePlanId) query.set('exclude_plan_id', String(params.excludePlanId))
  const response = await api.get(`/plans?${query}`, { signal: options.signal })
  return normalizePageResult<PlanCatalogItem>(requirePageResponse(unwrap(response)), params.offset || 0, params.limit || 25)
}

export async function fetchPlanCatalogItem(id: number, options: ApiRequestOptions = {}): Promise<PlanCatalogItem> {
  const response = await api.get(`/plans/${id}`, { signal: options.signal })
  return unwrap(response)
}

export async function fetchPlanCatalogSKUs(planId: number, params: { q?: string; operation?: NonNullable<PlanSKU['allowed_operations']>[number]; skuType?: PlanSKU['sku_type']; offset?: number; limit?: number; anchorId?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<PlanSKU>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.operation) query.set('operation', params.operation)
  if (params.skuType) query.set('sku_type', params.skuType)
  if (params.anchorId) query.set('anchor_id', String(params.anchorId))
  const response = await api.get(`/plans/${planId}/skus?${query}`, { signal: options.signal })
  return normalizePageResult<PlanSKU>(requirePageResponse(unwrap(response)), params.offset || 0, params.limit || 25)
}

export async function fetchPlanDetail(id: number, options: ApiRequestOptions = {}): Promise<PlanDetail> {
  const response = await api.get(`/admin/plans/${id}`, { signal: options.signal })
  return unwrap(response)
}

export async function fetchPlanSKUs(planId: number, params: { q?: string; active?: boolean; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<PlanSKU>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.active !== undefined) query.set('active', String(params.active))
  const response = await api.get(`/admin/plans/${planId}/skus?${query}`, { signal: options.signal })
  return normalizePageResult<PlanSKU>(unwrap(response), params.offset || 0, params.limit || 25)
}

export async function fetchPlanSKU(id: number, options: ApiRequestOptions = {}): Promise<PlanSKU> {
  const response = await api.get(`/admin/plan-skus/${id}`, { signal: options.signal })
  return unwrap(response)
}

export async function createPlan(payload: any) {
  const response = await api.post('/plans', payload)
  return unwrap(response)
}

export async function updatePlan(id: number, payload: any) {
  const response = await api.put(`/admin/plans/${id}`, payload)
  return unwrap(response)
}

export async function createPlanSKU(planId: number, payload: any) {
	const response = await api.post(`/admin/plans/${planId}/skus`, payload)
	return unwrap(response)
}

export async function updatePlanSKU(id: number, payload: any) {
	const response = await api.put(`/admin/plan-skus/${id}`, payload)
	return unwrap(response)
}

export async function fetchOrders(params: { status?: string; userId?: number } = {}, admin = false) {
  const query = new URLSearchParams()
  if (params.status) {
    query.set('status', params.status)
  }
  if (params.userId) {
    query.set('user_id', String(params.userId))
  }
  const base = admin ? '/admin/orders' : '/orders'
  const path = query.toString() ? `${base}?${query}` : base
  const response = await api.get(path)
  return unwrap(response) || []
}

export interface AdminOrderListItem {
  order_no?: string
  user_email?: string
  subscription_ended_at?: string | null
  subscription_end_reason?: 'expired' | 'exhausted'
  subscription_final_flow_total?: number
  subscription_final_flow_used?: number
  payable_amount?: number
  id: number
  user_id: number
  subscription_id: number
  plan_id: number
  plan_sku_id: number
  trade_no: string
  order_type: string
  amount_cents: number
  currency: string
  status: string
  plan_name: string
  sku_name: string
  created_at: string
  updated_at: string
}

export interface AdminOrderDetail extends AdminOrderListItem {
  assigned_by?: number
  assignment_note?: string
  target_subscription_id?: number | null
  payable_amount: number
  paid_amount: number
  refund_amount: number
  discount_amount: number
  channel: string
  provider_trade_no?: string | null
  billing_unit: string
  billing_value: number
  renewal_effect: PlanSKU['renewal_effect']
  traffic_bytes: number
  device_limit: number
  speed_limit_mbps: number
  paid_at?: string | null
  canceled_at?: string | null
  fulfilled_at?: string | null
  refunded_at?: string | null
  failure_reason: string
}

export interface AdminPaymentEventSummary {
  id: number
  provider: string
  provider_event_id: string
  event_type: string
  amount_minor: number
  signature_valid: boolean
  processed_at?: string | null
  created_at: string
}

export async function fetchOrdersPage(params: { q?: string; status?: string; orderType?: string; userId?: number; createdFrom?: string; createdTo?: string; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminOrderListItem>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.status) query.set('status', params.status)
  if (params.orderType) query.set('order_type', params.orderType)
  if (params.userId) query.set('user_id', String(params.userId))
  if (params.createdFrom) query.set('created_from', params.createdFrom)
  if (params.createdTo) query.set('created_to', params.createdTo)
  const response = await api.get(`/admin/orders?${query}`, { signal: options.signal })
  return normalizePageResult<AdminOrderListItem>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchAccountOrdersPage(params: { id?: number | string; status?: string; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminOrderListItem>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.id !== undefined) query.set('id', String(params.id))
  if (params.status) query.set('status', params.status)
  const response = await api.get(`/orders?${query}`, { signal: options.signal })
  return normalizePageResult<AdminOrderListItem>(unwrap(response), params.offset || 0, params.limit || 25)
}

export async function fetchAccountOrder(id: number, options: ApiRequestOptions = {}): Promise<AdminOrderListItem> {
  if (!Number.isSafeInteger(id) || id <= 0) throw new Error('订单编号无效。')
  const page = await fetchAccountOrdersPage({ id, offset: 0, limit: 1 }, options)
  const order = page.items[0]
  if (page.items.length !== 1 || order?.id !== id || typeof order.status !== 'string') throw new Error('订单不存在或当前账户无权查看。')
  return order
}

export async function fetchAdminOrderDetail(id: number, options: ApiRequestOptions = {}): Promise<AdminOrderDetail> {
  const response = await api.get(`/admin/orders/${id}`, { signal: options.signal })
  return unwrap(response)
}

export async function fetchAdminOrderPaymentEvents(orderId: number, params: { offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminPaymentEventSummary>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  const response = await api.get(`/admin/orders/${orderId}/payment-events?${query}`, { signal: options.signal })
  return normalizePageResult<AdminPaymentEventSummary>(unwrap(response), params.offset || 0, params.limit || 50)
}

export interface OrderPreview {
  base_price_minor?: number
  discount_amount?: number
  discount?: import('./commerceDiscounts').DiscountQuote
  price_basis?: 'purchased_period' | 'current_catalog'
  requires_price_acceptance?: boolean
  order_type: string
  amount_cents: number
  credit_amount: number
  change_mode?: 'full_term'
  settlement_amount?: string
  current_residual?: string
  future_residual?: string
  surplus_amount?: string
  additional_amount?: string
  payable_amount: number
  currency: string
  time_credit: number
  traffic_credit: number
  traffic_bytes: number
  used_bytes: number
  end_at?: string
  quote_fingerprint: string
}

export async function previewAdminOrder(userId: number, planSkuId: number, targetSubscriptionId: number, options: ApiRequestOptions = {}): Promise<OrderPreview> {
  const response = await api.post('/admin/orders/preview', { user_id: userId, plan_sku_id: planSkuId, target_subscription_id: targetSubscriptionId }, { signal: options.signal })
  return unwrap(response)
}

export async function previewOrder(planSkuId: number, targetSubscriptionId: number, options: ApiRequestOptions & { discount?: import('./commerceDiscounts').OrderDiscountSelection } = {}): Promise<OrderPreview> {
  const response = await api.post('/orders/preview', { plan_sku_id: planSkuId, target_subscription_id: targetSubscriptionId, ...(options.discount ? { discount: options.discount } : {}) }, { signal: options.signal })
  return unwrap(response)
}

export async function createOrder(planSkuId: number, options: { channel?: string; orderType?: string; targetSubscriptionId?: number; quoteFingerprint?: string; idempotencyKey?: string; discount?: import('./commerceDiscounts').OrderDiscountSelection } = {}) {
	const response = await api.post('/orders', {
		plan_sku_id: planSkuId,
		channel: options.channel || 'manual',
		order_type: options.orderType || 'new',
		target_subscription_id: options.targetSubscriptionId || undefined,
    quote_fingerprint: options.quoteFingerprint || undefined,
    idempotency_key: options.idempotencyKey || undefined,
    ...(options.discount ? { discount: options.discount } : {})
	})
  return unwrap(response)
}

export async function cancelOrder(orderId: number, admin = false) {
  const response = await api.post(`${admin ? '/admin' : ''}/orders/${orderId}/cancel`)
  return unwrap(response)
}

export async function fetchSubscriptions(params: { userId?: number; status?: string } = {}, admin = false) {
  const query = new URLSearchParams()
  if (params.userId) query.set('user_id', String(params.userId))
  if (params.status) query.set('status', params.status)
  const base = admin ? '/admin/subscriptions' : '/subscriptions'
  const path = query.toString() ? `${base}?${query}` : base
  const response = await api.get(path)
  return unwrap(response) || []
}

export interface AdminSubscriptionListItem {
  /** Persisted per-subscription renewal notice; an absent row has no consent. */
  automatic_renewal_state?: string
  automatic_renewal_message?: string
  automatic_renewal_checked_at?: string | null
  lifecycle?: 'renewable' | 'fixed'
  ends_on_quota_exhaustion?: boolean
  ended_at?: string | null
  end_reason?: 'expired' | 'exhausted'
  renewal_until?: string | null
  can_renew?: boolean
  can_change?: boolean
  can_addon?: boolean
  can_reset?: boolean
  quota_status?: 'available' | 'exhausted'
  reset_quota_bytes?: number
  reset_policy?: number
  next_reset_at?: string | null
  id: number
  user_id: number
  user_email: string
  plan_id: number
  plan_name: string
  plan_sku_id: number
  sku_name: string
  node_group_id: number
  start_at: string
  end_at: string
  status: string
  flow_total: number
  flow_used: number
  speed_limit_mbps: number
  device_limit: number
  family_limit: number
  created_at: string
  updated_at: string
}

export interface AdminSubscriptionDetail extends AdminSubscriptionListItem {
  subscription_type: number
  renewal_price_minor: number
  reset_policy: number
  next_reset_at?: string | null
  traffic_calc_mode: number
  active_credential_count: number
  total_credential_count: number
}

export async function fetchSubscriptionsPage(params: { q?: string; userId?: number; status?: string; eligibleFor?: Exclude<CatalogOperation, 'purchase'> | 'manage'; quota?: string; expiresFrom?: string; expiresTo?: string; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminSubscriptionListItem>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.userId) query.set('user_id', String(params.userId))
  if (params.status) query.set('status', params.status)
  if (params.eligibleFor) query.set('eligible_for', params.eligibleFor)
  if (params.quota) query.set('quota', params.quota)
  if (params.expiresFrom) query.set('expires_from', params.expiresFrom)
  if (params.expiresTo) query.set('expires_to', params.expiresTo)
  const response = await api.get(`/admin/subscriptions?${query}`, { signal: options.signal })
  return normalizePageResult<AdminSubscriptionListItem>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchAccountSubscriptionsPage(params: { status?: string; offset?: number; limit?: number; q?: string; subscriptionId?: number; eligibleFor?: 'manage' | 'renew' | 'change' | 'addon' | 'reset' } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminSubscriptionListItem>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.status) query.set('status', String(params.status))
  if (params.subscriptionId) query.set('subscription_id', String(params.subscriptionId))
  if (params.eligibleFor) query.set('eligible_for', params.eligibleFor)
  const response = await api.get(`/subscriptions?${query}`, { signal: options.signal })
  return normalizePageResult<AdminSubscriptionListItem>(requirePageResponse(unwrap(response)), params.offset || 0, params.limit || 25)
}

export interface SubscriptionQuotaUpdate {
  end_at?: string
  next_reset_at?: string
  expected_end_at?: string
  expected_next_reset_at?: string
  flow_total?: number
  flow_used?: number
  reset_quota_bytes?: number
  reset_policy?: number
  reason: string
  idempotency_key: string
}
export interface SubscriptionCredentialMigrationStatus {
  subscription_id: number
  state: 'legacy' | 'awaiting_confirmation' | 'compatibility' | 'revoking' | 'current'
  legacy_credentials: number
  pending_confirmation: number
  compatible_credentials: number
  revoking_credentials: number
  retired_credentials: number
  compatibility_until?: string
  can_rollback: boolean
}
export async function fetchSubscriptionCredentialMigration(id: number, options: ApiRequestOptions = {}): Promise<SubscriptionCredentialMigrationStatus> {
  return unwrap(await api.get(`/admin/subscriptions/${id}/credential-migration`, { signal: options.signal }))
}
export async function prepareSubscriptionCredentialMigration(id: number): Promise<SubscriptionCredentialMigrationStatus> {
  return unwrap(await api.post(`/admin/subscriptions/${id}/credential-migration`, {}))
}
export async function rollbackSubscriptionCredentialMigration(id: number): Promise<SubscriptionCredentialMigrationStatus> {
  return unwrap(await api.delete(`/admin/subscriptions/${id}/credential-migration`))
}

export async function updateSubscriptionQuota(id: number, input: SubscriptionQuotaUpdate): Promise<void> {
  await api.put(`/admin/subscriptions/${id}/quota`, input)
}

export async function fetchAdminSubscriptionDetail(id: number, options: ApiRequestOptions = {}): Promise<AdminSubscriptionDetail> {
  const response = await api.get(`/admin/subscriptions/${id}`, { signal: options.signal })
  return unwrap(response)
}

export async function fetchSubscriptionAccess() {
  const response = await api.get('/subscription/access')
  return unwrap(response) || { configured: false }
}

export interface AccountProtocolLoadItem {
	connector_online: boolean
	connector_last_seen_at?: string
	load_fresh: boolean
	load_observed_at?: string
	protocol_endpoint_id: number
	name: string
	region: string
	protocol: string
	active_users: number
	active_flows: number
	last_activity_at?: string
}

export interface AccountProtocolLoadSnapshot {
	sampled_at: string
	activity_window_seconds: number
	items: AccountProtocolLoadItem[]
}

export async function fetchAccountProtocolLoads(options: ApiRequestOptions = {}): Promise<AccountProtocolLoadSnapshot> {
	const response = await api.get('/subscription/protocol-loads', { signal: options.signal })
	return unwrap(response)
}

export async function rotateSubscriptionAccess() {
  const response = await api.post('/subscription/access/rotate')
  return unwrap(response)
}

export async function revokeSubscriptionAccess() {
  const response = await api.delete('/subscription/access')
  return unwrap(response)
}

export type SubscriptionRenderer = 'znet-sink' | 'clash' | 'sing-box' | 'unsupported'

export type SubscriptionPolicyGroupType = 'select' | 'urltest' | 'fallback'

export interface SubscriptionPolicyGroup {
	id: string
	name: string
	type: SubscriptionPolicyGroupType
	include_pattern?: string
	exclude_pattern?: string
	include_groups?: string[]
	default_group?: string
	default_target?: string
	probe_url?: string
	interval?: number
	tolerance?: number
}

export type SubscriptionRouteMode = 'rule' | 'global' | 'direct'
export type SubscriptionDNSServerType = 'system' | 'udp' | 'tcp' | 'doh' | 'dot' | 'doq'

export interface SubscriptionTunCustomization {
	enabled: boolean
	addresses: string[]
	mtu: number
	auto_route: boolean
	strict_route: boolean
	dns_hijack: boolean
}

export interface SubscriptionDNSServer {
	tag: string
	type: SubscriptionDNSServerType
	host?: string
	port?: number
	path?: string
	server_name?: string
}

export interface SubscriptionDNSCustomization {
	enabled: boolean
	servers: SubscriptionDNSServer[]
	default_server: string
	strategy: 'prefer_ipv4' | 'prefer_ipv6' | 'ipv4_only' | 'ipv6_only'
	cache_enabled: boolean
	cache_capacity: number
	fake_ip_enabled: boolean
	fake_ipv4_range: string
	fake_ipv6_range?: string
}

export interface SubscriptionTemplateRuleSet {
	rule_set_id?: number
	tag?: string
	url?: string
	behavior?: 'domain' | 'ipcidr' | 'classical'
	format?: 'domain_list' | 'cidr_list' | 'zero_rule_ir' | 'zrs' | 'yaml' | 'text' | 'mrs' | 'source' | 'binary'
	target: string
	interval?: number
}

export interface SubscriptionRuleSet {
	id: number
	name: string
	description: string
	renderer: Exclude<SubscriptionRenderer, 'unsupported'>
	tag: string
	url: string
	behavior?: 'domain' | 'ipcidr' | 'classical'
	format: NonNullable<SubscriptionTemplateRuleSet['format']>
	interval: number
	is_active: boolean
	revision: number
	usage_count: number
	created_at: string
	updated_at: string
}

export type SubscriptionRuleSetWriteRequest = Omit<SubscriptionRuleSet, 'id' | 'revision' | 'usage_count' | 'created_at' | 'updated_at'> & {
	expected_revision?: number
}

export interface SubscriptionTemplateCustomization {
	version: 3
	mode: SubscriptionRouteMode
	mixed_enabled: boolean
	mixed_port: number
	system_proxy: boolean
	tun: SubscriptionTunCustomization
	dns: SubscriptionDNSCustomization
	main_group: string
	policy_groups: SubscriptionPolicyGroup[]
	final: string
	rule_sets: SubscriptionTemplateRuleSet[]
	advanced_source?: string
}

export interface SubscriptionTemplate {
	id: number
	name: string
	slug: string
	description: string
	renderer: SubscriptionRenderer
	customization?: SubscriptionTemplateCustomization
	content_type?: 'text/plain' | 'text/yaml' | 'application/yaml' | 'application/json'
	is_active: boolean
	sort_order: number
	revision: number
	created_at: string
	updated_at: string
}

export type SubscriptionTemplateWriteRequest = Omit<SubscriptionTemplate, 'id' | 'content_type' | 'revision' | 'created_at' | 'updated_at'> & {
	expected_revision?: number
}

export type SubscriptionTemplatePreview = {
	content: string
	content_type: SubscriptionTemplate['content_type']
	bytes: number
	line_count: number
	truncated: boolean
	groups?: Array<{ name: string; type: string; members: string[]; default: string }>
	sample?: 'example' | 'subscription'
	sample_label?: string
	delivery_encoding?: 'identity' | 'base64'
	delivery_content_type?: string
}

export type SubscriptionTemplatePreviewRequest = Pick<SubscriptionTemplateWriteRequest, 'renderer' | 'customization'> & {
	subscription_id?: number
	live?: boolean
	full_content?: boolean
}

export async function fetchSubscriptionRuleSetsPage(params: {
	offset?: number
	limit?: number
	q?: string
	renderer?: Exclude<SubscriptionRenderer, 'unsupported'>
	active?: boolean
	id?: number
	ids?: number[]
} = {}, options: ApiRequestOptions = {}): Promise<PageResult<SubscriptionRuleSet>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.renderer) query.set('renderer', params.renderer)
	if (params.active !== undefined) query.set('active', String(params.active))
	if (params.id) query.set('id', String(params.id))
	if (params.ids?.length) query.set('ids', params.ids.join(','))
	const response = await api.get(`/admin/subscription-rule-sets?${query}`, { signal: options.signal })
	return normalizePageResult<SubscriptionRuleSet>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchSubscriptionRuleSet(id: number): Promise<SubscriptionRuleSet> {
	const response = await api.get(`/admin/subscription-rule-sets/${id}`)
	return unwrap(response)
}

export async function createSubscriptionRuleSet(payload: SubscriptionRuleSetWriteRequest): Promise<SubscriptionRuleSet> {
	const response = await api.post('/admin/subscription-rule-sets', payload)
	return unwrap(response)
}

export async function updateSubscriptionRuleSet(id: number, payload: SubscriptionRuleSetWriteRequest): Promise<SubscriptionRuleSet> {
	const response = await api.put(`/admin/subscription-rule-sets/${id}`, payload)
	return unwrap(response)
}

export async function deleteSubscriptionRuleSet(id: number) {
	const response = await api.delete(`/admin/subscription-rule-sets/${id}`)
	return unwrap(response)
}

export async function fetchSubscriptionTemplates(admin = false): Promise<SubscriptionTemplate[]> {
	const response = await api.get(`${admin ? '/admin' : ''}/subscription-templates`)
	return unwrap(response) || []
}

export async function fetchActiveSubscriptionTemplatesPage(params: {
	q?: string
	offset?: number
	limit?: number
} = {}, options: ApiRequestOptions = {}): Promise<PageResult<SubscriptionTemplate>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	const response = await api.get(`/subscription-templates?${query}`, { signal: options.signal })
	return normalizePageResult<SubscriptionTemplate>(unwrap(response), params.offset || 0, params.limit || 25)
}

export async function fetchSubscriptionTemplatesPage(params: {
	offset?: number
	limit?: number
	q?: string
	active?: boolean
} = {}, options: ApiRequestOptions = {}): Promise<PageResult<SubscriptionTemplate>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.active !== undefined) query.set('active', String(params.active))
	const response = await api.get(`/admin/subscription-templates?${query}`, { signal: options.signal })
	return normalizePageResult<SubscriptionTemplate>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchSubscriptionTemplate(id: number): Promise<SubscriptionTemplate> {
	const response = await api.get(`/admin/subscription-templates/${id}`)
	return unwrap(response)
}

export async function createSubscriptionTemplate(payload: SubscriptionTemplateWriteRequest): Promise<SubscriptionTemplate> {
	const response = await api.post('/admin/subscription-templates', payload)
	return unwrap(response)
}

export async function previewSubscriptionTemplate(payload: SubscriptionTemplatePreviewRequest, options: ApiRequestOptions = {}): Promise<SubscriptionTemplatePreview> {
	const response = await api.post('/admin/subscription-templates/preview', payload, { signal: options.signal })
	return unwrap(response)
}

export async function updateSubscriptionTemplate(id: number, payload: SubscriptionTemplateWriteRequest): Promise<SubscriptionTemplate> {
	const response = await api.put(`/admin/subscription-templates/${id}`, payload)
	return unwrap(response)
}

export async function deleteSubscriptionTemplate(id: number) {
	const response = await api.delete(`/admin/subscription-templates/${id}`)
	return unwrap(response)
}

export async function fetchTrafficSummary(admin = false, options: ApiRequestOptions = {}) {
  const response = await api.get(`${admin ? '/admin' : ''}/traffic/summary`, { signal: options.signal })
  return unwrap(response) || {}
}

export interface TrafficQuotaSnapshot {
  remaining_bytes: number
  scope_user: number
  as_of: string
}

export async function fetchTrafficQuota(admin = false, options: ApiRequestOptions = {}): Promise<TrafficQuotaSnapshot> {
  const response = await api.get(`${admin ? '/admin' : ''}/traffic/summary?view=quota`, { signal: options.signal })
  const data = unwrap(response)
  if (!data || !Number.isFinite(data.remaining_bytes) || data.remaining_bytes < 0 || !Number.isFinite(data.scope_user) || !data.as_of) {
    throw new Error('剩余流量响应不完整。')
  }
  return data
}

export async function fetchTrafficRecords(params: { userId?: number; nodeId?: number; protocolEndpointId?: number; subscriptionId?: number } = {}, admin = false) {
  const query = new URLSearchParams()
  if (params.userId) {
    query.set('user_id', String(params.userId))
  }
  if (params.nodeId) {
    query.set('node_id', String(params.nodeId))
  }
	if (params.protocolEndpointId) query.set('protocol_endpoint_id', String(params.protocolEndpointId))
  if (params.subscriptionId) {
    query.set('subscription_id', String(params.subscriptionId))
  }
  const base = admin ? '/admin/traffic/records' : '/traffic/records'
  const path = query.toString() ? `${base}?${query}` : base
  const response = await api.get(path)
  return unwrap(response) || []
}

export type TrafficRecordSummary = {
  is_aggregate?: boolean
  record_count?: number
  id: number
  user_id: number
  subscription_id?: number
  node_id: number
  protocol_endpoint_id: number
  raw_bytes: number
  upload_bytes: number
  download_bytes: number
  protocol_multiplier_milli: number
  used_bytes: number
  record_at: string
}

export type TrafficRecordAggregates = {
  raw_bytes: number
  used_bytes: number
  user_count: number
  subscription_count: number
  node_count: number
  protocol_endpoint_count: number
}

export async function fetchTrafficRecordsPage(params: { userId?: number; nodeId?: number; protocolEndpointId?: number; subscriptionId?: number; cursor?: string; from?: string; to?: string; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<TrafficRecordSummary, TrafficRecordAggregates>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.userId) query.set('user_id', String(params.userId))
  if (params.nodeId) query.set('node_id', String(params.nodeId))
  if (params.protocolEndpointId) query.set('protocol_endpoint_id', String(params.protocolEndpointId))
  if (params.subscriptionId) query.set('subscription_id', String(params.subscriptionId))
  const response = await api.get(`/admin/traffic/records?${query}`, { signal: options.signal })
  return normalizePageResult<TrafficRecordSummary, TrafficRecordAggregates>(unwrap(response), 0, params.limit || 50)
}

export async function fetchAccountTrafficRecordsPage(params: { subscriptionId?: number; cursor?: string; from?: string; to?: string; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<TrafficRecordSummary, TrafficRecordAggregates>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.subscriptionId) query.set('subscription_id', String(params.subscriptionId))
  const response = await api.get(`/traffic/records?${query}`, { signal: options.signal })
  return normalizePageResult<TrafficRecordSummary, TrafficRecordAggregates>(unwrap(response), 0, params.limit || 25)
}

export async function fetchTrafficReconciliation(params: { userId?: number; subscriptionId?: number } = {}, admin = false) {
  const query = new URLSearchParams()
  if (params.userId) query.set('user_id', String(params.userId))
  if (params.subscriptionId) query.set('subscription_id', String(params.subscriptionId))
  const base = admin ? '/admin/traffic/reconciliation' : '/traffic/reconciliation'
  const path = query.toString() ? `${base}?${query}` : base
  const response = await api.get(path)
  return unwrap(response) || []
}

export type TrafficReconciliationItem = {
  subscription_id: number
  user_id: number
  plan_id: number
  status: string
  flow_used: number
  recorded_bytes: number
  difference: number
  result: 'matched' | 'missing_records' | 'over_recorded'
}

export type TrafficReconciliationAggregates = {
  subscription_count: number
  matched_count: number
  missing_records_count: number
  over_recorded_count: number
  flow_used: number
  recorded_bytes: number
  missing_bytes: number
  over_recorded_bytes: number
}

export async function fetchTrafficReconciliationPage(params: { userId?: QueryID; subscriptionId?: QueryID; issuesOnly?: boolean; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<TrafficReconciliationItem, TrafficReconciliationAggregates>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  appendQueryID(query, 'user_id', params.userId)
  appendQueryID(query, 'subscription_id', params.subscriptionId)
  if (params.issuesOnly) query.set('issues_only', 'true')
  const response = await api.get(`/admin/traffic/reconciliation?${query}`, { signal: options.signal })
  return normalizePageResult<TrafficReconciliationItem, TrafficReconciliationAggregates>(unwrap(response), params.offset || 0, params.limit || 25)
}

export async function fetchDashboard() {
  const response = await api.get('/admin/dashboard')
  return unwrap(response) || {}
}

export interface AuditLogSummary {
  id: number
  actor: string
  action: string
  target: string
  has_detail: boolean
  created_at: string
}

export interface AuditLogDetail extends AuditLogSummary {
  user_id?: number
  detail?: string
}

export async function fetchAuditLogs(params: { actor?: string; action?: string; target?: string; cursor?: string; from?: string; to?: string; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AuditLogSummary>> {
  const query = new URLSearchParams()
  if (params.actor) query.set('actor', params.actor)
  if (params.action) query.set('action', params.action)
  if (params.target) query.set('target', params.target)
  if (params.cursor) query.set('cursor', params.cursor)
  if (params.from) query.set('from', params.from)
  if (params.to) query.set('to', params.to)
  if (params.limit !== undefined) query.set('limit', String(params.limit))
  const path = query.toString() ? `/admin/audit-logs?${query}` : '/admin/audit-logs'
  const response = await api.get(path, { signal: options.signal })
  return normalizePageResult<AuditLogSummary>(unwrap(response), 0, params.limit || 50)
}

export async function fetchAuditLog(id: number, options: ApiRequestOptions = {}): Promise<AuditLogDetail> {
  const response = await api.get(`/admin/audit-logs/${id}`, { signal: options.signal })
  return unwrap(response)
}

export interface OperationLog {
	id: number
	source: 'protocol_publish' | 'node_kernel' | 'task'
	action: string
	status: 'queued' | 'running' | 'succeeded' | 'failed' | 'deferred'
	target_type: string
	target_id: number
	node_id?: number
	protocol_endpoint_id?: number
	summary?: string
	has_output?: boolean
	has_error?: boolean
	output?: string
	error?: string
	started_at?: string
	finished_at?: string
	created_at: string
}

export async function fetchOperationLog(source: OperationLog['source'], id: number, options: ApiRequestOptions = {}): Promise<OperationLog> {
	const response = await api.get(`/admin/operation-logs/${source}/${id}`, { signal: options.signal })
	return unwrap(response)
}

export async function fetchOperationLogs(params: { source?: string; status?: string; nodeId?: number; protocolEndpointId?: number; cursor?: string; from?: string; to?: string; limit?: number } = {}, options: ApiRequestOptions = {}) {
	const query = new URLSearchParams()
	if (params.source) query.set('source', params.source)
	if (params.status) query.set('status', params.status)
	if (params.nodeId) query.set('node_id', String(params.nodeId))
	if (params.protocolEndpointId) query.set('protocol_endpoint_id', String(params.protocolEndpointId))
	if (params.cursor) query.set('cursor', params.cursor)
	if (params.from) query.set('from', params.from)
	if (params.to) query.set('to', params.to)
	if (params.limit !== undefined) query.set('limit', String(params.limit))
	const response = await api.get(query.toString() ? `/admin/operation-logs?${query}` : '/admin/operation-logs', { signal: options.signal })
	return normalizePageResult<OperationLog>(unwrap(response), 0, params.limit || 50)
}

export async function fetchUsers(params: { q?: string; status?: string; isAdmin?: boolean } = {}) {
  const query = new URLSearchParams()
  if (params.q) {
    query.set('q', params.q)
  }
  if (params.status) {
    query.set('status', params.status)
  }
  if (params.isAdmin !== undefined) {
    query.set('is_admin', String(params.isAdmin))
  }
  const path = query.toString() ? `/admin/users?${query}` : '/admin/users'
  const response = await api.get(path)
  return unwrap(response) || []
}

export interface AccountCleanupStatus {
  enabled: boolean
  inactive_days: number
  state: 'disabled' | 'protected' | 'subscribed' | 'scheduled' | 'eligible'
  eligible_at: string | null
  reason: string
}
export interface AccountWalletBalance {
  currency: string
  balance_minor: string
  reserved_minor: string
}
export async function fetchAccountCleanupStatus(options: ApiRequestOptions = {}): Promise<AccountCleanupStatus> {
  const response = await api.get('/account/cleanup-status', { signal: options.signal })
  return unwrap(response)
}

export interface AdminUserListItem {
  admin_note?: string
  id: number
  email: string
  is_admin: boolean
  status: string
  active_subscription_count: number
  total_subscription_count: number
  pending_order_count: number
  total_order_count: number
  created_at: string
  wallet_balances?: AccountWalletBalance[]
  cleanup?: AccountCleanupStatus
}

export interface AdminUserDetail extends AdminUserListItem {
  account_name: string
  email_verified_at?: string | null
  last_login_at?: string | null
  active_subscription_count: number
  total_subscription_count: number
  pending_order_count: number
  total_order_count: number
  created_at: string
  updated_at: string
}

export async function fetchUsersPage(params: { q?: string; status?: string; isAdmin?: boolean; emailVerified?: boolean; sort?: 'id' | 'email' | 'created_at'; direction?: 'asc' | 'desc'; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminUserListItem>> {
  const query = new URLSearchParams()
  appendPageParams(query, params)
  if (params.status) query.set('status', params.status)
  if (params.isAdmin !== undefined) query.set('is_admin', String(params.isAdmin))
  if (params.emailVerified !== undefined) query.set('email_verified', String(params.emailVerified))
  if (params.sort) query.set('sort', params.sort)
  if (params.direction) query.set('direction', params.direction)
  const response = await api.get(`/admin/users?${query}`, { signal: options.signal })
  return normalizePageResult<AdminUserListItem>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchAdminUserDetail(id: number, options: ApiRequestOptions = {}): Promise<AdminUserDetail> {
  const response = await api.get(`/admin/users/${id}`, { signal: options.signal })
  return unwrap(response)
}

export async function createAdminUser(payload: { email: string; password: string; is_admin?: boolean; status?: string; admin_note?: string }) {
  const response = await api.post('/admin/users', payload)
  return unwrap(response)
}

export async function updateAdminUser(id: number, payload: { status?: string; is_admin?: boolean; password?: string; admin_note?: string }) {
  const response = await api.put(`/admin/users/${id}`, payload)
  return unwrap(response)
}

export async function markOrderPaid(orderId: number) {
  const response = await api.post(`/admin/orders/${orderId}/pay?force=true`)
  return unwrap(response)
}

export interface AdminTask {
	id: number
	type: 'quota' | 'email' | 'node_detect' | 'node_reconcile' | 'node_lifecycle' | 'protocol_deploy' | 'protocol_active' | 'node_group_reconcile'
	scope: string
	content: string
	status: number
	errors: string
	total: number
	current: number
	pending_count?: number
	running_count?: number
	succeeded_count?: number
	failed_count?: number
	needs_review_count?: number
	suppressed_count?: number
	idempotency_key: string
	priority: number
	attempts: number
	max_attempts: number
	locked_until?: string
	started_at?: string
	finished_at?: string
	created_at: string
	updated_at: string
}

export interface AdminTaskCreateRequest {
	type: 'quota' | 'email'
	scope: {
		user_ids?: number[]
		subscription_ids?: number[]
		all_active?: boolean
	}
	content: { delta_mb: number; reason: string } | { subject: string; body: string }
	idempotency_key?: string
	priority?: number
	max_attempts?: number
	auto_run?: boolean
}

export interface AdminTaskSummary {
	total: number
	pending: number
	running: number
	completed: number
	failed: number
	active_current: number
	active_total: number
	pending_targets: number
	running_targets: number
	succeeded_targets: number
	failed_targets: number
}

export interface AdminTaskItem {
 target_name?: string
 target_description?: string
 target_missing?: boolean
	delivery_state?: 'accepted' | 'not_accepted' | 'unknown' | 'suppressed' | ''
	id: number
	task_id: number
	target_type: string
	target_id: string
	payload: string
	status: number
	attempts: number
	error: string
	started_at?: string
	finished_at?: string
	created_at: string
	updated_at: string
}

export async function fetchAdminTasks(params: { type?: string; status?: number; limit?: number; offset?: number } = {}): Promise<AdminTask[]> {
	const query = new URLSearchParams()
	if (params.type) query.set('type', params.type)
	if (params.status !== undefined) query.set('status', String(params.status))
	if (params.limit !== undefined) query.set('limit', String(params.limit))
	if (params.offset !== undefined) query.set('offset', String(params.offset))
	const response = await api.get(query.toString() ? `/admin/tasks?${query}` : '/admin/tasks')
	return unwrap(response) || []
}

export async function fetchAdminTasksPage(params: { type?: string; status?: number; limit?: number; offset?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminTask>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.type) query.set('type', params.type)
	if (params.status !== undefined) query.set('status', String(params.status))
	const response = await api.get(`/admin/tasks?${query}`, { signal: options.signal })
	return normalizePageResult<AdminTask>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchAdminTaskSummary(): Promise<AdminTaskSummary> {
	const response = await api.get('/admin/tasks/summary')
	return unwrap(response)
}

export async function createAdminTask(payload: AdminTaskCreateRequest): Promise<AdminTask> {
	const response = await api.post('/admin/tasks', payload)
	return unwrap(response)
}

export async function reviewAdminMailDelivery(taskID: number, itemID: number, input: { expected_attempt: number; acceptance: 'accepted' | 'not_accepted'; reason: string }) {
 const response = await api.post(`/admin/tasks/${taskID}/items/${itemID}/review`, input)
 return unwrap(response)
}

export async function runAdminTask(id: number) {
	const response = await api.post(`/admin/tasks/${id}/run`)
	return unwrap(response)
}

export async function fetchAdminTask(id: number, summary = true, options: ApiRequestOptions = {}): Promise<AdminTask> {
	const response = await api.get(`/admin/tasks/${id}${summary ? '?summary=true' : ''}`, { signal: options.signal })
	return unwrap(response)
}

export async function fetchAdminTaskItems(id: number, params: { status?: number; offset?: number; limit?: number } = {}, options: ApiRequestOptions = {}): Promise<PageResult<AdminTaskItem>> {
	const query = new URLSearchParams()
	appendPageParams(query, params)
	if (params.status !== undefined) query.set('status', String(params.status))
	const response = await api.get(`/admin/tasks/${id}/items?${query}`, { signal: options.signal })
	return normalizePageResult<AdminTaskItem>(unwrap(response), params.offset || 0, params.limit || 50)
}

export interface NodeBatchFilters {
	q?: string
	lifecycle_status?: string
	connector_online?: boolean
	enabled?: boolean
	kernel_status?: string
}

export async function createNodeBatchOperation(payload: {
	action: 'detect' | 'reconcile' | 'activate' | 'maintenance' | 'disable' | 'retire'
	node_ids?: number[]
	all_matching?: boolean
	filters?: NodeBatchFilters
	version?: string
	allow_downgrade?: boolean
	idempotency_key?: string
}): Promise<AdminTask> {
	const response = await api.post('/admin/node-operations', payload)
	return unwrap(response)
}

export interface ProtocolBatchFilters {
	q?: string
	node_id?: number
	protocol?: string
	active?: boolean
	deployment_status?: string
}

export async function createProtocolBatchDeployment(payload: {
	protocol_endpoint_ids?: number[]
	all_matching?: boolean
	filters?: ProtocolBatchFilters
	idempotency_key?: string
}): Promise<AdminTask> {
	const response = await api.post('/admin/protocol-deployments/batch', payload)
	return unwrap(response)
}

export async function updateProtocolEndpointsBatch(payload: {
	is_active: boolean
	protocol_endpoint_ids?: number[]
	all_matching?: boolean
	filters?: ProtocolBatchFilters
	idempotency_key?: string
}): Promise<AdminTask> {
	const response = await api.patch('/admin/protocol-endpoints/batch', payload)
	return unwrap(response)
}

export type TicketStatus = 'open' | 'pending_admin' | 'pending_user' | 'resolved' | 'closed'
export type TicketCategory = 'connection' | 'billing' | 'account' | 'other'

export interface TicketReferences {
	order_id?: number
	subscription_id?: number
	wallet_entry_id?: number
}

export interface Ticket {
	id: number
	ticket_no: string
	user_id: number
	user_email: string
	subject: string
	category: TicketCategory
	priority: 1 | 2
	status: TicketStatus
	message_count: number
	last_message_at: string
	resolved_at?: string | null
	closed_at?: string | null
	created_at: string
	updated_at: string
	references?: TicketReferences | null
}

export interface TicketMessage {
	id: number
	ticket_id: number
	author_id?: number | null
	author_role: 'user' | 'admin' | 'system'
	author_email: string
	type: 'message' | 'status'
	body: string
	attachments?: TicketAttachment[]
	from_status: string
	to_status: string
	created_at: string
}

export interface TicketDetail {
	ticket: Ticket
	messages: TicketMessage[]
	has_older_messages: boolean
	oldest_message_id?: number
}

export async function fetchTickets(params: { status?: string; category?: string; q?: string; offset?: number; limit?: number } = {}, admin = false, options: ApiRequestOptions = {}) {
	const query = new URLSearchParams()
	if (params.status) query.set('status', params.status)
	if (params.category) query.set('category', params.category)
	if (params.q) query.set('q', params.q)
	if (params.offset !== undefined) query.set('offset', String(params.offset))
	if (params.limit !== undefined) query.set('limit', String(params.limit))
	const base = admin ? '/admin/tickets' : '/tickets'
	const response = await api.get(query.toString() ? `${base}?${query}` : base, { signal: options.signal })
	return normalizePageResult<Ticket>(unwrap(response), params.offset || 0, params.limit || 50)
}

export async function fetchTicket(id: number, admin = false, options: ApiRequestOptions & { beforeId?: number; messageLimit?: number } = {}): Promise<TicketDetail> {
	const query = new URLSearchParams()
	if (options.beforeId) query.set('before_id', String(options.beforeId))
	if (options.messageLimit) query.set('message_limit', String(options.messageLimit))
	const path = `${admin ? '/admin' : ''}/tickets/${id}${query.toString() ? `?${query}` : ''}`
	const response = await api.get(path, { signal: options.signal })
	return unwrap(response)
}

function attachmentInputs(items: TicketAttachment[] = []) {
 return items.map(item => item.file_id ? { file_id: item.file_id } : { name: item.name, url: item.url })
}

export async function createTicket(payload: { subject: string; category: TicketCategory; priority: 1 | 2; body: string; attachments?: TicketAttachment[]; references?: TicketReferences }): Promise<TicketDetail> {
	const response = await api.post('/tickets', { ...payload, attachments: attachmentInputs(payload.attachments) })
	return unwrap(response)
}

export async function replyTicket(id: number, body: string, admin = false, attachments: TicketAttachment[] = []): Promise<TicketDetail> {
	const response = await api.post(`${admin ? '/admin' : ''}/tickets/${id}/messages`, { body, attachments: attachmentInputs(attachments) })
	return unwrap(response)
}

export async function closeTicket(id: number): Promise<TicketDetail> {
	const response = await api.post(`/tickets/${id}/close`)
	return unwrap(response)
}

export async function updateTicketStatus(id: number, status: TicketStatus): Promise<TicketDetail> {
	const response = await api.put(`/admin/tickets/${id}/status`, { status })
	return unwrap(response)
}

export interface MaintenanceState {
	enabled: boolean
	title: string
	message: string
	migration_in_progress: boolean
	migration_cutover_pending: boolean
}

export interface Announcement {
	id: number
	title: string
	content: string
	severity: 'info' | 'success' | 'warning' | 'critical'
	popup_enabled: boolean
	dismissible: boolean
	starts_at?: string | null
	ends_at?: string | null
	revision: number
	read?: boolean
	read_at?: string | null
	updated_at: string
}

export interface AdminAnnouncement extends Announcement {
	audience: 'all' | 'guest' | 'user' | 'admin'
	status: 'draft' | 'published' | 'archived'
	created_by: number
	created_at: string
}

export interface AccountAnnouncement extends Announcement {
	audience: AdminAnnouncement['audience']
	status: 'published'
	active: boolean
	created_at: string
}

export interface AccountAnnouncementPage extends PageResult<AccountAnnouncement> {
	unread_count: number
}

export interface SystemStatus {
	maintenance: MaintenanceState
	announcements: Announcement[]
	announcement_unread_count: number
	as_of: string
}

export async function fetchSystemStatus(): Promise<SystemStatus> {
	const response = await api.get('/system/status')
	return unwrap(response)
}

export async function updateMaintenanceSettings(payload: MaintenanceState & { expected_revisions: Record<string, number> }): Promise<MaintenanceState> {
	const response = await api.put('/admin/maintenance', {
		enabled: payload.enabled,
		title: payload.title,
		message: payload.message,
		expected_revisions: payload.expected_revisions,
	})
	return unwrap(response)
}

export async function fetchAdminAnnouncements(offset = 0, limit = 50): Promise<PageResult<AdminAnnouncement>> {
	const response = await api.get('/admin/announcements', { params: { paged: true, offset, limit } })
	return normalizePageResult<AdminAnnouncement>(unwrap(response), offset, limit)
}

export async function fetchAccountAnnouncements(offset = 0, limit = 20): Promise<AccountAnnouncementPage> {
	const response = await api.get('/account/announcements', { params: { paged: true, offset, limit } })
	const data = unwrap(response)
	return { ...normalizePageResult<AccountAnnouncement>(data, offset, limit), unread_count: Number(data?.unread_count || 0) }
}

export async function markAnnouncementRead(id: number, revision: number): Promise<void> {
	await api.post(`/account/announcements/${id}/read`, { revision })
}

export type AnnouncementWriteRequest = Pick<AdminAnnouncement, 'title' | 'content' | 'severity' | 'audience' | 'status' | 'popup_enabled' | 'dismissible'> & {
	starts_at?: string | null
	ends_at?: string | null
	expected_revision?: number
}

export async function createAnnouncement(payload: AnnouncementWriteRequest): Promise<AdminAnnouncement> {
	const response = await api.post('/admin/announcements', payload)
	return unwrap(response)
}

export async function updateAnnouncement(id: number, payload: AnnouncementWriteRequest): Promise<AdminAnnouncement> {
	const response = await api.put(`/admin/announcements/${id}`, payload)
	return unwrap(response)
}

export async function deleteAnnouncement(id: number): Promise<void> {
	await api.delete(`/admin/announcements/${id}`)
}

export interface DatabaseMigrationTask {
	run_id?: string
	id: number
	status: number
	total: number
	current: number
	errors: string
	created_at: string
	started_at?: string | null
	finished_at?: string | null
}

export interface DatabaseMigrationStatus {
	source_driver: 'mysql' | 'sqlite'
	task?: DatabaseMigrationTask
	maintenance: MaintenanceState
	next_step?: string
}

export async function fetchDatabaseMigrationStatus(): Promise<DatabaseMigrationStatus> {
	const response = await api.get('/admin/database-migrations/status')
	return unwrap(response)
}

export async function preflightDatabaseMigration(payload: { target_driver: 'mysql' | 'sqlite'; target_datasource: string }) {
	const response = await api.post('/admin/database-migrations/preflight', payload)
	return unwrap(response) as { source_driver: string; target_driver: string; target: string; tables: number; ready: boolean }
}

export async function startDatabaseMigration(payload: { target_driver: 'mysql' | 'sqlite'; target_datasource: string; confirm: true }): Promise<DatabaseMigrationTask> {
	const response = await api.post('/admin/database-migrations', payload)
	return unwrap(response)
}

export interface NetworkEntry {
 listen_address?: string
 deployment_mode?: 'managed' | 'external'
 node_online?: boolean
 node_last_seen_at?: string
  service_kind?: 'forward'; parent_protocol_id?: number; proxy_pool_id?: number | null; proxy_pool_selector?: string; node_group_memberships?: ProtocolEndpointNodeGroupMembership[]
  id: number; name: string; node_id: number; node_name: string; landing_node_id: number; endpoint_id: number; endpoint_name: string
  address: string; port: number; public_port: number; enabled: boolean; has_path: boolean; revision: number
  node_group_names?: string[]; pending: boolean; last_error: string; network: 'tcp' | 'tcp_udp'
  tunnel_bytes_up?: number; tunnel_bytes_down?: number; tunnel_bytes_today?: number; tunnel_bytes_total?: number; tunnel_observed?: boolean
}
export async function fetchNetworkEntries(): Promise<NetworkEntry[]> { return unwrap(await api.get('/admin/network-entries')) || [] }
export async function saveNetworkEntry(id: number, data: Record<string, unknown>): Promise<NetworkEntry> {
  return unwrap(id ? await api.put(`/admin/network-entries/${id}`, data) : await api.post('/admin/network-entries', data))
}
export interface NetworkEntryBatchPort {
  endpoint_id: number
  port: number
  public_port: number
  network: 'tcp' | 'tcp_udp'
  name?: string
}

export async function createNetworkEntriesBatch(data: {
  node_id: number
  address: string
  listen_address: string
  ports: NetworkEntryBatchPort[]
}): Promise<NetworkEntry[]> {
  return unwrap(await api.post('/admin/network-entries/batch', data))
}
export async function deleteNetworkEntry(id: number) { return unwrap(await api.delete(`/admin/network-entries/${id}`)) }

export interface ProxyPoolSelector {
  mode: 'default' | 'target' | 'filter'
  target?: string
  include_patterns?: string[]
  exclude_patterns?: string[]
  protocols?: string[]
  group_type?: 'url_test' | 'fallback' | 'selector'
  probe_url?: string
  interval_seconds?: number
  tolerance_ms?: number
}
export interface ProxyPoolMemberNode { tag: string; protocol: string; supports_udp: boolean }
export interface ProxyPoolMemberGroup { tag: string; type: string; member_count: number }
export interface ProxyPoolMemberCatalog {
  pool_id: number
  pool_name: string
  default_target: string
  outbounds: ProxyPoolMemberNode[]
  groups: ProxyPoolMemberGroup[]
}
export interface NodeProxyPool { nodes?: {id: number; name: string}[]; id: number; node_id: number; name: string; revision: number; entry_count: number; endpoint_count?: number; subscription_configured?: boolean; subscription_format?: string; auto_sync?: boolean; sync_interval_seconds?: number; subscription_node_count?: number; last_sync_at?: string; next_sync_at?: string; last_sync_error?: string }
export async function fetchNodeProxyPools(nodeID = 0): Promise<NodeProxyPool[]> { return unwrap(await api.get(`/admin/node-proxy-pools?node_id=${nodeID}`)) || [] }
export async function fetchNodeProxyPoolMembers(id: number): Promise<ProxyPoolMemberCatalog> { return unwrap(await api.get(`/admin/node-proxy-pools/${id}/members`)) }
export interface NodeProxyPoolSubscription { configured: boolean; url?: string; format: 'auto'|'zero'|'zero-json'|'clash'|'sing-box'|'links'; user_agent: string; auto_sync: boolean; sync_interval_seconds: number; node_count: number; last_sync_at?: string; next_sync_at?: string; last_sync_error?: string }
export interface NodeProxyPoolConfig { pool: NodeProxyPool; config: import('../utils/proxyPoolGraph').ProxyPoolGraph; compiled: Record<string, unknown>; subscription?: NodeProxyPoolSubscription }
export interface NodeProxyPoolRuntime { source: string; node_id: number; sha256: string; read_at: string; present: boolean; config: Record<string, unknown> }
export async function fetchNodeProxyPoolConfig(id: number): Promise<NodeProxyPoolConfig> { return unwrap(await api.get(`/admin/node-proxy-pools/${id}/config`)) }
export async function fetchNodeProxyPoolRuntime(id: number, nodeID?: number): Promise<NodeProxyPoolRuntime> { return unwrap(await api.get(`/admin/node-proxy-pools/${id}/runtime`, { timeout: 25000, params: nodeID ? {node_id: nodeID} : undefined })) }
export async function saveNodeProxyPool(id: number, payload: Record<string, unknown>): Promise<NodeProxyPool> { return unwrap(id ? await api.put(`/admin/node-proxy-pools/${id}`,payload) : await api.post('/admin/node-proxy-pools',payload)) }
export async function syncNodeProxyPool(id: number, expectedRevision: number): Promise<NodeProxyPool> { return unwrap(await api.post(`/admin/node-proxy-pools/${id}/sync`, { expected_revision: expectedRevision })) }
export async function setNodeProxyPoolReference(poolID: number, nodeID: number, attach: boolean) {
 return unwrap(await api.request({method: attach ? 'put' : 'delete', url: `/admin/node-proxy-pools/${poolID}/reference`, data: {node_id: nodeID}}))
}
export async function deleteNodeProxyPool(id: number) { return unwrap(await api.delete(`/admin/node-proxy-pools/${id}`)) }

export async function fetchNodeCleanupScript(): Promise<string> {
 return (await api.get('/admin/node-cleanup-script', {responseType:'text'})).data
}

export interface AdminOrderAssignmentRequest {
  payable_amount?: number
  user_id: number
  plan_sku_id: number
  target_subscription_id?: number
  note: string
  request_id: string
  quote_fingerprint?: string
}
export async function assignAdminOrder(payload: AdminOrderAssignmentRequest): Promise<AdminOrderDetail> {
  const response = await api.post('/admin/orders', payload)
  return unwrap(response)
}

// Shared authenticated client for bounded feature APIs.
export { api as authenticatedAPI }

export interface SubscriptionDeliveryOrderItem extends ProtocolEndpointOrderItem {
  key: string
  service_kind: 'listener' | 'forward'
}
export interface SubscriptionDeliveryOrderSnapshot {
  items: SubscriptionDeliveryOrderItem[]
  version: string
  total: number
}
export async function fetchSubscriptionDeliveryOrder(): Promise<SubscriptionDeliveryOrderSnapshot> {
  return unwrap(await api.get('/admin/subscription-delivery-order'))
}
export async function updateSubscriptionDeliveryOrder(payload: { ordered_keys: string[]; expected_version: string }): Promise<SubscriptionDeliveryOrderSnapshot> {
  return unwrap(await api.put('/admin/subscription-delivery-order', payload))
}

export interface MailDeliveryAttempt { id: number; attempt: number; acceptance: 'accepted' | 'not_accepted' | 'unknown'; started_at: string; finished_at: string | null }
export async function fetchMailDeliveryHistory(taskID: number, itemID: number, offset = 0, signal?: AbortSignal): Promise<PageResult<MailDeliveryAttempt>> {
 const response = await api.get(`/admin/tasks/${taskID}/items/${itemID}/attempts`, { params: { offset, limit: 25 }, signal })
 return normalizePageResult<MailDeliveryAttempt>(unwrap(response), offset, 25)
}

export async function deletePlan(id: number): Promise<void> {
  await api.delete(`/admin/plans/${id}`)
}
export async function deletePlanSKU(id: number): Promise<void> {
  await api.delete(`/admin/plan-skus/${id}`)
}
export async function deleteNodeGroup(id: number): Promise<void> {
  await api.delete(`/admin/node-groups/${id}`)
}

export type ResourceDeletionKind = 'protocol' | 'entry' | 'node-group' | 'plan' | 'plan-sku' | 'proxy-pool'

export interface ResourceDeletionCheck {
  id: number
  name: string
  already_deleted: boolean
  blockers: { code: string; message: string; href?: string }[]
  warnings?: { code: string; message: string; href?: string }[]
  effects: string[]
}
export async function checkResourceDeletion(kind: ResourceDeletionKind, id: number): Promise<ResourceDeletionCheck> {
  const resources: Record<ResourceDeletionKind, string> = {
    protocol: 'protocol-endpoints',
    entry: 'network-entries',
    'node-group': 'node-groups',
    plan: 'plans',
    'plan-sku': 'plan-skus',
    'proxy-pool': 'node-proxy-pools',
  }
  return unwrap(await api.get(`/admin/${resources[kind]}/${id}/deletion-check`))
}

export type UserDeletionPreview = { user_id: number; allowed: boolean; blockers: string[]; history_retained: boolean }
export async function fetchUserDeletionPreview(id: number): Promise<UserDeletionPreview> {
  return unwrap(await api.get(`/admin/users/${id}/deletion-preview`))
}
export async function deleteAdminUser(id: number): Promise<void> {
  await api.delete(`/admin/users/${id}`)
}

export interface SharedPortForward {
  id: number
  node_id: number
  node_name: string
  listen_address: string
  port: number
  target_address: string
  target_port: number
  enabled: boolean
  pending: boolean
  last_error: string
  observed: boolean
  bytes_up: number | null
  bytes_down: number | null
}

export async function fetchSharedPortForwards(period: string, options: ApiRequestOptions = {}): Promise<SharedPortForward[]> {
  return unwrap(await api.get('/admin/port-forwards', { params: { period }, signal: options.signal }))
}

export async function createSharedPortForwards(batch: {
  node_id: number
  listen_address: string
  mappings: import('../utils/portForwardBatch').PortForwardMapping[]
}) {
  return unwrap(await api.post('/admin/port-forwards', batch))
}

export async function changeSharedPortForward(id: number, enabled?: boolean) {
  const url = `/admin/port-forwards/${id}`
  return unwrap(enabled === undefined ? await api.delete(url) : await api.put(url, { enabled }))
}

export async function updateSharedPortForward(id: number, update: import('../utils/portForwardBatch').PortForwardMapping & { listen_address: string }) {
  return unwrap(await api.patch(`/admin/port-forwards/${id}`, update))
}
