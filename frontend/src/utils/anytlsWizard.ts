import type { ManagedCertificate } from '../api/client'

export const ANYTLS_MAX_IDLE_SESSION_DURATION_SECS = 86_400 * 365
export const ANYTLS_MAX_MIN_IDLE_SESSION = 4096
export const ANYTLS_DEFAULT_IDLE_CHECK_INTERVAL_SECS = 30
export const ANYTLS_DEFAULT_IDLE_TIMEOUT_SECS = 30
export const ANYTLS_DEFAULT_MIN_IDLE_SESSION = 0

export type AnyTLSCheckStatus = 'pass' | 'warning' | 'error' | 'unverified'

export interface AnyTLSCheckItem {
  id: string
  status: AnyTLSCheckStatus
  title: string
  detail: string
  actionField?: string
}

export interface AnyTLSCertificateCandidate {
  certificate: ManagedCertificate
  usable: boolean
  expired: boolean
  expiringSoon: boolean
  daysRemaining: number | null
  expiryLabel: string
  exactDomains: string[]
  wildcardDomains: string[]
  matchesAddress: boolean
  recommendedSni: string
  needsManualSubdomain: boolean
  needsDomainChoice: boolean
}

export interface AnyTLSRecommendation {
  usableCertificates: AnyTLSCertificateCandidate[]
  unavailableCertificates: AnyTLSCertificateCandidate[]
  preferred: AnyTLSCertificateCandidate | null
  canOneClickFill: boolean
  summary: string
}

export interface AnyTLSApplyRecommendationResult {
  managedCertificateId: number
  serverName: string
  sniUpdated: boolean
  preservedManualSni: boolean
  needsManualSubdomain: boolean
  needsDomainChoice: boolean
  notice: string
}

export interface AnyTLSPrecheckInput {
  address: string
  publicPort: number | string
  managedCertificateId: number
  managedCertificates: ManagedCertificate[]
  certPath: string
  keyPath: string
  serverName: string
  paddingSchemeText: string
  idleCheckIntervalSecs: string
  idleTimeoutSecs: string
  minIdleSession: string
  now?: Date
}

export interface AnyTLSPrecheckReport {
  items: AnyTLSCheckItem[]
  hasBlockingErrors: boolean
  hasUnverified: boolean
  hasWarnings: boolean
  effectiveSni: string
  sniFromFallback: boolean
}

export interface AnyTLSPredeploySummaryInput {
  address: string
  publicPort: number | string
  managedCertificateId: number
  managedCertificates: ManagedCertificate[]
  certPath: string
  keyPath: string
  serverName: string
  isNew: boolean
  isActive: boolean
  activeCredentials: number
  nodeGroupCount: number
  paddingSchemeText: string
  idleCheckIntervalSecs: string
  idleTimeoutSecs: string
  minIdleSession: string
  now?: Date
}

export interface AnyTLSPredeploySummary {
  connectAddress: string
  connectPort: string
  connectModeNote: string
  effectiveSni: string
  sniNote: string
  certificateSource: string
  certificateStatus: AnyTLSCheckStatus
  certificateStatusLabel: string
  credentialStatus: string
  listenerStatus: string
  listenerDeferred: boolean
  listenerReason: string
  advancedSummary: string
}

export function normalizeHost(raw: string): string {
  const trimmed = String(raw || '').trim().toLowerCase()
  const unwrapped = trimmed.startsWith('[') && trimmed.endsWith(']')
    ? trimmed.slice(1, -1)
    : trimmed
  return unwrapped.replace(/\.+$/, '')
}

export function isIPv4Address(host: string): boolean {
  const parts = host.split('.')
  if (parts.length !== 4) return false
  return parts.every(part => {
    if (!/^\d{1,3}$/.test(part)) return false
    if (part.length > 1 && part.startsWith('0')) return false
    const num = Number(part)
    return num >= 0 && num <= 255
  })
}

export function isIPv6Address(host: string): boolean {
  if (!host.includes(':')) return false
  // Strip optional IPv6 zone id
  const bare = host.split('%')[0]
  if (!/^[0-9a-f:.]+$/i.test(bare)) return false
  if (bare.split('::').length > 2) return false
  return true
}

