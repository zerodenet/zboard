import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import KernelReleaseSourceSettings from './KernelReleaseSourceSettings.vue'
import NodeFlowsPanel from './NodeFlowsPanel.vue'
import NodeManagementConnectionPanel from './NodeManagementConnectionPanel.vue'
import NodeRoutePolicyPanel from './NodeRoutePolicyPanel.vue'
import NodeRuntimeDiagnosticsModal from './NodeRuntimeDiagnosticsModal.vue'

const mocks = vi.hoisted(() => ({
  runNodeDiagnostics: vi.fn(),
  runNodeTraceRoute: vi.fn(),
  fetchNodeFlows: vi.fn(),
  fetchNodeRoutePolicy: vi.fn(),
  updateNodeRoutePolicy: vi.fn(),
  previewNodeRoutePolicy: vi.fn(),
  testNodeManagementConnection: vi.fn(),
  fetchKernelReleaseProxy: vi.fn(),
  updateKernelReleaseProxy: vi.fn(),
  testKernelReleaseProxy: vi.fn(),
}))

vi.mock('../api/nodeDiagnostics', () => ({
  runNodeDiagnostics: mocks.runNodeDiagnostics,
  runNodeTraceRoute: mocks.runNodeTraceRoute,
  fetchNodeFlows: mocks.fetchNodeFlows,
  fetchNodeRoutePolicy: mocks.fetchNodeRoutePolicy,
  updateNodeRoutePolicy: mocks.updateNodeRoutePolicy,
  previewNodeRoutePolicy: mocks.previewNodeRoutePolicy,
  testNodeManagementConnection: mocks.testNodeManagementConnection,
}))

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    fetchKernelReleaseProxy: mocks.fetchKernelReleaseProxy,
    updateKernelReleaseProxy: mocks.updateKernelReleaseProxy,
    testKernelReleaseProxy: mocks.testKernelReleaseProxy,
  }
})

