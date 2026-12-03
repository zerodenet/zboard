<template>
  <section class="standard-page">
    <PageHeader title="转发管理" />
    <UiTabs v-model="section" :items="sections" label="转发管理分区" />
    <UiSection v-if="section === 'pools'" variant="outlined"><NodeProxyPools /></UiSection>
    <SharedPortForwards v-else-if="section === 'ports'" />
    <NetworkEntries v-else embedded />
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import SharedPortForwards from '../components/SharedPortForwards.vue'
import NetworkEntries from './NetworkEntries.vue'
import NodeProxyPools from '../components/NodeProxyPools.vue'
import PageHeader from '../components/PageHeader.vue'
import UiSection from '../components/UiSection.vue'
import UiTabs from '../components/UiTabs.vue'

const section = ref('pools')
const sections = [{ value: 'pools', label: '代理池' }, { value: 'ports', label: '端口转发' }, { value: 'forward', label: '协议前置' }]
</script>
