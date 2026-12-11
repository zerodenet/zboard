<template>
  <div class="workbench-stripe-filters" role="group" :aria-label="label">
    <slot />
    <span v-if="activeCount > 0" class="workbench-filter-active-count" :aria-label="`已启用 ${activeCount} 项筛选`">{{ activeCount }} 项</span>
    <button
      v-if="active"
      class="workbench-filter-clear-all"
      type="button"
      :disabled="loading"
      @click="$emit('clear')"
    >
      <UiIcon name="close" />
      <slot name="clear-label">清除筛选</slot>
    </button>
    <slot name="trailing" />
    <button v-if="$slots.advanced" class="workbench-filter-advanced-toggle" type="button" :aria-expanded="advancedOpen" :aria-controls="advancedID" @click="advancedOpen = !advancedOpen">
      <UiIcon name="filter" /><span>{{ advancedOpen ? '收起更多筛选' : '更多筛选' }}</span><span v-if="advancedCount" class="workbench-filter-badge">{{ advancedCount }}</span><span v-if="advancedCount" class="sr-only">（{{ advancedCount }} 项）</span>
    </button>
    <div v-if="$slots.advanced && advancedOpen" :id="advancedID" class="advanced-filter-panel" role="group" aria-label="更多筛选条件"><slot name="advanced" /></div>
  </div>
</template>

<script setup lang="ts">
import { ref, useId, watch } from 'vue'
import UiIcon from './UiIcon.vue'

const props = withDefaults(defineProps<{
  active?: boolean
  loading?: boolean
  label?: string
  advancedCount?: number
  activeCount?: number
}>(), {
  active: false,
  loading: false,
  label: '列表筛选',
  activeCount: 0,
  advancedCount: 0,
})

defineEmits<{ clear: [] }>()
const advancedID = `advanced-filters-${useId()}`
const advancedOpen = ref(props.advancedCount > 0)
watch(() => props.advancedCount, count => { if (count > 0) advancedOpen.value = true })
</script>

<style scoped>
.advanced-filter-panel { flex: 1 0 100%; display: flex; flex-wrap: wrap; align-items: center; gap: 7px; margin-top: 2px; padding-top: 10px; border-top: 1px dashed var(--border); }
.workbench-filter-active-count { display: inline-flex; align-items: center; padding: 2px 7px; border-radius: 999px; color: var(--primary-strong); background: var(--primary-soft); font-size: 11px; font-weight: 600; font-variant-numeric: tabular-nums; }
.workbench-filter-advanced-toggle {
  min-height: 30px; display: inline-flex; align-items: center; gap: 6px; padding: 4px 10px;
  border: 1px solid var(--border); border-radius: 7px; color: var(--text-secondary); background: var(--surface-subtle);
  font-size: 12px; font-weight: 500; line-height: 1.25; white-space: nowrap; cursor: pointer;
  transition: border-color .15s ease, background-color .15s ease, color .15s ease;
}
.workbench-filter-advanced-toggle:hover { border-color: var(--input-hover); color: var(--foreground); background: var(--card); }
.workbench-filter-advanced-toggle[aria-expanded='true'] { border-color: var(--primary-border); color: var(--primary-strong); background: var(--primary-soft); }
.workbench-filter-advanced-toggle:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; }
.workbench-filter-advanced-toggle :deep(.ui-icon) { width: 13px; height: 13px; color: currentColor; }
.workbench-filter-badge { min-width: 17px; height: 17px; display: inline-grid; place-items: center; padding: 0 4px; border-radius: 999px; color: var(--primary-foreground); background: var(--primary); font-size: 10px; font-weight: 600; font-variant-numeric: tabular-nums; }
.workbench-filter-clear-all {
  min-height: 30px; display: inline-flex; align-items: center; gap: 5px; padding: 4px 8px;
  border: 0; border-radius: 7px; color: var(--muted-foreground); background: transparent;
  font-size: 12px; font-weight: 500; cursor: pointer;
  transition: background-color .15s ease, color .15s ease;
}
.workbench-filter-clear-all:hover { color: var(--danger); background: var(--danger-soft); }
.workbench-filter-clear-all:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; }
.workbench-filter-clear-all :deep(.ui-icon) { width: 12px; height: 12px; }
</style>
