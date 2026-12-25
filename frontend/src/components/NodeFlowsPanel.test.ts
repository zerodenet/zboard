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
    expect(text).toContain('缓存读取于')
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
    await wrapper.findAll('button').find(b => b.text().trim() === '订阅')!.trigger('click')
    const subInput = document.querySelector<HTMLInputElement>('input[aria-label="按订阅编号筛选"]')!
    subInput.value = '11'
    subInput.dispatchEvent(new Event('input', { bubbles: true }))
    subInput.dispatchEvent(new KeyboardEvent('keyup', { key: 'Enter', bubbles: true }))
    await flushPromises()
    expect(wrapper.text()).toContain('Alice')
    expect(wrapper.text()).not.toContain('Bob')
    expect(wrapper.text()).not.toContain('仅转发，本机未认证用户')
  })
})

describe('connection snapshot grouping', () => {
  it('counts only verified subscriptions, keeps IP sharers separate and expands all members', async () => {
    const [alice, bob, forward] = sampleSnapshot.active_flows
    fetchNodeFlowsMock.mockResolvedValue({
      ...sampleSnapshot,
      active_flows: [
        alice, bob, forward, { ...forward, flow_id: 'forward-2' },
        { ...alice, flow_id: 'alice-2', source: { ip: '2001:db8::7', port: 12345 } },
      ],
    })
    wrapper = mount(NodeFlowsPanel, { props: { nodeId: 2 }, global: { stubs: { RouterLink: true } } })
    await flushPromises()
    expect(wrapper.text()).toContain('已识别 2 个订阅 · 5 条连接')
    const groups = wrapper.findAll('.flow-group')
    expect(groups).toHaveLength(3)
    expect(groups[0].text()).toContain('2 个来源 IP')
    expect(groups[0].text()).toContain('8.00 KB')
    expect(groups[1].text()).toContain('仅转发')
    await groups[0].get('button[aria-expanded]').trigger('click')
    expect(groups[0].findAll('.flow-record')).toHaveLength(2)
    expect(groups[0].text()).toContain('[2001:db8::7]:12345')
    expect(groups[0].text()).toContain('example.com:443')

    await wrapper.findAll('[role="radio"]').find(b => b.text() === '按线路')!.trigger('click')
    expect(wrapper.findAll('.flow-group')).toHaveLength(2)
    expect(wrapper.get('.flow-group').text()).toContain('已识别 2 个订阅')
    expect(wrapper.get('.flow-group').text()).toContain('3 条')
    expect(wrapper.find('.flow-record').exists()).toBe(false)
    await wrapper.findAll('[role="radio"]').find(b => b.text() === '逐条查看')!.trigger('click')
    expect(wrapper.findAll('.flow-group')).toHaveLength(5)
    expect(wrapper.text()).toContain('github.com:443')
  })

  it('keeps restricted identities separate and does not turn missing traffic into zero', async () => {
    const hidden = sampleSnapshot.recent_flows[0]
    fetchNodeFlowsMock.mockResolvedValue({
      ...sampleSnapshot, active_flows: [hidden, { ...hidden, flow_id: 'second', traffic: null }],
    })
    wrapper = mount(NodeFlowsPanel, { props: { nodeId: 2 } })
    await flushPromises()
    expect(wrapper.text()).toContain('已识别 0 个订阅')
    expect(wrapper.findAll('.flow-group')).toHaveLength(2)
    expect(wrapper.text()).toContain('无权查看账号信息')
    expect(wrapper.text()).toContain('数据不全')
  })

  it('does not replace a new node snapshot with a delayed response', async () => {
    let release!: (value: NodeFlowsSnapshot) => void
    fetchNodeFlowsMock
      .mockReturnValueOnce(new Promise<NodeFlowsSnapshot>(resolve => { release = resolve }))
      .mockResolvedValueOnce({ ...sampleSnapshot, node_id: 3, active_flows: [] })
    wrapper = mount(NodeFlowsPanel, { props: { nodeId: 2 } })
    await wrapper.setProps({ nodeId: 3 })
    await flushPromises()
    release(sampleSnapshot)
    await flushPromises()
    expect(wrapper.text()).toContain('缓存中没有活跃记录，当前状态未知')
    expect(wrapper.text()).not.toContain('Alice')
    expect(wrapper.find('.flow-group').exists()).toBe(false)
  })
})

