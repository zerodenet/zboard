vi.mock('../stores/app', () => ({ useAppStore: () => ({ token: '', user: { id: 0 }, reauthRequired: false, sessionEpoch: 0 }) }))
import { defineComponent } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import Protocols from './Protocols.vue'
import ProtocolMultiplierCell from '../components/ProtocolMultiplierCell.vue'
import FormField from '../components/FormField.vue'
import NodeGroupMembershipEditor from '../components/NodeGroupMembershipEditor.vue'
import NodeGroupLookup from '../components/NodeGroupLookup.vue'
import WorkbenchFilterLookup from '../components/WorkbenchFilterLookup.vue'
import RealityDomainProbe from '../components/RealityDomainProbe.vue'
import AnytlsWizardHelper from '../components/AnytlsWizardHelper.vue'
import AnytlsPredeploySummary from '../components/AnytlsPredeploySummary.vue'
import { deployProtocolEndpoint, fetchManagedCertificatesPage, fetchProtocolEndpoint, fetchProtocolEndpointUsageResets, fetchProtocolEndpointsPage, getVersion, resetProtocolEndpointUsage, saveNetworkEntry, updateProtocolEndpoint, updateProtocolEndpointsBatch } from '../api/client'
import { trackedTaskSummaries } from '../utils/taskTracker'

const mocks = vi.hoisted(() => ({ create: vi.fn(), order: vi.fn(), saveOrder: vi.fn() }))
vi.mock('../api/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('../api/client')>(),
  getVersion: vi.fn(async () => ({ protocol_capabilities: {} })),
  fetchProtocolEndpointsPage: vi.fn(async () => ({ items: [], total: 0 })),
  fetchProtocolEndpoints: vi.fn(async () => [{ id: 3, name: '落地 VLESS', is_active: true, service_kind: 'listener' }]),
  fetchProtocolEndpoint: vi.fn(),
  fetchProtocolEndpointUsageResets: vi.fn(async () => []),
  resetProtocolEndpointUsage: vi.fn(),
  fetchProtocolDeployments: vi.fn(async () => ({ items: [], total: 0 })),
  fetchNodesPage: vi.fn(async () => ({ items: [{ id: 1, name: 'Fixture VPS', address: '192.0.2.1', is_enabled: true, kernel_state: { installed_version: '0.0.1-rc.1' } }] })),
  fetchManagedCertificatesPage: vi.fn(async () => ({ items: [] })),
  generateRealityKeyPair: vi.fn(async () => ({ private_key: 'private-fixture', public_key: 'public-fixture', short_id: '0123456789abcdef' })),
  fetchNodeGroupsPage: vi.fn(async () => ({ items: [], total: 0 })),
  createProtocolEndpoint: mocks.create,
  updateProtocolEndpoint: vi.fn(),
  fetchSubscriptionDeliveryOrder: mocks.order,
  updateSubscriptionDeliveryOrder: mocks.saveOrder,
  saveNetworkEntry: vi.fn(),
  deployProtocolEndpoint: vi.fn(),
  updateProtocolEndpointsBatch: vi.fn(),
}))
vi.mock('../utils/feedback', () => ({ confirmAction: vi.fn(async () => true), notify: vi.fn() }))

const Button = defineComponent({ template: '<button><slot /></button>' })
const Select = defineComponent({ name: 'UiSelect', props: ['modelValue', 'options'], emits: ['update:modelValue'], template: '<select />' })
const Checkbox = defineComponent({ name: 'UiCheckbox', props: ['modelValue'], emits: ['update:modelValue'], template: '<input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', !modelValue)" />' })
const Dialog = defineComponent({ props: ['open'], template: '<div v-if="open"><slot /><slot name="footer" :requestClose="() => {}" /></div>' })
async function render(query: Record<string, string> = {}) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: Protocols }] })
  await router.push({ path: '/', query })
  await router.isReady()
  const wrapper = shallowMount(Protocols, { global: { plugins: [router], renderStubDefaultSlot: true, stubs: {
    FormField, NodeGroupMembershipEditor, NodeGroupLookup, UiButton: Button, ModalDialog: Dialog, UiInput: true, UiSelect: Select, UiTextarea: true, UiCheckbox: Checkbox, PageRefreshButton: true, TimeBadge: true,
    PageHeader: { template: '<header><slot name="actions" /></header>' },
    DataWorkbench: { template: '<div><slot name="filters"/><slot name="actions"/><slot/></div>' },
    WorkbenchFilterBar: { template: '<div><slot/></div>' },
  } } })
  await flushPromises()
  return wrapper
}
async function click(wrapper: Awaited<ReturnType<typeof render>>, text: string) {
  await wrapper.findAll('button').find(button => button.text() === text)!.trigger('click')
  await flushPromises()
}
async function review(wrapper: Awaited<ReturnType<typeof render>>) {
  await click(wrapper, '创建协议服务')
  wrapper.findAllComponents({ name: 'UiInput' })[0].vm.$emit('update:modelValue', 'VLESS fixture')
  await click(wrapper, '下一步')
  await click(wrapper, '下一步')
}
const membership = { node_group_id: 9, name: 'Fixture group', code: 'fixture', description: '', revision: 7, is_enabled: true, sort_order: 0 }

