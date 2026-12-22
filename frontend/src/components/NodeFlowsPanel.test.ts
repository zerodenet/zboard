import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { NodeFlowsSnapshot } from '../api/nodeDiagnostics'

const fetchNodeFlowsMock = vi.fn()
const fetchNodeRoutePolicyMock = vi.fn()
const updateNodeRoutePolicyMock = vi.fn()

vi.mock('../api/nodeDiagnostics', () => ({
  fetchNodeFlows: (...args: unknown[]) => fetchNodeFlowsMock(...args),
  fetchNodeRoutePolicy: (...args: unknown[]) => fetchNodeRoutePolicyMock(...args),
  updateNodeRoutePolicy: (...args: unknown[]) => updateNodeRoutePolicyMock(...args),
}))

import NodeFlowsPanel from './NodeFlowsPanel.vue'

let wrapper: VueWrapper | undefined

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.clearAllMocks()
})

const sampleSnapshot: NodeFlowsSnapshot = {
  node_id: 2,
  source: 'event_cache',
  partial: true,
  captured_at: '2026-12-22T05:10:00Z',
  devices: [],
  active_flows: [
    {
      flow_id: 'f-alice',
      state: 'active',
      network: 'tcp',
      inbound_tag: 'endpoint-10',
      outbound_tag: 'direct',
      source: { ip: '198.51.100.10', port: 50001, process_name: 'zero', process_uid: 1000, mac: 'aa:bb:cc:dd:ee:01' },
      destination: { domain: 'example.com', port: 443 },
      traffic: { bytes_up: 1024, bytes_down: 4096 },
      identity: {
        status: 'resolved',
        label: 'Alice · 订阅 #11',
        reason: '已按当前节点与可信认证凭据唯一匹配。',
        user_id: 101,
        account_alias: 'Alice',
        subscription_id: 11,
        plan_name: '高速年付',
        credential_state: 'active',
        identifier_hint: 'sp1:11…a4f2',
      },
      route: {
        kind: 'protocol_endpoint',
        label: '东京 VLESS（VLESS :443）',
        inbound_tag: 'endpoint-10',
        protocol: 'vless',
        rule_id: 10,
        rule_name: '东京 VLESS',
        listen_port: 443,
        target_address: 'example.com',
        target_port: 443,
        outbound_label: 'direct',
      },
      source_match: {
        kind: 'known_node',
        node_id: 1,
        node_name: '香港入口',
        label: '来源地址匹配节点「香港入口」',
        note: '该来源 IP 与面板已登记节点地址一致，不能直接推断终端用户。',
      },
    },
    {
      flow_id: 'f-bob',
      state: 'active',
      network: 'tcp',
      inbound_tag: 'endpoint-10',
      outbound_tag: 'direct',
      source: { ip: '198.51.100.10', port: 50002 },
      destination: { domain: 'github.com', port: 443 },
      traffic: { bytes_up: 2048, bytes_down: 8192 },
      identity: {
        status: 'revoked',
        label: 'Bob · 订阅 #12',
        reason: '该连接使用的是已轮换的旧凭据。',
        user_id: 102,
        account_alias: 'Bob',
        subscription_id: 12,
        credential_state: 'rotated',
      },
      route: {
        kind: 'protocol_endpoint',
        label: '东京 VLESS',
        inbound_tag: 'endpoint-10',
        rule_name: '东京 VLESS',
        listen_port: 443,
        outbound_label: 'direct',
      },
    },
    {
      flow_id: 'f-forward',
      state: 'active',
      network: 'tcp',
      inbound_tag: 'port-forward-3',
      outbound_tag: 'direct',
      source: { ip: '198.51.100.10', port: 50003 },
      destination: { ip: '198.51.100.20', port: 443 },
      traffic: { bytes_up: 512, bytes_down: 1024 },
      identity: {
        status: 'unauthenticated_forward',
        label: '仅转发，本机未认证用户',
        reason: '该连接经由四层端口转发进入，用户可能在落地节点认证。',
      },
      route: {
        kind: 'port_forward',
        label: '端口转发 #3 · :20443 → 198.51.100.20:443',
        inbound_tag: 'port-forward-3',
        rule_id: 3,
        rule_name: '端口转发 #3',
        listen_port: 20443,
        target_address: '198.51.100.20',
        target_port: 443,
        outbound_label: 'direct',
        landing_node_id: 9,
        landing_node_name: '日本落地',
      },
    },
    {
      flow_id: 'f-unreported',
      state: 'active',
      network: 'tcp',
      inbound_tag: 'endpoint-10',
      outbound_tag: 'direct',
      source: { ip: '203.0.113.55', port: 60000 },
      traffic: { bytes_up: 10, bytes_down: 20 },
      identity: { status: 'kernel_unreported', label: '内核未上报身份' },
      route: { kind: 'protocol_endpoint', label: '东京 VLESS', inbound_tag: 'endpoint-10', rule_name: '东京 VLESS', rule_missing: true },
    },
  ],
  recent_flows: [
    {
      flow_id: 'f-unauth',
      state: 'closed',
      network: 'tcp',
      inbound_tag: 'endpoint-10',
      outbound_tag: 'direct',
      source: { ip: '203.0.113.77', port: 60001 },
      traffic: { bytes_up: 100, bytes_down: 200 },
      identity: { status: 'unauthorized', label: '无权查看账号信息' },
      route: { kind: 'port_forward', label: '端口转发 #8', inbound_tag: 'port-forward-8', rule_name: '端口转发 #8', landing_missing: true },
    },
  ],
}