export function isIPAddress(raw: string): boolean {
  const host = normalizeHost(raw)
  if (!host) return false
  return isIPv4Address(host) || isIPv6Address(host)
}

export function isWildcardDomain(domain: string): boolean {
  return normalizeHost(domain).startsWith('*.')
}

export function domainMatchesPattern(hostRaw: string, patternRaw: string): boolean {
  const host = normalizeHost(hostRaw)
  const pattern = normalizeHost(patternRaw)
  if (!host || !pattern) return false
  if (pattern.startsWith('*.')) {
    const suffix = pattern.slice(2)
    if (!suffix || !host.endsWith(`.${suffix}`)) return false
    const label = host.slice(0, host.length - suffix.length - 1)
    return Boolean(label) && !label.includes('.')
  }
  return host === pattern
}

export function formatCertificateExpiry(cert: ManagedCertificate, now = new Date()): {
  usable: boolean
  expired: boolean
  expiringSoon: boolean
  daysRemaining: number | null
  expiryLabel: string
} {
  if (!cert.not_after) {
    return {
      usable: false,
      expired: false,
      expiringSoon: false,
      daysRemaining: null,
      expiryLabel: cert.status === 'pending' || cert.status === 'issuing' ? '签发中' : '无有效期信息',
    }
  }
  const expiresAt = new Date(cert.not_after)
  if (Number.isNaN(expiresAt.getTime())) {
    return {
      usable: false,
      expired: false,
      expiringSoon: false,
      daysRemaining: null,
      expiryLabel: '有效期格式无效',
    }
  }
  const diffMs = expiresAt.getTime() - now.getTime()
  const dateText = expiresAt.toISOString().slice(0, 10)
  if (diffMs <= 0) {
    return {
      usable: false,
      expired: true,
      expiringSoon: false,
      daysRemaining: 0,
      expiryLabel: `已于 ${dateText} 过期`,
    }
  }
  const daysRemaining = Math.ceil(diffMs / 86_400_000)
  const statusUsable = cert.status === 'active' || cert.status === 'failed'
  const expiringSoon = daysRemaining <= 14
  const suffix = cert.status === 'failed' ? '（上次续期失败，当前证书仍有效）' : ''
  return {
    usable: statusUsable,
    expired: false,
    expiringSoon,
    daysRemaining,
    expiryLabel: statusUsable
      ? `有效期至 ${dateText}（剩余 ${daysRemaining} 天）${suffix}`
      : `状态：${cert.status}（到期 ${dateText}）`,
  }
}

