<template>
  <span v-if="!validDate" class="time-placeholder" :title="value ? exactLabel : undefined" :aria-label="exactLabel">-</span>
  <InfoPopover v-else-if="kind === 'heartbeat'" :label="`心跳时间详情：${heartbeat.exact}`" align="end">
    <template #trigger="{ triggerProps }">
      <button
        type="button"
        class="time-badge-trigger"
        :class="[`time-badge-${effectiveTone}`, { 'is-skewed': heartbeat.skewedFuture }]"
        :aria-label="ariaLabel"
        v-bind="triggerProps"
      >
        <time :datetime="dateTimeAttribute">{{ label }}</time>
      </button>
    </template>
    <div class="heartbeat-popover">
      <div class="heartbeat-popover-header">
        <strong>最近心跳</strong>
        <span v-if="heartbeat.skewedFuture" class="heartbeat-skew-tag">时钟偏快</span>
      </div>
      <dl class="heartbeat-facts">
        <div><dt>绝对时间</dt><dd class="mono">{{ heartbeat.exact }}</dd></div>
        <div><dt>显示时区</dt><dd class="mono">{{ heartbeat.timeZone }}</dd></div>
      </dl>
      <p v-if="heartbeat.note" class="heartbeat-note" :class="{ 'is-warning': heartbeat.skewedFuture }">{{ heartbeat.note }}</p>
    </div>
  </InfoPopover>
  <time v-else
    class="time-badge"
    :class="`time-badge-${tone}`"
    :datetime="dateTimeAttribute"
    :title="exactLabel"
    :aria-label="ariaLabel"
  >
    <span>{{ label }}</span>
  </time>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { formatCompactDateTime, formatDateTime, formatExactDateTime, formatHeartbeatTime, formatRelativeTime, isPerpetualDate } from '../utils/format'
import InfoPopover from './ui/InfoPopover.vue'

const props = withDefaults(defineProps<{
  value?: string | null
  mode?: 'compact' | 'relative' | 'exact'
  kind?: 'default' | 'heartbeat'
  tone?: 'neutral' | 'success' | 'warning' | 'danger' | 'info'
}>(), {
  value: null,
  mode: 'compact',
  kind: 'default',
  tone: 'neutral',
})

const validDate = computed(() => {
  if (!props.value) return null
  const date = new Date(props.value)
  return Number.isNaN(date.getTime()) ? null : date
})
const dateTimeAttribute = computed(() => validDate.value?.toISOString())
const heartbeat = computed(() => formatHeartbeatTime(props.value))
const effectiveTone = computed(() => props.kind === 'heartbeat' && heartbeat.value.skewedFuture ? 'warning' : props.tone)
const exactLabel = computed(() => validDate.value ? formatExactDateTime(props.value) : props.value ? `无效时间（${props.value}）` : formatExactDateTime(props.value))
const label = computed(() => {
  if (props.kind === 'heartbeat') return heartbeat.value.label
  if (props.mode === 'relative') return formatRelativeTime(props.value)
  if (props.mode === 'exact') return formatDateTime(props.value)
  return formatCompactDateTime(props.value)
})
const ariaLabel = computed(() => {
  if (props.kind === 'heartbeat') {
    return heartbeat.value.skewedFuture
      ? `${heartbeat.value.label}，精确时间 ${heartbeat.value.exact}（${heartbeat.value.timeZone}），${heartbeat.value.note}`
      : `${heartbeat.value.label}，精确时间 ${heartbeat.value.exact}（${heartbeat.value.timeZone}）`
  }
  return isPerpetualDate(props.value) ? exactLabel.value : `${label.value}，精确时间 ${exactLabel.value}`
})
</script>

<style scoped>
.time-badge-trigger {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 6px;
  margin: -2px -6px;
  border: 1px solid transparent;
  border-radius: 6px;
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
  white-space: nowrap;
}
.time-badge-trigger:hover {
  background: var(--surface-hover);
  border-color: var(--border);
}
.time-badge-trigger:focus-visible {
  outline: 2px solid var(--ring);
  outline-offset: 2px;
}
.time-badge-trigger.is-skewed {
  color: var(--warning);
  background: color-mix(in srgb, var(--warning) 10%, transparent);
  border-color: color-mix(in srgb, var(--warning) 26%, transparent);
  font-weight: 500;
}
.heartbeat-popover {
  display: grid;
  gap: 8px;
}
.heartbeat-popover-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  color: var(--text-strong);
}
.heartbeat-skew-tag {
  padding: 1px 6px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 600;
  color: var(--warning);
  background: color-mix(in srgb, var(--warning) 14%, transparent);
}
.heartbeat-facts {
  display: grid;
  gap: 4px;
  margin: 0;
}
.heartbeat-facts > div {
  display: flex;
  justify-content: space-between;
  gap: 12px;
}
.heartbeat-facts dt {
  color: var(--muted);
  white-space: nowrap;
}
.heartbeat-facts dd {
  margin: 0;
  color: var(--text-strong);
  text-align: right;
  overflow-wrap: anywhere;
}
.heartbeat-note {
  margin: 0;
  font-size: 12px;
  color: var(--muted);
}
.heartbeat-note.is-warning {
  color: var(--warning);
}
</style>