describe('Protocol creation and actionable errors', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [], total: 0 } as any)
    vi.mocked(getVersion).mockResolvedValue({ protocol_capabilities: {} } as any)
    mocks.create.mockResolvedValue({ protocol_endpoint: { id: 10 }, publish_status: 'queued', timing: {} })
  })

  it('saves constrained Direct egress without proxy server or credential fields', async () => {
    const wrapper = await render()
    await click(wrapper, '创建协议服务')
    wrapper.findAllComponents({ name: 'UiInput' })[0].vm.$emit('update:modelValue', 'IPv6 Direct')
    await click(wrapper, '下一步')
    const state = (wrapper.vm as any).$.setupState
    Object.assign(state.egress, { enabled: true, protocol: 'direct', address_family: 'only_ipv6', interface: 'eth1', source_ip: '2001:db8::5' })
    await flushPromises()
    expect(wrapper.text()).toContain('出站地址族')
    expect(wrapper.text()).not.toContain('出口服务器')
    await click(wrapper, '下一步'); await wrapper.get('#protocol-form').trigger('submit'); await flushPromises()
    expect(JSON.parse(mocks.create.mock.calls[0][0].egress_config)).toEqual({ type: 'direct', dial: { address_family: 'only_ipv6', interface: 'eth1', source_ip: '2001:db8::5' } })
    wrapper.unmount()
  })

  it('keeps the listen address independent of the node public address', async () => {
    const wrapper = await render()
    await click(wrapper, '创建协议服务')
    const state = (wrapper.vm as any).$.setupState
    state.handleNodeSelect({ id: 1, name: 'IPv6 VPS', address: '2001:db8::8' })
    expect(state.form.address).toBe('2001:db8::8')
    expect(state.form.listen_address).toBe('::')
    state.form.listen_address = '2001:db8::10'
    state.handleNodeSelect({ id: 2, name: 'IPv4 VPS', address: '192.0.2.2' })
    expect(state.form.listen_address).toBe('2001:db8::10')
    wrapper.unmount()
  })
  it('allows Mieru on reset release numbers even when an older API advertises a minimum', async () => {
    vi.mocked(getVersion).mockResolvedValue({ protocol_capabilities: { mieru: { supported: true, minimum_zero_version: '0.0.15-rc.4' } } } as any)
    const wrapper = await render()
    await click(wrapper, '创建协议服务')
    wrapper.findAllComponents({ name: 'UiSelect' }).find(item => item.props('modelValue') === 'vless')!.vm.$emit('update:modelValue', 'mieru')
    await flushPromises()
    await click(wrapper, '下一步')
    await click(wrapper, '下一步')
    expect(wrapper.find('page-alert-stub[title="当前内核不支持所选协议"]').exists()).toBe(false)
    await wrapper.get('#protocol-form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledWith(expect.objectContaining({ protocol: 'mieru', is_active: true, listen_address: '::' }))
    wrapper.unmount()
  })
  it('copies to an enabled draft and lets the user select groups before saving', async () => {
    const source = { id: 7, node_id: 1, name: 'Source', protocol: 'vless', address: '192.0.2.1', listen_address: '::', port: 443, public_port: 443, is_active: true, kernel_supported: true }
    vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [source], total: 1 } as any)
    vi.mocked(fetchProtocolEndpoint).mockResolvedValue({ ...source, config: '{"type":"vless","users":[]}', client_config: '{"type":"vless"}', node_group_memberships: [{ ...membership, node_group_id: 3 }] } as any)
    const wrapper = await render()
    await wrapper.get('button[aria-label="复制协议服务 Source"]').trigger('click')
    await flushPromises()
    await click(wrapper, '下一步')
    await click(wrapper, '下一步')
    expect(mocks.create).not.toHaveBeenCalled()
    expect(wrapper.getComponent(NodeGroupMembershipEditor).props('modelValue')).toEqual([])
    expect(wrapper.getComponent(NodeGroupMembershipEditor).getComponent(NodeGroupLookup).props('disabled')).toBe(false)
    const state = wrapper.get<HTMLInputElement>('#protocol-active')
    expect(state.element.checked).toBe(true)
    expect(state.element.closest('details')).toBeNull()
    await state.setValue(false)
    expect(wrapper.getComponent(NodeGroupMembershipEditor).getComponent(NodeGroupLookup).props('disabled')).toBe(true)
    await state.setValue(true)
    expect(wrapper.getComponent(NodeGroupMembershipEditor).getComponent(NodeGroupLookup).props('disabled')).toBe(false)
    wrapper.getComponent(NodeGroupMembershipEditor).getComponent(NodeGroupLookup).getComponent({ name: 'UiAutocomplete' }).vm.$emit('item-select', { value: { ...membership, id: membership.node_group_id } })
    await flushPromises()
    await wrapper.get('#protocol-form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledWith(expect.objectContaining({ name: 'Source 副本', is_active: true, listen_address: '::', node_group_membership_changes: [{ node_group_id: 9, expected_revision: 7, member: true }] }))
    wrapper.unmount()
  })
  it.each([
    ['::', '[::]:443'],
    ['0.0.0.0', '0.0.0.0:443'],
    ['192.0.2.5', '192.0.2.5:443'],
    ['[2001:db8::10]', '[2001:db8::10]:443'],
  ])('publishes editable listen address %s independently of the public endpoint', async (listenAddress, preview) => {
    const wrapper = await render()
    await click(wrapper, '创建协议服务')
    wrapper.findAllComponents({ name: 'UiInput' })[0].vm.$emit('update:modelValue', 'Listener fixture')
    const addressField = wrapper.findAllComponents(FormField).find(field => field.props('name') === 'protocol-listen-address')!
    const input = addressField.getComponent({ name: 'UiInput' })
    expect((wrapper.vm as any).$.setupState.form.listen_address).toBe('::')
    if (listenAddress !== '::') input.vm.$emit('update:modelValue', listenAddress)
    await flushPromises()
    await click(wrapper, '下一步')
    await click(wrapper, '下一步')
    expect(wrapper.text()).toContain(preview)
    await wrapper.get('#protocol-form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledWith(expect.objectContaining({ listen_address: listenAddress, address: '192.0.2.1', port: 443, public_port: 443 }))
    wrapper.unmount()
  })

  it('saves the reviewed protocol together with the selected node group', async () => {
    const wrapper = await render()
    await review(wrapper)
    wrapper.getComponent(NodeGroupMembershipEditor).getComponent(NodeGroupLookup).getComponent({ name: 'UiAutocomplete' }).vm.$emit('item-select', { value: { ...membership, id: membership.node_group_id } })
    await flushPromises()
    await wrapper.get('#protocol-form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledWith(expect.objectContaining({ name: 'VLESS fixture', node_id: 1, node_group_membership_changes: [{ node_group_id: 9, expected_revision: 7, member: true }] }))
    wrapper.unmount()
  })
  it('saves one optional SOCKS5 egress without changing the protocol inbound', async () => {
    const wrapper = await render()
    await click(wrapper, '创建协议服务')
    wrapper.findAllComponents({ name: 'UiInput' })[0].vm.$emit('update:modelValue', 'VLESS with egress')
    await click(wrapper, '下一步')
    const state = wrapper.vm as any
    state.egress.enabled = true
    state.egress.protocol = 'socks5'
    state.egress.server = 'proxy.example'
    state.egress.port = 1080
    state.egress.username = 'user'
    state.egress.password = 'pass'
    await click(wrapper, '下一步')
    await wrapper.get('#protocol-form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledWith(expect.objectContaining({
      protocol: 'vless',
      egress_config: JSON.stringify({ type: 'socks5', server: 'proxy.example', port: 1080, username: 'user', password: 'pass' }, null, 2),
    }))
    wrapper.unmount()
  })
  it('opens VPS domain probing from the SNI field and preserves key material on selection', async () => {
    const wrapper = await render()
    await click(wrapper, '创建协议服务')
    await click(wrapper, '下一步')
    const state = wrapper.vm as any
    state.structured.security = 'reality'
    await flushPromises()
    expect(state.structured.reality_server_name).toBe('')
    const keys = { privateKey: state.structured.reality_private_key, publicKey: state.structured.reality_public_key, shortID: state.structured.reality_short_id }
    await click(wrapper, '探测伪装域名')
    const probe = wrapper.getComponent(RealityDomainProbe)
    expect(probe.props('nodeId')).toBe(1)
    probe.vm.$emit('select', 'verified.example')
    await flushPromises()
    expect(state.structured.reality_server_name).toBe('verified.example')
    expect({ privateKey: state.structured.reality_private_key, publicKey: state.structured.reality_public_key, shortID: state.structured.reality_short_id }).toEqual(keys)
    probe.vm.$emit('close')
    await flushPromises()
    expect(wrapper.findComponent(RealityDomainProbe).exists()).toBe(false)
    wrapper.unmount()
  })
  it('shows the specific field failure and keeps the group selection for correction', async () => {
    mocks.create.mockRejectedValue({ response: { data: { message: '协议服务校验失败。', error: { version: 1, code: 'validation_failed', fields: { node_group_membership_changes: '节点组版本信息缺失，请重新选择。' } } } } })
    const wrapper = await render()
    await review(wrapper)
    wrapper.getComponent(NodeGroupMembershipEditor).getComponent(NodeGroupLookup).getComponent({ name: 'UiAutocomplete' }).vm.$emit('item-select', { value: { ...membership, id: membership.node_group_id } })
    await flushPromises()
    await wrapper.get('#protocol-form').trigger('submit')
    await flushPromises()
    const groupField = wrapper.findAllComponents(FormField).find(field => field.props('name') === 'protocol-node-groups')!
    expect(groupField.text()).toContain('节点组版本信息缺失，请重新选择。')
    expect(wrapper.get('page-alert-stub[tone="danger"]').text()).not.toContain('节点组版本信息缺失，请重新选择。')
    expect(wrapper.getComponent({ name: 'NodeGroupMembershipEditor' }).props('modelValue')).toEqual([membership])
    wrapper.unmount()
  })
})

