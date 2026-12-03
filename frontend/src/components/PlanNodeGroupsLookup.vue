<template>
  <div class="plan-group-picker">
    <NodeGroupLookup
      v-bind="$attrs"
      :model-value="0"
      :exclude-ids="modelValue"
      :disabled="modelValue.length >= 100"
      placeholder="搜索并添加节点组"
      @select="addGroup"
    />
    <ul v-if="modelValue.length" class="plan-group-selection" aria-label="已选节点组">
      <li v-for="id in modelValue" :key="id">
        <span>{{ groupName(id) }}</span>
        <Tooltip :text="`移除 ${groupName(id)}`">
          <UiButton
            class="plan-group-remove"
            variant="ghost"
            size="sm"
            icon
            :aria-label="`移除 ${groupName(id)}`"
            @click="removeGroup(id)"
          >
            <UiIcon name="close" />
          </UiButton>
        </Tooltip>
      </li>
    </ul>
  </div>
</template>

<script setup lang="ts">
import { reactive } from 'vue'
import type { PlanNodeGroupSummary } from '../api/client'
import NodeGroupLookup from './NodeGroupLookup.vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import Tooltip from './ui/Tooltip.vue'

defineOptions({ inheritAttrs: false })
const props = defineProps<{ modelValue: number[]; groups?: PlanNodeGroupSummary[] }>()
const emit = defineEmits<{ 'update:modelValue': [ids: number[]] }>()
const addedNames = reactive(new Map<number, string>())
function groupName(id: number) {
  return addedNames.get(id) || props.groups?.find(group => group.id === id)?.name || `节点组 #${id}`
}
function addGroup(group: PlanNodeGroupSummary | null) {
  if (!group || props.modelValue.includes(group.id) || props.modelValue.length >= 100) return
  addedNames.set(group.id, group.name)
  emit('update:modelValue', [...props.modelValue, group.id])
}
function removeGroup(id: number) {
  emit('update:modelValue', props.modelValue.filter(groupID => groupID !== id))
}
</script>

<style scoped>
.plan-group-picker { display: grid; gap: 6px; min-width: 0; }
.plan-group-selection {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin: 0;
  padding: 0;
  list-style: none;
}
.plan-group-selection li {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  max-width: 100%;
  padding: 1px 2px 1px 8px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--surface-subtle);
  color: var(--foreground);
  font-size: 12px;
  line-height: 1.4;
}
.plan-group-selection span { min-width: 0; overflow-wrap: anywhere; }
.plan-group-remove { flex: none; }
</style>
