<template>
  <div class="pool-selector-field">
    <FormField
      label="共享代理池"
      :name="`${idPrefix}-pool`"
      :error="error || poolsError"
      required
      full
    >
      <template #default="{ controlAttrs }">
        <div class="pool-picker-row">
          <UiSelect
            v-bind="controlAttrs"
            :model-value="poolId"
            :options="poolOptions"
            :disabled="poolsLoading"
            :placeholder="poolsLoading ? '正在加载共享代理池…' : '选择共享代理池'"
            @update:model-value="onPoolChange"
          />
          <router-link class="pool-manage-link" to="/admin/proxy-pools">管理代理池</router-link>
        </div>
      </template>
    </FormField>

    <template v-if="poolId > 0">
      <PageAlert v-if="membersError" tone="danger" title="无法读取代理池成员">{{ membersError }}</PageAlert>
      <PageAlert v-if="selectorError" tone="danger" :title="selectorError" />

      <div class="pool-selector-card">
        <div class="pool-selector-head">
          <strong>出站选路方式</strong>
          <span v-if="membersLoading" class="muted">正在读取池内节点…</span>
          <span v-else-if="catalog" class="muted">
            共 {{ catalog.outbounds.length }} 个节点 · {{ catalog.groups.length }} 个策略组
          </span>
        </div>

        <UiTabs
          :model-value="mode"
          :items="modeItems"
          label="代理池选路方式"
          @update:model-value="onModeChange"
        />

        <div v-if="mode === 'default'" class="pool-selector-summary">
          使用代理池默认出口：
          <strong>{{ catalog?.default_target || '默认目标' }}</strong>
        </div>

        <div v-else-if="mode === 'target'" class="pool-selector-grid">
          <FormField
            label="目标节点或策略组"
            :name="`${idPrefix}-target`"
            hint="可直接指定池内任意单个上游节点，或已有策略组。"
            required
            full
          >
            <template #default="{ controlAttrs }">
              <UiSelect
                v-bind="controlAttrs"
                :model-value="targetTag"
                :options="targetOptions"
                :disabled="membersLoading || !targetOptions.length"
                placeholder="选择目标节点或策略组"
                @update:model-value="onTargetChange"
              />
            </template>
          </FormField>
        </div>

        <div v-else class="pool-selector-grid">
          <FormField
            label="包含规则（正则，逗号分隔）"
            :name="`${idPrefix}-include`"
            hint="匹配节点名称，忽略大小写；例如：HK|香港, IPLC"
            full
          >
            <template #default="{ controlAttrs }">
              <UiInput
                v-bind="controlAttrs"
                :model-value="includeInput"
                placeholder="例如：HK|香港, SG"
                @update:model-value="onIncludeInput"
              />
            </template>
          </FormField>

          <FormField
            label="排除规则（正则，逗号分隔）"
            :name="`${idPrefix}-exclude`"
            hint="命中任意排除规则的节点将被过滤；例如：过期, 倍率"
            full
          >
            <template #default="{ controlAttrs }">
              <UiInput
                v-bind="controlAttrs"
                :model-value="excludeInput"
                placeholder="例如：过期, 流量"
                @update:model-value="onExcludeInput"
              />
            </template>
          </FormField>

          <FormField
            label="限定协议类型（可选，逗号分隔）"
            :name="`${idPrefix}-protocols`"
            hint="留空表示不限；例如：shadowsocks, trojan, vless, hysteria2, anytls, tuic, http"
          >
            <template #default="{ controlAttrs }">
              <UiInput
                v-bind="controlAttrs"
                :model-value="protocolsInput"
                placeholder="shadowsocks, trojan"
                @update:model-value="onProtocolsInput"
              />
            </template>
          </FormField>

          <FormField
            label="子组调度策略"
            :name="`${idPrefix}-group-type`"
          >
            <template #default="{ controlAttrs }">
              <UiSelect
                v-bind="controlAttrs"
                :model-value="groupType"
                :options="groupTypeOptions"
                @update:model-value="onGroupTypeChange"
              />
            </template>
          </FormField>

          <FormField
            v-if="groupType !== 'selector'"
            label="测速地址（可选，仅 http://）"
            :name="`${idPrefix}-probe-url`"
            hint="留空使用 Zero 内核默认探针。"
            full
          >
            <template #default="{ controlAttrs }">
              <UiInput
                v-bind="controlAttrs"
                :model-value="probeURL"
                placeholder="http://www.gstatic.com/generate_204"
                @update:model-value="onProbeURLInput"
              />
            </template>
          </FormField>

          <div class="pool-filter-preview">
            <div class="pool-filter-preview-head">
              <StatusBadge :tone="filterPreview.error ? 'danger' : filterPreview.matched.length > 0 ? 'success' : 'warning'">
                {{
                  filterPreview.error
                    ? '规则语法错误'
                    : `匹配 ${filterPreview.matched.length} / ${catalog?.outbounds.length || 0} 个节点`
                }}
              </StatusBadge>
              <span v-if="requireUdp" class="muted">已自动排除不支持 UDP 的节点</span>
            </div>
            <p v-if="filterPreview.error" class="pool-filter-error">{{ filterPreview.error }}</p>
            <div v-else-if="filterPreview.matched.length" class="pool-filter-tags">
              <span v-for="tag in filterPreview.matched.slice(0, 12)" :key="tag" class="pool-node-chip">{{ tag }}</span>
              <span v-if="filterPreview.matched.length > 12" class="muted">等 {{ filterPreview.matched.length }} 个</span>
            </div>
            <p v-else class="muted">当前规则未匹配任何可用节点，发布前请调整规则。</p>
          </div>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import {
  fetchNodeProxyPools,
  fetchNodeProxyPoolMembers,
  type NodeProxyPool,
  type ProxyPoolMemberCatalog,
  type ProxyPoolSelector,
} from '../api/client'
import FormField from './FormField.vue'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import UiInput from './UiInput.vue'
import UiSelect from './UiSelect.vue'
import UiTabs from './UiTabs.vue'

