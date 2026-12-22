export interface ControlLinkSubscription {
  enabled: boolean
  events?: string[]
}

export interface ControlLinkSnapshot {
  phase?: string
  connected_url?: string
  active_scheme?: string
  connect_attempts: number
  successful_connects: number
  disconnects: number
  consecutive_failures: number
  active_subscription?: ControlLinkSubscription | null
  connected_since_unix_ms?: number | null
  last_error?: string
  next_backoff_ms?: number | null
}

export type ControlLinkDetourPolicy = 'direct' | 'fixed_proxy'

export interface ControlLinkConnectOptions {
  connect_timeout_ms?: number
  announce_health_on_connect?: boolean
  auto_subscribe_events?: string[] | null
  detour_policy?: ControlLinkDetourPolicy | ''
  detour?: string
  detour_proxy_pool_id?: number | null
  detour_proxy_pool_selector?: string
}

export interface ServerTlsMtlsOptions {
  client_ca_paths: string[]
  client_crl_paths: string[]
  require_client_cert: boolean
  allowed_spiffe_trust_domains: string[]
  allowed_client_sans: string[]
  reload_interval_secs?: number
}

export type ZeroRouteConditionType =
  | 'domain'
  | 'domain_exact'
  | 'domain_keyword'
  | 'domain_regex'
  | 'ip_cidr'
  | 'source_ip_cidr'
  | 'source_mac'
  | 'process_name'
  | 'process_path'
  | 'process_path_regex'
  | 'process_uid'
  | 'ip_version'
  | 'ip_is_private'
  | 'source_ip_is_private'
  | 'geoip'
  | 'source_geoip'
  | 'sni'
  | 'asn'
  | 'principal'
  | 'spiffe_trust_domain'
  | 'inbound'
  | 'network'
  | 'port'
  | 'source_port'
  | 'protocol'
  | 'app_protocol'
  | 'user'
  | 'rule_set'

export interface ZeroRouteCondition {
  type: ZeroRouteConditionType | 'all' | 'any' | 'not'
  values?: Array<string | number>
  value?: number | boolean | string
  tag?: string
  conditions?: ZeroRouteCondition[]
  condition?: ZeroRouteCondition
}

export interface ZeroRouteAction {
  type: 'direct' | 'reject' | 'route'
  outbound?: string
}

export interface NodeRouteRule {
  name?: string
  condition: ZeroRouteCondition
  action: ZeroRouteAction
}

export interface NodeDNSDispatchRule {
  name?: string
  condition: ZeroRouteCondition
  server: string
}

export type NodeDNSServer = { type: 'system' } | { type: 'udp'; host: string; port?: number }

export interface NodeRoutePolicy {
  dns_servers?: Record<string, NodeDNSServer>
  dns_default_server?: string
  asn_database?: string
  rules: NodeRouteRule[]
  dns_dispatch?: NodeDNSDispatchRule[]
}

export interface NodeZeroConfig {
  control_link?: ControlLinkConnectOptions
  route_policy?: NodeRoutePolicy
}

export interface ZeroRouteConditionOption {
  value: ZeroRouteConditionType
  label: string
  category: '零信任身份' | '设备与进程' | '域名与规则集' | 'IP 与地理 / ASN' | '传输与入站'
  inputKind: 'strings' | 'uint32' | 'ip_version' | 'boolean' | 'rule_set' | 'network'
  placeholder: string
  dnsDispatchAllowed?: boolean
}

export const DEFAULT_CONTROL_LINK_TIMEOUT_MS = 15000

export const CONTROL_LINK_EVENT_PRESETS = [
  'flow.started',
  'flow.routed',
  'flow.updated',
  'flow.completed',
  'flow.snapshot',
  'principal.revoked',
  'policy.selected',
  'policy.probe.completed',
  'policy.passive_relay_health.changed',
  'stats.reset',
  'stats.scopes_sampled',
  'stats.host_interfaces_sampled',
  'stats.device_load_sampled',
  'dns.query.completed',
  'stats.sampled',
  'packet_route.closed',
  'endpoint.state_changed',
  'endpoint.stats_sampled',
  'config.changed',
  'engine.started',
  'engine.stopped',
  'engine.warning',
  'ipc.connected',
  'ipc.disconnected',
] as const

