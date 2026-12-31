<template>
  <form novalidate class="workbench-inline-number" :class="{ active }" role="search" :aria-label="label" @submit.prevent="apply()">
    <span class="workbench-inline-number-prefix" aria-hidden="true">{{ label }}</span>
    <UiNumberInput v-model="draft" v-bind="$attrs" :aria-label="label" :placeholder="placeholder || `输入${label}`" @keydown.esc="clear" />
    <span v-if="active" class="sr-only">{{ displayValue }}</span>
    <button v-if="active || (!Object.is(draft, emptyValue) && draft !== null)" type="button" class="workbench-inline-number-clear" :aria-label="`清除${label}筛选`" @click="clear"><UiIcon name="close" /></button>
  </form>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import UiIcon from './UiIcon.vue'
import UiNumberInput from './UiNumberInput.vue'

defineOptions({ inheritAttrs: false })

const props = withDefaults(defineProps<{
  label: string
  placeholder?: string
  valuePrefix?: string
  emptyValue?: number | null
}>(), {
  placeholder: '',
  valuePrefix: '',
  emptyValue: 0,
})

const model = defineModel<number | null>({ default: null })
const draft = ref<number | null>(model.value)
const emit = defineEmits<{ apply: [] }>()
const active = computed(() => !Object.is(model.value, props.emptyValue))
const displayValue = computed(() => active.value ? `${props.valuePrefix}${model.value}` : '')

watch(model, value => {
  draft.value = value
})

async function apply() {
  model.value = draft.value
  await nextTick()
  emit('apply')
}

async function clear() {
  model.value = props.emptyValue
  draft.value = props.emptyValue
  await nextTick()
  emit('apply')
}
</script>

<style scoped>
.workbench-inline-number {
  position: relative;
  display: inline-flex;
  align-items: center;
  flex: 0 1 180px;
  min-width: 142px;
  max-width: 210px;
  height: 32px;
  border: 1px dashed var(--border);
  border-radius: 999px;
  background: var(--card);
  transition: border-color .14s ease, background-color .14s ease;
}
.workbench-inline-number:hover {
  border-color: var(--input-hover);
  background: var(--surface-subtle);
}
.workbench-inline-number.active {
  border-style: dashed;
  border-color: var(--primary-border);
  background: var(--primary-soft);
}
.workbench-inline-number:focus-within {
  border-style: dashed;
  border-color: var(--primary);
  background: var(--card);
  box-shadow: 0 0 0 3px var(--focus-ring);
}
.workbench-inline-number-prefix {
  flex: none;
  padding: 0 7px 0 12px;
  border-right: 1px dashed var(--line-dashed);
  color: var(--text-body);
  font-size: 12px;
  font-weight: 500;
  line-height: 18px;
  white-space: nowrap;
}
.workbench-inline-number.active .workbench-inline-number-prefix {
  border-right-color: var(--primary-border);
  color: var(--primary-strong);
}
.workbench-inline-number :deep(.ui-number-field),
.workbench-inline-number :deep(.ui-input) {
  min-height: 30px;
  height: 30px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  box-shadow: none;
  padding: 0 24px 0 8px;
  font-size: 12px;
}
.workbench-inline-number-clear {
  position: absolute;
  right: 5px;
  width: 20px;
  height: 20px;
  display: inline-grid;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: 999px;
  color: var(--muted-foreground);
  background: transparent;
  cursor: pointer;
}
.workbench-inline-number-clear:hover { color: var(--foreground); background: var(--muted-surface); }
.workbench-inline-number-clear .ui-icon { width: 11px; height: 11px; }
</style>