const props = withDefaults(defineProps<{
  poolId: number
  selector: string
  requireUdp?: boolean
  error?: string
  selectorError?: string
  idPrefix?: string
}>(), {
  requireUdp: false,
  error: '',
  selectorError: '',
  idPrefix: 'proxy-pool',
})

const emit = defineEmits<{
  'update:poolId': [value: number]
  'update:selector': [value: string]
}>()

const pools = ref<NodeProxyPool[]>([])
const poolsLoading = ref(false)
const poolsError = ref('')
const catalog = ref<ProxyPoolMemberCatalog | null>(null)
const membersLoading = ref(false)
const membersError = ref('')

const mode = ref<'default' | 'target' | 'filter'>('default')
const targetTag = ref('')
const includeInput = ref('')
const excludeInput = ref('')
const protocolsInput = ref('')
const groupType = ref<'url_test' | 'fallback' | 'selector'>('url_test')
const probeURL = ref('')

const modeItems = [
  { value: 'default', label: '默认出口' },
  { value: 'target', label: '指定节点 / 策略组' },
  { value: 'filter', label: '规则过滤子组' },
]

const groupTypeOptions = [
  { value: 'url_test', label: '自动测速（url_test）' },
  { value: 'fallback', label: '故障转移（fallback）' },
  { value: 'selector', label: '手动选择（selector）' },
]

const poolOptions = computed(() =>
  pools.value.map(pool => ({
    value: pool.id,
    label: pool.subscription_node_count
      ? `${pool.name}（${pool.subscription_node_count} 节点）`
      : pool.name,
  })),
)

const targetOptions = computed(() => {
  if (!catalog.value) return []
  const options: Array<{ value: string; label: string }> = []
  for (const group of catalog.value.groups) {
    options.push({
      value: group.tag,
      label: `[策略组] ${group.tag} (${group.type} · ${group.member_count} 成员)`,
    })
  }
  for (const node of catalog.value.outbounds) {
    const udpHint = props.requireUdp && !node.supports_udp ? ' · 不支持 UDP' : ''
    options.push({
      value: node.tag,
      label: `${node.tag} (${node.protocol || 'outbound'}${udpHint})`,
    })
  }
  if (targetTag.value && !options.some(opt => opt.value === targetTag.value)) {
    options.unshift({ value: targetTag.value, label: `${targetTag.value}（当前配置，池中未找到）` })
  }
  return options
})

