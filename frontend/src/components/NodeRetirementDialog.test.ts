import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import NodeRetirementDialog from './NodeRetirementDialog.vue'
const api = vi.hoisted(() => ({ check: vi.fn(), read: vi.fn(), start: vi.fn() }))
vi.mock('../api/nodeRetirement', () => ({ checkNodeDeletion: api.check, fetchNodeRetirement: api.read, startNodeRetirement: api.start }))
const value = (state: string, mode = 'delete') => ({ node_id: 7, node_name: 'test-node', mode, state, attempt: 1, run_id: 'run-7', steps: [{ id: 1, kind: 'dns', label: '删除 DNS：node.example.test', state: state === 'failed' ? 'failed' : state === 'succeeded' ? 'succeeded' : 'pending' }] })
function open() { return mount(NodeRetirementDialog, { props: { open: true, nodeId: 7, nodeName: 'test-node' }, global: { stubs: { RouterLink: { props: ['to'], template: '<a :href="String(to)"><slot/></a>' }, ModalDialog: { props: ['open', 'title'], template: '<section v-if="open"><h2>{{ title }}</h2><slot/><slot name="footer"/></section>' } } } }) }
describe('node deletion progress', () => {
  beforeEach(() => { vi.clearAllMocks(); api.check.mockResolvedValue({ id: 7, name: 'test-node', already_deleted: false, blockers: [], warnings: [], effects: ['删除面板管理及节点关联'] }); api.read.mockResolvedValue(null); api.start.mockResolvedValue(value('queued')) })
  afterEach(() => vi.useRealTimers())
  it('has one delete action covering provider DNS and reports unavailable SSH separately', async () => {
    vi.useFakeTimers()
    const w = open(); await flushPromises()
    expect(w.text()).toContain('删除面板管理')
    expect(w.text()).not.toMatch(/退役|移除面板管理|归档/)
    expect(w.text()).not.toContain('保留剩余 DNS，继续删除')
    expect(w.findAll('input[type="radio"]')).toHaveLength(0)
    await w.findAll('button').find(b => b.text() === '确认删除节点')!.trigger('click'); await flushPromises()
    expect(api.start).toHaveBeenCalledWith(7, expect.any(AbortSignal), false)
    api.read.mockResolvedValue({ ...value('succeeded'), steps: [...value('succeeded').steps, { id: 7, kind: 'zero', label: '清理远端 Zero', state: 'unconfirmed', message: 'SSH 不可用，远端程序和文件未能清理。' }] })
    await vi.advanceTimersByTimeAsync(2000); await flushPromises()
    expect(w.emitted('completed')).toHaveLength(1)
    expect(w.text()).toContain('节点已删除')
    expect(w.text()).toContain('远端清理未确认')
    expect(w.text()).toContain('SSH 不可用')
    w.unmount()
  })
  it('retries failed provider deletion', async () => {
    api.read.mockResolvedValue({ ...value('failed'), last_error: '供应商权限不足，DNS 删除未完成。' })
    const w = open(); await flushPromises()
    expect(w.text()).toContain('DNS 删除未完成')
    await w.findAll('button').find(b => b.text() === '重试未完成项目')!.trigger('click'); await flushPromises()
    expect(api.start).toHaveBeenCalledWith(7, expect.any(AbortSignal), false)
    w.unmount()
  })
  it('lets the administrator keep remaining provider DNS and shows the skipped outcome', async () => {
    api.read.mockResolvedValue(value('failed'))
    const done = value('succeeded')
    api.start.mockResolvedValue({
      ...done,
      steps: [{ ...done.steps[0], state: 'retained', message: '管理员选择停止清理此供应商 DNS。' }],
    })
    const w = open(); await flushPromises()
    await w.findAll('button').find(b => b.text() === '保留剩余 DNS，继续删除')!.trigger('click'); await flushPromises()
    expect(api.start).toHaveBeenCalledWith(7, expect.any(AbortSignal), true)
    expect(w.emitted('completed')).toHaveLength(1)
    expect(w.text()).toContain('已跳过清理')
    expect(w.text()).toContain('管理员选择停止清理此供应商 DNS')
    w.unmount()
  })
  it('does not report a historical detach as completion of provider deletion', async () => {
    api.read.mockResolvedValue(value('succeeded', 'detach'))
    const w = open(); await flushPromises()
    expect(w.emitted('completed')).toBeUndefined()
    expect(w.text()).toContain('继续清理供应商 DNS')
    await w.findAll('button').find(b => b.text() === '确认删除节点')!.trigger('click'); await flushPromises()
    expect(api.start).toHaveBeenCalledWith(7, expect.any(AbortSignal), false)
    w.unmount()
  })
  it('prevents duplicate deletion while work is active', async () => {
    api.read.mockResolvedValue(value('running'))
    const w = open(); await flushPromises()
    const submit = w.findAll('button').find(b => b.text() === '确认删除节点')!
    expect(submit.attributes('disabled')).toBeDefined()
    await submit.trigger('click'); expect(api.start).not.toHaveBeenCalled()
    w.unmount()
  })
  it('discards a late response after closing without canceling submitted deletion', async () => {
    vi.useFakeTimers()
    let resolve!: (value: any) => void
    api.read.mockReturnValue(new Promise(done => { resolve = done }))
    const w = open(); await flushPromises()
    await w.setProps({ open: false })
    resolve(value('succeeded')); await flushPromises()
    await vi.advanceTimersByTimeAsync(5000)
    expect(w.emitted('completed')).toBeUndefined()
    expect(api.read).toHaveBeenCalledOnce()
    w.unmount()
  })
  it('surfaces pre-check blockers with remediation links and disables submission', async () => {
    api.check.mockResolvedValueOnce({
      id: 7, name: 'test-node', already_deleted: false,
      blockers: [{ code: 'shared_certificate_references', message: '本节点托管证书仍被其他节点引用', href: '/admin/certificates' }],
      warnings: [{ code: 'ssh_jump_dependents', message: '有 1 台服务器将此节点设为 SSH 跳板机', href: '/admin/nodes' }],
      effects: ['删除该节点'],
    })
    const w = open(); await flushPromises()
    expect(w.text()).toContain('本节点托管证书仍被其他节点引用')
    expect(w.text()).toContain('有 1 台服务器将此节点设为 SSH 跳板机')
    expect(w.get('a[href="/admin/certificates"]').text()).toContain('查看并处理')
    const submit = w.findAll('button').find(b => b.text() === '确认删除节点')!
    expect(submit.attributes('disabled')).toBeDefined()
    await submit.trigger('click')
    expect(api.start).not.toHaveBeenCalled()
    w.unmount()
  })
})
