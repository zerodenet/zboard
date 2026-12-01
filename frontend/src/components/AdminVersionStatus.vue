<template>
  <div class="admin-build-info" aria-label="系统版本信息">
    <component :is="about ? RouterLink : 'span'" :to="about?.to" class="version-about-link" :aria-label="about ? `${about.label}，版本 ${version}` : undefined" @click="about && $emit('navigate')">
      <span class="build-version" v-overflow-title="version">版本 {{ version }}</span>
    </component>

    <PopoverRoot :open="mode !== 'closed'" @update:open="setOpen">
      <PopoverTrigger as-child>
        <button type="button" class="version-trigger" :aria-label="update ? '发现新版本，查看版本详情' : '查看版本详情'"
          @pointerenter="preview" @pointerleave="scheduleClose" @click.capture="pinPreview" @keydown.esc="closeOnEscape">
          <span v-if="update" class="version-update-dot" aria-hidden="true" />
          <UiIcon v-else name="info" aria-hidden="true" />
        </button>
      </PopoverTrigger>
      <PopoverContent as-child side="top" align="end" :side-offset="4" :collision-padding="12"
        @open-auto-focus="onOpenAutoFocus" @close-auto-focus="onCloseAutoFocus">
        <div class="ui-popover-content version-popover" aria-label="版本详情"
          @pointerenter="cancelClose" @pointerleave="scheduleClose" @focusin="pinFocusedPreview" @keydown.esc="closeOnEscape">
          <div v-if="update" class="version-details">
            <strong>发现新版本</strong>
            <span class="version-tag">{{ update.tag_name }}</span>
            <div class="version-links">
              <a :href="update.html_url" target="_blank" rel="noopener noreferrer">更新说明</a>
              <a :href="ZBOARD_DEPLOYMENT_GUIDE_URL" target="_blank" rel="noopener noreferrer">部署文档</a>
            </div>
          </div>
          <div class="version-details">
            <span>当前版本 {{ version }}</span>
            <span>构建时间 {{ buildTime }}</span>
          </div>
          <p v-if="status === 'error'" class="version-error" role="status">暂时无法检查更新。</p>
          <div class="version-links">
            <button type="button" :disabled="checking || !canCompare" @click="checkForUpdates(true)">
              {{ checking ? '检查中…' : status === 'error' ? '重试检查' : '检查更新' }}
            </button>
            <a :href="ZBOARD_RELEASES_URL" target="_blank" rel="noopener noreferrer">GitHub 发布</a>
          </div>
          <span v-if="status === 'current' && !checking" class="version-current" role="status">已是最新</span>
        </div>
      </PopoverContent>
    </PopoverRoot>
  </div>
</template>

<script setup lang="ts">
import { vOverflowTitle } from '../directives/overflowTitle'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { PopoverContent, PopoverRoot, PopoverTrigger } from 'reka-ui'
import UiIcon from './UiIcon.vue'
import { RouterLink } from 'vue-router'
import type { AdminSystemInfo } from '../api/system'
import { compareZBoardVersions, fetchZBoardReleases, latestEligibleRelease, releaseChannelForVersion, ZBOARD_DEPLOYMENT_GUIDE_URL, ZBOARD_RELEASES_URL, type ZBoardRelease } from '../api/releaseUpdates'

const props = withDefaults(defineProps<{ info: AdminSystemInfo | null; about?: { to: string; label: string }; active?: boolean }>(), { active: true })
defineEmits<{ navigate: [] }>()
const version = computed(() => props.info?.release_version || props.info?.version || '—')
const canCompare = computed(() => compareZBoardVersions(version.value, version.value) !== null)
const buildTime = computed(() => {
  const value = props.info?.build_time
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return new Intl.DateTimeFormat('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' }).format(date)
})
const checking = ref(false)
const status = ref<'idle' | 'current' | 'error'>('idle')
const update = ref<ZBoardRelease | null>(null)
const mode = ref<'closed' | 'hover' | 'pinned'>('closed')
let closeTimer: ReturnType<typeof setTimeout> | undefined
let restoreFocus = false

function cancelClose() {
  clearTimeout(closeTimer)
}

