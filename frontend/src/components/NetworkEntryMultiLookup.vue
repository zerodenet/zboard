<template>
  <EndpointMultiLookup :model-value="modelValue" service-kind="forward" placeholder="搜索前置入口名称或地址" @update:model-value="$emit('update:modelValue', $event)" />
</template>

<script setup lang="ts">
import EndpointMultiLookup from './EndpointMultiLookup.vue'
defineProps<{ modelValue: number[] }>()
defineEmits<{ 'update:modelValue': [number[]] }>()
</script>
