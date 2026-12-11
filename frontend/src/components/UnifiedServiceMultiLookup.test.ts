import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import UnifiedServiceMultiLookup from './UnifiedServiceMultiLookup.vue'
import * as client from '../api/client'

vi.mock('../api/client', () => ({
  fetchProtocolEndpointsPage: vi.fn(),
}))

const mockItems = [
  {
    id: 10,
    service_kind: 'listener',
    node_id: 1,
    node_name: 'JP-Edge',
    name: 'JP VLESS',
    protocol: 'vless',
    address: 'jp.example.com',
    port: 443,
    public_port: 443,
    multiplier_milli: 1000,
    is_active: true,
  },
  {
    id: 20,
    service_kind: 'forward',
    node_id: 2,
    node_name: 'HK-Transit',
    name: 'HK->JP Entry',
    protocol: 'vless',
    address: 'hk.example.com',
    port: 10443,
    public_port: 10443,
    multiplier_milli: 1500,
    is_active: true,
    forward: {
      id: 20,
      node_name: 'HK-Transit',
      endpoint_name: 'JP VLESS',
      deployment_mode: 'managed',
    },
  },
]

describe('UnifiedServiceMultiLookup', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(client.fetchProtocolEndpointsPage).mockResolvedValue({
      items: mockItems as any,
      total: 2,
    } as any)
  })

  it('displays both direct listeners and forward services in one unified selector', async () => {
    const wrapper = mount(UnifiedServiceMultiLookup, {
      props: {
        endpointIds: [10],
        entryIds: [20],
      },
    })
    await flushPromises()
    expect(client.fetchProtocolEndpointsPage).toHaveBeenCalledWith(
      expect.objectContaining({ serviceKind: 'all', active: true }),
      expect.anything(),
    )
    expect(wrapper.text()).toContain('JP VLESS')
    expect(wrapper.text()).toContain('HK->JP Entry')
    expect(wrapper.text()).toContain('已选 2 个协议服务')
    expect(wrapper.text()).not.toContain('直连 1 · 前置 1')
  })
})