it('loads the protocol list without requesting publication-history facets', async () => {
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [], total: 7 } as any)
  const wrapper = await render()
  expect(fetchProtocolEndpointsPage).toHaveBeenCalledTimes(1)
  expect(vi.mocked(fetchProtocolEndpointsPage).mock.calls[0][0]).not.toHaveProperty('includeFacets')
  expect(vi.mocked(fetchProtocolEndpointsPage).mock.calls[0][0]).not.toHaveProperty('deploymentStatus')
  wrapper.unmount()
})

it('refreshes live usage without requesting publication-history facets', async () => {
  vi.useFakeTimers()
  vi.mocked(fetchProtocolEndpointsPage)
    .mockResolvedValueOnce({ items: [], total: 7 } as any)
    .mockResolvedValue({ items: [], total: 7 } as any)
  const wrapper = await render()
  try {
    vi.mocked(fetchProtocolEndpointsPage).mockClear()
    await vi.advanceTimersByTimeAsync(15_000)
    await flushPromises()
    expect(fetchProtocolEndpointsPage).toHaveBeenCalledTimes(1)
    expect(vi.mocked(fetchProtocolEndpointsPage).mock.calls[0][0]).not.toHaveProperty('includeFacets')
  } finally {
    wrapper.unmount()
    vi.useRealTimers()
  }
})

