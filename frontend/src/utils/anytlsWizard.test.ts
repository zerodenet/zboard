import { describe, expect, it } from 'vitest'
import type { ManagedCertificate } from '../api/client'
import {
  analyzeAnytlsCertificates,
  applyAnytlsCertificateRecommendation,
  buildAnytlsPredeploySummary,
  evaluateAnytlsPrecheck,
  validateAnytlsAdvancedFields,
} from './anytlsWizard'

function certFixture(overrides: Partial<ManagedCertificate> = {}): ManagedCertificate {
  return {
    id: 11,
    node_id: 1,
    node_name: 'HK-01',
    name: 'edge-cert',
    domains: ['edge.example.com'],
    contact_email: 'ops@example.com',
    environment: 'production',
    challenge_type: 'dns-01',
    webroot_path: '',
    status: 'active',
    cert_path: '/etc/zero/certs/edge.crt',
    key_path: '/etc/zero/certs/edge.key',
    serial_number: '01',
    fingerprint_sha256: 'abc',
    not_after: '2027-03-01T00:00:00Z',
    auto_renew: true,
    renew_before_days: 30,
    last_error: '',
    revision: 1,
    usage_count: 0,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    ...overrides,
  }
}

const fixedNow = new Date('2026-12-28T15:00:00Z')