describe('Issue #82: NodeFlowsPanel user/route/source distinction and expandable details', () => {
  it('explains forwarding on older nodes without assuming a direct outbound', async () => {
    fetchNodeFlowsMock.mockResolvedValue({
      ...sampleSnapshot, source: 'control_link', partial: false, recent_flows: [],
      active_flows: [{ flow_id: 'legacy', inbound_tag: 'port-forward-8', state: 'active' }],
    })
    wrapper = mount(NodeFlowsPanel, { props: { nodeId: 2 }, global: { stubs: { RouterLink: true } } })
    await flushPromises()
    const text = wrapper.text()
    expect(text).toContain('实时来源：反向控制通道')
    expect(text).toContain('仅转发，本机未认证用户')
    expect(text).toContain('端口转发 #8')
    expect(text).toContain('出站 未上报')
    expect(text).not.toMatch(/port-forward-8|直连/)
  })

  it('separates two authenticated users on the same source IP from forwarding traffic, shows landing jump, and tucks process/MAC into expandable details', async () => {
    fetchNodeFlowsMock.mockResolvedValue(sampleSnapshot)

    wrapper = mount(NodeFlowsPanel, {
      props: { nodeId: 2 },
      global: {
        stubs: {
          RouterLink: {
            props: ['to'],
            template: '<a :data-to="JSON.stringify(to)"><slot /></a>',
          },
        },
      },
    })
    await flushPromises()

    const text = wrapper.text()
    expect(text).toContain('来源：面板缓存')
    expect(text).toContain('部分实时查询失败')
    expect(text).toContain('采集于')
    expect(text).toContain('出站 直连')
    expect(text).not.toMatch(/endpoint-10|port-forward-3|direct/)
    expect(text).toContain('Alice')
    expect(text).toContain('订阅 #11')
    expect(text).toContain('Bob')
    expect(text).toContain('已轮换凭据')
    expect(text).toContain('仅转发，本机未认证用户')
    expect(text).toContain('用户可能在落地节点认证')
    const targets = wrapper.findAll('a[data-to]').map(link => JSON.parse(link.attributes('data-to')!))
    expect(targets).toContainEqual({ path: '/admin/users', query: { user: '101' } })
    expect(targets).toContainEqual({ path: '/admin/subscriptions', query: { subscription: '11' } })
    expect(text).toContain('查看落地节点「日本落地」')
    expect(text).toContain('来源地址匹配节点「香港入口」')
    expect(text).toContain('内核未上报身份')
    expect(text).toContain('规则已变更或删除')

    // Process / UID is NOT exposed in the main row until expanded.
    expect(text).not.toContain('宿主机进程上下文')

    // Expand Alice's row details
    const detailBtn = wrapper.findAll('button').find(b => b.text().trim() === '详情')!
    await detailBtn.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('宿主机进程上下文（非面板用户 ID）')
    expect(wrapper.text()).toContain('UID 1000')
    expect(wrapper.text()).toContain('endpoint-10 → direct')
    expect(wrapper.text()).toContain('sp1:11…a4f2')

    // Filter locally by subscription #11 -> only Alice remains visible
    const subInput = wrapper.get('input[aria-label="按订阅编号筛选"]')
    await subInput.setValue('11')
    await flushPromises()
    expect(wrapper.text()).toContain('Alice')
    expect(wrapper.text()).not.toContain('Bob')
    expect(wrapper.text()).not.toContain('仅转发，本机未认证用户')
  })
})