it('orders a forwarding entry independently of a direct service with the same numeric ID', async () => {
  const direct = { id: 1, key: 'protocol:1', service_kind: 'listener', name: '落地', node_id: 2, protocol: 'trojan', address: 'direct.example', port: 443, is_active: true, sort_order: 0 }
  const entry = { id: 1, key: 'entry:1', service_kind: 'forward', name: '广州专线', node_id: 6, protocol: 'trojan', address: 'forward.example', port: 443, is_active: true, sort_order: 1 }
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [direct, entry], total: 2 } as any)
  mocks.order.mockResolvedValue({ items: [direct, entry], version: 'v1', total: 2 })
  mocks.saveOrder.mockResolvedValue({ items: [entry, direct], version: 'v2', total: 2 })
  const wrapper = await render()
  await wrapper.get('[data-testid="protocol-delivery-order"]').trigger('click')
  await flushPromises()
  expect(wrapper.findAll('[data-order-key]')).toHaveLength(2)
  expect(wrapper.get('[data-order-key="entry:1"]').attributes('draggable')).toBe('true')
  await wrapper.get('[data-order-key="entry:1"]').trigger('dragstart', { dataTransfer: { setData: vi.fn(), setDragImage: vi.fn(), effectAllowed: 'move' } })
  await wrapper.get('[data-order-key="protocol:1"]').trigger('drop')
  expect(wrapper.findAll('[data-order-key]')[0].attributes('data-order-key')).toBe('entry:1')
  await click(wrapper, '查看完整顺序')
  expect(wrapper.findAll('.protocol-order-item')).toHaveLength(2)
  expect(wrapper.findAll('.protocol-order-item')[0].text()).toContain('广州专线')
  await click(wrapper, '保存展示顺序')
  await flushPromises()
  expect(mocks.saveOrder).toHaveBeenCalledWith({ ordered_keys: ['entry:1','protocol:1'], expected_version: 'v1' })
  wrapper.unmount()
})

it('uses the complete default table for sorting and restores the prior filtered view on cancel', async () => {
  mocks.order.mockResolvedValue({ items: [], version: 'v1', total: 0 })
  const wrapper = await render()
  const router = (wrapper.vm as any).$router
  await router.push('/?kind=forward&group=9&density=comfortable')
  await flushPromises()
  await wrapper.get('[data-testid="protocol-delivery-order"]').trigger('click')
  await flushPromises()
  expect(fetchProtocolEndpointsPage).toHaveBeenLastCalledWith(expect.objectContaining({ serviceKind: 'all', groupId: undefined, sort: 'sort_order', offset: 0 }), expect.anything())
  expect(router.currentRoute.value.query).toEqual({ density: 'comfortable' })
  await click(wrapper, '取消')
  expect(router.currentRoute.value.query).toEqual({ kind: 'forward', group: '9', density: 'comfortable' })
  wrapper.unmount()
})

it('applies and clears the node group filter on combined services', async () => {
  const wrapper = await render()
  vi.mocked(fetchProtocolEndpointsPage).mockClear()
  const groupFilter = wrapper.findAllComponents(WorkbenchFilterLookup).find(item => item.props('kind') === 'group')!
  groupFilter.vm.$emit('update:modelValue', 9)
  groupFilter.vm.$emit('apply')
  await flushPromises()
  expect(fetchProtocolEndpointsPage).toHaveBeenCalledWith(expect.objectContaining({ serviceKind: 'all', groupId: 9, offset: 0 }), expect.anything())
  const router = (wrapper.vm as any).$router
  router.back()
  await flushPromises()
  expect(fetchProtocolEndpointsPage).toHaveBeenLastCalledWith(expect.objectContaining({ groupId: undefined }), expect.anything())
  groupFilter.vm.$emit('update:modelValue', 9)
  groupFilter.vm.$emit('apply')
  await flushPromises()
  groupFilter.vm.$emit('update:modelValue', 0)
  groupFilter.vm.$emit('apply')
  await flushPromises()
  expect(fetchProtocolEndpointsPage).toHaveBeenLastCalledWith(expect.objectContaining({ serviceKind: 'all', groupId: undefined }), expect.anything())
  wrapper.unmount()
})

it('preserves route ?kind= filtering without rendering split tabs or extra mode filters', async () => {
  const wrapper = await render({ kind: 'forward' })
  expect(wrapper.findComponent({ name: 'UiTabs' }).exists()).toBe(false)
  expect(wrapper.findAllComponents({ name: 'WorkbenchFilterSelect' }).some(item => item.attributes('label') === '接入方式' || item.props('label') === '接入方式')).toBe(false)
  expect(fetchProtocolEndpointsPage).toHaveBeenLastCalledWith(expect.objectContaining({ serviceKind: 'forward' }), expect.anything())
  wrapper.unmount()
})

