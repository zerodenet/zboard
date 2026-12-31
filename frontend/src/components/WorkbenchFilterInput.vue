<template>
  <form novalidate v-if="inline" class="workbench-inline-search" :class="{ 'workbench-inline-search-labeled': showInlinePrefix, active }" role="search" :aria-label="label" @submit.prevent="apply()">
    <span v-if="showInlinePrefix" class="workbench-inline-search-prefix" aria-hidden="true">{{ label }}</span>
    <span v-else class="workbench-inline-search-icon" aria-hidden="true"><UiIcon name="search" /></span>
    <UiInput ref="inlineInputRef" v-model="draft" v-bind="$attrs" type="search" :aria-label="fieldLabel || label" :placeholder="resolvedPlaceholder" @keydown.esc="onInlineEscape" />
    <span v-if="active" class="sr-only">{{ displayValue }}</span>
    <button v-if="draft || model" type="button" class="workbench-inline-search-clear" :aria-label="`清除${fieldLabel || label}`" @click="clear"><UiIcon name="close" /></button>
  </form>
  <WorkbenchFilterChip v-else
    :label="label"
    :active="active"
    :value-label="displayValue"
    icon="search"
    @open="restoreDraft"
    @clear="clear"
  >
    <template #default="{ close }">
      <div class="workbench-filter-form workbench-filter-form-compact" @keyup.enter="apply(close)">
        <slot name="field" :draft="draft" :set-draft="setDraft">
          <UiInput v-model="draft" v-bind="$attrs" :aria-label="fieldLabel || label" :placeholder="resolvedPlaceholder" />
        </slot>
        <div class="workbench-filter-form-actions">
          <slot name="actions" :apply="() => apply(close)" :reset="resetDraft">
            <UiButton variant="ghost" size="sm" type="button" @click="resetDraft">重置</UiButton>
            <UiButton variant="secondary" size="sm" type="button" @click="apply(close)">应用</UiButton>
          </slot>
        </div>
      </div>
    </template>
  </WorkbenchFilterChip>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import WorkbenchFilterChip from './WorkbenchFilterChip.vue'

defineOptions({ inheritAttrs: false })

const props = withDefaults(defineProps<{
  label: string
  placeholder?: string
  valuePrefix?: string
  fieldLabel?: string
  inline?: boolean
  shortcut?: boolean
}>(), {
  placeholder: '',
  valuePrefix: '',
  fieldLabel: '',
  inline: false,
  shortcut: false,
})

const model = defineModel<string>({ default: '' })
const draft = ref(model.value)
const inlineInputRef = ref<{ $el?: HTMLElement } | null>(null)
const emit = defineEmits<{ apply: [] }>()
const active = computed(() => Boolean(model.value.trim()))
const displayValue = computed(() => active.value ? `${props.valuePrefix}${model.value.trim()}` : '')
const showInlinePrefix = computed(() => Boolean(props.label && props.label !== '搜索'))
const resolvedPlaceholder = computed(() => props.placeholder || (showInlinePrefix.value ? `输入${props.label}` : props.label))

watch(model, value => {
  draft.value = value
})

function resetDraft() {
  draft.value = ''
}

function restoreDraft() { draft.value = model.value }
function setDraft(value: string) { draft.value = value }

async function apply(close?: (restoreFocus?: boolean) => void) {
  model.value = draft.value.trim()
  await nextTick()
  emit('apply')
  close?.(true)
}

async function clear() {
  model.value = ''
  draft.value = ''
  await nextTick()
  emit('apply')
}

function onInlineEscape() {
  if (draft.value || model.value) {
    void clear()
  } else {
    const el = inlineInputRef.value?.$el
    if (el instanceof HTMLElement) el.blur()
  }
}

function handleSlashShortcut(event: KeyboardEvent) {
  if (!props.inline || !props.shortcut || event.key !== '/' || event.metaKey || event.ctrlKey || event.altKey) return
  const target = event.target as HTMLElement | null
  if (target && (['INPUT', 'TEXTAREA', 'SELECT'].includes(target.tagName) || target.isContentEditable)) return
  const input = inlineInputRef.value?.$el instanceof HTMLInputElement
    ? inlineInputRef.value.$el
    : inlineInputRef.value?.$el?.querySelector?.('input')
  if (!input) return
  event.preventDefault()
  input.focus()
  input.select()
}

onMounted(() => { if (props.inline && props.shortcut) document.addEventListener('keydown', handleSlashShortcut) })
onBeforeUnmount(() => document.removeEventListener('keydown', handleSlashShortcut))
</script>

<style scoped>
.workbench-inline-search {
  position: relative;
  display: inline-flex;
  align-items: center;
  flex: 0 1 196px;
  min-width: 140px;
  max-width: 248px;
  height: 32px;
  border: 1px dashed var(--border);
  border-radius: 999px;
  background: var(--card);
  transition: border-color .14s ease, background-color .14s ease, flex-basis .16s ease;
}
.workbench-inline-search:hover {
  border-color: var(--input-hover);
  background: var(--surface-subtle);
}
.workbench-inline-search.active {
  border-style: dashed;
  border-color: var(--primary-border);
  background: var(--primary-soft);
}
.workbench-inline-search:focus-within {
  flex-basis: 224px;
  border-style: dashed;
  border-color: var(--primary);
  background: var(--card);
  box-shadow: 0 0 0 3px var(--focus-ring);
}
.workbench-inline-search-labeled {
  flex: 0 1 196px;
  min-width: 152px;
  max-width: 240px;
}
.workbench-inline-search-prefix {
  flex: none;
  padding: 0 7px 0 12px;
  border-right: 1px dashed var(--line-dashed);
  color: var(--text-body);
  font-size: 12px;
  font-weight: 500;
  line-height: 18px;
  white-space: nowrap;
}
.workbench-inline-search-labeled.active .workbench-inline-search-prefix {
  border-right-color: var(--primary-border);
  color: var(--primary-strong);
}
.workbench-inline-search :deep(.ui-input) {
  width: 100%;
  min-height: 30px;
  height: 30px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  box-shadow: none;
  font-size: 12px;
  padding: 0 12px 0 30px;
}
.workbench-inline-search.active :deep(.ui-input),
.workbench-inline-search:focus-within :deep(.ui-input) {
  padding-right: 26px;
}
.workbench-inline-search-labeled :deep(.ui-input) {
  padding: 0 12px 0 8px;
}
.workbench-inline-search-labeled.active :deep(.ui-input),
.workbench-inline-search-labeled:focus-within :deep(.ui-input) {
  padding-right: 26px;
}
.workbench-inline-search :deep(.ui-input:focus) {
  border: 0;
  box-shadow: none;
}
.workbench-inline-search-icon {
  position: absolute;
  left: 11px;
  display: inline-flex;
  align-items: center;
  color: var(--muted-foreground);
  pointer-events: none;
}
.workbench-inline-search.active .workbench-inline-search-icon {
  color: var(--primary);
}
.workbench-inline-search-icon .ui-icon { width: 13px; height: 13px; }
.workbench-inline-search-clear {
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
.workbench-inline-search-clear:hover { color: var(--foreground); background: var(--muted-surface); }
.workbench-inline-search-clear .ui-icon { width: 11px; height: 11px; }
.workbench-filter-form-compact { display: grid; gap: 8px; padding: 8px; }
.workbench-filter-form-compact .workbench-filter-form-actions { display: flex; justify-content: flex-end; gap: 6px; }
</style>