export const ZERO_DNS_DISPATCH_ALLOWED_TYPES = new Set<string>([
  'domain',
  'domain_exact',
  'domain_keyword',
  'domain_regex',
  'rule_set',
  'all',
  'any',
  'not',
])

export const ZERO_ROUTE_CONDITION_OPTIONS: ZeroRouteConditionOption[] = [
  { value: 'principal', label: 'Principal（零信任主体 / SPIFFE）', category: '零信任身份', inputKind: 'strings', placeholder: 'spiffe://prod.internal/ns/payments/*' },
  { value: 'spiffe_trust_domain', label: 'SPIFFE Trust Domain', category: '零信任身份', inputKind: 'strings', placeholder: 'prod.internal' },
  { value: 'user', label: '用户（user）', category: '零信任身份', inputKind: 'strings', placeholder: 'alice, bob' },

  { value: 'source_mac', label: '来源 MAC 地址（source_mac）', category: '设备与进程', inputKind: 'strings', placeholder: 'aa:bb:cc:dd:ee:ff, 11-22-33-44-55-66' },
  { value: 'process_name', label: '进程名称（process_name）', category: '设备与进程', inputKind: 'strings', placeholder: 'curl, firefox' },
  { value: 'process_path', label: '进程路径（process_path）', category: '设备与进程', inputKind: 'strings', placeholder: '/usr/bin/curl' },
  { value: 'process_path_regex', label: '进程路径正则（process_path_regex）', category: '设备与进程', inputKind: 'strings', placeholder: '^/opt/apps/.*' },
  { value: 'process_uid', label: '进程 UID（process_uid）', category: '设备与进程', inputKind: 'uint32', placeholder: '1000, 1001' },

  { value: 'domain', label: '域名后缀（domain）', category: '域名与规则集', inputKind: 'strings', placeholder: 'example.com, internal.corp', dnsDispatchAllowed: true },
  { value: 'domain_exact', label: '精确域名（domain_exact）', category: '域名与规则集', inputKind: 'strings', placeholder: 'api.example.com', dnsDispatchAllowed: true },
  { value: 'domain_keyword', label: '域名关键字（domain_keyword）', category: '域名与规则集', inputKind: 'strings', placeholder: 'google, metrics', dnsDispatchAllowed: true },
  { value: 'domain_regex', label: '域名正则（domain_regex）', category: '域名与规则集', inputKind: 'strings', placeholder: '^api\\.[a-z]+\\.example\\.com$', dnsDispatchAllowed: true },
  { value: 'rule_set', label: '规则集（rule_set）', category: '域名与规则集', inputKind: 'rule_set', placeholder: 'cn-domains', dnsDispatchAllowed: true },
  { value: 'sni', label: 'TLS 服务器名（sni）', category: '域名与规则集', inputKind: 'strings', placeholder: 'api.example.com' },

  { value: 'ip_cidr', label: '目标 IP CIDR（ip_cidr）', category: 'IP 与地理 / ASN', inputKind: 'strings', placeholder: '10.0.0.0/8, 2001:db8::/32' },
  { value: 'source_ip_cidr', label: '来源 IP CIDR（source_ip_cidr）', category: 'IP 与地理 / ASN', inputKind: 'strings', placeholder: '192.168.1.0/24' },
  { value: 'ip_version', label: '目标 IP 版本（ip_version）', category: 'IP 与地理 / ASN', inputKind: 'ip_version', placeholder: '4 或 6' },
  { value: 'ip_is_private', label: '目标为私网 IP（ip_is_private）', category: 'IP 与地理 / ASN', inputKind: 'boolean', placeholder: 'true' },
  { value: 'source_ip_is_private', label: '来源为私网 IP（source_ip_is_private）', category: 'IP 与地理 / ASN', inputKind: 'boolean', placeholder: 'true' },
  { value: 'geoip', label: '目标 GeoIP（geoip）', category: 'IP 与地理 / ASN', inputKind: 'strings', placeholder: 'cn, private' },
  { value: 'source_geoip', label: '来源 GeoIP（source_geoip）', category: 'IP 与地理 / ASN', inputKind: 'strings', placeholder: 'cn, us' },
  { value: 'asn', label: '目标 ASN（asn）', category: 'IP 与地理 / ASN', inputKind: 'uint32', placeholder: '13335, 15169' },

  { value: 'inbound', label: '入站标签（inbound）', category: '传输与入站', inputKind: 'strings', placeholder: 'endpoint-1' },
  { value: 'network', label: '网络层协议（network）', category: '传输与入站', inputKind: 'network', placeholder: 'tcp, udp' },
  { value: 'port', label: '目标端口（port）', category: '传输与入站', inputKind: 'strings', placeholder: '443, 8443' },
  { value: 'source_port', label: '来源端口（source_port）', category: '传输与入站', inputKind: 'strings', placeholder: '5353' },
  { value: 'app_protocol', label: '应用层协议（app_protocol）', category: '传输与入站', inputKind: 'strings', placeholder: 'tls, http, quic' },
]

