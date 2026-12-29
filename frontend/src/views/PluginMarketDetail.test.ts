import { defineComponent } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import PluginMarketDetail from './PluginMarketDetail.vue'
import UiSelect from '../components/UiSelect.vue'
const api = vi.hoisted(() => ({ detail: vi.fn(), preview: vi.fn(), install: vi.fn() }))
vi.mock('../api/plugins', async original => ({ ...await original<typeof import('../api/plugins')>(), fetchMarketDetail: api.detail, previewMarketPlugin: api.preview, confirmMarketPlugin: api.install }))
const modal = defineComponent({ props: ['open'], template: '<section v-if="open" role="dialog"><slot/><slot name="footer"/></section>' })
let wrapper: ReturnType<typeof mount>
const stableRelease = { version: '0.0.1', channel: 'stable', title: 'OAuth v0.0.1', notes: 'Repository-owned release notes', url: 'https://github.com/example/plugin/releases/tag/v0.0.1', published_at: '2026-09-11T04:08:00Z', artifacts: [{ platform: 'linux-amd64', url: 'https://github.com/example/plugin/releases/download/v0.0.1/linux.zbplugin', sha256: 'digest', size: 1024 }, { platform: 'darwin-arm64', url: 'https://github.com/example/plugin/releases/download/v0.0.1/mac.zbplugin', sha256: 'mac', size: 2048 }] }
const detail = (id = 'zboard.oauth') => ({ entry: { id, name: id, publisher: 'publisher', repository: 'https://github.com/example/plugin' }, platform: 'linux-amd64', release: stableRelease, releases: [stableRelease, { version: '0.0.2-rc.1', channel: 'rc', artifacts: [{ platform: 'linux-amd64', url: 'https://github.com/example/plugin/releases/download/v0.0.2-rc.1/linux.zbplugin', sha256: 'rc-digest', size: 1024 }] }, { version: '0.0.3-dev.1', channel: 'dev', artifacts: [{ platform: 'linux-amd64', url: 'https://github.com/example/plugin/releases/download/v0.0.3-dev.1/linux.zbplugin', sha256: 'dev-digest', size: 1024 }] }] })
beforeEach(() => {
 vi.resetAllMocks()
 api.detail.mockImplementation(async (id, version) => {
  const value = detail(id)
  return version ? { ...value, release: value.releases.find(release => release.version === version) } : value
 })
 api.preview.mockResolvedValue({ manifest: { id: 'zboard.oauth', name: 'OAuth', version: '0.0.1', surfaces: ['admin'], capabilities: ['zboard.identity.provider.v1'] }, publisher: 'publisher', fingerprint: 'fingerprint', digest: 'digest', trusted: true, compatibility: { compatible: true, tested: false } })
 api.install.mockResolvedValue({ id: 'zboard.oauth' })
})
afterEach(() => wrapper?.unmount())
async function render() {
 const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/admin/plugin-market', component: { template: '<p>市场</p>' } }, { path: '/admin/plugin-market/:pluginId', component: PluginMarketDetail }, { path: '/admin/plugins/:pluginId', component: { template: '<p>插件管理</p>' } }] })
 await router.push('/admin/plugin-market/zboard.oauth'); await router.isReady()
 wrapper = mount({ template: '<RouterView />' }, { global: { plugins: [router], stubs: { ModalDialog: modal } } }); await flushPromises()
 return router
}
async function click(label: string) { const b = wrapper.findAll('button').find(b => b.text() === label)!; await b.trigger('click'); await flushPromises() }
it('offers platform downloads and installs an admitted publisher only after package inspection', async () => {
 const router = await render()
 expect(wrapper.get('a[href$="linux.zbplugin"]').text()).toContain('下载')
 expect(wrapper.text()).toContain('OAuth v0.0.1')
 expect(wrapper.text()).toContain('Repository-owned release notes')
 expect(wrapper.get('a[href$="/releases/tag/v0.0.1"]').text()).toContain('查看发布记录')
 wrapper.findAllComponents(UiSelect)[2].vm.$emit('update:modelValue', 'darwin-arm64'); await flushPromises()
 expect(wrapper.find('a[href$="mac.zbplugin"]').exists()).toBe(true)
 expect(api.preview).not.toHaveBeenCalled()
 await click('在线安装')
 expect(api.preview).toHaveBeenCalledWith('zboard.oauth', '0.0.1', expect.any(AbortSignal))
 expect(api.install).not.toHaveBeenCalled()
 expect(wrapper.text()).toContain('fingerprint')
 expect(wrapper.text()).toContain('签名来源已受信任')
 expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
 expect(wrapper.findAll('button').find(b => b.text() === '确认安装')!.attributes('disabled')).toBeUndefined()
 await click('确认安装')
 expect(api.install).toHaveBeenCalledWith('zboard.oauth', '0.0.1', expect.objectContaining({ digest: 'digest', fingerprint: 'fingerprint' }), false)
 expect(router.currentRoute.value.path).toBe('/admin/plugins/zboard.oauth')
})
it('selects stable, rc and dev releases and binds inspection to the selected version', async () => {
 await render()
 const selects = wrapper.findAllComponents(UiSelect)
 expect(selects).toHaveLength(3)
 selects[0].vm.$emit('update:modelValue', 'rc'); await flushPromises()
 expect(api.detail).toHaveBeenCalledWith('zboard.oauth', '0.0.2-rc.1', expect.any(AbortSignal))
 expect(wrapper.text()).toContain('已选 候选版 v0.0.2-rc.1')
 expect(wrapper.find('a[href*="v0.0.2-rc.1"]').exists()).toBe(true)
 await click('在线安装')
 expect(api.preview).toHaveBeenCalledWith('zboard.oauth', '0.0.2-rc.1', expect.any(AbortSignal))
})
it('links an installed package to management and avoids installing the identical package again', async () => {
 api.detail.mockResolvedValue({ ...detail(), installed: { version: '0.0.1', digest: 'digest', state: 'disabled' } })
 await render()
 expect(wrapper.get('a[href="/admin/plugins/zboard.oauth"]').text()).toBe('管理插件')
 expect(wrapper.findAll('button').find(b => b.text() === '当前版本已安装')!.attributes('disabled')).toBeDefined()
})
it('offers an online version switch when another package is installed', async () => {
 api.detail.mockResolvedValue({ ...detail(), installed: { version: '0.0.0', digest: 'old-digest', state: 'disabled' } })
 await render()
 expect(wrapper.findAll('button').some(b => b.text() === '查看变更并切换版本')).toBe(true)
})
it('keeps unavailable releases explicit and does not expose an install action', async () => {
 api.detail.mockResolvedValue({ ...detail(), release: undefined, releases: undefined, notice: '发行信息暂不可用' })
 await render(); expect(wrapper.text()).toContain('发行信息暂不可用')
 expect(wrapper.findAll('button').some(b => b.text() === '在线安装')).toBe(false)
})
it('drops stale previews and consent when navigation selects another plugin', async () => {
 let done!: (v: any) => void
 api.preview.mockReturnValue(new Promise(resolve => { done = resolve }))
 const router = await render(); await click('在线安装')
 await router.push('/admin/plugin-market/second'); await flushPromises()
 done({ manifest: { name: 'STALE SECRET' } }); await flushPromises()
 expect(wrapper.text()).not.toContain('STALE SECRET')
 expect(wrapper.find('[role="dialog"]').exists()).toBe(false)
 expect(api.install).not.toHaveBeenCalled()
})
it('keeps incompatible admitted packages blocked', async () => {
 const preview = await api.preview()
 api.preview.mockResolvedValue({ ...preview, compatibility: { compatible: false, tested: false, reason: '插件协议版本不受支持' } })
 await render(); await click('在线安装')
 expect(wrapper.text()).toContain('插件协议版本不受支持')
 expect(wrapper.findAll('button').find(b => b.text() === '确认安装')!.attributes('disabled')).toBeDefined()
 expect(api.install).not.toHaveBeenCalled()
})