export function analyzeAnytlsCertificates(
  certificates: ManagedCertificate[],
  address: string,
  now = new Date(),
): AnyTLSRecommendation {
  const normalizedAddress = normalizeHost(address)
  const addressIsDomain = Boolean(normalizedAddress) && !isIPAddress(normalizedAddress)

  const candidates: AnyTLSCertificateCandidate[] = certificates.map(certificate => {
    const expiry = formatCertificateExpiry(certificate, now)
    const domains = (certificate.domains || []).map(item => normalizeHost(item)).filter(Boolean)
    const exactDomains = domains.filter(domain => !isWildcardDomain(domain))
    const wildcardDomains = domains.filter(domain => isWildcardDomain(domain))
    const matchesAddress = addressIsDomain && domains.some(pattern => domainMatchesPattern(normalizedAddress, pattern))

    let recommendedSni = ''
    let needsManualSubdomain = false
    let needsDomainChoice = false

    if (matchesAddress) {
      recommendedSni = normalizedAddress
    } else if (exactDomains.length === 1 && wildcardDomains.length === 0) {
      recommendedSni = exactDomains[0]
    } else if (exactDomains.length > 1) {
      needsDomainChoice = true
    } else if (wildcardDomains.length > 0 && exactDomains.length === 0) {
      needsManualSubdomain = true
    } else if (exactDomains.length === 1 && wildcardDomains.length > 0) {
      // Both a concrete domain and a wildcard exist; let administrator pick explicitly.
      needsDomainChoice = true
    }

    return {
      certificate,
      ...expiry,
      exactDomains,
      wildcardDomains,
      matchesAddress,
      recommendedSni,
      needsManualSubdomain,
      needsDomainChoice,
    }
  })

  const usableCertificates = candidates
    .filter(item => item.usable)
    .sort((left, right) => {
      if (left.matchesAddress !== right.matchesAddress) return left.matchesAddress ? -1 : 1
      if (Boolean(left.recommendedSni) !== Boolean(right.recommendedSni)) return left.recommendedSni ? -1 : 1
      return (right.daysRemaining ?? 0) - (left.daysRemaining ?? 0)
    })

  const unavailableCertificates = candidates.filter(item => !item.usable)

  let preferred: AnyTLSCertificateCandidate | null = null
  if (usableCertificates.length > 0) {
    const addressMatched = usableCertificates.filter(item => item.matchesAddress)
    if (addressMatched.length === 1) {
      preferred = addressMatched[0]
    } else if (usableCertificates.length === 1) {
      preferred = usableCertificates[0]
    }
  }

  const canOneClickFill = Boolean(preferred && preferred.recommendedSni)
  let summary = ''
  if (usableCertificates.length === 0) {
    summary = unavailableCertificates.length > 0
      ? '当前节点没有有效托管证书（已有证书已过期或尚未签发），请续期/申请托管证书，或手动填写节点上的证书与私钥路径。'
      : '当前节点暂无托管证书，可前往「免费证书」申请，或手动填写节点上的证书与私钥路径。'
  } else if (canOneClickFill && preferred) {
    summary = preferred.matchesAddress
      ? `已匹配对外地址对应的托管证书「${preferred.certificate.name}」，可一键填入证书与 SNI（${preferred.recommendedSni}）。`
      : `当前节点有唯一可用托管证书「${preferred.certificate.name}」，可一键填入证书与 SNI（${preferred.recommendedSni}），同时保留原对外连接地址。`
  } else if (preferred?.needsManualSubdomain) {
    summary = `当前节点可用托管证书「${preferred.certificate.name}」为通配符证书（${preferred.wildcardDomains.join('、')}），请选用该证书并在下方填写具体子域名作为 SNI。`
  } else if (preferred?.needsDomainChoice) {
    summary = `托管证书「${preferred.certificate.name}」包含多个域名，请在下方选择证书并点选需要作为 SNI 的具体域名。`
  } else {
    summary = `当前节点有 ${usableCertificates.length} 张可用托管证书，请从下方选择对应证书及域名；对外连接地址将保持不变。`
  }

  return {
    usableCertificates,
    unavailableCertificates,
    preferred,
    canOneClickFill,
    summary,
  }
}

export function applyAnytlsCertificateRecommendation(
  candidate: AnyTLSCertificateCandidate,
  options: {
    currentAddress: string
    currentServerName: string
    explicitDomain?: string
  },
): AnyTLSApplyRecommendationResult {
  const currentAddress = normalizeHost(options.currentAddress)
  const currentServerName = String(options.currentServerName || '').trim()
  const normalizedCurrentSni = normalizeHost(currentServerName)

  // Explicit domain click by the administrator always applies that concrete domain.
  if (options.explicitDomain) {
    const targetDomain = normalizeHost(options.explicitDomain)
    return {
      managedCertificateId: candidate.certificate.id,
      serverName: targetDomain,
      sniUpdated: targetDomain !== normalizedCurrentSni,
      preservedManualSni: false,
      needsManualSubdomain: false,
      needsDomainChoice: false,
      notice: `已选用托管证书「${candidate.certificate.name}」并将 SNI 设为 ${targetDomain}（原对外连接地址未改动）。`,
    }
  }

  // Wildcard-only certificate: bind certificate but never fill "*.example.com" into SNI.
  if (candidate.needsManualSubdomain && !candidate.recommendedSni) {
    return {
      managedCertificateId: candidate.certificate.id,
      serverName: currentServerName,
      sniUpdated: false,
      preservedManualSni: Boolean(currentServerName),
      needsManualSubdomain: true,
      needsDomainChoice: false,
      notice: `已选用通配符证书「${candidate.certificate.name}」（${candidate.wildcardDomains.join('、')}），请在下方「证书域名（SNI）」手动填写具体子域名（例如 edge.${candidate.wildcardDomains[0]?.slice(2) || 'example.com'}）。`,
    }
  }

  // Multi-domain certificate without an unambiguous match: bind cert, ask admin to pick domain.
  if (candidate.needsDomainChoice && !candidate.recommendedSni) {
    return {
      managedCertificateId: candidate.certificate.id,
      serverName: currentServerName,
      sniUpdated: false,
      preservedManualSni: Boolean(currentServerName),
      needsManualSubdomain: false,
      needsDomainChoice: true,
      notice: `已选用多域名证书「${candidate.certificate.name}」，请点选下方具体域名填入 SNI（原对外连接地址未改动）。`,
    }
  }

  const targetSni = candidate.recommendedSni
  // Protect manual non-empty, non-IP SNI entered by the administrator.
  const isManualCustomSni = Boolean(normalizedCurrentSni)
    && !isIPAddress(normalizedCurrentSni)
    && normalizedCurrentSni !== currentAddress
    && normalizedCurrentSni !== targetSni

  if (isManualCustomSni) {
    return {
      managedCertificateId: candidate.certificate.id,
      serverName: currentServerName,
      sniUpdated: false,
      preservedManualSni: true,
      needsManualSubdomain: false,
      needsDomainChoice: false,
      notice: `已选用托管证书「${candidate.certificate.name}」，并保留你手填的 SNI（${currentServerName}）；如需改用 ${targetSni}，请直接点选下方域名。`,
    }
  }

  return {
    managedCertificateId: candidate.certificate.id,
    serverName: targetSni,
    sniUpdated: Boolean(targetSni) && targetSni !== normalizedCurrentSni,
    preservedManualSni: false,
    needsManualSubdomain: false,
    needsDomainChoice: false,
    notice: `已填入托管证书「${candidate.certificate.name}」与 SNI（${targetSni}），原对外连接地址保持不变。`,
  }
}