function splitList(raw: string): string[] {
  return raw
    .split(/[\n,，]+/)
    .map(item => item.trim())
    .filter(Boolean)
}

const filterPreview = computed(() => {
  const outbounds = catalog.value?.outbounds || []
  const includePatterns = splitList(includeInput.value)
  const excludePatterns = splitList(excludeInput.value)
  const protocols = splitList(protocolsInput.value).map(p => p.toLowerCase())
  const includes: RegExp[] = []
  const excludes: RegExp[] = []
  for (const pattern of includePatterns) {
    try {
      includes.push(new RegExp(pattern, 'i'))
    } catch {
      return { matched: [] as string[], error: `包含规则“${pattern}”不是有效的正则表达式。` }
    }
  }
  for (const pattern of excludePatterns) {
    try {
      excludes.push(new RegExp(pattern, 'i'))
    } catch {
      return { matched: [] as string[], error: `排除规则“${pattern}”不是有效的正则表达式。` }
    }
  }
  const matched: string[] = []
  for (const node of outbounds) {
    if (props.requireUdp && !node.supports_udp) continue
    if (protocols.length && !protocols.includes((node.protocol || '').toLowerCase())) continue
    if (includes.length && !includes.some(re => re.test(node.tag))) continue
    if (excludes.some(re => re.test(node.tag))) continue
    matched.push(node.tag)
  }
  return { matched, error: '' }
})

function parseSelectorProp(raw: string) {
  const trimmed = String(raw || '').trim()
  if (!trimmed || trimmed === '{}') {
    mode.value = 'default'
    targetTag.value = ''
    includeInput.value = ''
    excludeInput.value = ''
    protocolsInput.value = ''
    groupType.value = 'url_test'
    probeURL.value = ''
    return
  }
  try {
    const parsed = JSON.parse(trimmed) as ProxyPoolSelector
    if (parsed.mode === 'target') {
      mode.value = 'target'
      targetTag.value = parsed.target || ''
      return
    }
    if (parsed.mode === 'filter') {
      mode.value = 'filter'
      includeInput.value = (parsed.include_patterns || []).join(', ')
      excludeInput.value = (parsed.exclude_patterns || []).join(', ')
      protocolsInput.value = (parsed.protocols || []).join(', ')
      groupType.value = parsed.group_type === 'fallback' || parsed.group_type === 'selector' ? parsed.group_type : 'url_test'
      probeURL.value = parsed.probe_url || ''
      return
    }
  } catch {
    // fallback to default
  }
  mode.value = 'default'
}

function emitSelector() {
  if (mode.value === 'default') {
    emit('update:selector', '')
    return
  }
  if (mode.value === 'target') {
    const target = targetTag.value.trim()
    emit('update:selector', target ? JSON.stringify({ mode: 'target', target }) : '')
    return
  }
  const payload: ProxyPoolSelector = {
    mode: 'filter',
    group_type: groupType.value,
  }
  const inc = splitList(includeInput.value)
  const exc = splitList(excludeInput.value)
  const protos = splitList(protocolsInput.value).map(p => p.toLowerCase())
  if (inc.length) payload.include_patterns = inc
  if (exc.length) payload.exclude_patterns = exc
  if (protos.length) payload.protocols = protos
  if (groupType.value !== 'selector' && probeURL.value.trim()) {
    payload.probe_url = probeURL.value.trim()
  }
  emit('update:selector', JSON.stringify(payload))
}

function onPoolChange(value: string | number) {
  const nextID = Number(value) || 0
  emit('update:poolId', nextID)
  if (nextID !== props.poolId) {
    mode.value = 'default'
    targetTag.value = ''
    emit('update:selector', '')
  }
}

function onModeChange(value: string) {
  mode.value = (value === 'target' || value === 'filter' ? value : 'default')
  emitSelector()
}

function onTargetChange(value: string | number) {
  targetTag.value = String(value || '')
  emitSelector()
}

