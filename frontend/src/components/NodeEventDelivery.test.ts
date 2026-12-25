import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import NodeManagementConnectionPanel from './NodeManagementConnectionPanel.vue'
import NodeEventDelivery from './NodeEventDelivery.vue'
import UiSelect from './UiSelect.vue'
import UiCheckbox from './UiCheckbox.vue'

const calls = vi.hoisted(() => ({
  fetchNodeRoutePolicy: vi.fn(),
  updateNodeRoutePolicy: vi.fn(),
  previewNodeRoutePolicy: vi.fn(),
  testNodeManagementConnection: vi.fn(),
}))
vi.mock('../api/nodeDiagnostics', () => calls)

it('separates forwarding, control, queue, zero, unknown and expired evidence', async () => {
  const delivery = { unknown: false, sampled_at: new Date().toISOString(), unacked_count: 13, oldest_age_ms: 121000, duration_ms: 0, actual_egress: 'pool-5/hk', fallback_active: false }
  const w = mount(NodeEventDelivery, { props: { delivery, compact: true, control: true, forwarding: true } })
  for (const fact of ['控制在线', '转发正常', '上报积压 13 条', '2 分 1 秒', '0 ms', 'pool-5/hk', '未回退']) expect(w.text()).toContain(fact)
  await w.setProps({ delivery: { ...delivery, unacked_count: 0 } })
  expect(w.text()).toContain('上报无积压')
  await w.setProps({ delivery: { ...delivery, sampled_at: new Date(Date.now() - 121000).toISOString() } })
  expect(w.text()).toContain('采样已过期')
  expect(w.text()).not.toContain('pool-5/hk')
  await w.setProps({ delivery, control: false })
  expect(w.text()).toContain('上报积压未知')
  expect(w.text()).not.toContain('上报无积压')
  w.unmount()
})

it('previews and rolls back just the event exit, invalidating a preview on edits', async () => {
  const view = { effective_summary: { available_proxy_pools: [{ id: 5, name: 'HK', default_target: 'pick', outbounds: [{ tag: 'edge' }], groups: [] }] } }
  calls.fetchNodeRoutePolicy.mockResolvedValue(view)
  calls.updateNodeRoutePolicy.mockResolvedValue({ publish_queued: true })
  calls.previewNodeRoutePolicy.mockResolvedValue({ valid: true, changes: ['仅事件上报'], warnings: [], validation_errors: [] })
  calls.testNodeManagementConnection.mockResolvedValue({ ok: true, steps: [{ label: '事件接口认证 POST', status: 'ok', detail: '未计量' }] })
  const w = mount(NodeManagementConnectionPanel, { props: { nodeId: 8 } })
  await flushPromises()
  async function select(label: string, value: string) {
    const option = w.findAllComponents(UiSelect).find(s => s.props('options')?.some(o => o.label.includes(label)))
    option!.vm.$emit('update:modelValue', value)
    await flushPromises()
  }
  await select('跟随管理连接', 'follow_control')
  expect(w.get('[data-testid="event-resolution"]').text()).toContain('管理连接未配置代理')
  await select('跟随管理连接', 'fixed_proxy')
  await select('HK', '5')
  await select('出站 · edge', 'edge')
  const save = w.get('[data-testid="save-mgmt-connection"]')
  expect(save.attributes('disabled')).toBeDefined()
  const preview = w.get('[data-testid="preview-event"]')
  await preview.trigger('click')
  await flushPromises()
  expect(calls.previewNodeRoutePolicy.mock.calls[0][1]).toEqual({ event_egress: { mode: 'fixed_proxy', pool_id: 5, selector: '{"mode":"target","target":"edge"}' } })
  w.findAllComponents(UiCheckbox).at(-1)!.vm.$emit('update:modelValue', true)
  await flushPromises()
  expect(save.attributes('disabled')).toBeDefined()
  await w.get('[data-testid="test-event"]').trigger('click')
  await flushPromises()
  expect(w.text()).toContain('未计量')
  await preview.trigger('click')
  await flushPromises()
  await save.trigger('click')
  await flushPromises()
  expect(calls.updateNodeRoutePolicy.mock.calls[0][1]).toEqual({ event_egress: { mode: 'fixed_proxy', pool_id: 5, selector: '{"mode":"target","target":"edge"}', fallback_direct: true } })
  await w.findAll('button').find(b => b.text().includes('恢复上次'))!.trigger('click')
  await preview.trigger('click')
  await flushPromises()
  await save.trigger('click')
  await flushPromises()
  expect(calls.updateNodeRoutePolicy.mock.calls[1][1]).toEqual({ event_egress: { mode: 'direct' } })
  w.unmount()
})
