<template>
  <div class="unified-service-lookup" role="group" tabindex="-1">
    <div class="lookup-toolbar">
      <div class="lookup-search">
        <UiIcon name="search" />
        <UiInput v-model.trim="search" placeholder="搜索协议服务名称、地址或节点" aria-label="搜索协议服务" maxlength="100" />
      </div>
      <UiTabs v-model="kindFilter" :items="kindItems" label="服务类型筛选" />
    </div>

    <p v-if="error" class="lookup-error" role="alert"><UiIcon name="alert" />{{ error }}</p>

    <div class="lookup-scope">
      <span aria-live="polite">{{ loading ? '正在搜索…' : `${resultTotal} 个可选协议服务` }}</span>
      <div class="lookup-scope-actions">
        <UiButton variant="ghost" size="sm" type="button" :disabled="loading || !results.length" @click="invertPage">本页反选</UiButton>
        <UiButton variant="secondary" size="sm" type="button" :disabled="loading || !results.length" @click="selectPage(true)"><UiIcon name="plus" />全选本页</UiButton>
        <UiButton variant="ghost" size="sm" type="button" :disabled="loading || !results.length" @click="selectPage(false)"><UiIcon name="minus" />取消本页</UiButton>
      </div>
    </div>

    <div class="lookup-results" :aria-busy="loading">
      <label
        v-for="item in results"
        :key="serviceKey(item)"
        :class="{ selected: isSelected(item) }"
      >
        <UiCheckbox
          :disabled="loading"
          :model-value="isSelected(item)"
          @update:model-value="toggleItem(item, Boolean($event))"
        />
        <span>
          <strong>
            <StatusBadge :tone="item.service_kind === 'forward' ? 'info' : 'neutral'">
              {{ item.service_kind === 'forward' ? '前置' : '直连' }}
            </StatusBadge>
            {{ item.name }}
          </strong>
          <small>{{ serviceLocation(item) }} · {{ (item.protocol || '').toUpperCase() }} · {{ item.address }}:{{ item.public_port || item.port }}</small>
        </span>
        <em>{{ formatMultiplier(item.multiplier_milli) }}×</em>
      </label>
      <p v-if="!loading && !results.length" class="lookup-empty">{{ search ? '没有匹配的可用协议服务。' : '暂无可用协议服务。' }}</p>
      <p v-if="loading" class="lookup-empty">加载中…</p>
    </div>

    <TablePager
      v-if="resultTotal > resultLimit"
      :total="resultTotal"
      :offset="resultOffset"
      :limit="resultLimit"
      :loading="loading"
      @change="changeResultPage"
    />

    <section class="lookup-selected">
      <header>
        <strong>已选 {{ totalSelected }} 个协议服务</strong>
        <span class="muted">直连 {{ endpointIds.length }} · 前置 {{ entryIds.length }}</span>
      </header>
      <div v-if="totalSelected" class="selection-chips">
        <span v-for="chip in visibleChips" :key="chip.key">
          <em class="chip-kind">{{ chip.kind === 'forward' ? '前置' : '直连' }}</em>
          {{ chip.label }}
          <UiButton
            variant="ghost"
            size="sm"
            icon
            type="button"
            :aria-label="`移除${chip.kind === 'forward' ? '前置' : '直连'}服务 ${chip.id}`"
            @click="removeSelected(chip.kind, chip.id)"
          >
            <UiIcon name="close" />
          </UiButton>
        </span>
      </div>
      <p v-else>请从上方搜索结果中选择需要交付的协议服务（支持直连协议与前置转发统一分配）。</p>
      <nav v-if="selectedPageCount > 1" class="selected-pagination" aria-label="已选协议服务分页">
        <span aria-live="polite">第 {{ selectedStart + 1 }}–{{ selectedEnd }} 项，共 {{ totalSelected }} 项</span>
        <div>
          <UiButton variant="ghost" size="sm" type="button" :disabled="selectedPage <= 1" @click="changeSelectedPage(-1)">上一页</UiButton>
          <UiButton variant="ghost" size="sm" type="button" :disabled="selectedPage >= selectedPageCount" @click="changeSelectedPage(1)">下一页</UiButton>
        </div>
      </nav>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { fetchProtocolEndpointsPage, type ProtocolEndpointListItem } from '../api/client'
import StatusBadge from './StatusBadge.vue'
import TablePager from './TablePager.vue'
import UiButton from './UiButton.vue'
import UiCheckbox from './UiCheckbox.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import UiTabs from './UiTabs.vue'

const props = defineProps<{
  endpointIds: number[]
  entryIds: number[]
}>()

const emit = defineEmits<{
  'update:endpointIds': [value: number[]]
  'update:entryIds': [value: number[]]
}>()