export function parsePaddingSchemeLines(text: string): string[] {
  return String(text || '')
    .replace(/\r/g, '')
    .split('\n')
    .map(line => line.trim())
    .filter(Boolean)
}

export function formatPaddingSchemeLines(raw: unknown): string {
  if (Array.isArray(raw)) {
    return raw
      .filter((item): item is string => typeof item === 'string')
      .map(item => item.replace(/\r/g, ''))
      .join('\n')
  }
  if (typeof raw === 'string') {
    return raw.replace(/\r/g, '')
  }
  return ''
}

export function validateAnytlsPaddingSchemeText(text: string): string {
  const lines = parsePaddingSchemeLines(text)
  if (!lines.length) return ''
  let hasStop = false
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const eqIndex = line.indexOf('=')
    if (eqIndex < 0) {
      return `padding_scheme 第 ${i + 1} 行必须为 key=value 格式（例如 stop=8 或 0=30-30）。`
    }
    const key = line.slice(0, eqIndex)
    const value = line.slice(eqIndex + 1)
    if (key === 'stop') {
      if (hasStop) return 'padding_scheme 不能重复定义 stop 规则。'
      if (!/^\d+$/.test(value) || Number(value) > 0xffffffff) {
        return 'padding_scheme 的 stop 值必须是非负整数。'
      }
      hasStop = true
      continue
    }
    if (!/^\d+$/.test(key) || Number(key) > 0xffffffff) {
      return `padding_scheme 第 ${i + 1} 行的键必须是 stop 或非负整数。`
    }
    if (!value) {
      return `padding_scheme 第 ${i + 1} 行的值不能为空。`
    }
    const pkt = Number(key)
    const tokens = value.split(',')
    for (let idx = 0; idx < tokens.length; idx++) {
      const token = tokens[idx]
      if (token === 'c') {
        if (pkt === 0 && idx === 0) {
          return 'padding_scheme 的第 0 包规则不能以 c 开头。'
        }
        continue
      }
      const parts = token.split('-')
      if (parts.length !== 2 || !/^\d+$/.test(parts[0]) || !/^\d+$/.test(parts[1])) {
        return `padding_scheme 第 ${i + 1} 行的片段 "${token}" 必须为正整数范围 min-max 或 c。`
      }
      const minVal = Number(parts[0])
      const maxVal = Number(parts[1])
      if (minVal <= 0 || maxVal <= 0) {
        return `padding_scheme 第 ${i + 1} 行的范围 "${token}" 必须为正整数。`
      }
    }
  }
  if (!hasStop) {
    return 'padding_scheme 必须包含一条 stop=<N> 规则（例如 stop=8）。'
  }
  return ''
}

