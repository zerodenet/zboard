export function normalizeNodeKernelArch(raw?: string | null): string {
  const value = String(raw || '').trim().toLowerCase()
  if (value === 'x86_64' || value === 'amd64' || value === 'x64') return 'amd64'
  if (value === 'aarch64' || value === 'arm64') return 'arm64'
  if (value === 'armv7l' || value === 'armv7' || value === 'arm') return 'arm'
  if (value === '386' || value === 'i386' || value === 'i686' || value === 'x86') return '386'
  return value
}

// Mirrors the backend's preferredZeroPlatformABI/supportsOfficialZeroArtifact
// decision: only glibc >= 2.34 uses the GNU artifact; everything else uses musl.
export function expectedNodeABI(libc?: string | null): 'gnu' | 'musl' {
  const value = String(libc || '').trim().toLowerCase()
  if (value.includes('musl')) return 'musl'
  const match = value.match(/glibc\s+(\d+)\.(\d+)/)
  if (!match) return 'musl'
  const major = Number(match[1])
  const minor = Number(match[2])
  return major > 2 || (major === 2 && minor >= 34) ? 'gnu' : 'musl'
}

export function isCachedArtifactCompatible(
  artifact: { arch?: string | null; abi?: string | null },
  nodeArch?: string | null,
  nodeLibc?: string | null,
): boolean {
  const wantArch = normalizeNodeKernelArch(nodeArch)
  if (wantArch && normalizeNodeKernelArch(artifact.arch) !== wantArch) return false
  const wantABI = expectedNodeABI(nodeLibc)
  if (wantABI && String(artifact.abi || '').trim().toLowerCase() !== wantABI) return false
  return true
}
