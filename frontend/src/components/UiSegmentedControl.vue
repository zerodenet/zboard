<template>
  <RadioGroupRoot
    class="ui-segmented-control"
    :class="{ 'ui-segmented-control-compact': density === 'compact' }"
    orientation="horizontal"
    :aria-label="label"
    :model-value="modelValue"
    :disabled="disabled"
    @update:model-value="$emit('update:modelValue', String($event))"
    @keydown="handleKeydown"
  >
    <RadioGroupItem
      v-for="option in options"
      :key="option.value"
      class="ui-segmented-item"
      :value="option.value"
      :disabled="option.disabled"
    >{{ option.label }}</RadioGroupItem>
  </RadioGroupRoot>
</template>

<script setup lang="ts">
import { RadioGroupItem, RadioGroupRoot } from 'reka-ui'

const props = defineProps<{
  modelValue: string
  options: Array<{ value: string; label: string; disabled?: boolean }>
  label: string
  density?: 'default' | 'compact'
  disabled?: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()

function handleKeydown(event: KeyboardEvent) {
  if (props.disabled || !['ArrowRight', 'ArrowLeft', 'ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
  const enabled = props.options.filter(option => !option.disabled)
  if (!enabled.length) return
  const current = enabled.findIndex(option => option.value === props.modelValue)
  let next = current
  if (event.key === 'Home') next = 0
  else if (event.key === 'End') next = enabled.length - 1
  else next = (current + (event.key === 'ArrowRight' || event.key === 'ArrowDown' ? 1 : -1) + enabled.length) % enabled.length
  const value = enabled[next]?.value
  if (value && value !== props.modelValue) emit('update:modelValue', value)
}
</script>

<style scoped>
.ui-segmented-control {
  display: inline-flex;
  align-items: center;
  min-height: 32px;
  gap: 2px;
  padding: 2px;
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  background: var(--segment-track);
}
.ui-segmented-item {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 26px;
  min-width: 56px;
  padding: 3px 11px;
  border: 1px solid transparent;
  border-radius: 5px;
  color: var(--muted-foreground);
  background: transparent;
  font: inherit;
  font-size: 12px;
  font-weight: 500;
  line-height: 1.2;
  white-space: nowrap;
  cursor: pointer;
  transition: background-color .15s ease-out, border-color .15s ease-out, color .15s ease-out, box-shadow .15s ease-out;
}
.ui-segmented-item:hover:not([data-state='checked']):not(:disabled) { color: var(--text-strong); background: color-mix(in srgb, var(--segment-active-bg) 50%, transparent); }
.ui-segmented-item[data-state='checked'] { border-color: var(--segment-active-border); color: var(--text-strong); background: var(--segment-active-bg); box-shadow: var(--segment-active-shadow); font-weight: 600; }
.ui-segmented-item:focus-visible { outline: 2px solid var(--focus-border); outline-offset: 2px; z-index: 1; }
.ui-segmented-item:disabled { cursor: not-allowed; opacity: .5; }
@media (prefers-reduced-motion: reduce) { .ui-segmented-item { transition: none; } }

.ui-segmented-control-compact { padding: 0; background: transparent; gap: 4px; }
.ui-segmented-control-compact .ui-segmented-item { min-width: 30px; min-height: 26px; padding: 3px 7px; border-radius: 4px; font-size: 11px; }
.ui-segmented-control-compact .ui-segmented-item[data-state='checked'] { color: var(--background); background: var(--foreground); border-color: transparent; box-shadow: none; }
@media (pointer: coarse) { .ui-segmented-control-compact .ui-segmented-item { min-height: 36px; min-width: 36px; } }
</style>