it('creates a forwarded service via optional parent protocol without mode tabs or polluting protocol types', async () => {
  const landing = { id: 3, service_kind: 'listener', name: '落地 VLESS', node_id: 1, node_name: '香港 VPS', protocol: 'vless', address: 'hk.example.com', port: 443, public_port: 443, is_active: true, kernel_supported: true }
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [landing], total: 1 } as any)
  const wrapper = await render()
  const state = (wrapper.vm as any).$.setupState
  expect(state.protocolOptions.some((opt: any) => opt.value === 'forward')).toBe(false)

  await wrapper.get('button[aria-label="为 落地 VLESS 添加转发入口"]').trigger('click')
  await flushPromises()
  expect(state.isForwardForm).toBe(true)
  expect(state.form.parent_protocol_id).toBe(3)
  state.form.node_id = 2
  state.form.name = '广港专线入口'
  state.form.address = 'entry.example.com'
  await click(wrapper, '下一步')
  await click(wrapper, '下一步')
  await wrapper.get('#protocol-form').trigger('submit')
  await flushPromises()
  expect(saveNetworkEntry).toHaveBeenCalledWith(0, expect.objectContaining({
    deployment_mode: 'managed',
    node_id: 2,
    name: '广港专线入口',
    endpoint_id: 3,
    parent_protocol_id: 3,
    address: 'entry.example.com',
  }))
  wrapper.unmount()
})

it('queues a direct protocol toggle and persists a forward toggle with its revision', async () => {
  const direct = { id: 3, service_kind: 'listener', name: '直连', node_id: 1, protocol: 'vless', address: 'direct.example', port: 443, is_active: true, kernel_supported: true }
  const forward = { id: 4, service_kind: 'forward', name: '前置', node_id: 1, protocol: 'vless', address: 'entry.example', port: 1443, is_active: true, forward: { id: 4, deployment_mode: 'managed', network: 'tcp_udp', name: '前置', node_id: 1, endpoint_id: 3, address: 'entry.example', port: 1443, public_port: 443, revision: 7 } }
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [direct, forward], total: 2 } as any)
  vi.mocked(updateProtocolEndpointsBatch).mockResolvedValue({ id: 42, status: 0 } as any)
  vi.mocked(saveNetworkEntry).mockResolvedValue({ ...forward.forward, revision: 8, enabled: false } as any)
  const wrapper = await render()
  const switches = wrapper.findAllComponents({ name: 'UiSwitch' })
  expect(switches).toHaveLength(2)
  switches[0].vm.$emit('update:modelValue', false)
  await flushPromises()
  expect(updateProtocolEndpointsBatch).toHaveBeenCalledWith({ protocol_endpoint_ids: [3], is_active: false })
  expect(switches[0].props('disabled')).toBe(true)
  trackedTaskSummaries[42].status = 2
  await flushPromises()
  expect(switches[0].props('disabled')).toBe(false)
  switches[1].vm.$emit('update:modelValue', false)
  await flushPromises()
  expect(saveNetworkEntry).toHaveBeenCalledWith(4, expect.objectContaining({ revision: 7, enabled: false, endpoint_id: 3, parent_protocol_id: 3, node_group_membership_changes: [] }))
  wrapper.unmount()
})

it('shows current load without treating retained publication records as protocol status', async () => {
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [
    { id: 3, service_kind: 'listener', name: '直连', node_id: 1, protocol: 'vless', address: 'direct.example', port: 443, is_active: true, kernel_supported: true, publication: { status: 'queued' }, usage: { active_users: 4, active_flows: 26, used_bytes_today: 2048, used_bytes_total: 8192 } },
    { id: 4, service_kind: 'forward', name: '前置', node_id: 1, protocol: 'vless', address: 'entry.example', port: 1443, is_active: true, forward: { id: 4, deployment_mode: 'managed' }, usage: { active_users: 4, active_flows: 26, used_bytes_today: 2048, used_bytes_total: 8192 } },
  ], total: 2 } as any)
  const wrapper = await render()
  expect(wrapper.findAll('.protocol-load').map(item => [
    item.findAll('strong span').map(value => value.text()),
    item.findAll('.protocol-load-traffic').map(value => value.text()),
  ])).toEqual([[['4', '26'], ['今日 2 KB', '累计 8 KB']], [['4', '26'], ['今日 2 KB', '落地累计 8 KB']]])
  expect(wrapper.findAll('button').filter(button => button.text() === '重置流量')).toHaveLength(1)
  expect(wrapper.findAll('.protocol-load')[1].attributes('title')).toContain('父协议汇总')
  expect(wrapper.text()).not.toContain('等待节点发布')
  expect(wrapper.text()).not.toContain('等待首次发布')
  expect(wrapper.find('status-count-filters-stub').exists()).toBe(false)
  expect(wrapper.text()).toContain('查看发布任务')
  expect(fetchProtocolEndpointsPage).toHaveBeenCalledWith(expect.not.objectContaining({ includeFacets: true, deploymentStatus: 'never' }), expect.anything())
  wrapper.unmount()
})

