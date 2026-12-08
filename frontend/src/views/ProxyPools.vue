<template>
  <section class="standard-page">
    <PageHeader title="转发与代理池">
      <template #actions>
        <UiButton as-child variant="ghost" size="sm">
          <RouterLink to="/admin/protocols">管理协议节点</RouterLink>
        </UiButton>
      </template>
    </PageHeader>
    <UiTabs v-model="section" :items="sections" label="转发与代理池分区" />
    <UiSection v-if="section === 'pools'" variant="outlined"><NodeProxyPools /></UiSection>
    <SharedPortForwards v-else />
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import SharedPortForwards from '../components/SharedPortForwards.vue'
import NodeProxyPools from '../components/NodeProxyPools.vue'
import PageHeader from '../components/PageHeader.vue'
import UiButton from '../components/UiButton.vue'
import UiSection from '../components/UiSection.vue'
import UiTabs from '../components/UiTabs.vue'

const section = ref('pools')
const sections = [
  { value: 'pools', label: '共享代理池' },
  { value: 'ports', label: '端口转发' },
]
</script>