function onIncludeInput(value: string | number) {
  includeInput.value = String(value || '')
  emitSelector()
}

function onExcludeInput(value: string | number) {
  excludeInput.value = String(value || '')
  emitSelector()
}

function onProtocolsInput(value: string | number) {
  protocolsInput.value = String(value || '')
  emitSelector()
}

function onGroupTypeChange(value: string | number) {
  const raw = String(value || '')
  groupType.value = raw === 'fallback' || raw === 'selector' ? raw : 'url_test'
  emitSelector()
}

function onProbeURLInput(value: string | number) {
  probeURL.value = String(value || '')
  emitSelector()
}

let membersSeq = 0
async function loadMembers(id: number) {
  const seq = ++membersSeq
  catalog.value = null
  membersError.value = ''
  if (!id) return
  membersLoading.value = true
  try {
    const result = await fetchNodeProxyPoolMembers(id)
    if (seq === membersSeq) catalog.value = result
  } catch (cause: any) {
    if (seq === membersSeq) {
      membersError.value = cause?.response?.data?.message || cause?.message || '无法加载代理池成员列表。'
    }
  } finally {
    if (seq === membersSeq) membersLoading.value = false
  }
}

async function loadPools() {
  poolsLoading.value = true
  poolsError.value = ''
  try {
    pools.value = await fetchNodeProxyPools(0)
  } catch (cause: any) {
    poolsError.value = cause?.response?.data?.message || cause?.message || '无法加载共享代理池列表。'
  } finally {
    poolsLoading.value = false
  }
}

watch(() => props.poolId, id => { void loadMembers(id) }, { immediate: true })
watch(() => props.selector, raw => {
  if (raw !== serializedCurrent()) parseSelectorProp(raw)
}, { immediate: true })

function serializedCurrent(): string {
  if (mode.value === 'default') return ''
  if (mode.value === 'target') return targetTag.value.trim() ? JSON.stringify({ mode: 'target', target: targetTag.value.trim() }) : ''
  const payload: ProxyPoolSelector = { mode: 'filter', group_type: groupType.value }
  const inc = splitList(includeInput.value)
  const exc = splitList(excludeInput.value)
  const protos = splitList(protocolsInput.value).map(p => p.toLowerCase())
  if (inc.length) payload.include_patterns = inc
  if (exc.length) payload.exclude_patterns = exc
  if (protos.length) payload.protocols = protos
  if (groupType.value !== 'selector' && probeURL.value.trim()) payload.probe_url = probeURL.value.trim()
  return JSON.stringify(payload)
}

onMounted(() => { void loadPools() })
</script>

<style scoped>
.pool-selector-field {
  display: grid;
  gap: 12px;
  grid-column: 1 / -1;
}
.pool-picker-row {
  display: flex;
  align-items: center;
  gap: 12px;
}
.pool-picker-row > :first-child {
  flex: 1;
  min-width: 0;
}
.pool-manage-link {
  white-space: nowrap;
  font-size: var(--text-sm, 0.875rem);
  color: var(--accent);
}
.pool-selector-card {
  display: grid;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: var(--surface-subtle, var(--panel));
}
.pool-selector-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.pool-selector-summary {
  font-size: var(--text-sm, 0.875rem);
  color: var(--text-muted);
}
.pool-selector-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.pool-selector-grid :deep(.form-field-full),
.pool-filter-preview {
  grid-column: 1 / -1;
}
.pool-filter-preview {
  display: grid;
  gap: 8px;
  padding-top: 4px;
}
.pool-filter-preview-head {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.pool-filter-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.pool-node-chip {
  padding: 2px 8px;
  border-radius: 999px;
  border: 1px solid var(--line);
  font-size: var(--text-xs, 0.75rem);
  background: var(--surface, transparent);
}
.pool-filter-error {
  color: var(--danger);
  margin: 0;
  font-size: var(--text-sm, 0.875rem);
}
.muted {
  color: var(--text-muted);
  font-size: var(--text-sm, 0.875rem);
  margin: 0;
}
@media (max-width: 640px) {
  .pool-selector-grid {
    grid-template-columns: 1fr;
  }
}
</style>
