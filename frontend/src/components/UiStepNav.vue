<template>
  <nav class="ui-step-nav" :aria-label="label">
    <ol class="ui-step-list">
      <li v-for="step in steps" :key="step.id" class="ui-step-item" :class="{ 'is-active': current === step.id, 'is-complete': current > step.id }">
        <UiButton
          type="button"
          variant="ghost"
          class="ui-step-button"
          :class="{ 'is-active': current === step.id, 'is-complete': current > step.id }"
          :disabled="step.id > maxStep"
          :aria-current="current === step.id ? 'step' : undefined"
          @click="$emit('select', step.id)"
        >
          <span class="ui-step-index">
            <UiIcon v-if="current > step.id" name="check" />
            <span v-else>{{ step.id }}</span>
          </span>
          <span class="ui-step-title">{{ step.title }}</span>
        </UiButton>
      </li>
    </ol>
  </nav>
</template>

<script setup lang="ts">
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'

withDefaults(defineProps<{
  steps: Array<{ id: number; title: string }>
  current: number
  maxStep: number
  label?: string
}>(), {
  label: '流程步骤',
})

defineEmits<{ select: [step: number] }>()
</script>

<style scoped>
.ui-step-nav {
  padding-bottom: 14px;
  border-bottom: 1px solid var(--border);
}

.ui-step-list {
  display: flex;
  align-items: center;
  gap: 10px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.ui-step-item {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.ui-step-item:not(:last-child) {
  flex: 1 1 auto;
}

.ui-step-item:not(:last-child)::after {
  content: '';
  flex: 1 1 20px;
  height: 1px;
  background: var(--border);
  transition: background-color .15s ease;
}

.ui-step-item.is-complete:not(:last-child)::after {
  background: var(--primary-border);
}

:deep(.ui-step-button.ui-button) {
  min-width: 0;
  min-height: 30px;
  justify-content: flex-start;
  gap: 7px;
  padding: 3px 6px 3px 2px;
  border: 0;
  border-radius: 6px;
  color: var(--muted-foreground);
  background: transparent;
  font-weight: 500;
  white-space: nowrap;
}

:deep(.ui-step-button.ui-button:hover:not(:disabled)) {
  color: var(--foreground);
  background: var(--surface-subtle);
}

:deep(.ui-step-button.ui-button:disabled) {
  opacity: .72;
}

:deep(.ui-step-button.ui-button.is-active) {
  color: var(--foreground);
  font-weight: 600;
}

:deep(.ui-step-button.ui-button.is-complete) {
  color: var(--text-body);
}

.ui-step-index {
  width: 22px;
  height: 22px;
  display: inline-grid;
  place-items: center;
  flex: 0 0 auto;
  border: 1px solid var(--input);
  border-radius: 999px;
  color: var(--muted-foreground);
  background: var(--card);
  font-size: 11px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  transition: background-color .15s ease, border-color .15s ease, color .15s ease;
}

:deep(.ui-step-button.is-active) .ui-step-index {
  border-color: var(--primary);
  color: var(--primary-foreground);
  background: var(--primary);
}

:deep(.ui-step-button.is-complete) .ui-step-index {
  border-color: var(--success-border);
  color: var(--success);
  background: var(--success-soft);
}

.ui-step-index .ui-icon {
  width: 12px;
  height: 12px;
  stroke-width: 2.5;
}

.ui-step-title {
  min-width: 0;
  font-size: 13px;
  line-height: 1.3;
}

@media (max-width: 560px) {
  .ui-step-list { gap: 6px; }
  .ui-step-item { gap: 6px; }
  .ui-step-title { font-size: 12px; }
}
</style>
