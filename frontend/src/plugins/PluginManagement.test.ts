import { defineComponent } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import Plugins from '../views/Plugins.vue'
import PluginDetail from '../views/PluginDetail.vue'
import PluginConfiguration from '../views/PluginConfiguration.vue'
import PluginImportDialog from './PluginImportDialog.vue'
import PluginConfigDialog from './PluginConfigDialog.vue'
import UiFileUpload from '../components/UiFileUpload.vue'
import type { Plugin } from '../api/plugins'
const mocks = vi.hoisted(() => ({ list: vi.fn(), config: vi.fn(), operations: vi.fn(), logs: vi.fn(), import: vi.fn(), preview: vi.fn(), save: vi.fn(), action: vi.fn(), confirm: vi.fn(), migrations: vi.fn() }))
vi.mock('../stores/app', () => ({ useAppStore: () => ({ token: '', user: { id: 0 }, reauthRequired: false, sessionEpoch: 0 }) }))
vi.mock('../api/plugins', async importOriginal => ({ ...await importOriginal<typeof import('../api/plugins')>(), fetchPlugins: mocks.list, fetchPluginConfig: mocks.config, fetchPluginOperations: mocks.operations, fetchPluginLogs: mocks.logs, importPlugin: mocks.import, previewPlugin: mocks.preview, savePluginConfig: mocks.save, pluginAction: mocks.action, fetchPluginMigrations: mocks.migrations }))
vi.mock('../utils/feedback', async importOriginal => ({ ...await importOriginal<typeof import('../utils/feedback')>(), confirmAction: mocks.confirm }))
const plugin = (id = 'zboard.oauth'): Plugin => ({
  admission: { accepted: true, capabilities: ['zboard.ui.page.v1', 'zboard.config.v1'] }, data: { version: 0, target_version: 0, epoch: 0, revision: 0, stored: false, compatible: true, migration_required: false },
  id, name: id === 'zboard.oauth' ? 'OAuth 登录' : '第二个插件', version: '0.2.0', version_id: 'v2', digest: 'digest', publisher: 'publisher', state: 'disabled', enabled: false, generation: 3, config_revision: 7, last_error: '',
  manifest: { surfaces: ['public', 'admin'], description: '第三方账号登录', capabilities: ['zboard.ui.page.v1', 'zboard.config.v1'], components: { server: {} }, contributions: { pages: [{ id: 'configuration', surface: 'admin', title: '配置', purpose: 'configuration' }] } },
  compatibility: { compatible: true, tested: true, reason: '' }, versions: [{ id: 'v2', version: '0.2.0', digest: 'digest', created_at: '2026-09-09' }, { id: 'v1', version: '0.1.0', digest: 'old-digest', created_at: '2026-09-08' }],
})
const ModalStub = defineComponent({ props: ['open'], emits: ['close'], template: '<section v-if="open" role="dialog"><slot/><slot name="footer" :request-close="() => $emit(\'close\')"/></section>' })
const mounted: Array<{ unmount: () => void }> = []
async function render(path: string) {
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/admin/plugins', component: Plugins },
    { path: '/admin/plugin-market', component: { template: '<div>市场</div>' } },
    { path: '/admin/plugin-market/:pluginId', component: { template: '<div>发行版本</div>' } },
    { path: '/admin/plugins/:pluginId', component: PluginDetail },
    { path: '/admin/plugins/:pluginId/configuration', component: PluginConfiguration },
  ] })
  await router.push(path); await router.isReady()
  const wrapper = mount({ template: '<RouterView />' }, { attachTo: document.body, global: { plugins: [router], stubs: { ModalDialog: ModalStub, PluginFrame: { template: '<iframe title="插件配置页面" />' } } } })
  mounted.push(wrapper); await flushPromises()
  return { wrapper, router }
}
const clickText = async (wrapper: ReturnType<typeof mount>, label: string) => {
  const button = wrapper.findAll('button').find(b => b.text() === label)
  expect(button, label).toBeDefined(); await button!.trigger('click'); await flushPromises()
}
beforeEach(() => {
  mocks.list.mockResolvedValue([plugin()]); mocks.config.mockResolvedValue({ configured: true, revision: 7 }); mocks.operations.mockResolvedValue([]); mocks.logs.mockResolvedValue({ plugin_id: 'zboard.oauth', lines: [], truncated: false })
  mocks.preview.mockResolvedValue({ manifest: { ...plugin().manifest, id: plugin().id, name: plugin().name, version: plugin().version }, publisher: 'publisher', public_key: 'key', fingerprint: 'fingerprint', digest: 'digest', trusted: true, compatibility: plugin().compatibility }); mocks.import.mockResolvedValue(plugin()); mocks.save.mockResolvedValue({ revision: 8 }); mocks.confirm.mockResolvedValue(true); mocks.action.mockResolvedValue(plugin()); mocks.migrations.mockResolvedValue([])
})
afterEach(() => { mounted.splice(0).forEach(w => w.unmount()); document.body.innerHTML = '' })
describe('plugin management navigation', () => {
  it('lists retained versions without advertising the removed rollback operation', async () => {
    const { wrapper } = await render('/admin/plugins/zboard.oauth?tab=versions')
    expect(wrapper.text()).toContain('v0.1.0')
    expect(wrapper.text()).not.toContain('恢复此版本')
    expect(wrapper.text()).not.toContain('恢复旧版本')
    expect(wrapper.find('a[href="/admin/plugin-market/zboard.oauth"]').exists()).toBe(true)
  })
  it.each([
    ['plugin changed; refresh and retry', '插件状态或配置已更新，请刷新后再操作。'],
    ['admin required', '此操作需要管理员权限'],
    ['plugin capability is outside the host admission scope', '插件未通过宿主能力准入'],
    ['plugin API or runtime is incompatible', '运行平台与当前宿主不兼容'],
    ['plugin lifecycle data preparation is incomplete or incompatible', '数据准备尚未完成'],
    ['plugin process failed to start', '插件进程启动失败'],
  ])('shows the host failure without a false success: %s', async (message, expected) => {
    mocks.action.mockRejectedValueOnce({ response: { data: { message } } })
    const { wrapper } = await render('/admin/plugins/zboard.oauth')
    await clickText(wrapper, '启用插件')
    expect(wrapper.text()).toContain(expected)
    expect(wrapper.text()).not.toContain('启用已完成')
    expect(wrapper.findAll('button').some(button => button.text() === '启用插件')).toBe(true)
  })
  it('keeps retained uninstall records out of the installed plugin list', async () => {
    const removed = { ...plugin('removed'), name: '已卸载插件', state: 'uninstalled' }
    mocks.list.mockResolvedValue([plugin(), removed])
    const { wrapper } = await render('/admin/plugins')
    expect(wrapper.text()).toContain('1 个插件')
    expect(wrapper.text()).toContain('OAuth 登录')
    expect(wrapper.text()).not.toContain('已卸载插件')
  })
  it('shows the installation empty state when only retained uninstall records exist', async () => {
    const removed = { ...plugin('removed'), name: '已卸载插件', state: 'uninstalled' }
    mocks.list.mockResolvedValue([removed])
    const { wrapper } = await render('/admin/plugins')
    expect(wrapper.text()).toContain('0 个插件')
    expect(wrapper.text()).toContain('还没有安装插件')
    expect(wrapper.text()).not.toContain('已卸载插件')
  })
  it('opens publisher releases from installed plugin version management', async () => {
    const { wrapper } = await render('/admin/plugins/zboard.oauth?tab=versions')
    const link = wrapper.findAll('a').find(item => item.text() === '切换发布版本')
    expect(link?.attributes('href')).toBe('/admin/plugin-market/zboard.oauth')
    expect(wrapper.text()).toContain('stable、rc 或 dev')
  })
  it('keeps configuration out of the list and loads operations only in their detail section', async () => {
    const { wrapper, router } = await render('/admin/plugins?q=OAuth&surface=admin')
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(mocks.config).not.toHaveBeenCalled(); expect(mocks.operations).not.toHaveBeenCalled()
    await wrapper.get('a[href="/admin/plugins/zboard.oauth"]').trigger('click'); await flushPromises()
    expect(wrapper.text()).toContain('关于插件'); expect(wrapper.text()).not.toContain('恢复此版本')
    expect(mocks.operations).not.toHaveBeenCalled()
    await router.push('/admin/plugins/zboard.oauth?tab=operations'); await flushPromises()
    expect(mocks.operations).toHaveBeenCalledWith('zboard.oauth', expect.any(AbortSignal))
    await router.push('/admin/plugins/zboard.oauth/configuration'); await flushPromises()
    expect(wrapper.find('iframe').exists()).toBe(true)
    expect(wrapper.find('textarea').exists()).toBe(false)
  })
  it('selects a package without importing and keeps a failed import open for retry', async () => {
    const { wrapper } = await render('/admin/plugins')
    await clickText(wrapper, '离线导入')
    const dialog = wrapper.getComponent(PluginImportDialog)
    const file = new File(['package'], 'org.zerodenet.connect.zboard-0.0.2-dev.202609181350-linux-amd64.zbplugin')
    dialog.getComponent(UiFileUpload).vm.$emit('select', [file]); await flushPromises()
    expect(mocks.import).not.toHaveBeenCalled()
    expect(wrapper.get('.plugin-import-file strong').attributes('title')).toBeUndefined()
    expect(wrapper.text()).toContain(file.name)
    expect(wrapper.text()).toContain('7 B')
    mocks.import.mockRejectedValueOnce({ response: { data: { message: '发布者签名不受信任' } } })
    await clickText(wrapper, '查看插件'); await clickText(wrapper, '确认导入')
    expect(wrapper.text()).toContain('发布者签名不受信任'); expect(wrapper.find('[role="dialog"]').exists()).toBe(true)
    await clickText(wrapper, '取消'); expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
    await clickText(wrapper, '离线导入'); expect(wrapper.text()).not.toContain(file.name)
    expect(mocks.import).toHaveBeenCalledTimes(1)
  })
  it('opens the imported plugin detail and leaves activation as an explicit action', async () => {
    const { wrapper, router } = await render('/admin/plugins')
    await clickText(wrapper, '离线导入')
    wrapper.getComponent(UiFileUpload).vm.$emit('select', [new File(['package'], 'oauth.zbplugin')]); await flushPromises()
    await clickText(wrapper, '查看插件'); await clickText(wrapper, '确认导入')
    expect(router.currentRoute.value.path).toBe('/admin/plugins/zboard.oauth')
    expect(wrapper.text()).toContain('插件已安装，请完成配置后启用'); expect(mocks.action).not.toHaveBeenCalled()
  })
  it('requires explicit trust for an unknown key and clears consent on package replacement', async () => {
    mocks.preview.mockResolvedValueOnce({ ...await mocks.preview(), trusted: false })
    const { wrapper } = await render('/admin/plugins')
    await clickText(wrapper, '离线导入')
    const file = new File(['package'], 'oauth.zbplugin')
    wrapper.getComponent(UiFileUpload).vm.$emit('select', [file]); await flushPromises()
    await clickText(wrapper, '查看插件')
    expect(mocks.import).not.toHaveBeenCalled()
    expect(wrapper.findAll('button').find(b => b.text() === '确认导入')!.attributes('disabled')).toBeDefined()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    mocks.preview.mockResolvedValueOnce({ ...await mocks.preview(), trusted: false })
    wrapper.getComponent(UiFileUpload).vm.$emit('select', [file]); await flushPromises()
    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
    await clickText(wrapper, '查看插件')
    expect((wrapper.get('input[type="checkbox"]').element as HTMLInputElement).checked).toBe(false)
    await wrapper.get('input[type="checkbox"]').setValue(true)
    await clickText(wrapper, '确认导入')
    expect(mocks.import).toHaveBeenCalledWith(file, expect.objectContaining({ fingerprint: 'fingerprint', digest: 'digest' }), true)
  })
  it('requires separate same-key publisher migration consent and rechecks after a conflict', async () => {
    const migration = { from_publisher: 'local.publisher', to_publisher: 'formal.publisher', from_version_id: 'old-digest', previous_state: 'uninstalled', generation: 4, confirmation: 'bound-confirmation' }
    mocks.preview.mockResolvedValue({ ...await mocks.preview(), publisher_migration: migration })
    const { wrapper } = await render('/admin/plugins')
    await clickText(wrapper, '离线导入')
    const file = new File(['package'], 'plugin.zbplugin')
    wrapper.getComponent(UiFileUpload).vm.$emit('select', [file]); await flushPromises()
    await clickText(wrapper, '查看插件')
    expect(wrapper.text()).toContain('local.publisher → formal.publisher')
    expect(wrapper.text()).toContain('保持停用')
    expect(wrapper.text()).toContain('历史业务记录继续保留')
    expect(wrapper.text()).toContain('安装包摘要：digest')
    expect(wrapper.text()).toContain('不提供旧包回滚')
    expect(wrapper.findAll('button').find(b => b.text() === '确认导入')!.attributes('disabled')).toBeDefined()
    await wrapper.get('input[type="checkbox"]').setValue(true)
    mocks.import.mockRejectedValueOnce({ response: { status: 409, data: { message: 'stale' } } })
    await clickText(wrapper, '确认导入')
    expect(mocks.import).toHaveBeenCalledWith(file, expect.objectContaining({ publisher_migration: migration }), false, true)
    expect(wrapper.text()).toContain('请重新查看安装包并确认')
    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
    await clickText(wrapper, '查看插件')
    expect((wrapper.get('input[type="checkbox"]').element as HTMLInputElement).checked).toBe(false)
    expect(wrapper.findAll('button').find(b => b.text() === '确认导入')!.attributes('disabled')).toBeDefined()
  })
  it('shows publisher migration audit identity with its result and operator', async () => {
    mocks.operations.mockResolvedValue([{ id: 'migration', action: 'publisher_migration', state: 'failed', actor: 'operator', message: 'candidate rejected', previous_publisher: 'local.publisher', publisher: 'formal.publisher', signing_key_fingerprint: 'verified-fingerprint', package_digest: 'target-digest', created_at: '2026-10-15' }])
    const { wrapper } = await render('/admin/plugins/zboard.oauth?tab=operations')
    expect(wrapper.text()).toContain('发布者迁移')
    expect(wrapper.text()).toContain('local.publisher → formal.publisher')
    expect(wrapper.text()).toContain('verified-fingerprint')
    expect(wrapper.text()).toContain('target-digest')
    expect(wrapper.text()).toContain('operator')
    expect(wrapper.text()).toContain('candidate rejected')
  })
  it('ignores stale detail and operation responses after switching plugins', async () => {
    const { wrapper, router } = await render('/admin/plugins/zboard.oauth?tab=operations')
    let finish!: (value: Plugin[]) => void
    let finishOps!: (value: unknown[]) => void
    mocks.list.mockReturnValueOnce(new Promise<Plugin[]>(resolve => { finish = resolve }))
    mocks.operations.mockReturnValueOnce(new Promise(resolve => { finishOps = resolve }))
    await router.push('/admin/plugins/slow?tab=operations'); await flushPromises()
    mocks.list.mockResolvedValueOnce([plugin('second')])
    await router.push('/admin/plugins/second?tab=operations'); await flushPromises()
    finish([plugin('slow')]); finishOps([{ id: 'old', action: 'OLD OPERATION', state: 'succeeded' }]); await flushPromises()
    expect(wrapper.text()).toContain('第二个插件'); expect(wrapper.text()).not.toContain('slow'); expect(wrapper.text()).not.toContain('OLD OPERATION')
  })
  it('reads a fresh revision for advanced configuration and validates before saving', async () => {
    const { wrapper } = await render('/admin/plugins/zboard.oauth/configuration')
    await clickText(wrapper, '高级 JSON 配置')
    expect(wrapper.get('iframe').isVisible()).toBe(false)
    const dialog = wrapper.getComponent(PluginConfigDialog)
    await dialog.get('textarea').setValue('[]'); await dialog.get('form').trigger('submit'); await flushPromises()
    expect(mocks.save).not.toHaveBeenCalled(); expect(dialog.text()).toContain('请输入有效的 JSON 对象')
    await dialog.get('textarea').setValue('{"enabled":true}'); await dialog.get('form').trigger('submit'); await flushPromises()
    expect(mocks.save).toHaveBeenCalledWith('zboard.oauth', 7, { enabled: true })
    expect(wrapper.findComponent(PluginConfigDialog).exists()).toBe(false); expect(wrapper.find('iframe').exists()).toBe(true)
  })
  it('pages recent operations without appending a long history to the detail', async () => {
    mocks.operations.mockResolvedValue(Array.from({ length: 21 }, (_, i) => ({ id: String(i), action: 'test', state: 'succeeded', actor: 'admin', message: `Record ${i}`, created_at: '2026-09-09' })))
    const { wrapper } = await render('/admin/plugins/zboard.oauth?tab=operations')
    expect(wrapper.findAll('.plugin-history')).toHaveLength(10)
    expect(wrapper.text()).not.toContain('Record 10')
    await clickText(wrapper, '下一页')
    expect(wrapper.text()).toContain('Record 10'); expect(wrapper.text()).not.toContain('Record 0')
    await clickText(wrapper, '下一页')
    expect(wrapper.findAll('.plugin-history')).toHaveLength(1)
  })
  it('uses completed host admission without an administrator permission workflow', async () => {
    const { wrapper } = await render('/admin/plugins/zboard.oauth')
    expect(wrapper.findAll('button').find(b => b.text() === '启用插件')!.attributes('disabled')).toBeUndefined()
    expect(wrapper.find('a[href$="/configuration"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('能力授权')
    expect(wrapper.text()).toContain('由 ZBoard 根据插件声明、调用身份和站点策略约束')
    await clickText(wrapper, '启用插件')
    expect(mocks.action).toHaveBeenCalledWith(plugin(), 'enable')
  })
  it('shows host migration status without exposing a manual migration action', async () => {
    const migrating = plugin()
    migrating.data = { ...migrating.data, target_version: 1, compatible: false, migration_required: true }
    mocks.list.mockResolvedValue([migrating])
    const { wrapper } = await render('/admin/plugins/zboard.oauth?tab=versions')
    expect(wrapper.text()).toContain('数据准备尚未完成')
    expect(wrapper.text()).toContain('重新导入插件时会自动重试')
    expect(wrapper.text()).not.toContain('执行数据迁移')
    expect(mocks.migrations).toHaveBeenCalled()
    expect(mocks.action).not.toHaveBeenCalled()
    expect(wrapper.findAll('button').find(b => b.text() === '启用插件')!.attributes('disabled')).toBeDefined()
  })
  it('lets the host stop a running plugin as part of uninstall', async () => {
    const active = { ...plugin(), enabled: true, state: 'active' }
    mocks.list.mockResolvedValue([active])
    const { wrapper } = await render('/admin/plugins/zboard.oauth')
    await clickText(wrapper, '卸载插件')
    expect(mocks.action).toHaveBeenCalledWith(active, 'uninstall')
  })
  it('protects a dirty advanced configuration from switching to a different plugin', async () => {
    const { wrapper, router } = await render('/admin/plugins/zboard.oauth/configuration')
    await clickText(wrapper, '高级 JSON 配置'); await wrapper.get('textarea').setValue('{"draft":true}')
    mocks.confirm.mockResolvedValueOnce(false)
    await router.push('/admin/plugins/second/configuration'); await flushPromises()
    expect(router.currentRoute.value.params.pluginId).toBe('zboard.oauth'); expect(wrapper.get('textarea').element.value).toContain('draft')
  })
  it('loads bounded runtime logs only when the logs tab is opened', async () => {
    mocks.logs.mockResolvedValueOnce({
      plugin_id: 'zboard.oauth',
      truncated: true,
      lines: [{ timestamp: '2026-12-11T06:00:00Z', stream: 'stderr', message: 'provider handshake failed' }],
    })
    const { wrapper, router } = await render('/admin/plugins/zboard.oauth')
    expect(mocks.logs).not.toHaveBeenCalled()
    await router.push('/admin/plugins/zboard.oauth?tab=logs'); await flushPromises()
    expect(mocks.logs).toHaveBeenCalledWith('zboard.oauth', expect.any(AbortSignal))
    expect(wrapper.text()).toContain('provider handshake failed')
    expect(wrapper.text()).toContain('环形缓冲上限')
  })
  it('renders native schema configuration form when config_schema is declared without a custom iframe config page', async () => {
    const schemaPlugin = plugin('zboard.webhook')
    schemaPlugin.manifest = {
      ...schemaPlugin.manifest,
      contributions: { pages: [] },
      config_schema: {
        type: 'object',
        title: 'Webhook 设置',
        required: ['endpoint'],
        properties: {
          endpoint: { type: 'string', title: '回调地址', format: 'url' },
          retries: { type: 'integer', title: '重试次数', default: 3 },
          enabled: { type: 'boolean', title: '启用通知', default: true },
        },
      },
    }
    mocks.list.mockResolvedValue([schemaPlugin])
    mocks.config.mockResolvedValue({ configured: false, revision: 2 })
    mocks.save.mockResolvedValueOnce({ configured: true, revision: 3 })
    const { wrapper } = await render('/admin/plugins/zboard.webhook/configuration')
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.text()).toContain('Webhook 设置')
    await wrapper.get('input[type="url"]').setValue('https://hooks.example.test/zboard')
    await clickText(wrapper, '保存配置')
    expect(mocks.save).toHaveBeenCalledWith('zboard.webhook', 2, {
      endpoint: 'https://hooks.example.test/zboard',
      retries: 3,
      enabled: true,
    })
  })
})
