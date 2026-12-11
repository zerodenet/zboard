<template>
  <div v-if="open && selected" class="announcement-backdrop" @click.self="closePrompt">
    <section :class="['announcement-dialog', { 'reader-mode': readerMode }]" role="dialog" aria-modal="true" aria-labelledby="announcement-dialog-title">
      <header class="dialog-header">
        <div class="dialog-context"><span class="eyebrow">NOTICE DESK</span><span>{{ visible.length }} 条待阅读</span></div>
        <button type="button" class="close-button" aria-label="暂时关闭公告" @click="closePrompt"><UiIcon name="close" /></button>
      </header>
      <nav v-if="priorityItems.length && otherItems.length" class="announcement-tabs" role="tablist" aria-label="公告分类">
        <button type="button" role="tab" :aria-selected="tab === 'priority'" :class="{ active: tab === 'priority' }" @click="selectTab('priority')">重点公告 <span>{{ priorityItems.length }}</span></button>
        <button type="button" role="tab" :aria-selected="tab === 'other'" :class="{ active: tab === 'other' }" :disabled="!otherItems.length" @click="selectTab('other')">其他未读 <span>{{ otherItems.length }}</span></button>
      </nav>
      <div class="announcement-layout">
        <article :class="['announcement-feature', `severity-${selected.severity}`]">
          <div :key="keyOf(selected)" class="announcement-reading">
            <div class="feature-meta"><span>{{ severityLabel(selected.severity) }}</span><time>{{ formatDate(selected.updated_at) }}</time></div>
            <h2 id="announcement-dialog-title">{{ selected.title }}</h2>
            <MarkdownContent :content="selected.content" />
          </div>
          <footer>
            <RouterLink v-if="app.isAuthenticated" to="/account/announcements" @click="closePrompt">进入公告中心</RouterLink>
            <span v-else>访客阅读记录仅保存在当前浏览器</span>
            <button type="button" class="acknowledge" :disabled="busy" @click="acknowledge(selected)">{{ selected.dismissible ? '关闭并标记已读' : '我知道了' }}</button>
          </footer>
        </article>
        <aside v-if="readerMode" class="announcement-queue" aria-label="本分类公告">
          <span class="queue-title">本分类 {{ candidates.length }} 条</span>
          <button v-for="(item, index) in candidates" :key="keyOf(item)" type="button" :aria-pressed="keyOf(item) === keyOf(selected)" @click="selectItem(item)">
            <span class="queue-rank">{{ String(index + 1).padStart(2, '0') }}</span>
            <span><strong>{{ item.title }}</strong><small>{{ severityLabel(item.severity) }} · {{ formatDate(item.updated_at) }}</small></span>
          </button>
        </aside>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Announcement } from '../api/client'
import { useAppStore } from '../stores/app'
import MarkdownContent from './MarkdownContent.vue'
import UiIcon from './UiIcon.vue'

const props = defineProps<{ items: Announcement[] }>()
const app = useAppStore()
const busy = ref(false)
const open = ref(false)
const readerMode = ref(false)
const tab = ref<'priority' | 'other'>('priority')
const selectedKey = ref('')
const lastPromptKey = ref('')
const hidden = ref<Record<string, boolean>>(readGuestReceipts())
const keyOf = (item: Announcement) => `${item.id}:${item.revision}`
const visible = computed(() => props.items.filter(item => !item.read && !hidden.value[keyOf(item)]).slice(0, 5))
const priorityItems = computed(() => visible.value.filter(item => item.popup_enabled))
const otherItems = computed(() => visible.value.filter(item => !item.popup_enabled))
const candidates = computed(() => tab.value === 'priority' ? priorityItems.value : otherItems.value)
const selected = computed(() => candidates.value.find(item => keyOf(item) === selectedKey.value) || candidates.value[0])

