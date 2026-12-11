<template>
  <section class="standard-page">
    <PageHeader
      title="转发与代理池"
      :description="section === 'pools' ? '共享代理池供节点协议与跳板转发作为流量出站（分流 / 链式代理 / 故障转移）。' : '独立 TCP/UDP 透明端口转发，直接转发原始流量，不进入用户订阅。'"
    >
      <template #actions>
        <UiButton as-child variant="secondary" size="sm">
          <RouterLink to="/admin/protocols">管理节点协议</RouterLink>
        </UiButton>
      </template>
    </PageHeader>
    <UiTabs v-model="section" :items="sections" label="代理池与端口转发分区" />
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

<style scoped>
.pool-scope-hint {
  margin: 0;
  color: var(--muted-foreground);
  font-size: 12px;
}
</style>
