import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import NodeFlowsPanel from './NodeFlowsPanel.vue'
import NodeRoutePolicyPanel from './NodeRoutePolicyPanel.vue'
import NodeRuntimeDiagnosticsModal from './NodeRuntimeDiagnosticsModal.vue'

const mocks = vi.hoisted(() => ({
  runNodeDiagnostics: vi.fn(),
  runNodeTraceRoute: vi.fn(),
  fetchNodeFlows: vi.fn(),
  fetchNodeRoutePolicy: vi.fn(),
  updateNodeRoutePolicy: vi.fn(),
}))

vi.mock('../api/nodeDiagnostics', () => ({
  runNodeDiagnostics: mocks.runNodeDiagnostics,
  runNodeTraceRoute: mocks.runNodeTraceRoute,
  fetchNodeFlows: mocks.fetchNodeFlows,
  fetchNodeRoutePolicy: mocks.fetchNodeRoutePolicy,
  updateNodeRoutePolicy: mocks.updateNodeRoutePolicy,
}))

describe('Zero control-plane alignment UI components', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('submits extended diagnostics.trace_route params and displays route_mode', async () => {
    mocks.runNodeDiagnostics.mockResolvedValue({
      node_id: 7,
      source: 'control_link',
      status: 'healthy',
      checks: { ssh: 'skipped', zero: 'healthy' },
      protocols: [],
    })
    mocks.runNodeTraceRoute.mockResolvedValue({
      node_id: 7,
      source: 'control_link',
      result: {
        route_mode: 'rule',
        action: 'reject',
        matched_rule_index: 0,
        bypassed: false,
        raw: { route_mode: 'rule', action: 'reject' },
      },
    })

    const wrapper = mount(NodeRuntimeDiagnosticsModal, {
      props: { open: true, nodeId: 7, nodeName: 'GW-01', sshReady: false, controlReady: true },
      global: {
        stubs: {
          ModalDialog: {
            props: ['open'],
            template: '<section v-if="open"><slot /><slot name="footer" :request-close="() => {}" /></section>',
          },
        },
      },
    })
    await flushPromises()

    const tabs = wrapper.findComponent({ name: 'UiTabs' })
    expect(tabs.exists()).toBe(true)
    tabs.vm.$emit('update:modelValue', 'trace')
    await flushPromises()

    await wrapper.find('#trace-route-form').trigger('submit')
    await flushPromises()
    expect(mocks.runNodeTraceRoute).not.toHaveBeenCalled()
    expect(wrapper.get('#trace-host').attributes('aria-invalid')).toBe('true')
    await wrapper.find('#trace-host').setValue('payments.prod.internal')
    await wrapper.find('#trace-sni').setValue('payments.prod.internal')
    await wrapper.find('#trace-source-ip').setValue('192.168.1.50')
    await wrapper.find('#trace-source-port').setValue('54321')
    await wrapper.find('#trace-source-mac').setValue('aa:bb:cc:dd:ee:ff')
    await wrapper.find('#trace-app-protocol').setValue('tls')
    await wrapper.find('#trace-process-name').setValue('curl')
    await wrapper.find('#trace-process-path').setValue('/usr/bin/curl')
    await wrapper.find('#trace-process-uid').setValue('1000')
    await wrapper.find('#trace-user').setValue('alice')
    await wrapper.find('#trace-principal').setValue('spiffe://prod.internal/ns/payments/sa/web')
    await wrapper.find('#trace-resolved-ips').setValue('10.0.0.8, 10.0.0.9')

    await wrapper.find('#trace-route-form').trigger('submit')
    await flushPromises()

    expect(mocks.runNodeTraceRoute).toHaveBeenCalledWith(7, expect.objectContaining({
      host: 'payments.prod.internal',
      sni: 'payments.prod.internal',
      source_ip: '192.168.1.50',
      source_port: 54321,
      source_mac: 'aa:bb:cc:dd:ee:ff',
      app_protocol: 'tls',
      process_name: 'curl',
      process_path: '/usr/bin/curl',
      process_uid: 1000,
      user: 'alice',
      principal: 'spiffe://prod.internal/ns/payments/sa/web',
      resolved_ips: ['10.0.0.8', '10.0.0.9'],
    }))
    expect(wrapper.find('[data-testid="trace-route-result"]').text()).toContain('rule')
    expect(wrapper.find('[data-testid="trace-route-result"]').text()).toContain('reject')
  })

  it('displays FlowSource MAC/UID and dispatches a source_mac policy rule from LAN device view', async () => {
    mocks.fetchNodeFlows.mockResolvedValue({
      node_id: 9,
      source: 'control_link',
      active_flows: [{
        flow_id: 'fl-1',
        state: 'active',
        inbound_tag: 'lan-in',
        outbound_tag: 'direct',
        source: { ip: '192.168.1.20', port: 50123, mac: 'aa:bb:cc:dd:ee:01', process_name: 'curl', process_uid: 1000 },
        destination: { domain: 'example.com', port: 443 },
        traffic: { bytes_up: 1024, bytes_down: 4096 },
      }],
      recent_flows: [],
      devices: [{
        mac: 'aa:bb:cc:dd:ee:01',
        source_ips: ['192.168.1.20'],
        process_uids: [1000],
        process_names: ['curl'],
        principals: [],
        active_flow_count: 1,
        recent_flow_count: 0,
        bytes_up: 1024,
        bytes_down: 4096,
        total_bytes: 5120,
        policy_actions: [],
      }],
    })
    mocks.fetchNodeRoutePolicy.mockResolvedValue({
      node_id: 9,
      route_policy: { rules: [], dns_dispatch: [] },
    })
    mocks.updateNodeRoutePolicy.mockResolvedValue({
      node_id: 9,
      route_policy: { rules: [], dns_dispatch: [] },
      publish_queued: true,
    })

    const wrapper = mount(NodeFlowsPanel, { attachTo: document.body, props: { nodeId: 9 } })
    await flushPromises()

    const devicesTab = wrapper.findAll('[role="tab"]').find(tab => tab.text().includes('局域网设备'))
    expect(devicesTab).toBeTruthy()
    await devicesTab!.trigger('mousedown', { button: 0 })
    await devicesTab!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('aa:bb:cc:dd:ee:01')
    expect(wrapper.text()).toContain('UID: 1000')

    await wrapper.get('[aria-haspopup="menu"]').trigger('keydown', { key: 'ArrowDown' })
    await flushPromises()
    const rejectBtn = Array.from(document.querySelectorAll<HTMLButtonElement>('[role="menu"] button')).find(btn => btn.textContent?.trim() === '拒绝')
    expect(rejectBtn).toBeTruthy()
    rejectBtn!.click()
    await flushPromises()

    expect(mocks.updateNodeRoutePolicy).toHaveBeenCalledWith(9, expect.objectContaining({
      route_policy: expect.objectContaining({
        rules: [expect.objectContaining({
          condition: { type: 'source_mac', values: ['aa:bb:cc:dd:ee:01'] },
          action: { type: 'reject' },
        })],
      }),
    }))
  })

  it('keeps nested matchers and dual-stack preferences intact on unrelated edits', async () => {
    const rules = [
      { condition: { type: 'all', conditions: [
        { type: 'source_ip_cidr', values: ['192.0.2.0/24'] },
        { type: 'not', condition: { type: 'app_protocol', values: ['tls'] } },
      ] }, action: { type: 'direct' } },
      { condition: { type: 'ip_version', values: [4, 6] }, action: { type: 'reject' } },
    ]
    mocks.fetchNodeRoutePolicy.mockResolvedValue({ node_id: 11, route_policy: { rules } })
    mocks.updateNodeRoutePolicy.mockResolvedValue({ publish_queued: false })
    const wrapper = mount(NodeRoutePolicyPanel, { props: { nodeId: 11 } })
    await flushPromises()
    await wrapper.get('[data-testid="add-dns-dispatch"]').trigger('click')
    await wrapper.get('[data-testid="save-node-policy"]').trigger('click')
    expect(mocks.updateNodeRoutePolicy).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('选择默认服务器')
    await wrapper.get('[data-testid="add-dns-server"]').trigger('click')
    await wrapper.get('#dns-tag-0').setValue('corp')
    await wrapper.get('#dns-host-0').setValue('192.0.2.53')
    const selects = wrapper.findAllComponents({ name: 'UiSelect' })
    selects.at(-1)!.vm.$emit('update:modelValue', 'corp')
    selects.at(-3)!.vm.$emit('update:modelValue', 'corp')
    await wrapper.findAll('.rule-card').at(-1)!.findAll('input').at(-1)!.setValue('qa.invalid')
    await wrapper.get('[data-testid="save-node-policy"]').trigger('click')
    await flushPromises()
    expect(mocks.updateNodeRoutePolicy).toHaveBeenCalledWith(11, expect.objectContaining({
      route_policy: expect.objectContaining({ rules, dns_default_server: 'corp',
        dns_servers: { corp: { type: 'udp', host: '192.0.2.53', port: 53 } },
      }),
    }))
  })

  it('saves control_link options, zero-trust principal route rule, asn_database, and dns.dispatch', async () => {
    mocks.fetchNodeRoutePolicy.mockResolvedValue({
      node_id: 11,
      control_link: { connect_timeout_ms: 15000, announce_health_on_connect: true, auto_subscribe_events: null },
      route_policy: {
        asn_database: '', rules: [],
        dns_servers: { corp: { type: 'udp', host: '192.0.2.53', port: 53 } }, dns_default_server: 'corp',
        dns_dispatch: [{ server: 'corp', condition: { type: 'domain_exact', values: ['qa.invalid'] } }],
      },
    })
    mocks.updateNodeRoutePolicy.mockResolvedValue({
      node_id: 11,
      publish_queued: true,
      route_policy: { rules: [], dns_dispatch: [] },
    })

    const wrapper = mount(NodeRoutePolicyPanel, { props: { nodeId: 11 } })
    await flushPromises()

    await wrapper.find('#policy-asn-db').setValue('/var/lib/zerodenet/GeoLite2-ASN.mmdb')
    await wrapper.find('[data-testid="add-route-rule"]').trigger('click')
    const inputs = wrapper.findAll('input')
    const matcherInput = inputs.find(i => i.attributes('placeholder')?.includes('spiffe://'))
    expect(matcherInput).toBeTruthy()
    await matcherInput!.setValue('spiffe://prod.internal/ns/payments/*')

    await wrapper.find('[data-testid="save-node-policy"]').trigger('click')
    await flushPromises()

    expect(mocks.updateNodeRoutePolicy).toHaveBeenCalledWith(11, expect.objectContaining({
      control_link: expect.objectContaining({
        connect_timeout_ms: 15000,
        announce_health_on_connect: true,
      }),
      route_policy: expect.objectContaining({
        dns_servers: { corp: { type: 'udp', host: '192.0.2.53', port: 53 } }, dns_default_server: 'corp',
        dns_dispatch: [{ server: 'corp', condition: { type: 'domain_exact', values: ['qa.invalid'] } }],
        asn_database: '/var/lib/zerodenet/GeoLite2-ASN.mmdb',
        rules: [expect.objectContaining({
          condition: { type: 'principal', values: ['spiffe://prod.internal/ns/payments/*'] },
          action: { type: 'reject' },
        })],
      }),
    }))
  })
})
