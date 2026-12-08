import { defineComponent } from 'vue'
import { flushPromises, shallowMount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import Plans from './Plans.vue'
import SKUCycleFields from '../components/SKUCycleFields.vue'
import TableText from '../components/TableText.vue'
import UiCheckbox from '../components/UiCheckbox.vue'
import FormField from '../components/FormField.vue'
import NodeGroupLookup from '../components/NodeGroupLookup.vue'
import { checkResourceDeletion, fetchPlanDetail, fetchPlanSKU, fetchPlanSKUs, fetchPlansPage, updatePlan, updatePlanSKU, deletePlan, deletePlanSKU } from '../api/client'
import { confirmAction } from '../utils/feedback'

vi.mock('../api/client', () => ({ checkResourceDeletion: vi.fn(), createPlan: vi.fn(), createPlanSKU: vi.fn(), fetchPlanDetail: vi.fn(), fetchPlanSKU: vi.fn(), fetchPlanSKUs: vi.fn(), fetchPlansPage: vi.fn(), updatePlan: vi.fn(), updatePlanSKU: vi.fn(), deletePlan: vi.fn(), deletePlanSKU: vi.fn() }))
const currencyState = vi.hoisted(() => ({ configs: [] as { config_key: string; value: string }[] }))
vi.mock('../stores/app', () => ({ useAppStore: () => ({ isAdmin: true, publicConfigs: currencyState.configs }) }))
vi.mock('../utils/feedback', () => ({ notify: vi.fn(), confirmAction: vi.fn() }))
const plan = { id: 1, name: 'Starter', slug: 'starter', summary: '', description: '', node_group_id: 1, traffic_bytes: 1024 ** 3, speed_limit_mbps: 0, max_active_subscriptions: 0, is_renewable: true, device_limit: 1, family_limit: 0, reset_policy: 2, traffic_calc_mode: 0, is_active: true, sort_order: 0, revision: 1, sku_count: 1, active_sku_count: 1 }
const sku = { id: 1, plan_id: 1, code: 'starter-month', name: 'Month', sku_type: 'new', billing_mode: 'periodic', entitlement_mode: 'plan', renewal_effect: 'none', allowed_operations: ['purchase'], billing_unit: 'month', billing_value: 1, currency: 'CNY', price_cents: 1000, is_active: true, sort_order: 0, grant_traffic_bytes: 0 }
const groupNine = { id: 9, name: 'IXP', code: 'ixp', is_enabled: true }
const groupTen = { id: 10, name: 'Asia', code: 'asia', is_enabled: true }
const modal = defineComponent({ props: ['open'], template: '<div v-if="open"><slot /><slot name="footer" :request-close="() => {}" /></div>' })
const button = defineComponent({ template: '<button><slot /></button>' })
let wrapper: VueWrapper | undefined
beforeEach(() => {
  vi.resetAllMocks()
  currencyState.configs = []
  vi.mocked(confirmAction).mockResolvedValue(true)
  vi.mocked(fetchPlanDetail).mockResolvedValue(structuredClone(plan) as any)
  vi.mocked(fetchPlanSKU).mockResolvedValue(structuredClone(sku) as any)
  vi.mocked(fetchPlanSKUs).mockResolvedValue({ items: [structuredClone(sku)], total: 1 } as any)
  vi.mocked(fetchPlansPage).mockResolvedValue({ items: [structuredClone(plan)], total: 1 } as any)
  vi.mocked(checkResourceDeletion).mockResolvedValue({ id: 1, name: 'Starter', already_deleted: false, blockers: [], warnings: [], effects: ['删除资源'] })
})
afterEach(() => { wrapper?.unmount(); wrapper = undefined })
async function open(query: string) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/admin/plans', component: Plans }] })
  await router.push('/admin/plans?plan=1' + query)
  wrapper = shallowMount(Plans, { global: {
    plugins: [router], renderStubDefaultSlot: true,
    components: { UiCheckbox, UiButton: button },
    stubs: { PlanNodeGroupsLookup: false, ResourceDeletionDialog: false, SKUCycleFields: false, UiCheckbox: false, CheckboxRoot: false, UiButton: button, UiInput: true, UiTextarea: true, UiSelect: true, PageRefreshButton: true, UiNumberInput: false, FormField, ModalDialog: modal, DetailDrawer: modal },
  } })
  await flushPromises()
  return wrapper
}
it('allows clearing the last scene without silently restoring purchase', async () => {
  const view = await open('&sku=1')
  const operations = view.get('#sku-form .sku-operation-grid')
  expect(operations.findAll('[role="checkbox"]')).toHaveLength(3)
  const purchase = operations.get('[role="checkbox"]')
  await purchase.trigger('click')
  expect(purchase.attributes('aria-checked')).toBe('false')
  await view.get('#sku-form').trigger('submit'); await flushPromises()
  expect(updatePlanSKU).not.toHaveBeenCalled()
  expect(view.text()).toContain('至少选择')
  const change = operations.findAll('[role="checkbox"]')[2]
  await change.trigger('click')
  await view.get('#sku-form').trigger('submit'); await flushPromises()
  expect(updatePlanSKU).toHaveBeenCalledWith(1, expect.objectContaining({ allowed_operations: ['change'] }))
})
it('shows reset purpose once without disabled scenes or a fake execution count', async () => {
  vi.mocked(fetchPlanSKU).mockResolvedValue({ ...sku, entitlement_mode: 'traffic_reset', allowed_operations: ['reset'], billing_mode: 'one_time', billing_unit: 'once', billing_value: 1 } as any)
  const view = await open('&sku=1')
  const form = view.get('#sku-form')
  expect(form.find('.sku-operation-grid').exists()).toBe(false)
  expect(form.text()).not.toContain('周期数量')
  expect(form.text()).not.toContain('执行次数')
  expect(form.text()).toContain('到期时间和自动重置日期保持不变')
  await form.trigger('submit'); await flushPromises()
  expect(updatePlanSKU).toHaveBeenCalledWith(1, expect.objectContaining({ entitlement_mode: 'traffic_reset', allowed_operations: ['reset'], billing_value: 1 }))
})
it('saves false renewal and publication values', async () => {
  const view = await open('&editor=plan')
  await view.get('#edit-plan-is_renewable').trigger('click')
  await view.get('#edit-plan-is_active').trigger('click')
  await view.get('#edit-plan-form').trigger('submit'); await flushPromises()
  expect(updatePlan).toHaveBeenCalledWith(1, expect.objectContaining({ is_renewable: false, is_active: false }))
})
it('keeps historical quota synchronization off unless explicitly selected', async () => {
  const view = await open('&editor=plan')
  const control = view.get('#edit-plan-sync-traffic-quota')
  expect(control.attributes('aria-checked')).toBe('false')
  expect(view.text()).toContain('保留已用流量、有效期、原重置日期和续费锁价')
  await view.get('#edit-plan-form').trigger('submit'); await flushPromises()
  expect(updatePlan).toHaveBeenCalledWith(1, expect.objectContaining({ sync_traffic_quota: false, traffic_bytes: plan.traffic_bytes, expected_revision: plan.revision }))
})
it('sends explicit historical quota synchronization and retains its draft on failure', async () => {
  vi.mocked(updatePlan).mockRejectedValueOnce(new Error('temporary save failure'))
  const view = await open('&editor=plan')
  await view.get('#edit-plan-sync-traffic-quota').trigger('click')
  await view.get('#edit-plan-form').trigger('submit'); await flushPromises()
  expect(updatePlan).toHaveBeenCalledWith(1, expect.objectContaining({ sync_traffic_quota: true, traffic_bytes: plan.traffic_bytes }))
  expect(view.get('#edit-plan-sync-traffic-quota').attributes('aria-checked')).toBe('true')
  expect(view.find('#edit-plan-form').exists()).toBe(true)
})
it('synchronizes reset policy independently and retains the selection on failure', async () => {
  vi.mocked(updatePlan).mockRejectedValueOnce(new Error('temporary save failure'))
  const view = await open('&editor=plan')
  expect(view.get('#edit-plan-sync-reset-policy').attributes('aria-checked')).toBe('false')
  await view.get('#edit-plan-sync-reset-policy').trigger('click')
  await view.get('#edit-plan-form').trigger('submit'); await flushPromises()
  expect(updatePlan).toHaveBeenCalledWith(1, expect.objectContaining({ sync_reset_policy: true, sync_traffic_quota: false, reset_policy: 2 }))
  expect(view.get('#edit-plan-sync-reset-policy').attributes('aria-checked')).toBe('true')
})
it('explains automatic group synchronization independently of the optional quota checkbox', async () => {
  const view = await open('&editor=plan')
  const editor = view.get('#edit-plan-form')
  expect(editor.text()).toContain('所有未结束订阅的接入范围自动同步')
  expect(editor.text()).toContain('共有且已确认交付的接入点继续保留')
  expect(editor.text()).toContain('新增接入点需等待配置交付核验后才能使用')
  expect(editor.text()).toContain('此选项只控制流量配额')
  const group = view.getComponent(NodeGroupLookup)
  group.vm.$emit('select', groupNine)
  await flushPromises()
  expect(editor.get('#edit-plan-sync-traffic-quota').attributes('aria-checked')).toBe('false')
  await editor.trigger('submit'); await flushPromises()
  expect(updatePlan).toHaveBeenCalledWith(1, expect.objectContaining({ node_group_ids: [1, 9], sync_traffic_quota: false, expected_revision: plan.revision }))
})
it('keeps multiple selections and removes groups individually', async () => {
  const view = await open('&editor=plan')
  const editor = view.get('#edit-plan-form')
  const lookup = view.getComponent(NodeGroupLookup)
  lookup.vm.$emit('select', groupNine)
  await flushPromises()
  lookup.vm.$emit('select', groupNine)
  lookup.vm.$emit('select', groupTen)
  await flushPromises()
  expect(lookup.props('excludeIds')).toEqual([1, 9, 10])
  await editor.get('[aria-label="移除 IXP"]').trigger('click')
  await editor.trigger('submit')
  await flushPromises()
  expect(updatePlan).toHaveBeenCalledWith(1, expect.objectContaining({ node_group_ids: [1, 10] }))
})
it('keeps a group-change draft and original revision on retryable 503 until an explicit retry', async () => {
  vi.mocked(updatePlan).mockRejectedValueOnce({ response: { status: 503, data: { message: 'resource contention', error: { version: 1, code: 'unavailable', retryable: true } } } })
  const view = await open('&editor=plan')
  const editor = view.get('#edit-plan-form')
  const group = view.getComponent(NodeGroupLookup)
  group.vm.$emit('select', groupNine)
  editor.get('#edit-plan-name').getComponent({ name: 'UiInput' }).vm.$emit('update:modelValue', 'Changed name')
  await editor.get('#edit-plan-sync-traffic-quota').trigger('click')
  await editor.trigger('submit'); await flushPromises()
  expect(updatePlan).toHaveBeenCalledTimes(1)
  expect(updatePlan).toHaveBeenLastCalledWith(1, expect.objectContaining({ name: 'Changed name', node_group_ids: [1, 9], sync_traffic_quota: true, expected_revision: plan.revision }))
  const firstPayload = structuredClone(vi.mocked(updatePlan).mock.calls[0][1])
  expect(view.find('#edit-plan-form').exists()).toBe(true)
  expect(group.props('excludeIds')).toEqual([1, 9])
  expect(editor.get('#edit-plan-name').attributes('modelvalue')).toBe('Changed name')
  expect(editor.get('#edit-plan-sync-traffic-quota').attributes('aria-checked')).toBe('true')
  expect(editor.get('.editor-version-meta').text()).toContain('版本 1')
  expect(editor.text()).toContain('请稍后再次点击“保存套餐”重试')
  await flushPromises()
  expect(updatePlan).toHaveBeenCalledTimes(1)
  expect(fetchPlanDetail).toHaveBeenCalledTimes(1)
  await editor.trigger('submit'); await flushPromises()
  expect(updatePlan).toHaveBeenCalledTimes(2)
  expect(updatePlan).toHaveBeenLastCalledWith(1, firstPayload)
  expect(view.find('#edit-plan-form').exists()).toBe(false)
})
it('deletes an inactive SKU and reloads the counts', async () => {
  vi.mocked(fetchPlanSKUs).mockResolvedValue({ items: [{ ...sku, is_active: false }], total: 1 } as any)
  const view = await open('')
  await view.findAll('button').find(button => button.text() === '删除')!.trigger('click'); await flushPromises()
  expect(checkResourceDeletion).toHaveBeenCalledWith('plan-sku', 1)
  await view.findAll('button').find(button => button.text() === '确认删除')!.trigger('click'); await flushPromises()
  expect(deletePlanSKU).toHaveBeenCalledWith(1)
  expect(fetchPlanDetail).toHaveBeenCalledTimes(2)
})
it('removes a product and closes its detail after confirmation', async () => {
  const view = await open('')
  await view.findAll('button').find(button => button.text() === '删除套餐')!.trigger('click'); await flushPromises()
  expect(checkResourceDeletion).toHaveBeenCalledWith('plan', 1)
  await view.findAll('button').find(button => button.text() === '确认删除')!.trigger('click'); await flushPromises()
  expect(deletePlan).toHaveBeenCalledWith(1)
  expect(view.find('.detail-toolbar').exists()).toBe(false)
})
it('leaves catalog data intact when deletion confirmation is cancelled', async () => {
  const view = await open('')
  await view.findAll('button').find(button => button.text() === '删除套餐')!.trigger('click'); await flushPromises()
  await view.findAll('button').find(button => button.text() === '取消')!.trigger('click'); await flushPromises()
  expect(deletePlan).not.toHaveBeenCalled()
})