export function splitListInput(raw: string): string[] {
  return String(raw || '')
    .split(/[\n,]/)
    .map(item => item.trim())
    .filter(Boolean)
}

export function normalizeMacAddress(raw: string): string | null {
  const trimmed = String(raw || '').trim()
  if (!trimmed) return null
  const hasColon = trimmed.includes(':')
  const hasDash = trimmed.includes('-')
  if (hasColon && hasDash) return null
  const sep = hasColon ? ':' : hasDash ? '-' : ''
  if (!sep) return null
  const parts = trimmed.split(sep)
  if (parts.length !== 6) return null
  if (!parts.every(part => /^[0-9a-fA-F]{2}$/.test(part))) return null
  return parts.map(part => part.toLowerCase()).join(':')
}

export function validateSpiffeTrustDomain(raw: string): string | null {
  const trimmed = String(raw || '').trim()
  if (!trimmed) return 'SPIFFE trust domain 不能为空'
  if (trimmed.length > 255) return `SPIFFE trust domain "${raw}" 长度不能超过 255`
  if (trimmed.includes('://') || trimmed.includes('/') || /\s/.test(trimmed)) {
    return `SPIFFE trust domain "${raw}" 不能包含协议前缀、斜杠或空白字符`
  }
  if (!/^[a-z0-9._-]+$/.test(trimmed)) {
    return `SPIFFE trust domain "${raw}" 只能包含小写字母、数字、点、下划线或连字符`
  }
  return null
}

export function validatePrincipalMatcher(raw: string): string | null {
  const trimmed = String(raw || '').trim()
  if (!trimmed) return 'principal 匹配值不能为空'
  if (/[\r\n\0]/.test(trimmed)) return 'principal 匹配值包含非法控制字符'
  if (trimmed.includes('*')) {
    if (!trimmed.endsWith('/*')) return `principal "${raw}" 仅支持段边界后缀 /* 通配`
    const prefix = trimmed.slice(0, -2)
    if (!prefix || prefix.includes('*')) return `principal "${raw}" 通配符格式无效`
  }
  return null
}