it('allows installation when the publisher host version declaration is only advisory', async () => {
 const preview = await api.preview()
 api.preview.mockResolvedValue({ ...preview, trusted: true, compatibility: { compatible: true, tested: false, reason: '', warning: '发行版本声明仅供参考' } })
 await render(); await click('在线安装')
 expect(wrapper.text()).toContain('发行版本声明仅供参考')
 expect(wrapper.findAll('button').find(b => b.text() === '确认安装')!.attributes('disabled')).toBeUndefined()
 await click('确认安装')
 expect(api.install).toHaveBeenCalledOnce()
})

it('keeps other-platform downloads while disabling installation on this server', async () => {
 const value = detail(); value.platform = 'windows-arm64'; api.detail.mockResolvedValue(value)
 await render()
 expect(wrapper.find('a[href$="linux.zbplugin"]').exists()).toBe(true)
 expect(wrapper.findAll('button').find(b => b.text() === '在线安装')!.attributes('disabled')).toBeDefined()
 expect(api.preview).not.toHaveBeenCalled()
})

it('blocks an oversized package without hiding its download', async () => {
 const value = detail(); value.release = { ...stableRelease, artifacts: stableRelease.artifacts.map(a => ({ ...a, size: 33 * 1024 * 1024 })) }; value.releases = [value.release]
 api.detail.mockResolvedValue(value); await render()
 expect(wrapper.find('a[href$="linux.zbplugin"]').exists()).toBe(true)
 expect(wrapper.findAll('button').find(b => b.text() === '在线安装')!.attributes('disabled')).toBeDefined()
})

