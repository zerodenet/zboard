<template>
  <component
    :is="interactive ? 'button' : 'article'"
    class="overview-card"
    :class="{ 'overview-card-interactive': interactive, 'overview-card-with-badge': Boolean($slots.badge) }"
    :data-tone="tone"
    :type="interactive ? 'button' : undefined"
    :aria-pressed="interactive ? selected : undefined"
    :disabled="interactive ? disabled || loading : undefined"
    @click="interactive && $emit('select')"
  >
    <div class="overview-card-top">
      <span class="overview-card-label metric-label">{{ label }}</span>
      <span v-if="$slots.badge" class="overview-card-badge"><slot name="badge" /></span>
      <span v-else class="overview-card-icon metric-icon" aria-hidden="true"><UiIcon :name="icon" /></span>
    </div>
    <strong class="overview-card-value metric-value"><slot name="value">{{ loading ? '—' : value }}</slot></strong>
    <span v-if="description || $slots.description" class="overview-card-description" v-overflow-title="description"><slot name="description">{{ description }}</slot></span>
  </component>
</template>

<script setup lang="ts">
import { vOverflowTitle } from '../directives/overflowTitle'
import UiIcon from './UiIcon.vue'

type Tone = 'neutral' | 'success' | 'warning' | 'danger' | 'info'

withDefaults(defineProps<{
  label: string
  value: string | number
  icon: string
  description?: string
  tone?: Tone
  interactive?: boolean
  selected?: boolean
  loading?: boolean
  disabled?: boolean
}>(), {
  description: '',
  tone: 'neutral',
  interactive: false,
  selected: false,
  loading: false,
  disabled: false,
})

defineEmits<{ select: [] }>()
</script>

<style scoped>
.overview-card {
  min-width: 0;
  min-height: 96px;
  position: relative;
  display: grid;
  align-content: start;
  gap: 8px;
  padding: 15px 16px;
  border: 1px dashed var(--line-dashed);
  border-radius: var(--radius-card);
  color: var(--text-body);
  background: var(--surface);
  box-shadow: none;
  font: inherit;
  text-align: left;
  transition: border-color .14s ease-out, background-color .14s ease-out;
}
.overview-card-top {
  min-width: 0;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 24px;
}
.overview-card-icon {
  width: 26px;
  height: 26px;
  display: grid;
  place-items: center;
  flex: none;
  border-radius: 7px;
  color: var(--muted-foreground);
  background: var(--surface-subtle);
}
.overview-card-icon .ui-icon { width: 14px; height: 14px; }
.overview-card[data-tone='info'] .overview-card-icon { color: var(--primary); background: var(--primary-soft); }
.overview-card[data-tone='success'] .overview-card-icon { color: var(--success); background: var(--success-soft); }
.overview-card[data-tone='warning'] .overview-card-icon { color: var(--warning); background: var(--warning-soft); }
.overview-card[data-tone='danger'] .overview-card-icon { color: var(--danger); background: var(--danger-soft); }
.overview-card-label { overflow: hidden; color: var(--muted-foreground); font-size: 12px; font-weight: 500; text-overflow: ellipsis; white-space: nowrap; }
.overview-card-value { color: var(--text-strong); font-size: 22px; font-weight: 600; line-height: 1.2; letter-spacing: -.025em; font-variant-numeric: tabular-nums; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.overview-card-description { overflow: hidden; color: var(--muted-foreground); font-size: 12px; font-weight: 400; line-height: 1.4; text-overflow: ellipsis; white-space: nowrap; }
.overview-card-badge { flex: none; }
.overview-card-interactive {
  cursor: pointer;
  transition: border-color .15s ease-out, background-color .15s ease-out;
}
.overview-card-interactive:hover:not(:disabled) {
  border-color: var(--input-hover);
  background: var(--surface-subtle);
}
.overview-card-interactive:focus-visible {
  outline: 0;
  border-color: var(--focus-border);
  box-shadow: 0 0 0 3px var(--focus-ring);
}
.overview-card-interactive[aria-pressed='true'] {
  border-color: var(--primary);
  background: var(--primary-soft);
}
.overview-card-interactive:disabled { cursor: not-allowed; opacity: .58; }
</style>