it('allows editing Shadowsocks ports and resets only the selected service measurement period', async () => {
  const endpoint = { id: 8, service_kind: 'listener', node_id: 1, name: 'SS 入口', protocol: 'shadowsocks', address: 'edge.example.test', port: 443, public_port: 443, is_active: true, kernel_supported: true, usage: { used_bytes_today: 1024, used_bytes_total: 4096 } }
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [endpoint], total: 1 } as any)
  vi.mocked(fetchProtocolEndpoint).mockResolvedValue({ ...endpoint, config: '{"type":"shadowsocks","users":[]}', client_config: '{"type":"shadowsocks"}', node_group_memberships: [] } as any)
  vi.mocked(fetchProtocolEndpointUsageResets).mockResolvedValue([])
  vi.mocked(resetProtocolEndpointUsage).mockResolvedValue({ id: 1, protocol_endpoint_id: 8, actor_user_id: 1, reset_at: '2026-09-30T00:00:00Z', period_used_bytes: 4096, reason: '更换端口' })
  const wrapper = await render()
  await wrapper.get('button[aria-label="编辑协议服务 SS 入口"]').trigger('click')
  await flushPromises()
  const ports = wrapper.findAllComponents({ name: 'PortInput' })
  expect(ports).toHaveLength(2)
  expect(ports.every(port => port.attributes('disabled') === undefined)).toBe(true)
  await click(wrapper, '取消')
  await wrapper.get('button[aria-label="查看协议服务 SS 入口"]').trigger('click')
  await flushPromises()
  await click(wrapper, '重置统计')
  ;(wrapper.vm as any).usageResetReason = '更换端口'
  await flushPromises()
  await click(wrapper, '确认重置')
  expect(resetProtocolEndpointUsage).toHaveBeenCalledWith(8, '更换端口')
  wrapper.unmount()
})

it('resets a protocol from its row and refreshes the cumulative counter', async () => {
  const endpoint = { id: 12, service_kind: 'listener', node_id: 1, name: '直接协议', protocol: 'shadowsocks', address: 'edge.example.test', port: 443, is_active: true, kernel_supported: true, usage: { used_bytes_today: 1024, used_bytes_total: 4096 } }
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [endpoint], total: 1 } as any)
  const wrapper = await render()
  await click(wrapper, '重置流量')
  ;(wrapper.vm as any).usageResetReason = '新一轮统计'
  await flushPromises()
  vi.mocked(fetchProtocolEndpoint).mockClear()
  vi.mocked(resetProtocolEndpointUsage).mockResolvedValueOnce({ id: 2, protocol_endpoint_id: 12, actor_user_id: 1, reset_at: '2026-09-30T00:00:00Z', period_used_bytes: 4096, reason: '新一轮统计' })
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [{ ...endpoint, usage: { used_bytes_today: 1024, used_bytes_total: 0 } }], total: 1 } as any)
  await click(wrapper, '确认重置')
  expect(resetProtocolEndpointUsage).toHaveBeenCalledWith(12, '新一轮统计')
  expect(fetchProtocolEndpoint).not.toHaveBeenCalled()
  expect(wrapper.find('.protocol-load').text()).toContain('累计 0 B')
  expect(wrapper.find('.protocol-load').text()).toContain('今日 1 KB')
  wrapper.unmount()
})

it('shows pending traffic statistics as unknown and waits before resetting the period', async () => {
  const endpoint = { id: 8, service_kind: 'listener', node_id: 1, name: '统计积压入口', protocol: 'vless', address: 'edge.example.test', port: 443, public_port: 443, is_active: true, kernel_supported: true, usage: { active_users: 2, active_flows: 4, used_bytes_today: null, used_bytes_total: null, traffic_projection_pending: true } }
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [endpoint], total: 1 } as any)
  vi.mocked(fetchProtocolEndpoint).mockResolvedValue({ ...endpoint, config: '{}', client_config: '{}', node_group_memberships: [] } as any)
  vi.mocked(fetchProtocolEndpointUsageResets).mockResolvedValue([])
  const wrapper = await render()
  expect(wrapper.text()).toContain('统计更新中')
  await wrapper.get('button[aria-label="查看协议服务 统计积压入口"]').trigger('click')
  await flushPromises()
  expect(wrapper.text()).toContain('已结算流量不受影响')
  const reset = wrapper.findAll('button').find(button => button.text().includes('重置统计'))
  expect(reset?.attributes('disabled')).toBeDefined()
  expect(resetProtocolEndpointUsage).not.toHaveBeenCalled()
  wrapper.unmount()
})


it('shows capability deferral as preserved runtime rather than publication failure', async () => {
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [{ id: 8, service_kind: 'listener', node_id: 1, name: 'IPv6 入口', protocol: 'vless', is_active: true, kernel_supported: true, latest_deployment: { id: 9, status: 'deferred', has_error: true }, publication: { status: 'deferred', attempts: 0, has_error: true } }], total: 1 } as any)
  vi.mocked(deployProtocolEndpoint).mockResolvedValue({ deployment: { status: 'deferred', error: 'only_ipv6 尚不可用' }, latency_ms: 0 })
  const wrapper = await render()
  expect(wrapper.find('button[aria-label="发布协议服务 IPv6 入口"]').attributes('disabled')).toBeUndefined()
  await wrapper.get('button[aria-label="发布协议服务 IPv6 入口"]').trigger('click')
  await flushPromises()
  expect(wrapper.text()).toContain('新设置暂未生效，节点保持当前配置')
  expect(wrapper.getComponent({ name: 'TransientFeedback' }).props('success')).toBe('')
  expect(wrapper.find('router-link-stub').exists()).toBe(true)
  expect(wrapper.text()).not.toContain('发布失败')
  wrapper.unmount()
})