watch(() => priorityItems.value.map(keyOf).join(','), value => {
  const first = priorityItems.value[0]
  if (!first || !value || keyOf(first) === lastPromptKey.value) return
  // Keep one layout for the entire open session, even as notices are read.
  if (!open.value) readerMode.value = visible.value.length > 1
  tab.value = 'priority'
  selectedKey.value = keyOf(first)
  lastPromptKey.value = keyOf(first)
  open.value = true
}, { immediate: true })

function readGuestReceipts() {
  if (typeof localStorage === 'undefined') return {}
  try { return JSON.parse(localStorage.getItem('zboard.guestAnnouncementReceipts') || '{}') || {} } catch { return {} }
}
function selectTab(value: 'priority' | 'other') {
  if (value === 'other' && !otherItems.value.length) return
  tab.value = value
  const first = (value === 'priority' ? priorityItems.value : otherItems.value)[0]
  selectedKey.value = first ? keyOf(first) : ''
}
function selectItem(item: Announcement) { tab.value = item.popup_enabled ? 'priority' : 'other'; selectedKey.value = keyOf(item) }
function closePrompt() { open.value = false }
function formatDate(value: string) { return new Intl.DateTimeFormat('zh-CN', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }).format(new Date(value)) }
function severityLabel(value: Announcement['severity']) { return ({ info: '公告', success: '进展', warning: '提醒', critical: '重要' })[value] }
async function acknowledge(item: Announcement) {
  if (busy.value) return
  busy.value = true
  try {
    if (app.isAuthenticated) {
      await app.markAnnouncementRead(item)
    } else {
      hidden.value = { ...hidden.value, [keyOf(item)]: true }
      localStorage.setItem('zboard.guestAnnouncementReceipts', JSON.stringify(hidden.value))
    }
    const remaining = candidates.value.filter(candidate => keyOf(candidate) !== keyOf(item))
    if (remaining.length) selectedKey.value = keyOf(remaining[0])
    else if (tab.value === 'priority' && otherItems.value.length) selectTab('other')
    else open.value = false
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.announcement-backdrop { position: fixed; z-index: 1350; inset: 0; display: grid; place-items: center; padding: 20px; background: color-mix(in srgb, var(--navigation-scrim) 88%, transparent); backdrop-filter: blur(8px); }
.announcement-dialog { width: min(660px, 100%); max-height: min(760px, calc(100vh - 40px)); overflow: auto; border: 1px solid var(--line-strong); border-radius: 22px; background: var(--surface); box-shadow: 0 32px 100px var(--sidebar-shadow); }
.announcement-dialog.reader-mode { display: flex; flex-direction: column; width: min(920px, 100%); height: min(640px, calc(100vh - 40px)); height: min(640px, calc(100dvh - 40px)); overflow: hidden; }
.reader-mode .dialog-header, .reader-mode .announcement-tabs { flex-shrink: 0; }
.reader-mode .announcement-layout { flex: 1; min-height: 0; grid-template-columns: minmax(0, 1fr) 250px; overflow: hidden; }
.reader-mode .announcement-feature { display: flex; min-height: 0; flex-direction: column; overflow: hidden; }
.reader-mode .announcement-reading { flex: 1; min-height: 0; overflow-y: auto; overscroll-behavior: contain; scrollbar-gutter: stable; }
.reader-mode .announcement-feature footer { flex-shrink: 0; }
.reader-mode .announcement-queue { min-height: 0; overflow-y: auto; overscroll-behavior: contain; }
.dialog-header { display: flex; align-items: center; justify-content: space-between; gap: 20px; padding: 16px 20px; border-bottom: 1px solid var(--line); }.dialog-context { display: flex; align-items: center; gap: 10px; color: var(--muted); font-size: 12px; }.eyebrow { color: var(--primary); font-size: 11px; font-weight: 600; letter-spacing: .16em; }.close-button { display: inline-flex; width: 32px; height: 32px; align-items: center; justify-content: center; border: 1px solid var(--line); border-radius: 8px; background: transparent; color: var(--muted); cursor: pointer; }.close-button .ui-icon { width: 15px; height: 15px; }.close-button:hover { color: var(--foreground); background: var(--muted-surface); }
.announcement-tabs { display: flex; gap: 6px; padding: 0 20px; border-bottom: 1px solid var(--line); }.announcement-tabs button { position: relative; padding: 10px 11px 11px; border: 0; background: transparent; color: var(--muted); cursor: pointer; font: inherit; font-size: 11px; font-weight: 600; }.announcement-tabs button.active { color: var(--text); }.announcement-tabs button.active::after { position: absolute; right: 8px; bottom: -1px; left: 8px; height: 2px; background: var(--primary); content: ''; }.announcement-tabs button span { margin-left: 5px; color: var(--primary); }.announcement-tabs button:disabled { cursor: default; opacity: .45; }
.announcement-layout { display: grid; grid-template-columns: minmax(0, 1fr); }.announcement-feature { padding: 22px 24px 24px; border-left: 4px solid var(--primary); }.announcement-feature.severity-critical { border-color: var(--danger); }.announcement-feature.severity-warning { border-color: var(--warning); }.announcement-feature.severity-success { border-color: var(--success); }.feature-meta { display: flex; justify-content: space-between; gap: 12px; color: var(--muted); font-size: 12px; }.feature-meta span { color: var(--primary); font-weight: 600; }.announcement-feature h2 { margin: 12px 0 16px; font-size: clamp(24px, 4vw, 30px); line-height: 1.2; }.announcement-feature footer { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-top: 20px; padding-top: 15px; border-top: 1px solid var(--line); color: var(--muted); font-size: 12px; }.announcement-feature footer a { color: var(--primary); font-weight: 600; text-decoration: none; }.acknowledge { padding: 9px 13px; border: 0; border-radius: 9px; background: var(--primary); color: var(--text-inverse); cursor: pointer; font: inherit; font-size: 11px; font-weight: 600; }
.announcement-queue { display: grid; align-content: start; gap: 6px; padding: 20px 18px; border-left: 1px solid var(--line); background: var(--surface-soft); }.queue-title { padding: 0 8px 8px; color: var(--muted); font-size: 12px; font-weight: 600; letter-spacing: .1em; text-transform: uppercase; }.announcement-queue button { display: grid; grid-template-columns: 28px minmax(0, 1fr); gap: 8px; padding: 11px 8px; border: 0; border-radius: 10px; background: transparent; color: inherit; cursor: pointer; text-align: left; }.announcement-queue button:hover { background: var(--surface); }.queue-rank { color: var(--line-strong); font-size: 16px; font-weight: 600; }.announcement-queue button span:last-child { display: grid; gap: 4px; min-width: 0; }.announcement-queue strong { white-space:normal; overflow-wrap:anywhere; font-size:11px; }.announcement-queue small { color: var(--muted); font-size: 12px; }
.announcement-feature { min-width: 0; }
.announcement-queue button[aria-pressed="true"] { background: var(--surface); color: var(--primary); box-shadow: inset 3px 0 var(--primary); }
.announcement-queue button[aria-pressed="true"] .queue-rank { color: var(--primary); }
@media (max-width: 720px) {
  .announcement-dialog.reader-mode { height: min(760px, calc(100vh - 40px)); height: min(760px, calc(100dvh - 40px)); }
  .reader-mode .announcement-layout { grid-template-columns: minmax(0, 1fr); grid-template-rows: minmax(0, 1fr) 92px; }
  .reader-mode .announcement-queue { display: flex; align-items: stretch; gap: 8px; padding: 10px 16px; border-top: 1px solid var(--line); border-left: 0; overflow-x: auto; overflow-y: hidden; }
  .announcement-queue .queue-title { display: none; }
  .announcement-queue button { flex: 0 0 min(230px, 72vw); align-content: center; }
  .announcement-feature { padding: 20px 18px 22px; }
  .announcement-feature footer { align-items: flex-start; flex-direction: column; }
  .acknowledge { width: 100%; }
  .dialog-header, .announcement-tabs { padding-inline: 18px; }
}
</style>
