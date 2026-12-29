<template>
  <div class="standard-page plugins-page plugins-list-page">
    <PageHeader title="插件市场" :show-section-navigation="false"><template #actions><PageRefreshButton label="刷新插件" :loading="loading" :disabled="busy" @click="load" /><UiButton as-child variant="secondary"><RouterLink to="/admin/plugin-market">添加插件</RouterLink></UiButton><UiButton :loading="busy" @click="importOpen = true">离线导入</UiButton></template></PageHeader>
    <AdminPageNavigation />
    <TransientFeedback :success="message" />
    <p v-if="error || actionError" role="alert" class="plugins-error">
      {{ actionError || error }}
    </p>
    <div class="plugins-toolbar">
      <WorkbenchFilterBar :active="hasFilters" :active-count="activeFilterCount" @clear="clearFilters">
        <WorkbenchFilterInput v-model="query" label="搜索" placeholder="插件名称或 ID" />
        <WorkbenchFilterSelect v-model="surface" label="页面位置" :options="surfaceOptions" />
        <WorkbenchFilterSelect v-model="state" label="运行状态" :options="stateOptions" />
        <WorkbenchFilterSelect v-model="business" label="扩展用途" :options="businessOptions" />
      </WorkbenchFilterBar>
      <span>{{ loaded ? `${filtered.length} / ${installedItems.length} 个插件` : '—' }}</span>
    </div>
    <p v-if="loading && !loaded">正在读取插件…</p>
    <section v-else-if="loaded && !error && !filtered.length" class="plugins-empty">
      <h2>{{ installedItems.length ? "没有匹配的插件" : "还没有安装插件" }}</h2>
      <template v-if="hasFilters"><p>没有符合当前名称、运行状态、扩展用途和页面位置的插件。</p><UiButton variant="secondary" @click="clearFilters">清除筛选</UiButton></template>
      <template v-else><p>从插件市场选择扩展，或导入发布者提供的签名 .zbplugin 文件。</p><p>离线导入不需要连接市场，安装后默认停用。</p></template>
    </section>
    <div class="plugin-grid">
      <article v-for="plugin in filtered" :key="plugin.id" class="plugin-card">
        <div class="plugin-card-top">
          <div class="plugin-monogram">{{ plugin.name.slice(0, 1) }}</div>
          <span class="plugin-status" :class="plugin.state">{{
            pluginStateLabel(plugin.state)
          }}</span>
        </div>
        <h2><RouterLink v-overflow-title="plugin.name" class="entity-title-link" :to="pluginDetailPath(plugin.id)">{{ plugin.name }}</RouterLink></h2>
        <p class="plugin-id">{{ plugin.id }} · v{{ plugin.version }}</p>
        <p v-if="plugin.manifest.description"><TableText :value="plugin.manifest.description" /></p>
        <p>{{ pluginBusinessLabel(plugin) }}</p>
        <p v-if="!plugin.admission?.accepted">宿主校验未通过，请查看详情。</p>
        <div class="plugin-tags">
          <span v-for="s in plugin.manifest.surfaces" :key="s">{{
            surfaceLabel(s)
          }}</span
          ><span>{{
            plugin.manifest.components.server ? "包含服务端组件" : "页面扩展"
          }}</span>
        </div>
        <p v-if="plugin.last_error" class="plugins-error">
          {{ plugin.last_error }}
        </p>
        <div class="plugin-card-actions">
          <RouterLink class="plugin-text-link" :to="`/admin/plugin-market/${encodeURIComponent(plugin.id)}`">检查更新</RouterLink>
          <UiButton
            v-if="plugin.enabled"
            variant="secondary"
            :disabled="busy"
            @click="act(plugin, 'disable')"
            >停用</UiButton
          ><UiButton
            v-else-if="plugin.state !== 'uninstalled'"
            :disabled="busy || !plugin.compatibility.compatible || !canPluginRun(plugin)"
            @click="act(plugin, 'enable')"
            >启用</UiButton
          >
          <RouterLink v-if="hasPluginConfig(plugin) && plugin.compatibility.compatible" class="plugin-text-link" :to="`${pluginDetailPath(plugin.id)}/configuration`">配置</RouterLink>
        </div>
      </article>
    </div>
    <PluginImportDialog :open="importOpen" @close="importOpen = false" @imported="imported" />
  </div>
