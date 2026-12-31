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
          @keydown.esc="onEscapeKey"
        >
          <slot :close="close" />
        </div>
      </PopoverContent>
    </PopoverPortal>
  </PopoverRoot>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { PopoverContent, PopoverPortal, PopoverRoot, PopoverTrigger } from 'reka-ui'

withDefaults(defineProps<{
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

const isOpen = ref(false)
let restoreFocus = false

function close() {
  restoreFocus = true
  isOpen.value = false
}

function handleOpenChange(open: boolean) {
  restoreFocus = !open
  isOpen.value = open
}

function onEscapeKey(event: KeyboardEvent) {
  if (!isOpen.value) return
  event.preventDefault()
  event.stopPropagation()
  close()
}

function onOpenAutoFocus(event: Event) {
  event.preventDefault()
}

function onCloseAutoFocus(event: Event) {
  if (!restoreFocus) event.preventDefault()
}

const triggerBindings = computed(() => ({
  onKeydown: (event: KeyboardEvent) => {
    if (event.key === 'Escape') onEscapeKey(event)
  },
  'aria-expanded': isOpen.value,
  'aria-haspopup': 'dialog' as const,
}))
</script>

<style scoped>
.info-popover-panel {
  box-sizing: border-box;
  width: min(300px, calc(100vw - 32px), var(--reka-popover-content-available-width, 300px));
  max-height: min(68vh, var(--reka-popover-content-available-height, 520px));
  overflow: auto;
  overscroll-behavior: contain;
  padding: 10px 12px;
  font-size: 12px;
  line-height: 1.5;
  color: var(--text-body);
  z-index: var(--z-dialog);
}
</style>
