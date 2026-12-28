import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import type { ManagedCertificate } from '../api/client'
import AnytlsWizardHelper from './AnytlsWizardHelper.vue'
import AnytlsPredeploySummary from './AnytlsPredeploySummary.vue'

function certFixture(overrides: Partial<ManagedCertificate> = {}): ManagedCertificate {
  return {
    id: 41,
    node_id: 1,
    node_name: 'HK-01',
    name: 'Edge Cert',
    domains: ['edge.example.test'],
    contact_email: 'ops@example.test',
    environment: 'production',
    challenge_type: 'dns-01',
    webroot_path: '',
    status: 'active',
    cert_path: '/etc/zero/certs/edge.crt',
    key_path: '/etc/zero/certs/edge.key',
    serial_number: '01',
    fingerprint_sha256: 'abc',
    not_after: '2027-06-01T00:00:00Z',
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

describe('AnytlsWizardHelper and AnytlsPredeploySummary components', () => {
  it('supports one-click fill for a single-domain cert and protects manual SNI', async () => {
    const wrapper = mount(AnytlsWizardHelper, {
      props: {
        address: '198.51.100.10',
        publicPort: 443,
        managedCertificateId: 0,
        managedCertificates: [certFixture()],
        certPath: '',
        keyPath: '',
        serverName: '',
        paddingSchemeText: '',
        idleCheckIntervalSecs: '',
        idleTimeoutSecs: '',
        minIdleSession: '',
      },
    })

    const button = wrapper.get('[data-testid="anytls-one-click-fill"]')
    await button.trigger('click')
    expect(wrapper.emitted('apply')).toEqual([
      [{ managedCertificateId: 41, serverName: 'edge.example.test', updateServerName: true }],
    ])

    await wrapper.setProps({ serverName: 'manual.example.test' })
    await button.trigger('click')
    expect(wrapper.emitted('apply')?.[1]).toEqual([
      { managedCertificateId: 41, serverName: 'manual.example.test', updateServerName: false },
    ])
    expect(wrapper.text()).toContain('保留你手填的 SNI')
    wrapper.unmount()
  })

  it('marks manual cert/key paths honestly as unverified without disabling TLS verification', async () => {
    const wrapper = mount(AnytlsWizardHelper, {
      props: {
        address: '198.51.100.10',
        publicPort: 443,
        managedCertificateId: 0,
        managedCertificates: [],
        certPath: '/etc/zero/tls/cert.pem',
        keyPath: '/etc/zero/tls/key.pem',
        serverName: 'edge.example.test',
        paddingSchemeText: '',
        idleCheckIntervalSecs: '',
        idleTimeoutSecs: '',
        minIdleSession: '',
      },
    })

    await wrapper.get('[data-testid="anytls-run-precheck"]').trigger('click')
    const panel = wrapper.get('[data-testid="anytls-precheck-panel"]')
    expect(panel.text()).toContain('未验证')
    expect(panel.text()).toContain('不会自动关闭客户端证书校验')
    wrapper.unmount()
  })

  it('renders predeploy summary with IP/SNI split, deferred listening notice, and no secrets', () => {
    const wrapper = mount(AnytlsPredeploySummary, {
      props: {
        address: '198.51.100.10',
        publicPort: 443,
        managedCertificateId: 41,
        managedCertificates: [certFixture()],
        certPath: '',
        keyPath: '',
        serverName: 'edge.example.test',
        isNew: true,
        isActive: true,
        activeCredentials: 0,
        nodeGroupCount: 0,
        paddingSchemeText: 'stop=8\n0=30-30',
        idleCheckIntervalSecs: '45',
        idleTimeoutSecs: '90',
        minIdleSession: '2',
      },
    })

    const text = wrapper.text()
    expect(text).toContain('198.51.100.10:443')
    expect(text).toContain('edge.example.test')
    expect(text).toContain('IP 连接 + 域名 SNI')
    expect(text).toContain('暂不启动监听')
    expect(text).toContain('不写入订阅')
    expect(text).not.toContain('BEGIN PRIVATE KEY')
    wrapper.unmount()
  })
})