it('keeps applied configuration separate from pending existing connection revocation', async () => {
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [{ id: 8, service_kind: 'listener', node_id: 1, name: '原生流控', protocol: 'vless', address: 'node.example', port: 443, is_active: true, kernel_supported: true, latest_deployment: { id: 9, status: 'succeeded' }, publication: { status: 'connections_pending', attempts: 0, has_error: true } }], total: 1 } as any)
  const wrapper = await render()
  expect(wrapper.text()).toContain('配置已应用；旧连接撤权待核验')
  expect(wrapper.text()).not.toContain('发布失败')
  expect(vi.mocked(deployProtocolEndpoint)).not.toHaveBeenCalled()
  wrapper.unmount()
})


it('opens the dashboard failure link with a visible filter and can clear it', async () => {
  const wrapper = await render({ deployment: 'failed' })
  expect(fetchProtocolEndpointsPage).toHaveBeenLastCalledWith(expect.objectContaining({ deploymentStatus: 'failed' }), expect.anything())
  const filter = wrapper.findAllComponents({ name: 'WorkbenchFilterSelect' }).find(item => item.attributes('label') === '配置发布' || item.props('label') === '配置发布')
  expect(filter).toBeTruthy()
  const state = (wrapper.vm as any).$.setupState
  expect(state.filters.deployment).toBe('failed')
  await state.resetFilters()
  await flushPromises()
  expect(vi.mocked(fetchProtocolEndpointsPage).mock.calls.at(-1)![0]).not.toHaveProperty('deploymentStatus')
  expect(wrapper.vm.$route.query.deployment).toBeUndefined()
  wrapper.unmount()
})

it('keeps forward multipliers read-only and synchronizes them after editing the parent without id collisions', async () => {
  const rows = [
    { id: 21, service_kind: 'listener', name: 'Parent', node_id: 1, protocol: 'shadowsocks', multiplier_milli: 2000 },
    { id: 3, service_kind: 'forward', name: 'Forward', parent_protocol_id: 21, node_id: 2, protocol: 'shadowsocks', multiplier_milli: 2000 },
    { id: 3, service_kind: 'listener', name: 'Unrelated', node_id: 3, protocol: 'vless', multiplier_milli: 7000 },
  ]
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValueOnce({ items: rows, total: 3 } as any)
  const view = await render()
  const cells = view.findAllComponents(ProtocolMultiplierCell)
  expect(cells.map(cell => cell.props('endpointId'))).toEqual([21, 3])
  expect(view.get('.protocol-multiplier-readonly').text()).toBe('2')
  expect(view.get('.protocol-multiplier-readonly').find('button').exists()).toBe(false)
  expect(view.get('.protocol-multiplier-readonly').attributes('tabindex')).toBeUndefined()
  vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: rows.map((row, index) => index < 2 ? { ...row, multiplier_milli: 2500 } : row), total: 3 } as any)
  const before = vi.mocked(fetchProtocolEndpointsPage).mock.calls.length
  cells[0].vm.$emit('saved', { id: 21, multiplier_milli: 2500 }); await flushPromises()
  expect(fetchProtocolEndpointsPage).toHaveBeenCalledTimes(before + 1)
  expect(view.findAllComponents(ProtocolMultiplierCell).map(cell => cell.props('multiplierMilli'))).toEqual([2500, 7000])
  expect(view.get('.protocol-multiplier-readonly').text()).toBe('2.5')
  view.unmount()
})