export function validateControlLinkConnectOptions(opts?: ControlLinkConnectOptions | null): string | null {
  if (!opts) return null
  if (opts.connect_timeout_ms !== undefined) {
    if (!Number.isInteger(opts.connect_timeout_ms) || opts.connect_timeout_ms <= 0) {
      return '连接超时必须大于 0 毫秒'
    }
    if (opts.connect_timeout_ms > 600_000) {
      return '连接超时不能超过 600 秒（600000 毫秒）'
    }
  }
  if (Array.isArray(opts.auto_subscribe_events)) {
    const seen = new Set<string>()
    for (const item of opts.auto_subscribe_events) {
      if (seen.has(item)) return `重复的订阅事件 ${item}`
      seen.add(item)
      if (!CONTROL_LINK_EVENT_PRESETS.some(event => event === item)) {
        return `包含不支持的订阅事件 "${item}"`
      }
    }
  }
  const policy = String(opts.detour_policy || '').trim()
  if (policy && policy !== 'direct' && policy !== 'fixed_proxy') {
    return `不支持的管理连接出口策略 "${policy}"`
  }
  const detour = String(opts.detour || '').trim()
  if (detour) {
    const lower = detour.toLowerCase()
    if (
      lower === 'direct'
      || lower === 'reject'
      || lower === 'block'
      || lower === 'zboard-control-bootstrap'
      || lower.startsWith('entry-')
      || lower.startsWith('forward-')
      || (lower.startsWith('endpoint-') && !lower.endsWith('-egress'))
    ) {
      return `管理连接代理出口不能指向内置动作或本机入站 "${detour}"（避免循环依赖）`
    }
  }
  if (policy === 'fixed_proxy' && !detour && !(opts.detour_proxy_pool_id && opts.detour_proxy_pool_id > 0)) {
    return '固定代理模式必须选择代理池或指定出站标签'
  }
  return null
}

export function conditionRequiresAsnDatabase(cond?: ZeroRouteCondition | null): boolean {
  if (!cond || typeof cond !== 'object') return false
  if (cond.type === 'asn') return true
  if ((cond.type === 'all' || cond.type === 'any') && Array.isArray(cond.conditions)) {
    return cond.conditions.some(child => conditionRequiresAsnDatabase(child))
  }
  if (cond.type === 'not' && cond.condition) {
    return conditionRequiresAsnDatabase(cond.condition)
  }
  return false
}

export function conditionDependencyHint(type: ZeroRouteConditionType): string {
  switch (type) {
    case 'asn':
      return '依赖条件：需要在节点上提供 MMDB ASN 数据库文件路径（例如 /var/lib/zerodenet/GeoLite2-ASN.mmdb）。'
    case 'source_mac':
      return '适用范围：仅对节点所在局域网内可获取二层 MAC 地址的直连客户端流量生效。'
    case 'process_name':
    case 'process_path':
    case 'process_path_regex':
    case 'process_uid':
      return '适用范围：仅对从节点宿主机本机进程发起的透明代理/本机入站流量生效。'
    case 'geoip':
    case 'source_geoip':
      return '依赖条件：需确保节点运行环境包含可用的 GeoIP 数据，否则匹配可能不命中。'
    case 'principal':
    case 'spiffe_trust_domain':
      return '适用范围：仅对启用了零信任身份认证或 mTLS 证书鉴权的入站连接生效。'
    default:
      return ''
  }
}

export function timeoutMsToSeconds(ms?: number | null): number {
  const value = Number(ms)
  if (!Number.isFinite(value) || value <= 0) return DEFAULT_CONTROL_LINK_TIMEOUT_MS / 1000
  return Math.round(value) / 1000
}

export function timeoutSecondsToMs(seconds: number): number {
  const value = Number(seconds)
  if (!Number.isFinite(value) || value <= 0) return 0
  return Math.round(value * 1000)
}

export function validateServerTlsMtlsOptions(opts: ServerTlsMtlsOptions): string | null {
  const hasMtlsConstraint = opts.require_client_cert
    || opts.client_crl_paths.length > 0
    || opts.allowed_spiffe_trust_domains.length > 0
    || opts.allowed_client_sans.length > 0

  if (hasMtlsConstraint && opts.client_ca_paths.length === 0) {
    return '启用入站 mTLS、CRL 吊销列表或客户端身份白名单时，必须配置至少一个客户端 CA 证书路径（client_ca_paths）。'
  }
  for (const td of opts.allowed_spiffe_trust_domains) {
    const err = validateSpiffeTrustDomain(td)
    if (err) return err
  }
  if (opts.reload_interval_secs !== undefined && opts.reload_interval_secs !== null) {
    if (!Number.isInteger(opts.reload_interval_secs) || opts.reload_interval_secs < 0) {
      return 'CA/CRL 热重载周期（reload_interval_secs）必须是非负整数。'
    }
  }
  return null
}