export function parseOptionalNonNegativeInt(raw: string): { present: boolean; valid: boolean; value: number } {
  const trimmed = String(raw ?? '').trim()
  if (!trimmed) return { present: false, valid: true, value: 0 }
  if (!/^\d+$/.test(trimmed)) return { present: true, valid: false, value: 0 }
  const value = Number(trimmed)
  if (!Number.isSafeInteger(value) || value < 0) return { present: true, valid: false, value: 0 }
  return { present: true, valid: true, value }
}

export function validateAnytlsAdvancedFields(input: {
  paddingSchemeText: string
  idleCheckIntervalSecs: string
  idleTimeoutSecs: string
  minIdleSession: string
}): Record<string, string> {
  const errors: Record<string, string> = {}
  const paddingError = validateAnytlsPaddingSchemeText(input.paddingSchemeText)
  if (paddingError) errors['structured.anytls_padding_scheme'] = paddingError

  const checkInterval = parseOptionalNonNegativeInt(input.idleCheckIntervalSecs)
  if (checkInterval.present && (!checkInterval.valid || checkInterval.value < 1 || checkInterval.value > ANYTLS_MAX_IDLE_SESSION_DURATION_SECS)) {
    errors['structured.anytls_idle_check_interval_secs'] = `空闲会话检查间隔必须是 1 至 ${ANYTLS_MAX_IDLE_SESSION_DURATION_SECS} 之间的整数（单位：秒）。`
  }

  const idleTimeout = parseOptionalNonNegativeInt(input.idleTimeoutSecs)
  if (idleTimeout.present && (!idleTimeout.valid || idleTimeout.value < 1 || idleTimeout.value > ANYTLS_MAX_IDLE_SESSION_DURATION_SECS)) {
    errors['structured.anytls_idle_timeout_secs'] = `空闲会话超时必须是 1 至 ${ANYTLS_MAX_IDLE_SESSION_DURATION_SECS} 之间的整数（单位：秒）。`
  }

  const minIdle = parseOptionalNonNegativeInt(input.minIdleSession)
  if (minIdle.present && (!minIdle.valid || minIdle.value < 0 || minIdle.value > ANYTLS_MAX_MIN_IDLE_SESSION)) {
    errors['structured.anytls_min_idle_session'] = `最少空闲会话数必须是 0 至 ${ANYTLS_MAX_MIN_IDLE_SESSION} 之间的整数。`
  }

  return errors
}