const kindItems = [
  { value: 'all', label: '全部服务' },
  { value: 'listener', label: '直连协议' },
  { value: 'forward', label: '前置转发' },
]
const kindFilter = ref<'all' | 'listener' | 'forward'>('all')
const search = ref('')
const resultOffset = ref(0)
const resultLimit = ref(25)
const loading = ref(false)
const error = ref('')
const results = ref<ProtocolEndpointListItem[]>([])
const resultTotal = ref(0)
const known = ref<Record<string, ProtocolEndpointListItem>>({})

const endpointSet = computed(() => new Set(props.endpointIds))
const entrySet = computed(() => new Set(props.entryIds))
const totalSelected = computed(() => props.endpointIds.length + props.entryIds.length)

const selectedPage = ref(1)
const selectedPageSize = 50
const selectedPageCount = computed(() => Math.max(1, Math.ceil(totalSelected.value / selectedPageSize)))
const selectedStart = computed(() => (selectedPage.value - 1) * selectedPageSize)
const selectedEnd = computed(() => Math.min(totalSelected.value, selectedStart.value + selectedPageSize))

const allChips = computed(() => {
  const chips: Array<{ key: string; kind: 'listener' | 'forward'; id: number; label: string }> = []
  for (const id of props.endpointIds) {
    const key = `listener:${id}`
    const item = known.value[key]
    chips.push({ key, kind: 'listener', id, label: item ? `${serviceLocation(item)} / ${item.name}` : `协议 #${id}` })
  }
  for (const id of props.entryIds) {
    const key = `forward:${id}`
    const item = known.value[key]
    chips.push({ key, kind: 'forward', id, label: item ? `${serviceLocation(item)} / ${item.name}` : `前置 #${id}` })
  }
  return chips
})
const visibleChips = computed(() => allChips.value.slice(selectedStart.value, selectedEnd.value))

let sequence = 0
let timer: number | undefined
let resultController: AbortController | null = null
let hydrateController: AbortController | null = null

function serviceKey(item: ProtocolEndpointListItem) {
  return `${item.service_kind === 'forward' ? 'forward' : 'listener'}:${item.id}`
}

function isSelected(item: ProtocolEndpointListItem) {
  return item.service_kind === 'forward' ? entrySet.value.has(item.id) : endpointSet.value.has(item.id)
}

function remember(items: ProtocolEndpointListItem[]) {
  const next = { ...known.value }
  for (const item of items) next[serviceKey(item)] = item
  known.value = next
}

function serviceLocation(item: ProtocolEndpointListItem) {
  if (item.forward) {
    return `${item.forward.deployment_mode === 'external' ? '外部转发' : item.forward.node_name} → ${item.forward.endpoint_name}`
  }
  return item.node_name || `服务器 #${item.node_id}`
}

function formatMultiplier(value: number) {
  return (Number(value || 1000) / 1000).toLocaleString('zh-CN', { maximumFractionDigits: 3 })
}

function toggleItem(item: ProtocolEndpointListItem, checked: boolean) {
  if (item.service_kind === 'forward') {
    const next = new Set(props.entryIds)
    if (checked) next.add(item.id)
    else next.delete(item.id)
    emit('update:entryIds', [...next])
  } else {
    const next = new Set(props.endpointIds)
    if (checked) next.add(item.id)
    else next.delete(item.id)
    emit('update:endpointIds', [...next])
  }
}

function removeSelected(kind: 'listener' | 'forward', id: number) {
  if (kind === 'forward') {
    emit('update:entryIds', props.entryIds.filter(item => item !== id))
  } else {
    emit('update:endpointIds', props.endpointIds.filter(item => item !== id))
  }
}

function invertPage() {
  const nextEndpoints = new Set(props.endpointIds)
  const nextEntries = new Set(props.entryIds)
  for (const item of results.value) {
    const target = item.service_kind === 'forward' ? nextEntries : nextEndpoints
    if (!target.delete(item.id)) target.add(item.id)
  }
  emit('update:endpointIds', [...nextEndpoints])
  emit('update:entryIds', [...nextEntries])
}

function selectPage(selected: boolean) {
  const nextEndpoints = new Set(props.endpointIds)
  const nextEntries = new Set(props.entryIds)
  for (const item of results.value) {
    const target = item.service_kind === 'forward' ? nextEntries : nextEndpoints
    if (selected) target.add(item.id)
    else target.delete(item.id)
  }
  emit('update:endpointIds', [...nextEndpoints])
  emit('update:entryIds', [...nextEntries])
}

function changeSelectedPage(delta: number) {
  selectedPage.value = Math.min(selectedPageCount.value, Math.max(1, selectedPage.value + delta))
}

async function changeResultPage(page: { offset: number; limit: number }) {
  resultOffset.value = page.offset
  resultLimit.value = page.limit
  await loadResults()
}