describe('AnyTLS wizard recommendations, precheck, summary, and custom config round-trip', () => {
  const managedCertFixture = {
    id: 41,
    node_id: 1,
    node_name: 'Fixture VPS',
    name: 'Edge Cert',
    domains: ['edge.example.test'],
    contact_email: 'ops@example.test',
    environment: 'production' as const,
    challenge_type: 'dns-01' as const,
    webroot_path: '',
    status: 'active' as const,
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
  }

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [], total: 0 } as any)
    vi.mocked(fetchManagedCertificatesPage).mockResolvedValue({ items: [] } as any)
    vi.mocked(getVersion).mockResolvedValue({ protocol_capabilities: {} } as any)
    mocks.create.mockResolvedValue({ protocol_endpoint: { id: 90 }, publish_status: 'queued', timing: {} })
    vi.mocked(updateProtocolEndpoint).mockResolvedValue({ protocol_endpoint: { id: 90 }, publish_status: 'queued', timing: {} } as any)
  })

  it('blocks AnyTLS when no managed cert is chosen and manual TLS paths are empty', async () => {
    const wrapper = await render()
    await click(wrapper, '创建协议服务')
    const state = (wrapper.vm as any).$.setupState
    state.form.protocol = 'anytls'
    state.handleProtocolChange()
    state.form.name = 'AnyTLS Missing TLS'
    await flushPromises()
    await click(wrapper, '下一步')
    expect(state.editorStep).toBe(2)

    await click(wrapper, '下一步')
    expect(state.editorStep).toBe(2)
    expect(state.editorErrors.fields['structured.cert_path']).toBeTruthy()
    expect(state.editorErrors.fields['structured.key_path']).toBeTruthy()
    expect(mocks.create).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('recommends managed certificate for IP endpoint, preserves public IP, and shows predeploy summary', async () => {
    vi.mocked(fetchManagedCertificatesPage).mockResolvedValue({ items: [managedCertFixture] } as any)
    const wrapper = await render()
    await click(wrapper, '创建协议服务')
    const state = (wrapper.vm as any).$.setupState
    state.form.protocol = 'anytls'
    state.handleProtocolChange()
    state.form.name = 'IP AnyTLS'
    state.form.address = '192.0.2.1'
    await flushPromises()
    await click(wrapper, '下一步')

    const helper = wrapper.getComponent(AnytlsWizardHelper)
    helper.vm.$emit('apply', { managedCertificateId: 41, serverName: 'edge.example.test', updateServerName: true })
    await flushPromises()
    expect(state.form.managed_certificate_id).toBe(41)
    expect(state.form.address).toBe('192.0.2.1')
    expect(state.structured.server_name).toBe('edge.example.test')

    await click(wrapper, '下一步')
    expect(state.editorStep).toBe(3)
    const summary = wrapper.getComponent(AnytlsPredeploySummary)
    expect(summary.props('address')).toBe('192.0.2.1')
    expect(summary.props('serverName')).toBe('edge.example.test')
    expect(summary.props('activeCredentials')).toBe(0)

    await wrapper.get('#protocol-form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledTimes(1)
    const submitted = mocks.create.mock.calls[0][0]
    expect(submitted.managed_certificate_id).toBe(41)
    expect(submitted.address).toBe('192.0.2.1')
    expect(JSON.parse(submitted.client_config).tls).toEqual({ server_name: 'edge.example.test', insecure: false })
    wrapper.unmount()
  })

  it('round-trips custom AnyTLS padding_scheme and client idle session params without leaking server fields to client_config', async () => {
    vi.mocked(fetchManagedCertificatesPage).mockResolvedValue({ items: [managedCertFixture] } as any)
    const existing = {
      id: 90,
      service_kind: 'listener',
      node_id: 1,
      name: 'Existing AnyTLS',
      protocol: 'anytls',
      address: '198.51.100.20',
      listen_address: '::',
      port: 8443,
      public_port: 443,
      managed_certificate_id: 41,
      is_active: true,
      kernel_supported: true,
      usage: { active_credentials: 3 },
      config: JSON.stringify({
        type: 'anytls',
        users: [],
        padding_scheme: ['stop=8', '0=30-30', '1=100-400'],
      }),
      client_config: JSON.stringify({
        type: 'anytls',
        server: '198.51.100.20',
        port: 443,
        sni: 'old.example.test',
        server_name: 'obsolete.example.test',
        insecure: true,
        client_fingerprint: 'legacy',
        idle_session_check_interval_secs: 45,
        idle_session_timeout_secs: 120,
        min_idle_session: 2,
        tls: {
          server_name: 'edge.example.test',
          insecure: false,
          client_fingerprint: 'chrome',
        },
      }),
      node_group_memberships: [],
    }
    vi.mocked(fetchProtocolEndpointsPage).mockResolvedValue({ items: [existing], total: 1 } as any)
    vi.mocked(fetchProtocolEndpoint).mockResolvedValue(existing as any)

    const wrapper = await render()
    await wrapper.get('button[aria-label="编辑协议服务 Existing AnyTLS"]').trigger('click')
    await flushPromises()
    const state = (wrapper.vm as any).$.setupState
    expect(state.structured.server_name).toBe('edge.example.test')
    expect(state.structured.anytls_padding_scheme).toBe('stop=8\n0=30-30\n1=100-400')
    expect(state.structured.anytls_idle_check_interval_secs).toBe('45')
    expect(state.structured.anytls_idle_timeout_secs).toBe('120')
    expect(state.structured.anytls_min_idle_session).toBe('2')
    expect(state.form.active_credentials).toBe(3)

    await click(wrapper, '下一步')
    await click(wrapper, '下一步')
    await wrapper.get('#protocol-form').trigger('submit')
    await flushPromises()

    expect(updateProtocolEndpoint).toHaveBeenCalledTimes(1)
    const updated = vi.mocked(updateProtocolEndpoint).mock.calls[0][1]
    const savedServer = JSON.parse(updated.config)
    const savedClient = JSON.parse(updated.client_config)
    expect(savedServer.padding_scheme).toEqual(['stop=8', '0=30-30', '1=100-400'])
    expect(savedClient.padding_scheme).toBeUndefined()
    expect(savedClient.idle_session_check_interval_secs).toBe(45)
    expect(savedClient.idle_session_timeout_secs).toBe(120)
    expect(savedClient.min_idle_session).toBe(2)
    for (const key of ['sni', 'server_name', 'insecure', 'client_fingerprint']) {
      expect(savedClient).not.toHaveProperty(key)
    }
    expect(savedClient.tls).toEqual({
      server_name: 'edge.example.test',
      insecure: false,
      client_fingerprint: 'chrome',
    })
    wrapper.unmount()
  })
})