const routerStub = { RouterLink: { props: ['to'], template: '<a :href="String(to)"><slot /></a>' } }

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

  it('keeps nested matchers and dual-stack preferences intact on unrelated edits without touching control_link (#83)', async () => {
    const rules = [
      { condition: { type: 'all', conditions: [
        { type: 'source_ip_cidr', values: ['192.0.2.0/24'] },
        { type: 'not', condition: { type: 'app_protocol', values: ['tls'] } },
      ] }, action: { type: 'direct' } },
      { condition: { type: 'ip_version', values: [4, 6] }, action: { type: 'reject' } },
    ]
    mocks.fetchNodeRoutePolicy.mockResolvedValue({ node_id: 11, route_policy: { rules } })
    mocks.updateNodeRoutePolicy.mockResolvedValue({ publish_queued: false })
    const wrapper = mount(NodeRoutePolicyPanel, { props: { nodeId: 11 }, global: { stubs: routerStub } })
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

    expect(mocks.updateNodeRoutePolicy).toHaveBeenCalledTimes(1)
    const sentPayload = mocks.updateNodeRoutePolicy.mock.calls[0][1]
    expect(sentPayload.control_link).toBeUndefined()
    expect(sentPayload.route_policy).toEqual(expect.objectContaining({
      rules,
      dns_default_server: 'corp',
      dns_servers: { corp: { type: 'udp', host: '192.0.2.53', port: 53 } },
    }))
  })

  it('shows system inbound bindings, supports preset apply/undo, preview impact, and hides implementation noise (#83)', async () => {
    mocks.fetchNodeRoutePolicy.mockResolvedValue({
      node_id: 11,
      route_policy: { rules: [], dns_dispatch: [] },
      effective_summary: {
        evidence_mode: 'config_preview',
        evidence_note: '当前拿不到节点在线运行证据，以下为基于面板配置的生效预览。',
        default_egress_type: 'direct',
        default_egress_label: '直连（未命中规则时默认出口）',
        rule_order_note: '自定义 -> 系统 -> 默认',
        dns_relation_note: '未配置自定义 DNS 时使用系统解析器',
        inbounds: [{
          tag: 'endpoint-1',
          kind: 'protocol_endpoint',
          label: 'VLESS 协议服务 #1',
          listen: '0.0.0.0:443',
          system_egress_kind: 'proxy_pool',
          system_egress_target: 'pool-3/auto',
          system_egress_label: '代理池「香港池」→ 默认出口',
          editable_in_route_policy: false,
        }],
        available_outbounds: [{
          tag: 'pool-3/auto',
          label: '代理池「香港池」· 策略组 auto',
          source: 'proxy_pool',
          kind: 'group',
        }],
        available_proxy_pools: [],
        publish_status: { state: 'applied', label: '已生效' },
      },
    })
    mocks.previewNodeRoutePolicy.mockResolvedValue({
      valid: true,
      evidence_mode: 'config_preview',
      validation_errors: [],
      warnings: ['当前节点未在线'],
      changes: ['自定义业务路由规则数量：0 → 1 条'],
      effective_rule_order: [
        { order: 1, source: 'custom', name: '示例：特定域名直连', condition: 'domain: example.com', action: '直连（direct）', editable: true },
        { order: 2, source: 'system', name: 'VLESS 协议服务 #1', condition: 'endpoint-1', action: '代理池「香港池」→ 默认出口', editable: false },
      ],
      impact_scope: {
        affects_business_routing: true,
        affects_management_connection: false,
        affected_inbounds: ['endpoint-1'],
        ssh_rescue_preserved: true,
      },
    })

    const wrapper = mount(NodeRoutePolicyPanel, { props: { nodeId: 11 }, global: { stubs: routerStub } })
    await flushPromises()

    // First screen clearly shows offline preview badge and existing proxy pool binding without technical noise.
    expect(wrapper.get('[data-testid="route-evidence-badge"]').text()).toContain('配置预览')
    expect(wrapper.get('[data-testid="system-inbound-bindings"]').text()).toContain('代理池「香港池」→ 默认出口')
    expect(wrapper.text()).not.toContain('connect_timeout_ms')
    expect(wrapper.text()).not.toContain('id: null')

    // Apply preset, preview impact, and undo preset cleanly.
    await wrapper.get('[data-testid="preset-domain-direct"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="route-rule-0"]').exists()).toBe(true)

    await wrapper.get('[data-testid="preview-node-policy"]').trigger('click')
    await flushPromises()
    expect(mocks.previewNodeRoutePolicy).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="route-policy-preview-box"]').text()).toContain('自定义业务路由规则数量：0 → 1 条')
    expect(wrapper.get('[data-testid="route-policy-preview-box"]').text()).toContain('管理连接：保持不变')

    await wrapper.get('[data-testid="undo-route-preset"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="route-rule-0"]').exists()).toBe(false)
  })

  it('manages reverse-control detour, timeout seconds round-trip, and event modes without touching route_policy (#84)', async () => {
    mocks.fetchNodeRoutePolicy.mockResolvedValue({
      node_id: 12,
      control_link: {
        connect_timeout_ms: 15500,
        announce_health_on_connect: true,
        auto_subscribe_events: [],
        detour_policy: 'direct',
      },
      route_policy: { rules: [] },
      effective_summary: {
        evidence_mode: 'live_control_link',
        evidence_note: '在线',
        default_egress_type: 'direct',
        default_egress_label: '直连',
        rule_order_note: '',
        dns_relation_note: '',
        inbounds: [],
        available_outbounds: [],
        available_proxy_pools: [{
          id: 5,
          name: '新加坡管理池',
          default_target: 'sg-auto',
          outbounds: [{ tag: 'sg-1', protocol: 'socks5', supports_udp: true }],
          groups: [{ tag: 'sg-auto', type: 'urltest', member_count: 1 }],
        }],
        publish_status: { state: 'applied', label: '已生效' },
      },
      management_connections: {
        channels: [
          {
            channel: 'reverse_control',
            title: '反向控制通道',
            initiator: 'node_kernel',
            initiator_label: '节点 Zero 内核主动发起',
            detour_support: 'supported',
            detour_policy: 'direct',
            effective_exit: '直连',
            online: true,
            note: '支持单独代理出口',
          },
          {
            channel: 'event_webhook',
            title: '事件与流量上报（Webhook）',
            initiator: 'node_kernel',
            initiator_label: '节点 Zero 内核独立拨号',
            detour_support: 'unsupported',
            detour_policy: 'direct',
            effective_exit: '直连（独立拨号路径，不受反向控制代理影响）',
            online: true,
            note: 'Webhook 独立直连',
          },
        ],
        reverse_control_detour_known: true,
        reverse_control_detour_ready: true,
        ssh_rescue_available: true,
        ssh_rescue_summary: '独立 SSH/SCP 救援通道已验证',
        maintenance_notify_supported: true,
      },
    })
    mocks.updateNodeRoutePolicy.mockResolvedValue({
      node_id: 12,
      publish_queued: true,
      route_policy: { rules: [] },
    })
    mocks.testNodeManagementConnection.mockResolvedValue({
      node_id: 12,
      target: 'reverse_control',
      ok: true,
      tested_at: new Date().toISOString(),
      steps: [{ key: 'config', label: '配置检查', status: 'ok', detail: '无循环依赖' }],
    })

    const wrapper = mount(NodeManagementConnectionPanel, { props: { nodeId: 12 } })
    await flushPromises()

    // Verify honest channel disclosure and human-readable timeout in seconds (15.5s).
    expect(wrapper.get('[data-testid="mgmt-channel-event_webhook"]').text()).toContain('不受反向控制代理影响')
    expect((wrapper.get('#mgmt-timeout-seconds').element as HTMLInputElement).value).toBe('15.5')

    // Switch to fixed proxy pool and save -> sends ONLY control_link, never route_policy!
    const selects1 = wrapper.findAllComponents({ name: 'UiSelect' })
    selects1[0].vm.$emit('update:modelValue', 'fixed_proxy')
    await flushPromises()

    const selects2 = wrapper.findAllComponents({ name: 'UiSelect' })
    const poolSelect = selects2.find(s => s.props('options')?.some((o: any) => o.value === '5'))
    expect(poolSelect).toBeTruthy()
    poolSelect!.vm.$emit('update:modelValue', '5')
    await flushPromises()

    await wrapper.get('[data-testid="test-mgmt-connection"]').trigger('click')
    await flushPromises()
    expect(mocks.testNodeManagementConnection).toHaveBeenCalledWith(12, expect.objectContaining({
      target: 'reverse_control',
      control_link: expect.objectContaining({
        detour_policy: 'fixed_proxy',
        detour_proxy_pool_id: 5,
      }),
    }))

    expect(wrapper.get('[data-testid="mgmt-test-result"]').text()).toContain('无循环依赖')
    const timeout = wrapper.get('#mgmt-timeout-seconds')
    await timeout.setValue('20')
    expect(wrapper.find('[data-testid="mgmt-test-result"]').exists()).toBe(false)

    let finish!: (result: unknown) => void
    mocks.testNodeManagementConnection.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    await wrapper.get('[data-testid="test-mgmt-connection"]').trigger('click')
    await timeout.setValue('15.5')
    finish({ ok: true, steps: [] })
    await flushPromises()
    expect(wrapper.find('[data-testid="mgmt-test-result"]').exists()).toBe(false)

    await wrapper.get('[data-testid="save-mgmt-connection"]').trigger('click')
    await flushPromises()
    expect(mocks.updateNodeRoutePolicy).toHaveBeenCalledTimes(1)
    const savedPayload = mocks.updateNodeRoutePolicy.mock.calls[0][1]
    expect(savedPayload.route_policy).toBeUndefined()
    expect(savedPayload.control_link).toEqual(expect.objectContaining({
      connect_timeout_ms: 15500,
      announce_health_on_connect: true,
      auto_subscribe_events: [],
      detour_policy: 'fixed_proxy',
      detour_proxy_pool_id: 5,
    }))
  })

  it('configures and tests panel kernel release proxy independently (#85)', async () => {
    mocks.fetchKernelReleaseProxy.mockResolvedValue({
      mode: 'direct',
      has_password: false,
      timeout_seconds: 30,
    })
    mocks.testKernelReleaseProxy.mockResolvedValue({
      ok: true,
      mode: 'socks5',
      stage: 'completed',
      release_tag: 'v0.2.0',
      manifest_tested: true,
      latency_ms: 128,
    })
    mocks.updateKernelReleaseProxy.mockResolvedValue({
      mode: 'socks5',
      scheme: 'socks5h',
      address: '127.0.0.1:1080',
      has_password: false,
      timeout_seconds: 30,
    })

    const wrapper = mount(KernelReleaseSourceSettings, { props: { open: true } })
    await flushPromises()

    const modeSelect = wrapper.findAllComponents({ name: 'UiSelect' })[0]
    modeSelect.vm.$emit('update:modelValue', 'socks5')
    await flushPromises()

    await wrapper.get('#release-proxy-pass').setValue('temporary')
    await wrapper.get('#release-proxy-address').setValue('127.0.0.1:1080')
    expect((wrapper.get('#release-proxy-pass').element as HTMLInputElement).value).toBe('')
    await wrapper.get('[data-testid="test-release-proxy"]').trigger('click')
    await flushPromises()
    expect(mocks.testKernelReleaseProxy).toHaveBeenCalledWith(expect.objectContaining({
      mode: 'socks5',
      address: '127.0.0.1:1080',
    }))
    expect(wrapper.get('[data-testid="release-proxy-test-result"]').text()).toContain('测试通过')

    expect(mocks.testKernelReleaseProxy.mock.calls[0][0]).not.toHaveProperty('password')
    await wrapper.get('#release-proxy-address').setValue('127.0.0.1:1081')
    expect(wrapper.find('[data-testid="release-proxy-test-result"]').exists()).toBe(false)
    let finish!: (result: unknown) => void
    mocks.testKernelReleaseProxy.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    await wrapper.get('[data-testid="test-release-proxy"]').trigger('click')
    await wrapper.get('#release-proxy-address').setValue('127.0.0.1:1080')
    finish({ ok: true, mode: 'socks5', latency_ms: 2 })
    await flushPromises()
    expect(wrapper.find('[data-testid="release-proxy-test-result"]').exists()).toBe(false)

    await wrapper.get('[data-testid="save-release-proxy"]').trigger('click')
    await flushPromises()
    expect(mocks.updateKernelReleaseProxy).toHaveBeenCalledWith(expect.objectContaining({
      mode: 'socks5',
      address: '127.0.0.1:1080',
    }))
  })

  it('shows every affected inbound and clears stale preview after edits or failed save (#83)', async () => {
    mocks.fetchNodeRoutePolicy.mockResolvedValue({
      node_id: 21,
      route_policy: { rules: [{ name: 'domain-direct', condition: { type: 'domain', values: ['example.com'] }, action: { type: 'direct' } }], dns_dispatch: [] },
      effective_summary: {
        evidence_mode: 'live_control_link',
        evidence_note: '在线',
        default_egress_type: 'direct',
        default_egress_label: '直连',
        rule_order_note: '',
        dns_relation_note: '',
        inbounds: [
          { tag: 'endpoint-1', kind: 'protocol_endpoint', label: 'VLESS 协议服务 #1', listen: '0.0.0.0:443', system_egress_kind: 'proxy_pool', system_egress_target: 'pool-1/auto', system_egress_label: '代理池「主池」→ 默认出口', editable_in_route_policy: false },
          { tag: 'endpoint-2', kind: 'protocol_endpoint', label: 'VLESS 协议服务 #2', listen: '0.0.0.0:8443', system_egress_kind: 'proxy_pool', system_egress_target: 'pool-1/auto', system_egress_label: '代理池「主池」→ 默认出口', editable_in_route_policy: false },
        ],
        available_outbounds: [{ tag: 'pool-1/auto', label: '代理池「主池」· 策略组 auto', source: 'proxy_pool', kind: 'group' }],
        available_proxy_pools: [],
        publish_status: { state: 'applied', label: '已生效' },
      },
    })
    mocks.previewNodeRoutePolicy.mockResolvedValue({
      valid: true,
      evidence_mode: 'live_control_link',
      validation_errors: [],
      warnings: [],
      changes: ['已更新自定义业务路由或 DNS 分流配置（当前共 1 条自定义规则）'],
      effective_rule_order: [
        { order: 1, source: 'custom', name: 'domain-direct', condition: 'domain: example.com', action: '直连（direct）', editable: true },
      ],
      impact_scope: {
        affects_business_routing: true,
        affects_management_connection: false,
        affected_inbounds: ['endpoint-1', 'endpoint-2'],
        ssh_rescue_preserved: true,
      },
    })
    mocks.updateNodeRoutePolicy.mockRejectedValueOnce({
      response: {
        data: {
          code: 400,
          message: '配置校验未通过，未保存且未进入发布队列：[自定义路由规则] 不存在的 outbound missing-exit',
          error: { version: 1, code: 'validation_failed', fields: { route_policy: '不存在的 outbound missing-exit' } },
        },
      },
    })

    const wrapper = mount(NodeRoutePolicyPanel, { props: { nodeId: 21 }, global: { stubs: routerStub } })
    await flushPromises()

    await wrapper.get('[data-testid="preview-node-policy"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="route-evidence-badge"]').text()).toBe('配置预览（管理连接在线）')
    const affected = wrapper.get('[data-testid="preview-affected-inbounds"]').text()
    expect(affected).toContain('VLESS 协议服务 #1（0.0.0.0:443）')
    expect(affected).toContain('VLESS 协议服务 #2（0.0.0.0:8443）')

    // Saving an invalid rule surfaces backend validation failure without clearing the form.
    await wrapper.get('[data-testid="save-node-policy"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('配置校验未通过，未保存且未进入发布队列')

    // Editing the form invalidates the old passing preview instead of showing stale success.
    expect(wrapper.find('[data-testid="route-policy-preview-box"]').exists()).toBe(true)
    await wrapper.get('[data-testid="add-route-rule"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="route-policy-preview-box"]').exists()).toBe(false)
  })

  it('shows pending confirmation or legacy direct consistently instead of claiming an unconfirmed fixed proxy (#84)', async () => {
    const pendingView = {
      node_id: 22,
      control_link: { detour_policy: 'fixed_proxy', detour_proxy_pool_id: 5 },
      route_policy: { rules: [] },
      effective_summary: { evidence_mode: 'live_control_link', evidence_note: '在线', default_egress_type: 'direct', default_egress_label: '直连', rule_order_note: '', dns_relation_note: '', inbounds: [], available_outbounds: [], available_proxy_pools: [{ id: 5, name: '管理池', default_target: 'auto', outbounds: [], groups: [] }], publish_status: { state: 'queued', label: '配置已变更，等待发布生效' } },
      management_connections: {
        channels: [{
          channel: 'reverse_control',
          title: '反向控制通道',
          initiator: 'node_kernel',
          initiator_label: '节点 Zero 内核主动发起',
          detour_support: 'unknown',
          detour_policy: 'fixed_proxy',
          configured_exit: '代理池「管理池」→ 默认出口（auto）',
          effective_exit: '待确认：固定代理 · 代理池「管理池」→ 默认出口（auto） 已配置，但尚未确认新管理链路生效；当前在线会话仅证明原链路可达，发布重连并验证前不视为已生效',
          effective_exit_state: 'pending_confirmation',
          online: true,
          note: '配置、现有在线会话探活与新管理出口生效是三件事。',
        }],
        reverse_control_detour_known: false,
        reverse_control_detour_ready: false,
        ssh_rescue_available: true,
        ssh_rescue_summary: 'SSH 已验证',
        maintenance_notify_supported: true,
      },
    }
    const legacyView = {
      ...pendingView,
      management_connections: {
        ...pendingView.management_connections,
        channels: [{
          ...pendingView.management_connections.channels[0],
          detour_support: 'unsupported',
          effective_exit: '直连（当前节点 Zero 内核版本暂不支持管理连接代理，已按旧版兼容方式直连）',
          effective_exit_state: 'legacy_direct',
        }],
      },
    }
    mocks.fetchNodeRoutePolicy.mockResolvedValueOnce(pendingView).mockResolvedValueOnce(legacyView)

    const pendingWrapper = mount(NodeManagementConnectionPanel, { props: { nodeId: 22 } })
    await flushPromises()
    const pendingBadge = pendingWrapper.get('[data-testid="mgmt-channel-reverse_control"] header').text()
    expect(pendingBadge).toContain('在线 · 新出口待确认')
    expect(pendingBadge).not.toContain('在线 · 固定代理')
    expect(pendingWrapper.get('[data-testid="mgmt-channel-reverse_control"]').text()).toContain('配置的新出口（待确认）')
    expect(pendingWrapper.get('[data-testid="mgmt-channel-reverse_control"]').text()).toContain('当前在线会话仅证明原链路可达')

    const legacyWrapper = mount(NodeManagementConnectionPanel, { props: { nodeId: 22 } })
    await flushPromises()
    const legacyCard = legacyWrapper.get('[data-testid="mgmt-channel-reverse_control"]').text()
    expect(legacyCard).toContain('在线 · 直连（旧版兼容）')
    expect(legacyCard).not.toContain('在线 · 固定代理')
    expect(legacyCard).toContain('旧版兼容方式直连')
  })
})
