import { describe, expect, it } from 'vitest'
import { expectedNodeABI, isCachedArtifactCompatible, normalizeNodeKernelArch } from './kernelArtifactCompatibility'

describe('kernel artifact compatibility', () => {
  it('normalizes the architecture aliases used by node probes and manifests', () => {
    expect(normalizeNodeKernelArch('x86_64')).toBe('amd64')
    expect(normalizeNodeKernelArch('AMD64')).toBe('amd64')
    expect(normalizeNodeKernelArch('aarch64')).toBe('arm64')
    expect(normalizeNodeKernelArch('armv7l')).toBe('arm')
  })

  it('matches the backend gnu/musl decision including unknown libc', () => {
    expect(expectedNodeABI('glibc 2.36')).toBe('gnu')
    expect(expectedNodeABI('glibc 2.34')).toBe('gnu')
    expect(expectedNodeABI('glibc 2.17')).toBe('musl')
    expect(expectedNodeABI('musl libc')).toBe('musl')
    expect(expectedNodeABI('')).toBe('musl')
    expect(expectedNodeABI('unknown')).toBe('musl')
  })

  it('filters cached artifacts by both architecture and ABI', () => {
    const x86Musl = { arch: 'amd64', abi: 'musl' }
    const x86Gnu = { arch: 'amd64', abi: 'gnu' }
    const armMusl = { arch: 'arm64', abi: 'musl' }
    expect(isCachedArtifactCompatible(x86Musl, 'x86_64', 'musl')).toBe(true)
    expect(isCachedArtifactCompatible(x86Gnu, 'x86_64', 'musl')).toBe(false)
    expect(isCachedArtifactCompatible(armMusl, 'x86_64', 'musl')).toBe(false)
    expect(isCachedArtifactCompatible(x86Gnu, 'x86_64', 'glibc 2.39')).toBe(true)
    expect(isCachedArtifactCompatible(x86Musl, 'x86_64', 'glibc 2.39')).toBe(false)
  })
})