it('retries the selected version after a request failure and does not install stale metadata', async () => {
 await render()
 api.detail.mockRejectedValueOnce(new Error('offline'))
 wrapper.findAllComponents(UiSelect)[0].vm.$emit('update:modelValue', 'rc'); await flushPromises()
 expect(wrapper.text()).toContain('无法读取所选版本')
 expect(wrapper.find('a[href$="linux.zbplugin"]').exists()).toBe(false)
 expect(wrapper.findAll('button').find(b => b.text() === '在线安装')!.attributes('disabled')).toBeDefined()
 await click('重试')
 expect(api.detail).toHaveBeenLastCalledWith('zboard.oauth', '0.0.2-rc.1', expect.any(AbortSignal))
 expect(wrapper.text()).toContain('已选 候选版 v0.0.2-rc.1')
 expect(wrapper.findAll('button').find(b => b.text() === '在线安装')!.attributes('disabled')).toBeUndefined()
})

it('discards an older version response after another channel is selected', async () => {
 await render()
 let done!: (value: any) => void
 api.detail.mockImplementationOnce(() => new Promise(resolve => { done = resolve }))
 wrapper.findAllComponents(UiSelect)[0].vm.$emit('update:modelValue', 'rc'); await flushPromises()
 wrapper.findAllComponents(UiSelect)[0].vm.$emit('update:modelValue', 'dev'); await flushPromises()
 const rc = detail(); done({ ...rc, release: rc.releases[1] }); await flushPromises()
 expect(wrapper.text()).toContain('已选 开发版 v0.0.3-dev.1')
 await click('在线安装')
 expect(api.preview).toHaveBeenLastCalledWith('zboard.oauth', '0.0.3-dev.1', expect.any(AbortSignal))
})

