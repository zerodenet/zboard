<template>
  <ModalDialog :open="open" :title="marketId ? '在线安装插件' : '离线导入插件'" description="先查看插件来源和所需能力，再确认导入。" size="lg" :busy="busy" @close="$emit('close')">
    <div class="plugin-import-content">
      <PageAlert v-if="error" tone="danger">{{ error }}</PageAlert>
      <UiFileUpload v-if="!marketId" choose-label="选择插件包" accept=".zbplugin" :max-file-size="32 * 1024 * 1024" :disabled="busy" @select="select" />
      <div v-if="file" class="plugin-import-file" role="status" aria-live="polite">
        <span class="plugin-import-file-icon"><UiIcon name="plans" /></span>
        <span class="plugin-import-file-identity">
          <strong v-overflow-title="file.name">{{ file.name }}</strong>
          <small>已选择的 .zbplugin 安装包</small>
        </span>
        <span class="plugin-import-file-size">{{ formatCompactBytes(file.size) }}</span>
      </div>
      <p v-else-if="!marketId">支持 .zbplugin 文件，最大 32 MiB。</p>
      <p v-if="marketId && busy && !preview" role="status">正在下载并校验安装包…</p>
      <details v-if="!marketId && !preview"><summary>旧版插件包兼容选项</summary><label>发布者公钥（.pub 文件内容）<input v-model="publicKey" :disabled="busy" autocomplete="off" placeholder="仅旧包未附带公钥时需要" /></label></details>
      <div v-if="preview" class="plugin-import-preview">
        <strong>{{ preview.manifest.name }} · v{{ preview.manifest.version }}</strong>
        <p>插件：{{ preview.manifest.id }} · 发布者：{{ preview.publisher }}</p>
        <p>{{ preview.manifest.description }}</p>
        <p>使用范围：{{ preview.manifest.surfaces.map(surfaceLabel).join('、') || '后台服务' }}</p>
        <PageAlert v-if="addedCapabilities.length || addedSurfaces.length" tone="warning">
          <p v-if="addedCapabilities.length">新增权限包括 {{ addedCapabilities.map(capabilityLabel).join('、') }}</p>
          <p v-if="addedSurfaces.length">新增使用范围包括 {{ addedSurfaces.map(surfaceLabel).join('、') }}</p>
        </PageAlert>
        <p>所需能力：{{ preview.manifest.capabilities.map(capabilityLabel).join('、') }}</p>
        <p class="plugin-key-fingerprint">安装包摘要：{{ preview.digest }}</p>
        <p class="plugin-key-fingerprint">签名指纹：{{ preview.fingerprint }}</p>
        <PageAlert v-if="!preview.compatibility.compatible" tone="danger">{{ preview.compatibility.reason }}</PageAlert>
        <PageAlert v-else-if="!preview.trusted" tone="warning">首次安装此来源。签名有效，但发布者身份尚未经本站确认。确认来源后，仅为此插件保存信任。</PageAlert>
        <p v-else>签名来源已受信任。</p>
        <PageAlert v-if="preview.publisher_migration" tone="warning">
          <strong>同签名密钥的发布者迁移</strong>
          <p class="plugin-key-fingerprint">{{ preview.publisher_migration.from_publisher }} → {{ preview.publisher_migration.to_publisher }}</p>
          <p>{{ preview.publisher_migration.previous_state === 'uninstalled' ? '将重装已卸载的插件，保持停用。' : '将更新当前安装，保留原启停状态。' }} 配置、私有数据及历史业务记录继续保留，插件身份与签名密钥不变。</p>
          <p>失败保留原安装和数据，可重新检查安装包后重试。不提供旧包回滚；恢复其他版本须重新导入，仍需通过数据兼容性检查。</p>
          <label><input v-model="migratePublisher" type="checkbox" :disabled="busy" /> 我已核对签名指纹，确认迁移此插件的发布者并保留数据</label>
        </PageAlert>
        <PageAlert v-if="preview.compatibility.warning" tone="warning">{{ preview.compatibility.warning }}</PageAlert>
        <label v-if="!preview.trusted"><input v-model="trust" type="checkbox" :disabled="busy" /> 我已确认来源，信任此插件的签名密钥</label>
      </div>
      <p>新安装保持停用，配置后即可启用。升级自动迁移数据并保留原启停状态，失败时保留原版本和数据。</p>
    </div>
    <template #footer>
      <UiButton variant="secondary" :disabled="busy" @click="$emit('close')">取消</UiButton>
      <UiButton :disabled="(!file && !marketId) || busy || (!!preview && (!preview.compatibility.compatible || (!preview.trusted && !trust) || (!!preview.publisher_migration && !migratePublisher)))" :loading="busy" @click="submit">{{ preview ? (marketId ? '确认安装' : '确认导入') : '查看插件' }}</UiButton>
    </template>
  </ModalDialog>