describe('node business observations', () => {
  const alice = sampleSnapshot.active_flows[0]
  const live = {
    ...sampleSnapshot, source: 'control_link', partial: false, control_online: true,
    stats: { active_sessions: 125, upload_bps: 0, download_bps: 2400 },
    listeners: { ready: 1, total: 2 },
    subscription_counts: { 11: 120, 12: 4, 13: 1 },
    active_flows: Array.from({ length: 100 }, (_, i) => ({
      ...alice, flow_id: String(i), started_at_unix_ms: 10000,
      identity: { ...alice.identity!, subscription_id: i === 99 ? 12 : 11 },
      throughput: { upload_bps: 1200, download_bps: 2400, sampled_at_unix_ms: 13500 },
    })),
  }
  function render() {
    wrapper = mount(NodeFlowsPanel, { props: { nodeId: 2 }, global: { stubs: { RouterLink: true } } })
    return wrapper
  }

  it('separates node, complete subscription and limited sample counts, including an unsampled subscription', async () => {
    fetchNodeFlowsMock.mockResolvedValue(live)
    const page = render()
    await flushPromises()
    expect(page.text()).toContain('节点活跃 125')
    expect(page.text()).toContain('已识别订阅 3')
    expect(page.text()).toContain('订阅 #13 · 1 条')
    expect(page.text()).toContain('业务 ↑ 0 B/s · ↓ 2.34 KB/s')
    expect(page.text()).toContain('监听 1/2 就绪')
    expect(page.text()).toContain('已识别 2 个订阅 · 100 条连接')
    const groups = page.findAll('.flow-group')
    expect(groups).toHaveLength(2)
    expect(groups[0].text()).toContain('订阅并发 120')
    expect(groups[1].text()).toContain('当前样本↑ 1.17 KB/s↓ 2.34 KB/s')
    await page.get('.flow-overview button').trigger('click')
    expect(page.emitted('diagnose')).toHaveLength(1)
  })

  it('does not infer idle from missing, incomplete or initial samples', async () => {
    const flow = live.active_flows[0]
    fetchNodeFlowsMock.mockResolvedValue({
      ...live, stats: undefined, partial: true, failed: ['stats'],
      active_flows: [alice, { ...flow, throughput: { upload_bps: 0, download_bps: 0, sampled_at_unix_ms: 10500 },
        identity: { ...flow.identity, subscription_id: 12 } }],
    })
    const page = render()
    await flushPromises()
    expect(page.text()).toContain('节点活跃 未知')
    expect(page.text()).toContain('速率未知')
    expect(page.text()).toContain('采样中')
    expect(page.text()).not.toContain('0 B/s')
  })

  it('backs off after failure, keeps events distinct and stops while hidden or unmounted', async () => {
    vi.useFakeTimers()
    let hidden = false
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden)
    try {
      fetchNodeFlowsMock.mockResolvedValueOnce(live).mockRejectedValueOnce(new Error('failed'))
        .mockResolvedValue({ ...sampleSnapshot, partial: false, control_online: false, last_event: sampleSnapshot.captured_at })
      const page = render()
      await flushPromises()
      await vi.advanceTimersByTimeAsync(5000)
      expect(page.text()).toContain('上次结果 · 已过期')
      expect(page.text()).toContain('缺口 · 读取失败')
      await vi.advanceTimersByTimeAsync(9999)
      expect(fetchNodeFlowsMock).toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(1)
      expect(page.text()).toContain('反向控制 离线')
      expect(page.text()).toContain('最近业务事件')
      expect(page.text()).toContain('节点活跃 未知')
      expect(page.text()).toContain('有历史事件')
      expect(fetchNodeFlowsMock.mock.calls.every(call => call[1].no_ssh)).toBe(true)
      hidden = true
      document.dispatchEvent(new Event('visibilitychange'))
      await vi.advanceTimersByTimeAsync(65000)
      expect(fetchNodeFlowsMock).toHaveBeenCalledTimes(3)
      hidden = false
      document.dispatchEvent(new Event('visibilitychange'))
      await flushPromises()
      expect(fetchNodeFlowsMock).toHaveBeenCalledTimes(4)
      await page.findAll('.flows-toolbar button').find(button => button.text().includes('刷新'))!.trigger('click')
      await flushPromises()
      expect(fetchNodeFlowsMock.mock.calls.at(-1)?.[1].no_ssh).toBe(false)
      page.unmount()
      wrapper = undefined
      await vi.advanceTimersByTimeAsync(65000)
      expect(fetchNodeFlowsMock).toHaveBeenCalledTimes(5)
    } finally {
      visibility.mockRestore()
      vi.useRealTimers()
    }
  })
})