async function loadResults() {
  resultController?.abort()
  resultController = new AbortController()
  const controller = resultController
  const current = ++sequence
  loading.value = true
  error.value = ''
  try {
    const page = await fetchProtocolEndpointsPage(
      {
        serviceKind: kindFilter.value,
        q: search.value || undefined,
        active: true,
        limit: resultLimit.value,
        ...(resultOffset.value ? { offset: resultOffset.value } : {}),
      },
      { signal: controller.signal },
    )
    if (current !== sequence || controller.signal.aborted) return
    results.value = page.items
    resultTotal.value = page.total
    remember(page.items)
  } catch (cause: any) {
    if (current !== sequence || controller.signal.aborted) return
    error.value = cause?.response?.data?.message || '协议服务搜索失败。'
    results.value = []
    resultTotal.value = 0
  } finally {
    if (current === sequence) loading.value = false
  }
}

async function hydrateSelected() {
  hydrateController?.abort()
  hydrateController = new AbortController()
  const controller = hydrateController
  const missingEndpoints = props.endpointIds.filter(id => !known.value[`listener:${id}`]).slice(0, selectedPageSize)
  const missingEntries = props.entryIds.filter(id => !known.value[`forward:${id}`]).slice(0, selectedPageSize)
  const tasks: Promise<void>[] = []
  if (missingEndpoints.length) {
    tasks.push(
      fetchProtocolEndpointsPage({ serviceKind: 'listener', ids: missingEndpoints, limit: selectedPageSize }, { signal: controller.signal })
        .then(page => { if (!controller.signal.aborted) remember(page.items) })
        .catch(() => {}),
    )
  }
  if (missingEntries.length) {
    tasks.push(
      fetchProtocolEndpointsPage({ serviceKind: 'forward', ids: missingEntries, limit: selectedPageSize }, { signal: controller.signal })
        .then(page => { if (!controller.signal.aborted) remember(page.items) })
        .catch(() => {}),
    )
  }
  if (tasks.length) await Promise.all(tasks)
}

watch(search, () => {
  resultOffset.value = 0
  resultController?.abort()
  sequence++
  loading.value = true
  window.clearTimeout(timer)
  timer = window.setTimeout(loadResults, 250)
})
watch(kindFilter, () => {
  resultOffset.value = 0
  void loadResults()
})
watch(() => [props.endpointIds.slice(), props.entryIds.slice()], () => {
  if (selectedPage.value > selectedPageCount.value) selectedPage.value = selectedPageCount.value
  void hydrateSelected()
})
watch(selectedPage, () => void hydrateSelected())

onMounted(async () => { await Promise.all([loadResults(), hydrateSelected()]) })
onBeforeUnmount(() => {
  window.clearTimeout(timer)
  resultController?.abort()
  hydrateController?.abort()
})
</script>

<style scoped>
.unified-service-lookup { display: grid; gap: 10px; }
.lookup-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.lookup-search { flex: 1; min-width: 220px; display: flex; align-items: center; gap: 8px; padding: 0 11px; border: 1px solid var(--line-strong); border-radius: 9px; background: var(--surface); color: var(--muted); }
.lookup-search:focus-within { border-color: var(--focus-border); box-shadow: 0 0 0 3px var(--primary-soft); }
.lookup-search :deep(input) { min-height: 38px; padding-inline: 0; border: 0; box-shadow: none; }
.lookup-scope { display: flex; align-items: center; justify-content: space-between; gap: 10px; color: var(--muted); font-size: 12px; }
.lookup-scope-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 6px; }
.lookup-results { min-height: 76px; max-height: 340px; overflow-y: auto; border: 1px solid var(--line); border-radius: 9px; background: var(--surface); }
.lookup-results > label { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; align-items: center; gap: 9px; padding: 10px 12px; cursor: pointer; }
.lookup-results > label + label { border-top: 1px solid var(--line); }
.lookup-results > label:hover, .lookup-results > label.selected { background: var(--primary-soft); }
.lookup-results strong { display: flex; align-items: center; gap: 6px; font-size: 13px; }
.lookup-results small { display: block; margin-top: 2px; color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.lookup-results em { color: var(--primary); font-size: 12px; font-style: normal; font-weight: 600; }
.lookup-empty { margin: 0; padding: 18px; color: var(--muted); text-align: center; font-size: 12px; }
.lookup-error { display: flex; align-items: center; gap: 6px; margin: 0; color: var(--danger); font-size: 12px; }
.lookup-selected { display: grid; gap: 8px; padding: 11px; border: 1px solid var(--line); border-radius: 9px; background: var(--surface-soft); }
.lookup-selected header { display: flex; justify-content: space-between; align-items: center; gap: 10px; }
.lookup-selected strong { font-size: 12px; }
.lookup-selected > p, .muted { margin: 0; color: var(--muted); font-size: 12px; }
.selection-chips { display: flex; flex-wrap: wrap; gap: 6px; }
.selection-chips > span { display: inline-flex; align-items: center; gap: 5px; padding: 4px 7px; border-radius: 7px; color: var(--text-body); background: var(--surface); font-size: 12px; }
.chip-kind { font-style: normal; font-size: 11px; color: var(--muted); }
.selected-pagination { display: flex; align-items: center; justify-content: space-between; gap: 10px; color: var(--muted); font-size: 12px; }
.selected-pagination > div { display: flex; gap: 4px; }
</style>