export function validateZeroRouteCondition(
  cond: ZeroRouteCondition | null | undefined,
  opts?: { nodePolicy?: boolean; dnsDispatch?: boolean; cidrOnlyRuleSets?: Set<string> },
): string | null {
  if (!cond || typeof cond !== 'object') return '路由条件不能为空'
  const kind = String(cond.type || '').trim()
  if (!kind) return '请选择路由条件类型'

  if (opts?.dnsDispatch && !ZERO_DNS_DISPATCH_ALLOWED_TYPES.has(kind)) {
    return `dns.dispatch 仅允许使用 domain、domain_exact、domain_keyword、domain_regex 或非纯 CIDR 的 rule_set，禁止使用 "${kind}"`
  }

  if (kind === 'all' || kind === 'any') {
    if (!Array.isArray(cond.conditions) || cond.conditions.length === 0) return `${kind} 条件至少需要一个子条件`
    for (const child of cond.conditions) {
      const err = validateZeroRouteCondition(child, opts)
      if (err) return err
    }
    return null
  }
  if (kind === 'not') {
    return validateZeroRouteCondition(cond.condition, opts)
  }
  if (kind === 'ip_version') {
    const versions = cond.values ?? [cond.value]
    if (!versions.length || versions.some(v => v !== 4 && v !== 6)) return 'ip_version 仅支持 4 或 6'
    return null
  }
  if (kind === 'ip_is_private' || kind === 'source_ip_is_private') {
    if (cond.value !== undefined && typeof cond.value !== 'boolean') return `${kind} 的值必须是布尔值`
    return null
  }
  if (kind === 'rule_set') {
    if (opts?.nodePolicy) return '节点没有可引用的规则集，请改用具体匹配条件'
    const tag = String(cond.tag || '').trim()
    if (!tag) return 'rule_set 条件必须指定规则集 tag'
    if (opts?.dnsDispatch && opts.cidrOnlyRuleSets?.has(tag)) {
      return `dns.dispatch 禁止引用纯 CIDR 规则集 "${tag}"`
    }
    return null
  }

  const values = Array.isArray(cond.values) ? cond.values : []
  if (values.length === 0) return `${kind} 条件至少需要填写一个匹配值`

  if (kind === 'source_mac') {
    for (const item of values) {
      if (!normalizeMacAddress(String(item))) return `无效的 MAC 地址 "${item}"（支持 : 或 - 分隔）`
    }
  } else if (kind === 'principal') {
    for (const item of values) {
      const err = validatePrincipalMatcher(String(item))
      if (err) return err
    }
  } else if (kind === 'spiffe_trust_domain') {
    for (const item of values) {
      const err = validateSpiffeTrustDomain(String(item))
      if (err) return err
    }
  } else if (kind === 'domain_regex' || kind === 'process_path_regex') {
    for (const item of values) {
      try { new RegExp(String(item)) } catch { return `${kind} 正则表达式无效："${item}"` }
    }
  } else if (kind === 'process_uid') {
    for (const item of values) {
      const n = Number(item)
      if (!Number.isInteger(n) || n < 0 || n > 0xffffffff) return `process_uid 必须是 32 位非负整数："${item}"`
    }
  } else if (kind === 'asn') {
    for (const item of values) {
      const n = Number(item)
      if (!Number.isInteger(n) || n <= 0 || n > 0xffffffff) return `asn 必须是大于 0 的 32 位整数："${item}"`
    }
  } else if (kind === 'network') {
    for (const item of values) {
      const lower = String(item).toLowerCase()
      if (lower !== 'tcp' && lower !== 'udp') return `network 仅支持 tcp 或 udp："${item}"`
    }
  }
  return null
}

export function parseNodeZeroConfig(raw?: string): NodeZeroConfig {
  if (!raw || !raw.trim()) return {}
  try {
    const parsed = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    return parsed as NodeZeroConfig
  } catch {
    return {}
  }
}

export function defaultNodeControlLinkOptions(): ControlLinkConnectOptions {
  return {
    connect_timeout_ms: DEFAULT_CONTROL_LINK_TIMEOUT_MS,
    announce_health_on_connect: true,
    auto_subscribe_events: null,
  }
}