export function evaluateAnytlsPrecheck(input: AnyTLSPrecheckInput): AnyTLSPrecheckReport {
  const now = input.now || new Date()
  const items: AnyTLSCheckItem[] = []
  const address = String(input.address || '').trim()
  const serverName = String(input.serverName || '').trim()
  const effectiveSni = serverName || address
  const sniFromFallback = !serverName && Boolean(address)
  const certPath = String(input.certPath || '').trim()
  const keyPath = String(input.keyPath || '').trim()

  const selectedCert = input.managedCertificateId
    ? input.managedCertificates.find(item => item.id === input.managedCertificateId) || null
    : null

  // 1. Certificate presence & expiry check
  if (input.managedCertificateId > 0) {
    if (!selectedCert) {
      items.push({
        id: 'certificate',
        status: 'error',
        title: '托管证书不可用',
        detail: '当前所选托管证书不在所选节点的证书列表中，请重新选择「TLS 证书来源」或切换为手动文件路径。',
        actionField: 'TLS 证书来源',
      })
    } else {
      const expiry = formatCertificateExpiry(selectedCert, now)
      if (expiry.expired) {
        items.push({
          id: 'certificate',
          status: 'error',
          title: '托管证书已过期',
          detail: `托管证书「${selectedCert.name}」${expiry.expiryLabel}。请前往「免费证书」续期，或在「TLS 证书来源」改选有效证书。`,
          actionField: 'TLS 证书来源',
        })
      } else if (!expiry.usable) {
        items.push({
          id: 'certificate',
          status: 'error',
          title: '托管证书尚未就绪',
          detail: `托管证书「${selectedCert.name}」${expiry.expiryLabel}。请等待签发完成，或改选其他有效证书。`,
          actionField: 'TLS 证书来源',
        })
      } else if (expiry.expiringSoon) {
        items.push({
          id: 'certificate',
          status: 'warning',
          title: '托管证书即将到期',
          detail: `托管证书「${selectedCert.name}」${expiry.expiryLabel}，建议确认自动续期状态。`,
          actionField: 'TLS 证书来源',
        })
      } else {
        items.push({
          id: 'certificate',
          status: 'pass',
          title: '托管证书有效',
          detail: `已绑定「${selectedCert.name}」，${expiry.expiryLabel}。`,
        })
      }
    }
  } else {
    if (!certPath && !keyPath) {
      items.push({
        id: 'certificate',
        status: 'error',
        title: '缺少服务端 TLS 证书',
        detail: 'AnyTLS 入站必须启用 TLS。请在「TLS 证书来源」选择托管证书，或在下方同时填写「证书文件路径」和「私钥文件路径」。',
        actionField: 'TLS 证书来源 / 证书与私钥路径',
      })
    } else if (!certPath || !keyPath) {
      const missingLabel = !certPath ? '证书文件路径' : '私钥文件路径'
      items.push({
        id: 'certificate',
        status: 'error',
        title: `缺少${missingLabel}`,
        detail: `手动维护模式必须同时提供证书和私钥路径，请补全「${missingLabel}」，或改选托管证书。`,
        actionField: missingLabel,
      })
    } else {
      items.push({
        id: 'certificate',
        status: 'unverified',
        title: '手动证书路径（未验证）',
        detail: '仅填写了节点本地文件路径，面板无法直接核实证书文件内容、有效期和 SAN；状态为「未验证」，不会宣称握手成功，也不会自动关闭客户端证书校验。',
        actionField: '证书文件路径 / 私钥文件路径',
      })
    }
  }

  // 2. SNI & certificate domain matching check
  if (!effectiveSni) {
    items.push({
      id: 'sni',
      status: 'error',
      title: '缺少客户端 SNI',
      detail: '请在第一步填写「对外地址」，或在下方填写「证书域名（SNI）」。',
      actionField: '证书域名（SNI）',
    })
  } else if (effectiveSni.includes('*')) {
    items.push({
      id: 'sni',
      status: 'error',
      title: 'SNI 不能使用通配符',
      detail: `当前 SNI「${effectiveSni}」包含通配符 *，客户端无法直接以此值发起 TLS 握手。请修改「证书域名（SNI）」为证书覆盖的具体子域名。`,
      actionField: '证书域名（SNI）',
    })
  } else if (selectedCert) {
    const domains = (selectedCert.domains || []).map(item => normalizeHost(item)).filter(Boolean)
    const matched = domains.some(pattern => domainMatchesPattern(effectiveSni, pattern))
    if (matched) {
      const sepNote = isIPAddress(address)
        ? `（客户端将连接 IP ${address}，并使用 ${effectiveSni} 做 TLS SNI 校验）`
        : ''
      items.push({
        id: 'sni',
        status: 'pass',
        title: 'SNI 与托管证书域名匹配',
        detail: `客户端 SNI「${effectiveSni}」在证书覆盖范围内${sepNote}。`,
      })
    } else if (isIPAddress(effectiveSni)) {
      items.push({
        id: 'sni',
        status: 'error',
        title: 'SNI 回退为 IP，与域名证书不匹配',
        detail: `当前对外地址为 IP（${address}），且未填写「证书域名（SNI）」，导致客户端将使用 IP 做 SNI 校验，与托管证书域名（${domains.join('、') || '无'}）不匹配。请保留对外地址为 IP，并修改「证书域名（SNI）」为证书对应域名。`,
        actionField: '证书域名（SNI）',
      })
    } else {
      items.push({
        id: 'sni',
        status: 'error',
        title: 'SNI 与托管证书域名不匹配',
        detail: `当前 SNI「${effectiveSni}」不在证书「${selectedCert.name}」的覆盖域名（${domains.join('、') || '无'}）中。请修改「证书域名（SNI）」，或改选覆盖该域名的托管证书。`,
        actionField: '证书域名（SNI）',
      })
    }
  } else if (isIPAddress(effectiveSni)) {
    items.push({
      id: 'sni',
      status: 'warning',
      title: 'SNI 为 IP 地址（未验证）',
      detail: `当前客户端 SNI 为 IP（${effectiveSni}）。如果节点上的手动证书签发给域名而非该 IP，客户端校验会失败（系统不会自动关闭证书校验）。建议保留「对外地址」为 IP，并在「证书域名（SNI）」填写证书对应的域名。`,
      actionField: '证书域名（SNI）',
    })
  } else {
    items.push({
      id: 'sni',
      status: 'unverified',
      title: 'SNI 域名匹配（未验证）',
      detail: `客户端将使用 SNI「${effectiveSni}」发起 TLS 校验${sniFromFallback ? '（沿用对外地址）' : ''}。因未绑定托管证书，面板无法核实手动证书是否包含该域名，标记为「未验证」。`,
      actionField: '证书域名（SNI）',
    })
  }

  // 3. Advanced AnyTLS parameters check
  const advancedErrors = validateAnytlsAdvancedFields({
    paddingSchemeText: input.paddingSchemeText,
    idleCheckIntervalSecs: input.idleCheckIntervalSecs,
    idleTimeoutSecs: input.idleTimeoutSecs,
    minIdleSession: input.minIdleSession,
  })
  const advancedErrorEntries = Object.entries(advancedErrors)
  if (advancedErrorEntries.length > 0) {
    items.push({
      id: 'advanced',
      status: 'error',
      title: 'AnyTLS 高级参数格式有误',
      detail: advancedErrorEntries.map(([, msg]) => msg).join(' '),
      actionField: 'AnyTLS 高级参数',
    })
  } else {
    const hasCustomPadding = parsePaddingSchemeLines(input.paddingSchemeText).length > 0
    const hasCustomIdle = Boolean(
      String(input.idleCheckIntervalSecs || '').trim()
      || String(input.idleTimeoutSecs || '').trim()
      || String(input.minIdleSession || '').trim(),
    )
    items.push({
      id: 'advanced',
      status: 'pass',
      title: '高级参数校验通过',
      detail: hasCustomPadding || hasCustomIdle
        ? '已配置自定义高级参数：服务端 padding_scheme 仅下发至节点（绝不写入订阅），客户端空闲会话参数按订阅格式能力导出。'
        : '未填写自定义高级参数，将沿用 Zero 内核默认配置。',
    })
  }

  return {
    items,
    hasBlockingErrors: items.some(item => item.status === 'error'),
    hasUnverified: items.some(item => item.status === 'unverified'),
    hasWarnings: items.some(item => item.status === 'warning'),
    effectiveSni,
    sniFromFallback,
  }
}