</template>
<script setup lang="ts">
import { vOverflowTitle } from '../directives/overflowTitle'
import { computed, onScopeDispose, ref, watch } from 'vue'
import ModalDialog from '../components/ModalDialog.vue'
import UiFileUpload from '../components/UiFileUpload.vue'
import UiButton from '../components/UiButton.vue'
import UiIcon from '../components/UiIcon.vue'
import PageAlert from '../components/PageAlert.vue'
import { importPlugin, previewPlugin, previewMarketPlugin, confirmMarketPlugin, capabilityLabel, surfaceLabel, type ImportPreview, type Plugin } from '../api/plugins'
import { formatCompactBytes } from '../utils/format'
const props = defineProps<{ open: boolean; marketId?: string; marketVersion?: string; previousCapabilities?: string[]; previousSurfaces?: string[] }>()
const emit = defineEmits<{ close: []; imported: [plugin: Plugin] }>()
const file = ref<File | null>(null), error = ref(''), busy = ref(false)
const preview = ref<ImportPreview | null>(null), publicKey = ref(''), trust = ref(false), migratePublisher = ref(false)
const addedCapabilities = computed(() => preview.value?.manifest.capabilities.filter(value => props.previousCapabilities && !props.previousCapabilities.includes(value)) ?? [])
const addedSurfaces = computed(() => preview.value?.manifest.surfaces.filter(value => props.previousSurfaces && !props.previousSurfaces.includes(value)) ?? [])
let generation = 0
let controller: AbortController | undefined
onScopeDispose(() => { generation++; controller?.abort() })
watch(() => [props.open, props.marketId, props.marketVersion], () => {
  generation++; controller?.abort(); busy.value = false
  file.value = null; error.value = ''; preview.value = null; publicKey.value = ''; trust.value = false; migratePublisher.value = false
  if (props.open && props.marketId) void submit()
}, { immediate: true })
function select(files: File[]) {
  const chosen = files[0]
  error.value = ''; file.value = null; preview.value = null; trust.value = false; migratePublisher.value = false
  if (!chosen) return
  if (!chosen.name.toLowerCase().endsWith('.zbplugin') || chosen.size > 32 * 1024 * 1024) {
    error.value = '请选择不超过 32 MiB 的 .zbplugin 文件。'; return
  }
  file.value = chosen
}
async function submit() {
  if ((!file.value && !props.marketId) || busy.value) return
  const request = generation
  controller = new AbortController()
  busy.value = true; error.value = ''
  try {
    if (!preview.value) { const result = props.marketId ? await previewMarketPlugin(props.marketId, props.marketVersion || '', controller.signal) : await previewPlugin(file.value!, publicKey.value); if (request === generation) preview.value = result; return }
    if (!preview.value.compatibility.compatible || (!preview.value.trusted && !trust.value) || (preview.value.publisher_migration && !migratePublisher.value)) return
    const consent: [boolean?] = preview.value.publisher_migration ? [migratePublisher.value] : []
    const plugin = props.marketId ? await confirmMarketPlugin(props.marketId, props.marketVersion || '', preview.value, trust.value, ...consent) : await importPlugin(file.value!, preview.value, trust.value, ...consent); if (request === generation) emit('imported', plugin)
  }
  catch (cause: any) { if (request === generation) {
    error.value = cause?.response?.data?.message || '导入失败，请检查插件包和发布者签名后重试。'
    if (cause?.response?.status === 409) { preview.value = null; trust.value = false; migratePublisher.value = false; error.value = '插件状态或安装包已变化，请重新查看安装包并确认。' }
  } }
  finally { if (request === generation) busy.value = false }
}
</script>

<style scoped>
.plugin-key-fingerprint { overflow-wrap: anywhere; font-family: monospace; }
.plugin-import-preview { display: grid; gap: .5rem; }
details label { display: grid; gap: .5rem; margin-top: .75rem; }
.plugin-import-file { display: grid; grid-template-columns: 38px minmax(0, 1fr) auto; align-items: center; gap: 12px; min-width: 0; padding: 13px 14px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface-soft); }
.plugin-import-file-icon { width: 38px; height: 38px; display: grid; place-items: center; border-radius: 9px; color: var(--primary); background: var(--primary-soft); font-size: 18px; }
.plugin-import-file-identity { display: grid; gap: 4px; min-width: 0; }
.plugin-import-file-identity strong { overflow: hidden; font-family: var(--font-mono); font-size: 12px; text-overflow: ellipsis; white-space: nowrap; }
.plugin-import-file-identity small, .plugin-import-file-size { color: var(--muted); font-size: 11px; }
.plugin-import-file-size { white-space: nowrap; font-variant-numeric: tabular-nums; }
@media(max-width:560px) { .plugin-import-file { grid-template-columns: 34px minmax(0, 1fr); } .plugin-import-file-icon { width: 34px; height: 34px; } .plugin-import-file-size { grid-column: 2; } }
</style>
