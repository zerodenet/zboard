<template>
  <div class="event-delivery">
    <div v-if="compact" class="signals">
      <span>{{ control ? '控制在线' : '控制未连接' }}</span>
      <span>{{ forwarding == null ? '转发未知' : forwarding ? '转发正常' : '转发异常' }}</span>
    </div>
    <details :open="!compact">
      <summary>
        <StatusBadge :tone="count == null ? 'neutral' : count || live?.reason ? 'warning' : 'success'">
          {{ count == null ? '上报积压未知' : count ? `上报积压 ${count.toLocaleString()} 条` : '上报无积压' }}
        </StatusBadge>
        <span v-if="live?.fallback_active">已回退直连</span>
      </summary>
      <dl>
        <div><dt>实际出口</dt><dd>{{ live?.actual_egress === 'direct' ? '直连' : live?.actual_egress || '未知' }}</dd></div>
        <div><dt>直连回退</dt><dd>{{ live?.fallback_active == null ? '未知' : live.fallback_active ? '已回退' : '未回退' }}</dd></div>
        <div><dt>最近确认</dt><dd><TimeBadge v-if="live?.last_success_at" :value="live.last_success_at" /><template v-else>未知</template></dd></div>
        <div><dt>最近耗时</dt><dd>{{ live?.duration_ms == null ? '未知' : live.duration_ms + ' ms' }}</dd></div>
        <div><dt>最早积压</dt><dd>{{ count === 0 ? '无' : ageLabel(live?.oldest_age_ms) }}</dd></div>
        <div><dt>采样时间</dt><dd><TimeBadge v-if="delivery?.sampled_at" :value="delivery.sampled_at" /><template v-else>未知</template></dd></div>
      </dl>
    </details>
    <p v-if="expired">采样已过期，请刷新核对</p>
    <p v-else-if="delivery?.reason || delivery?.suggestion">{{ [delivery.reason, delivery.suggestion].filter(Boolean).join(' · ') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import type { EventDelivery } from '../api/nodeDiagnostics'
import StatusBadge from './StatusBadge.vue'
import TimeBadge from './TimeBadge.vue'

const props = defineProps<{ delivery?: EventDelivery; compact?: boolean; control?: boolean; forwarding?: boolean | null }>()
const now = ref(Date.now())
let timer: ReturnType<typeof setTimeout> | undefined
watch(() => props.delivery?.sampled_at, sample => {
  clearTimeout(timer)
  now.value = Date.now()
  const remaining = Date.parse(sample || '') + 120001 - now.value
  if (remaining > 0 && remaining <= 130001) {
    timer = setTimeout(() => { now.value = Date.now() }, remaining)
  }
}, { immediate: true })
onUnmounted(() => clearTimeout(timer))
const expired = computed(() => {
  const value = props.delivery
  if (!value || value.unknown) return false
  const age = now.value - Date.parse(value.sampled_at || '')
  return !Number.isFinite(age) || age > 120000 || age < -10000
})
const live = computed(() => props.delivery?.unknown || expired.value || props.control === false ? undefined : props.delivery)
const count = computed(() => live.value?.unacked_count)
function ageLabel(ms?: number) {
  if (ms == null) return '未知'
  const seconds = Math.floor(ms / 1000)
  return seconds < 60 ? `${seconds} 秒` : `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`
}
</script>

<style scoped>
.event-delivery { display: grid; gap: 5px; font-size: 12px; white-space: normal; overflow-wrap: anywhere; }
.signals, summary { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
summary { cursor: pointer; }
summary::after { content: '展开'; color: var(--muted); }
details[open] summary::after { content: '收起'; }
dl { display: grid; gap: 4px; margin: 8px 0 0; }
dl div { display: flex; flex-wrap: wrap; gap: 6px; }
dt { color: var(--muted); }
p, dd { margin: 0; }
p { max-width: 34em; }
</style>