it('uses a common cycle without overwriting the SKU name, code or scenes', async () => {
  const view = await open('&sku=1')
  view.get('#edit-sku-cycle').getComponent({name:'UiSelect'}).vm.$emit('update:modelValue', 'quarter')
  await flushPromises()
  expect(view.get('#sku-form').text()).not.toContain('周期数量')
  await view.get('#sku-form').trigger('submit'); await flushPromises()
  expect(updatePlanSKU).toHaveBeenCalledWith(1, expect.objectContaining({name: 'Month', code: 'starter-month', billing_unit: 'month', billing_value: 3, allowed_operations: ['purchase']}))
})
it('shows only the new-purchase price in the plan table without loading its SKU list', async () => {
  vi.mocked(fetchPlansPage).mockResolvedValue({items:[{...plan,sales_options:[{operation:'purchase',currency:'CNY',min_price_cents:1000,max_price_cents:4300},{operation:'reset',currency:'CNY',min_price_cents:500,max_price_cents:500}]}],total:1} as any)
  const view = await open('')
  const values = view.findAllComponents(TableText).map(item=>item.props('value'))
  expect(values).toContain('¥10.00 起')
  expect(values.join(' ')).not.toMatch(/重置流量|¥5\.00/)
  expect(fetchPlanSKUs).toHaveBeenCalledTimes(1) // Only the explicitly opened detail.
})

it('uses the platform currency for a new SKU while retaining the currency on an existing SKU', async () => {
  currencyState.configs = [{ config_key: 'default_currency', value: 'USD' }]
  await open('&sku=new')
  expect((wrapper!.vm as any).skuDraft.currency).toBe('USD')
  currencyState.configs[0]!.value = 'EUR'
  expect((wrapper!.vm as any).skuDraft.currency).toBe('USD')
  wrapper!.unmount(); wrapper = undefined
  await open('&sku=1')
  expect((wrapper!.vm as any).skuDraft.currency).toBe('CNY')
})
