<template>
  <PopoverRoot :open="isOpen" @update:open="handleOpenChange">
    <PopoverTrigger as-child>
      <slot
        name="trigger"
        :open="isOpen"
        :trigger-props="triggerBindings"
      />
    </PopoverTrigger>
    <PopoverPortal>
      <PopoverContent
        as-child
        :side="side"
        :align="align"
        :side-offset="sideOffset"
        :collision-padding="16"
        @open-auto-focus="onOpenAutoFocus"
        @close-auto-focus="onCloseAutoFocus"
        @escape-key-down="close"
      >
        <div
          class="ui-popover-content info-popover-panel"
          :class="contentClass"
          role="dialog"
          :aria-label="label"
          @pointerenter="cancelClose"
          @pointerleave="scheduleClose"
          @focusin="pinFromFocus"
          @keydown.esc="onEscapeKey"
        >
          <slot :close="close" />
        </div>
      </PopoverContent>
    </PopoverPortal>
  </PopoverRoot>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { PopoverContent, PopoverPortal, PopoverRoot, PopoverTrigger } from 'reka-ui'

const props = withDefaults(defineProps<{
  label: string
  side?: 'top' | 'right' | 'bottom' | 'left'
  align?: 'start' | 'center' | 'end'
  sideOffset?: number
  contentClass?: string
}>(), {
  side: 'bottom',
  align: 'start',
  sideOffset: 6,
  contentClass: '',
})

const mode = ref<'closed' | 'hover' | 'focus' | 'pinned'>('closed')
let closeTimer: ReturnType<typeof setTimeout> | undefined
let restoreFocus = false
let suppressNextFocus = false

const isOpen = computed(() => mode.value !== 'closed')

function cancelClose() {
  if (closeTimer) {
    clearTimeout(closeTimer)
    closeTimer = undefined
  }
}

function setMode(next: 'closed' | 'hover' | 'focus' | 'pinned') {
  cancelClose()
  restoreFocus = next === 'closed' && (mode.value === 'pinned' || mode.value === 'focus')
  if (next === 'closed') {
    suppressNextFocus = true
    setTimeout(() => {
      suppressNextFocus = false
    }, 0)
  }
  mode.value = next
}

function close() {
  setMode('closed')
}

function handleOpenChange(open: boolean) {
  if (!open) {
    setMode('closed')
    return
  }
  setMode('pinned')
}

function onPointerEnter(event: PointerEvent) {
  if (event.pointerType !== 'mouse') return
  cancelClose()
  if (mode.value === 'closed') mode.value = 'hover'
}

function scheduleClose(event: PointerEvent) {
  if (event.pointerType !== 'mouse' || mode.value !== 'hover') return
  cancelClose()
  closeTimer = setTimeout(() => {
    if (mode.value === 'hover') setMode('closed')
  }, 180)
}

function onTriggerFocus(event: FocusEvent) {
  if (suppressNextFocus) {
    suppressNextFocus = false
    return
  }
  const target = event.target as HTMLElement | null
  if (!target) return
  if (mode.value === 'closed') {
    cancelClose()
    mode.value = 'focus'
  }
}

function onTriggerBlur(event: FocusEvent) {
  if (mode.value !== 'focus') return
  const next = event.relatedTarget as HTMLElement | null
  if (next && next.closest('.info-popover-panel')) return
  setMode('closed')
}

function onTriggerClickCapture(event: MouseEvent) {
  cancelClose()
  if (mode.value === 'hover' || mode.value === 'focus') {
    event.stopImmediatePropagation()
    mode.value = 'pinned'
  }
}

function pinFromFocus() {
  if (mode.value === 'hover' || mode.value === 'focus') mode.value = 'pinned'
}

function onEscapeKey(event: KeyboardEvent) {
  if (mode.value === 'closed') return
  event.preventDefault()
  event.stopPropagation()
  setMode('closed')
}

function onOpenAutoFocus(event: Event) {
  if (mode.value === 'hover' || mode.value === 'focus') event.preventDefault()
}

function onCloseAutoFocus(event: Event) {
  if (!restoreFocus) event.preventDefault()
}

const triggerBindings = computed(() => ({
  onPointerenter: onPointerEnter,
  onPointerleave: scheduleClose,
  onFocus: onTriggerFocus,
  onBlur: onTriggerBlur,
  onClickCapture: onTriggerClickCapture,
  onKeydown: (event: KeyboardEvent) => {
    if (event.key === 'Escape') onEscapeKey(event)
  },
  'aria-expanded': isOpen.value,
  'aria-haspopup': 'dialog' as const,
}))

onBeforeUnmount(cancelClose)
</script>

<style scoped>
.info-popover-panel {
  box-sizing: border-box;
  width: min(360px, calc(100vw - 32px), var(--reka-popover-content-available-width, 360px));
  max-height: min(72vh, var(--reka-popover-content-available-height, 560px));
  overflow: auto;
  overscroll-behavior: contain;
  font-size: 12px;
  line-height: 1.55;
  color: var(--text-body);
  z-index: var(--z-dialog);
}
</style>
