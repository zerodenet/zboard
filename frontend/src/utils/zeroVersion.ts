type ParsedZeroVersion = {
  core: [number, number, number]
  prerelease: Array<number | string>
}

function parseZeroVersion(value: string): ParsedZeroVersion | null {
  const normalized = value.trim().replace(/^v/i, '')
  const match = /^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$/.exec(normalized)
  if (!match) return null
  return {
    core: [Number(match[1]), Number(match[2]), Number(match[3])],
    prerelease: match[4]
      ? match[4].split('.').map(part => /^\d+$/.test(part) ? Number(part) : part)
      : [],
  }
}

export function compactZeroVersion(value?: string | null): string {
  const normalized = value?.trim() || ''
  if (!normalized) return ''
  const parsed = parseZeroVersion(normalized)
  return parsed ? `v${parsed.core.join('.')}` : normalized
}

export function normalizeFullZeroVersion(value?: string | null): string {
  const normalized = value?.trim() || ''
  if (!normalized) return ''
  const parsed = parseZeroVersion(normalized)
  if (!parsed) return normalized
  return `v${normalized.replace(/^v/i, '')}`
}

export function zeroVersionBuildSuffix(value?: string | null): string {
  const normalized = value?.trim().replace(/^v/i, '') || ''
  if (!normalized) return ''
  const match = /^\d+\.\d+\.\d+-([0-9A-Za-z.-]+)$/.exec(normalized)
  return match?.[1] || ''
}

export function compactZeroBuildTag(value?: string | null): string {
  const suffix = zeroVersionBuildSuffix(value)
  if (!suffix) return ''
  const devMatch = /^dev\.(\d{4})(\d{4})(\d{4})?$/.exec(suffix)
  if (devMatch) return `dev.${devMatch[2]}${devMatch[3] ? `.${devMatch[3]}` : ''}`
  return suffix.length > 14 ? `${suffix.slice(0, 12)}…` : suffix
}

// Sanitize kernel/maintenance error strings before displaying in lists/popovers:
// never expose signed URLs, auth headers, bearer tokens, API keys, or private keys.
export function sanitizeKernelError(value?: string | null): string {
  const raw = value?.trim() || ''
  if (!raw) return ''
  let sanitized = raw
  sanitized = sanitized.replace(/-----BEGIN [A-Z0-9 ]+-----[\s\S]*?-----END [A-Z0-9 ]+-----/g, '[密钥已脱敏]')
  sanitized = sanitized.replace(/\b[a-z][\w+.-]*:\/\/[^\s"'<>]+/gi, url =>
    url.includes('@') || /[?#]/.test(url) ? '[链接已脱敏]' : url,
  )
  sanitized = sanitized.replace(/\b(Bearer|Basic|Token)\s+[A-Za-z0-9._~+/=-]+/gi, '$1 [凭据已脱敏]')
  // Match the entire quoted value, including spaces, escaped quotes and truncated logs.
  sanitized = sanitized.replace(
    /\b(authorization|x-api-key|api[_-]?key|access[_-]?token|refresh[_-]?token|token|secret|password|passwd|signature|sig|credential|cookie)["']?\s*([:=])\s*(?:"(?:\\.|[^"\\])*(?:"|$)|'(?:\\.|[^'\\])*(?:'|$)|[^\s,;'"}\]]+)/gi,
    '$1$2[已脱敏]',
  )
  sanitized = sanitized.replace(/\bsp1:[^\s,;'"}\]]+/gi, '[凭据已脱敏]')
  return sanitized.replace(/\s+/g, ' ').trim()
}

export function compareZeroVersions(left: string, right: string): number {
  const a = parseZeroVersion(left)
  const b = parseZeroVersion(right)
  if (!a || !b) return 0
  for (let index = 0; index < a.core.length; index++) {
    if (a.core[index] !== b.core[index]) return a.core[index] < b.core[index] ? -1 : 1
  }
  if (a.prerelease.length === 0 || b.prerelease.length === 0) {
    if (a.prerelease.length === b.prerelease.length) return 0
    return a.prerelease.length === 0 ? 1 : -1
  }
  for (let index = 0; index < Math.max(a.prerelease.length, b.prerelease.length); index++) {
    const av = a.prerelease[index]
    const bv = b.prerelease[index]
    if (av === undefined || bv === undefined) return av === undefined ? -1 : 1
    if (av === bv) continue
    if (typeof av === 'number' && typeof bv === 'number') return av < bv ? -1 : 1
    if (typeof av === 'number') return -1
    if (typeof bv === 'number') return 1
    return av < bv ? -1 : 1
  }
  return 0
}

export function zeroVersionAtLeast(version: string, minimum: string): boolean {
  return parseZeroVersion(version) !== null &&
    parseZeroVersion(minimum) !== null &&
    compareZeroVersions(version, minimum) >= 0
}