function setOpen(open: boolean) {
  cancelClose()
  restoreFocus = !open && mode.value === 'pinned'
  mode.value = open ? 'pinned' : 'closed'
}

function preview(event: PointerEvent) {
  if (event.pointerType !== 'mouse' || props.active === false) return
  cancelClose()
  if (mode.value === 'closed') mode.value = 'hover'
}

function scheduleClose(event: PointerEvent) {
  if (event.pointerType !== 'mouse' || mode.value !== 'hover') return
  cancelClose()
  closeTimer = setTimeout(() => setOpen(false), 200)
}

function pinPreview(event: MouseEvent) {
  if (mode.value !== 'hover') return
  event.stopImmediatePropagation()
  setOpen(true)
}

function pinFocusedPreview() {
  if (mode.value === 'hover') setOpen(true)
}

function closeOnEscape(event: KeyboardEvent) {
  if (mode.value === 'closed') return
  event.preventDefault()
  event.stopPropagation()
  setOpen(false)
}

function onOpenAutoFocus(event: Event) {
  if (mode.value === 'hover') event.preventDefault()
}

function onCloseAutoFocus(event: Event) {
  if (!restoreFocus) event.preventDefault()
}

watch(() => props.active, active => { if (active === false) setOpen(false) })
onBeforeUnmount(cancelClose)

let requestId = 0

async function checkForUpdates(force = false) {
  if (!canCompare.value || checking.value) return
  const id = ++requestId
  const current = version.value
  const channel = props.info?.release_channel || releaseChannelForVersion(current)
  checking.value = true
  status.value = 'idle'
  try {
    const releases = await fetchZBoardReleases(channel, force)
    if (id !== requestId) return
    update.value = latestEligibleRelease(releases, current, channel)
    status.value = update.value ? 'idle' : 'current'
  } catch {
    if (id !== requestId) return
    update.value = null
    status.value = 'error'
  } finally {
    if (id === requestId) checking.value = false
  }
}

watch(version, () => { update.value = null; status.value = 'idle'; void checkForUpdates() }, { immediate: true })
</script>

<style scoped>
.admin-build-info { display: flex; align-items: center; gap: 4px; padding: 7px 16px 7px 20px; border-top: 1px solid var(--border); color: var(--muted-foreground); font-size: 11px; font-variant-numeric: tabular-nums; }
.version-about-link { flex: 0 1 auto; min-width: 0; color: inherit; }
.build-version { display: block; margin: 0; overflow: hidden; color: var(--text-secondary); font-weight: 500; text-overflow: ellipsis; white-space: nowrap; }
.version-trigger { display: grid; flex: 0 0 auto; place-items: center; width: 32px; height: 32px; padding: 0; border: 0; border-radius: 6px; background: transparent; color: var(--muted-foreground); cursor: pointer; }
.version-trigger:hover, .version-trigger[data-state='open'] { background: var(--muted-surface); color: var(--foreground); }
.version-trigger > svg { width: 14px; height: 14px; }
.version-update-dot { width: 8px; height: 8px; border-radius: 50%; background: var(--warning-bright); }
.version-popover { display: grid; gap: 10px; width: min(208px, calc(88vw - 36px)); font-size: 12px; line-height: 1.4; }
.version-details { display: grid; gap: 4px; color: var(--muted-foreground); overflow-wrap: anywhere; }
.version-details strong, .version-tag { color: var(--foreground); }
.version-tag, .version-current { font-variant-numeric: tabular-nums; }
.version-links { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 10px; }
.version-links button { padding: 0; border: 0; background: transparent; color: var(--primary); font: inherit; cursor: pointer; }
.version-links button:disabled, .version-current { color: var(--muted-foreground); cursor: default; }
a { color: var(--text-secondary); text-decoration: none; }
a:hover, .version-links button:not(:disabled):hover { color: var(--foreground); text-decoration: underline; }
a:focus-visible, button:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; border-radius: 2px; }
.version-error { margin: 0; color: var(--muted-foreground); }
@media (pointer: coarse) { .version-trigger { width: 44px; height: 44px; } }
</style>