describe('anytlsWizard certificate recommendation and precheck', () => {
  it('recommends single usable managed cert for IP connection without touching public IP', () => {
    const cert = certFixture({ id: 21, name: 'HK Edge', domains: ['hk.example.com'] })
    const rec = analyzeAnytlsCertificates([cert], '198.51.100.10', fixedNow)
    expect(rec.canOneClickFill).toBe(true)
    expect(rec.preferred?.recommendedSni).toBe('hk.example.com')

    const applied = applyAnytlsCertificateRecommendation(rec.preferred!, {
      currentAddress: '198.51.100.10',
      currentServerName: '',
    })
    expect(applied.managedCertificateId).toBe(21)
    expect(applied.serverName).toBe('hk.example.com')
    expect(applied.sniUpdated).toBe(true)
  })

  it('does not silently overwrite a manually filled custom SNI during one-click apply', () => {
    const cert = certFixture({ id: 22, name: 'HK Edge', domains: ['hk.example.com'] })
    const rec = analyzeAnytlsCertificates([cert], '198.51.100.10', fixedNow)
    const applied = applyAnytlsCertificateRecommendation(rec.preferred!, {
      currentAddress: '198.51.100.10',
      currentServerName: 'custom.example.com',
    })
    expect(applied.managedCertificateId).toBe(22)
    expect(applied.serverName).toBe('custom.example.com')
    expect(applied.sniUpdated).toBe(false)
    expect(applied.preservedManualSni).toBe(true)
  })

  it('requires explicit admin choice for multi-domain certificates and manual subdomain for wildcards', () => {
    const multi = certFixture({ id: 31, name: 'Multi', domains: ['a.example.com', 'b.example.com'] })
    const multiRec = analyzeAnytlsCertificates([multi], '198.51.100.10', fixedNow)
    expect(multiRec.canOneClickFill).toBe(false)
    expect(multiRec.preferred?.needsDomainChoice).toBe(true)

    const wild = certFixture({ id: 32, name: 'Wildcard', domains: ['*.example.com'] })
    const wildRec = analyzeAnytlsCertificates([wild], '198.51.100.10', fixedNow)
    expect(wildRec.canOneClickFill).toBe(false)
    expect(wildRec.preferred?.needsManualSubdomain).toBe(true)

    const appliedWild = applyAnytlsCertificateRecommendation(wildRec.preferred!, {
      currentAddress: '198.51.100.10',
      currentServerName: '',
    })
    expect(appliedWild.managedCertificateId).toBe(32)
    expect(appliedWild.serverName).toBe('')
    expect(appliedWild.needsManualSubdomain).toBe(true)
  })

  it('flags missing manual paths, expired cert, IP SNI mismatch, and honest unverified manual files', () => {
    const missing = evaluateAnytlsPrecheck({
      address: 'edge.example.com',
      publicPort: 443,
      managedCertificateId: 0,
      managedCertificates: [],
      certPath: '',
      keyPath: '',
      serverName: 'edge.example.com',
      paddingSchemeText: '',
      idleCheckIntervalSecs: '',
      idleTimeoutSecs: '',
      minIdleSession: '',
      now: fixedNow,
    })
    expect(missing.hasBlockingErrors).toBe(true)
    expect(missing.items.find(i => i.id === 'certificate')?.status).toBe('error')

    const manual = evaluateAnytlsPrecheck({
      address: '198.51.100.10',
      publicPort: 443,
      managedCertificateId: 0,
      managedCertificates: [],
      certPath: '/etc/zero/cert.pem',
      keyPath: '/etc/zero/key.pem',
      serverName: 'edge.example.com',
      paddingSchemeText: '',
      idleCheckIntervalSecs: '',
      idleTimeoutSecs: '',
      minIdleSession: '',
      now: fixedNow,
    })
    expect(manual.hasBlockingErrors).toBe(false)
    expect(manual.hasUnverified).toBe(true)
    expect(manual.items.find(i => i.id === 'certificate')?.status).toBe('unverified')
    expect(manual.items.find(i => i.id === 'sni')?.status).toBe('unverified')

    const expiredCert = certFixture({ id: 41, not_after: '2026-12-01T00:00:00Z' })
    const expiredReport = evaluateAnytlsPrecheck({
      address: '198.51.100.10',
      publicPort: 443,
      managedCertificateId: 41,
      managedCertificates: [expiredCert],
      certPath: '',
      keyPath: '',
      serverName: '',
      paddingSchemeText: '',
      idleCheckIntervalSecs: '',
      idleTimeoutSecs: '',
      minIdleSession: '',
      now: fixedNow,
    })
    expect(expiredReport.hasBlockingErrors).toBe(true)
    expect(expiredReport.items.find(i => i.id === 'certificate')?.title).toContain('过期')
    expect(expiredReport.items.find(i => i.id === 'sni')?.status).toBe('error')
    expect(expiredReport.items.find(i => i.id === 'sni')?.actionField).toContain('SNI')
  })

  it('validates padding_scheme and idle session parameters matching Zero contract', () => {
    expect(validateAnytlsAdvancedFields({
      paddingSchemeText: 'stop=8\n0=30-30\n1=100-400',
      idleCheckIntervalSecs: '45',
      idleTimeoutSecs: '120',
      minIdleSession: '2',
    })).toEqual({})

    const invalid = validateAnytlsAdvancedFields({
      paddingSchemeText: '0=c,30-30',
      idleCheckIntervalSecs: '0',
      idleTimeoutSecs: '-1',
      minIdleSession: '5000',
    })
    expect(invalid['structured.anytls_padding_scheme']).toBeTruthy()
    expect(invalid['structured.anytls_idle_check_interval_secs']).toBeTruthy()
    expect(invalid['structured.anytls_idle_timeout_secs']).toBeTruthy()
    expect(invalid['structured.anytls_min_idle_session']).toBeTruthy()
  })

  it('builds predeploy summary explaining deferred listening when no active credentials exist and hides secrets', () => {
    const cert = certFixture({ id: 51, name: 'Wildcard Cert', domains: ['*.example.com'] })
    const summary = buildAnytlsPredeploySummary({
      address: '198.51.100.10',
      publicPort: 443,
      managedCertificateId: 51,
      managedCertificates: [cert],
      certPath: '',
      keyPath: '',
      serverName: 'hk.example.com',
      isNew: true,
      isActive: true,
      activeCredentials: 0,
      nodeGroupCount: 0,
      paddingSchemeText: 'stop=8\n0=30-30',
      idleCheckIntervalSecs: '45',
      idleTimeoutSecs: '90',
      minIdleSession: '2',
      now: fixedNow,
    })
    expect(summary.connectAddress).toBe('198.51.100.10')
    expect(summary.effectiveSni).toBe('hk.example.com')
    expect(summary.connectModeNote).toContain('IP 连接 + 域名 SNI')
    expect(summary.listenerDeferred).toBe(true)
    expect(summary.listenerReason).toContain('暂不启动监听')
    expect(summary.advancedSummary).toContain('padding_scheme')
    expect(summary.advancedSummary).toContain('不写入订阅')
  })
})
