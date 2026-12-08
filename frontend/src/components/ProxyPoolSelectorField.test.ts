import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import ProxyPoolSelectorField from './ProxyPoolSelectorField.vue'
import * as client from '../api/client'

vi.mock('../api/client', () => ({
  fetchNodeProxyPools: vi.fn(),
  fetchNodeProxyPoolMembers: vi.fn(),
}))

const mockPools = [
  { id: 7, node_id: 0, name: 'HK Upstream', revision: 1, entry_count: 0, subscription_node_count: 3 },
]

const mockCatalog = {
  pool_id: 7,
  pool_name: 'HK Upstream',
  default_target: 'auto',
  outbounds: [
    { tag: 'HK-IPLC-01', protocol: 'shadowsocks', supports_udp: true },
    { tag: 'HK-HTTP-02', protocol: 'http', supports_udp: false },
    { tag: 'JP-Trojan-01', protocol: 'trojan', supports_udp: true },
  ],
  groups: [
    { tag: 'auto', type: 'url_test', member_count: 3 },
  ],
}

describe('ProxyPoolSelectorField', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(client.fetchNodeProxyPools).mockResolvedValue(mockPools as any)
    vi.mocked(client.fetchNodeProxyPoolMembers).mockResolvedValue(mockCatalog as any)
  })

  it('loads pools and members, and previews filtered UDP-compatible nodes', async () => {
    const wrapper = mount(ProxyPoolSelectorField, {
      props: {
        poolId: 7,
        selector: JSON.stringify({ mode: 'filter', include_patterns: ['HK'], group_type: 'url_test' }),
        requireUdp: true,
      },
      global: {
        stubs: {
          RouterLink: { template: '<a><slot /></a>' },
        },
      },
    })
    await flushPromises()
    expect(client.fetchNodeProxyPools).toHaveBeenCalledWith(0)
    expect(client.fetchNodeProxyPoolMembers).toHaveBeenCalledWith(7)
    expect(wrapper.text()).toContain('匹配 1 / 3 个节点')
    expect(wrapper.text()).toContain('HK-IPLC-01')
    expect(wrapper.text()).not.toContain('HK-HTTP-02')
  })

  it('shows all matching nodes when UDP is not required (L7 egress)', async () => {
    const wrapper = mount(ProxyPoolSelectorField, {
      props: {
        poolId: 7,
        selector: JSON.stringify({ mode: 'filter', include_patterns: ['HK'], group_type: 'fallback' }),
        requireUdp: false,
      },
      global: {
        stubs: {
          RouterLink: { template: '<a><slot /></a>' },
        },
      },
    })
    await flushPromises()
    expect(wrapper.text()).toContain('匹配 2 / 3 个节点')
    expect(wrapper.text()).toContain('HK-IPLC-01')
    expect(wrapper.text()).toContain('HK-HTTP-02')
  })

  it('renders target selector with groups and individual nodes', async () => {
    const wrapper = mount(ProxyPoolSelectorField, {
      props: {
        poolId: 7,
        selector: JSON.stringify({ mode: 'target', target: 'JP-Trojan-01' }),
      },
      global: {
        stubs: {
          RouterLink: { template: '<a><slot /></a>' },
        },
      },
    })
    await flushPromises()
    expect(wrapper.text()).toContain('共 3 个节点 · 1 个策略组')
    expect(wrapper.text()).toContain('目标节点或策略组')
  })
})