</template>
<script setup lang="ts">
import PageHeader from '../components/PageHeader.vue'
import PageRefreshButton from '../components/PageRefreshButton.vue'
import TableText from '../components/TableText.vue'
import { vOverflowTitle } from '../directives/overflowTitle'
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AdminPageNavigation from '../components/AdminPageNavigation.vue'
import WorkbenchFilterBar from '../components/WorkbenchFilterBar.vue'
import WorkbenchFilterInput from '../components/WorkbenchFilterInput.vue'
import WorkbenchFilterSelect from '../components/WorkbenchFilterSelect.vue'
import TransientFeedback from '../components/TransientFeedback.vue'
import UiButton from '../components/UiButton.vue'
import PluginImportDialog from '../plugins/PluginImportDialog.vue'
import { useRemoteResource } from '../composables/useRemoteResource'
import { usePluginActions, pluginDetailPath, hasPluginConfig, canPluginRun } from '../plugins/usePluginManagement'
import { fetchPlugins, surfaceLabel, pluginStateLabel, pluginBusinessLabel, type Plugin, type Surface } from '../api/plugins'
import '../styles/plugins.css'
const router = useRouter(), route = useRoute()
const { data: items, loading, loaded, error, load } = useRemoteResource<Plugin[]>({
  initial: () => [], fetch: ({ signal }) => fetchPlugins(signal), errorMessage: '无法读取插件列表，请重试。',
})
const { busy, error: actionError, message, act } = usePluginActions(load)
const importOpen = ref(false)
const surfaceOptions = [{ label: '所有页面位置', value: '' }, { label: '公开前台', value: 'public' }, { label: '用户前台', value: 'account' }, { label: '管理后台', value: 'admin' }]
const query = computed({ get: () => String(route.query.q || ''), set: q => { void router.replace({ query: { ...route.query, q: q || undefined } }) } })
const surface = computed({ get: () => String(route.query.surface || ''), set: surface => { void router.replace({ query: { ...route.query, surface: surface || undefined } }) } })
const stateOptions = [{ label: '全部运行状态', value: '' }, ...['active', 'disabled', 'failed', 'incompatible'].map(value => ({ label: pluginStateLabel(value), value }))]
const businessOptions = [{ label: '全部扩展用途', value: '' }, ...['第三方登录与注册', '服务扩展', '页面扩展'].map(value => ({ label: value, value }))]
const state = computed({ get: () => String(route.query.state || ''), set: state => { void router.replace({ query: { ...route.query, state: state || undefined } }) } })
const business = computed({ get: () => String(route.query.business || ''), set: business => { void router.replace({ query: { ...route.query, business: business || undefined } }) } })
const activeFilterCount = computed(() => [query.value, surface.value, state.value, business.value].filter(Boolean).length)
const hasFilters = computed(() => Boolean(query.value || surface.value || state.value || business.value))
function clearFilters() { const { q, surface, state, business, ...rest } = route.query; void router.replace({ query: rest }) }
const installedItems = computed(() => items.value.filter(p => p.state !== 'uninstalled'))
const filtered = computed(() => installedItems.value.filter(p => `${p.name} ${p.id}`.toLowerCase().includes(query.value.trim().toLowerCase()) && (!surface.value || p.manifest.surfaces.includes(surface.value as Surface)) && (!state.value || p.state === state.value) && (!business.value || pluginBusinessLabel(p) === business.value)))
function imported(plugin: Plugin) {
  importOpen.value = false
  void router.push({ path: pluginDetailPath(plugin.id), query: { imported: '1' } })
}
onMounted(load)
</script>
