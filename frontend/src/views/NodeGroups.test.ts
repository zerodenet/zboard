import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { beforeEach, expect, it, vi } from 'vitest'
import NodeGroups from './NodeGroups.vue'
import FormField from '../components/FormField.vue'
import UiButton from '../components/UiButton.vue'
import UiInput from '../components/UiInput.vue'
import UiCheckbox from '../components/UiCheckbox.vue'
import UiTextarea from '../components/UiTextarea.vue'

const mocks = vi.hoisted(() => ({ list: vi.fn(), detail: vi.fn(), create: vi.fn(), update: vi.fn(), checkDelete: vi.fn(), remove: vi.fn() }))
vi.mock('../api/client', () => ({ fetchNodeGroupsPage: mocks.list, fetchNodeGroupDetail: mocks.detail, createNodeGroup: mocks.create, updateNodeGroup: mocks.update, checkResourceDeletion: mocks.checkDelete, deleteNodeGroup: mocks.remove }))
vi.mock('../stores/app', () => ({ useAppStore: () => ({ token: '', user: { id: 0 }, reauthRequired: false, sessionEpoch: 0 }) }))
vi.mock('../utils/taskTracker', () => ({ trackAdminTask: vi.fn() }))
vi.mock('../utils/feedback', () => ({ confirmAction: vi.fn(async () => true), notify: vi.fn() }))
const group = { id: 1, name: '高级组', code: 'premium', description: '', is_enabled: true, revision: 3, updated_at: '', protocol_endpoint_count: 0, network_entry_count: 1, protocol_endpoint_ids: null, network_entry_ids: [7] }
beforeEach(() => { vi.clearAllMocks(); mocks.list.mockResolvedValue({ items: [group], total: 1 }); mocks.detail.mockResolvedValue(group); mocks.update.mockResolvedValue(group); mocks.checkDelete.mockResolvedValue({ id: 1, name: '高级组', already_deleted: false, blockers: [], warnings: [{ code: 'bound_plans', message: '有 1 个套餐关联了此权限组', href: '/admin/plans' }], effects: ['删除此权限组'] }); mocks.remove.mockResolvedValue(undefined) })

async function renderGroups() {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: NodeGroups }] })
  await router.push('/'); await router.isReady()
  const wrapper = mount({ template: '<router-view />' }, { global: {
    plugins: [router], components: { FormField, UiButton, UiInput, UiCheckbox, UiTextarea },
    stubs: { teleport: true, TimeBadge: true, PageRefreshButton: true, EndpointMultiLookup: true, NetworkEntryMultiLookup: true, UnifiedServiceMultiLookup: true, ModalDialog: { props: ['open'], template: '<div v-if="open"><slot /><slot name="footer" :requestClose="() => {}" /></div>' } },
  } })
  await flushPromises()
  return wrapper
}

it('creates an inactive group with only a name and leaves member selection for later', async () => {
  mocks.create.mockResolvedValue({ id: 2, is_enabled: false })
  const wrapper = await renderGroups()
  try {
    await wrapper.findAll('button').find(button => button.text().includes('创建权限组'))!.trigger('click')
    const form = wrapper.get('#node-group-form')
    expect(form.find('#node-group-endpoints').exists()).toBe(false)
    expect(form.find('#node-group-enabled').exists()).toBe(false)
    expect(form.get<HTMLElement>('#node-group-optional-fields').element.style.display).toBe('none')
    await form.trigger('submit')
    await flushPromises()
    expect(form.text()).toContain('请输入权限组名称。')
    expect(mocks.create).not.toHaveBeenCalled()
    await form.get('#node-group-name').setValue('IXP')
    await form.trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledWith({ name: 'IXP', code: 'ixp', description: '', is_enabled: false })
    expect(wrapper.find('#node-group-form').exists()).toBe(false)
  } finally {
    wrapper.unmount()
  }
})

it('edits and saves a front-only group without adding the landing endpoint', async () => {
  const wrapper = await renderGroups()
  await wrapper.findAll('button').find(button => button.text().includes('编辑'))!.trigger('click')
  await flushPromises()
  expect(wrapper.text()).toContain('协议服务')
  expect(wrapper.text()).toContain('选择要向该权限组交付的协议服务')
  expect(wrapper.text()).not.toContain('直连 /')
  expect(wrapper.text()).not.toContain('同时显式授予')
  await wrapper.get('#node-group-form').trigger('submit')
  await flushPromises()
  expect(mocks.update).toHaveBeenCalledWith(1, expect.objectContaining({ expected_revision: 3, protocol_endpoint_ids: [], network_entry_ids: [7] }))
  wrapper.unmount()
})

it('honors the product management group link and clears only that exact filter', async () => {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/admin/node-groups', component: NodeGroups }, { path: '/admin/protocols', component: { template: '<div />' } }] })
  await router.push('/admin/node-groups?group=7&return_to=/admin/plans'); await router.isReady()
  const wrapper = mount({ template: '<router-view />' }, { global: { plugins: [router], components: { FormField, UiButton, UiInput, UiCheckbox, UiTextarea }, stubs: { TimeBadge: true, PageRefreshButton: true } } })
  await flushPromises()
  expect(mocks.list).toHaveBeenCalledWith(expect.objectContaining({ groupId: 7 }), expect.anything())
  await wrapper.findAll('button').find(button => button.text().includes('权限组 #7'))!.trigger('click')
  await flushPromises()
  expect(mocks.list).toHaveBeenLastCalledWith(expect.objectContaining({ groupId: undefined }), expect.anything())
  expect(router.currentRoute.value.query.return_to).toBe('/admin/plans')
  expect(router.currentRoute.value.query.group).toBeUndefined()
  wrapper.unmount()
})

it('deletes a node group through the unified deletion check dialog', async () => {
  const wrapper = await renderGroups()
  await wrapper.findAll('button').find(button => button.text() === '删除')!.trigger('click')
  await flushPromises()
  expect(mocks.checkDelete).toHaveBeenCalledWith('node-group', 1)
  expect(wrapper.text()).toContain('有 1 个套餐关联了此权限组')
  await wrapper.findAll('button').find(button => button.text() === '确认删除')!.trigger('click')
  await flushPromises()
  expect(mocks.remove).toHaveBeenCalledWith(1)
  expect(mocks.list).toHaveBeenCalledTimes(2)
  wrapper.unmount()
})