export function buildAnytlsPredeploySummary(input: AnyTLSPredeploySummaryInput): AnyTLSPredeploySummary {
  const now = input.now || new Date()
  const address = String(input.address || '').trim()
  const port = String(input.publicPort ?? '').trim() || '443'
  const serverName = String(input.serverName || '').trim()
  const effectiveSni = serverName || address || '未填写'
  const certPath = String(input.certPath || '').trim()
  const keyPath = String(input.keyPath || '').trim()

  const connectModeNote = address && serverName && normalizeHost(address) !== normalizeHost(serverName)
    ? (isIPAddress(address) ? 'IP 连接 + 域名 SNI 分离模式' : '连接地址与 SNI 分离')
    : '连接地址与 SNI 一致'

  const sniNote = serverName
    ? '已显式指定 SNI；强制开启客户端证书校验（insecure: false）'
    : '未单独填写 SNI，当前回退至对外地址；强制开启客户端证书校验（insecure: false）'

  const selectedCert = input.managedCertificateId
    ? input.managedCertificates.find(item => item.id === input.managedCertificateId) || null
    : null

  let certificateSource = '未配置 TLS 证书'
  let certificateStatus: AnyTLSCheckStatus = 'error'
  let certificateStatusLabel = '未就绪'

  if (input.managedCertificateId > 0) {
    if (!selectedCert) {
      certificateSource = `托管证书 #${input.managedCertificateId}（当前节点不可用）`
      certificateStatus = 'error'
      certificateStatusLabel = '不可用'
    } else {
      const expiry = formatCertificateExpiry(selectedCert, now)
      certificateSource = `托管证书「${selectedCert.name}」 · ${expiry.expiryLabel}`
      if (!expiry.usable) {
        certificateStatus = 'error'
        certificateStatusLabel = expiry.expired ? '已过期' : '未签发'
      } else if (expiry.expiringSoon) {
        certificateStatus = 'warning'
        certificateStatusLabel = '即将到期'
      } else {
        certificateStatus = 'pass'
        certificateStatusLabel = '已托管'
      }
    }
  } else if (certPath && keyPath) {
    // Only display the file path indicator without exposing key content.
    certificateSource = `节点手动文件路径（cert: ${certPath}，私钥路径已配置，内容隐藏）`
    certificateStatus = 'unverified'
    certificateStatusLabel = '未验证'
  } else if (certPath || keyPath) {
    certificateSource = '节点手动文件路径不完整（缺少证书或私钥路径）'
    certificateStatus = 'error'
    certificateStatusLabel = '配置缺失'
  }

  const activeCredentials = Math.max(0, Number(input.activeCredentials) || 0)
  let credentialStatus = ''
  let listenerStatus = ''
  let listenerDeferred = false
  let listenerReason = ''

  if (!input.isActive) {
    credentialStatus = activeCredentials > 0 ? `已有 ${activeCredentials} 个活跃凭证（服务已停用）` : '订阅自动生成凭证（服务已停用）'
    listenerStatus = '服务处于停用状态，不会启动监听'
    listenerDeferred = true
    listenerReason = '业务启用开关已关闭，保存后不会向节点启动监听，也不会向用户订阅交付。'
  } else if (input.isNew || activeCredentials === 0) {
    credentialStatus = '订阅自动生成凭证 · 当前尚无有效订阅凭证（不展示密码或真实订阅链接）'
    listenerStatus = '保存与发布可执行，但节点暂不启动监听'
    listenerDeferred = true
    listenerReason = input.nodeGroupCount === 0
      ? 'AnyTLS 仅在存在有效订阅凭证时启动监听。当前服务尚未关联节点组且无有效订阅凭证，保存后暂不启动监听；关联节点组并有有效订阅开通后，系统将自动生成凭证并启动监听。'
      : 'AnyTLS 仅在存在有效订阅凭证时启动监听。当前尚无有效订阅凭证，保存后暂不启动监听；对应节点组有有效订阅开通并生成凭证后，节点将自动启动监听。'
  } else {
    credentialStatus = `订阅自动生成凭证 · 当前已有 ${activeCredentials} 个活跃凭证（密码与真实订阅链接已隐藏）`
    listenerStatus = '保存发布后将在节点按最新配置启动/更新监听'
    listenerDeferred = false
    listenerReason = ''
  }

  const parts: string[] = []
  const paddingLines = parsePaddingSchemeLines(input.paddingSchemeText)
  if (paddingLines.length > 0) {
    parts.push(`服务端 padding_scheme（${paddingLines.length} 行，仅节点生效，不写入订阅）`)
  }
  const idleParts: string[] = []
  if (String(input.idleCheckIntervalSecs || '').trim()) idleParts.push(`检查间隔 ${String(input.idleCheckIntervalSecs).trim()}s`)
  if (String(input.idleTimeoutSecs || '').trim()) idleParts.push(`超时 ${String(input.idleTimeoutSecs).trim()}s`)
  if (String(input.minIdleSession || '').trim()) idleParts.push(`最少空闲 ${String(input.minIdleSession).trim()}`)
  if (idleParts.length > 0) {
    parts.push(`客户端空闲会话：${idleParts.join(' / ')}（按格式能力导出）`)
  }
  const advancedSummary = parts.length > 0 ? parts.join('；') : '服务端填充与客户端空闲会话均沿用内核默认'

  return {
    connectAddress: address || '未填写',
    connectPort: port,
    connectModeNote,
    effectiveSni,
    sniNote,
    certificateSource,
    certificateStatus,
    certificateStatusLabel,
    credentialStatus,
    listenerStatus,
    listenerDeferred,
    listenerReason,
    advancedSummary,
  }
}
