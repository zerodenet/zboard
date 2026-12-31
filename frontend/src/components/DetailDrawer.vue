<template>
  <DialogRoot :open="open" @update:open="handleOpenChange">
    <DialogPortal>
      <DialogOverlay class="ui-dialog-overlay ui-sheet-overlay drawer-overlay-enter" />
      <DialogContent class="detail-drawer ui-sheet-content drawer-sheet-enter" :class="{ 'ui-sheet-expanded': expanded }" @open-auto-focus="handleOpenAutoFocus" @close-auto-focus="handleCloseAutoFocus" @keydown="handleKeydown">
        <header class="detail-drawer-header">
          <div>
            <span v-if="eyebrow">{{ eyebrow }}</span>
            <DialogTitle>{{ title }}</DialogTitle>
            <DialogDescription :class="{ 'sr-only': !description }">{{ description || title }}</DialogDescription>
          </div>
          <div class="drawer-window-actions">
            <UiButton ref="closeButton" variant="ghost" size="sm" icon type="button" aria-label="关闭详情" title="关闭详情 (Esc)" @click="emit('close')"><UiIcon name="close" /></UiButton>
            <UiButton class="drawer-expand" variant="ghost" size="sm" type="button" :aria-expanded="expanded" @click="expanded = !expanded">{{ expanded ? '还原宽度' : '展开详情' }}</UiButton>
            <div v-if="showStepper" class="drawer-stepper" role="group" aria-label="切换上下条记录">
              <UiButton variant="ghost" size="sm" icon type="button" :disabled="!hasPrev" aria-label="查看上一条" title="上一条 (Alt+↑)" @click="emit('prev')"><UiIcon name="chevron" class="stepper-prev-icon" /></UiButton>
              <span v-if="positionLabel" class="drawer-stepper-pos">{{ positionLabel }}</span>
              <UiButton variant="ghost" size="sm" icon type="button" :disabled="!hasNext" aria-label="查看下一条" title="下一条 (Alt+↓)" @click="emit('next')"><UiIcon name="chevron" class="stepper-next-icon" /></UiButton>
            </div>
          </div>
        </header>
        <div class="detail-drawer-body"><slot /></div>
        <div ref="taskTrayHost" class="task-tray-host" />
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { DialogContent, DialogDescription, DialogOverlay, DialogPortal, DialogRoot, DialogTitle } from 'reka-ui'
import { useTaskTrayHost } from '../composables/taskTrayHost'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'

const props = withDefaults(defineProps<{
  open: boolean
  title: string
  eyebrow?: string
  description?: string
  returnFocusSelector?: string
  hasPrev?: boolean
  hasNext?: boolean
  positionLabel?: string
}>(), { eyebrow: '', description: '', returnFocusSelector: '', hasPrev: false, hasNext: false, positionLabel: '' })
const emit = defineEmits<{ close: []; prev: []; next: [] }>()
const showStepper = computed(() => Boolean(props.positionLabel || props.hasPrev || props.hasNext))
const taskTrayHost = useTaskTrayHost()
const closeButton = ref<InstanceType<typeof UiButton> | null>(null)
const expanded = ref(false)
let previousFocus: HTMLElement | null = null
let returnFocusSelector = ''
watch(() => props.open, async (open, wasOpen) => {
  if (open && !wasOpen) {
    previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
    returnFocusSelector = props.returnFocusSelector
  } else if (!open && wasOpen) {
    expanded.value = false
    await nextTick()
    restoreFocus()
  }
}, { immediate: true })
function handleOpenChange(open: boolean) { if (!open) emit('close') }
function handleOpenAutoFocus(event: Event) {
  event.preventDefault()
  ;(closeButton.value?.$el as HTMLElement | undefined)?.focus()
}
function handleKeydown(event: KeyboardEvent) {
  if (event.altKey && event.key === 'ArrowUp' && props.hasPrev) {
    event.preventDefault()
    emit('prev')
    return
  }
  if (event.altKey && event.key === 'ArrowDown' && props.hasNext) {
    event.preventDefault()
    emit('next')
    return
  }
  if (event.key !== 'Tab') return
  const drawer = event.currentTarget as HTMLElement
  const focusable = Array.from(drawer.querySelectorAll<HTMLElement>(
    'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
  )).filter(element => !element.hasAttribute('hidden'))
  if (!focusable.length) return
  const first = focusable[0]
  const last = focusable[focusable.length - 1]
  if (event.shiftKey && document.activeElement === first) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault()
    first.focus()
  }
}
function handleCloseAutoFocus(event: Event) {
  event.preventDefault()
  restoreFocus()
}
function restoreFocus() {
  const replacement = returnFocusSelector ? document.querySelector<HTMLElement>(returnFocusSelector) : null
  ;(replacement || (previousFocus?.isConnected ? previousFocus : null))?.focus()
  previousFocus = null
  returnFocusSelector = ''
}
</script>

<style scoped>
.ui-sheet-content { height: 100dvh; overflow: clip; }
.task-tray-host { display: contents; }
.drawer-window-actions { display: flex; flex-direction: row-reverse; align-items: center; gap: 6px; }
.drawer-stepper { display: inline-flex; align-items: center; gap: 2px; padding: 1px; border: 1px solid var(--border); border-radius: 6px; background: var(--surface-subtle); }
.drawer-stepper :deep(.ui-button-icon) { width: 24px; min-width: 24px; height: 24px; min-height: 24px; }
.drawer-stepper-pos { padding: 0 5px; color: var(--muted-foreground); font-size: 11px; font-weight: 500; font-variant-numeric: tabular-nums; white-space: nowrap; }
.stepper-prev-icon { transform: rotate(180deg); }
.stepper-next-icon { transform: none; }
.ui-sheet-expanded { width: min(1200px, calc(100vw - 32px)); }
@media (max-width: 820px) { .drawer-expand { display: none; } .ui-sheet-expanded { width: 100vw; } }
</style>