it('reinstalls an uninstalled identical package with retained data and separate migration consent', async () => {
 api.detail.mockResolvedValue({ ...detail(), installed: { version: '0.0.1', digest: 'digest', state: 'uninstalled' } })
 const migration = { from_publisher: 'local.publisher', to_publisher: 'formal.publisher', previous_state: 'uninstalled', confirmation: 'bound-confirmation' }
 api.preview.mockResolvedValue({ ...await api.preview(), publisher_migration: migration })
 await render()
 expect(wrapper.text()).toContain('复用保留的配置和私有数据')
 await click('重新安装')
 const confirm = () => wrapper.findAll('button').find(b => b.text() === '确认安装')!
 expect(confirm().attributes('disabled')).toBeDefined()
 expect(api.install).not.toHaveBeenCalled()
 await wrapper.get('input[type="checkbox"]').setValue(true)
 await click('确认安装')
 expect(api.install).toHaveBeenCalledWith('zboard.oauth', '0.0.1', expect.objectContaining({ publisher_migration: migration }), false, true)
})

it('shows newly requested permissions and surfaces before switching versions', async () => {
 api.detail.mockResolvedValue({ ...detail(), installed: { state: 'disabled', version: '0.0.0', digest: 'old', capabilities: [], surfaces: [] } })
 await render()
 await click('查看变更并切换版本')
 expect(wrapper.text()).toContain('新增权限包括')
 expect(wrapper.text()).toContain('新增使用范围包括')
 expect(api.install).not.toHaveBeenCalled()
})

it('does not preselect a prerelease when an installed stable build has no compatible update', async () => {
 const dev = detail().releases.find(r => r.channel === 'dev')!
 api.detail.mockResolvedValue({ ...detail(), installed: { version: '0.0.1', state: 'enabled' }, release: undefined, releases: [dev], notice: '当前渠道暂无兼容更新' })
 await render()
 expect(wrapper.text()).toContain('当前渠道暂无兼容更新')
 expect(wrapper.text()).not.toContain('查看变更并切换版本')
 expect(api.detail).toHaveBeenCalledTimes(1)
 expect(api.preview).not.toHaveBeenCalled()
})

it('keeps other channels selectable after a single-version check and never selects an older release on refresh', async () => {
 const value = detail()
 const dev = value.releases[2]
 const installed = { version: '0.0.4-dev.1', digest: 'local', state: 'enabled' }
 api.detail.mockResolvedValueOnce(value)
   .mockResolvedValueOnce({ ...value, releases: [dev], release: dev, notice: '市场快照可能滞后' })
   .mockResolvedValueOnce({ ...value, installed, releases: [stableRelease], release: undefined, notice: '市场快照可能滞后' })
 await render()
 wrapper.findAllComponents(UiSelect)[0].vm.$emit('update:modelValue', 'dev')
 await flushPromises()
 expect(wrapper.text()).toContain('已选 开发版')
 expect(wrapper.findAllComponents(UiSelect)[0].props('options')).toHaveLength(3)
 await click('刷新发行信息')
 expect(wrapper.text()).toContain('市场快照可能滞后')
 expect(wrapper.text()).not.toContain('已选 正式版')
 expect(wrapper.text()).not.toContain('查看变更并切换版本')
 expect(api.detail).toHaveBeenCalledTimes(3)
})

it('only allows a lower version after explicit selection and shows the fallback warning', async () => {
 const value = { ...detail(), installed: { version: '0.0.3-dev.1', state: 'enabled', digest: 'local' }, releases: [stableRelease] }
 api.detail.mockResolvedValueOnce({ ...value, release: undefined, notice: '市场快照可能滞后' })
   .mockResolvedValueOnce({ ...value, notice: '市场快照可能滞后。所选版本低于本地已安装版本，请确认是否需要降级。' })
 await render()
 expect(wrapper.text()).not.toContain('查看变更并切换版本')
 wrapper.findAllComponents(UiSelect)[1].vm.$emit('update:modelValue', stableRelease.version)
 await flushPromises()
 expect(wrapper.text()).toContain('市场快照可能滞后')
 expect(wrapper.text()).toContain('确认是否需要降级')
 expect(wrapper.text()).toContain('查看变更并切换版本')
 expect(api.preview).not.toHaveBeenCalled()
 expect(api.install).not.toHaveBeenCalled()
})
