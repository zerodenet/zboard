<template>
  <ModalDialog :open="open" :busy="saving" title="批量创建固定落地转发" size="xl" @close="emit('close')">
    <form id="network-entry-batch-form" ref="formElement" class="batch-form" novalidate @submit.prevent="save">
      <PageAlert v-if="errors.formError.value" tone="danger">{{ errors.formError.value }}<p v-if="errors.fields.ports">{{ errors.fields.ports }}</p></PageAlert>
      <div class="batch-settings">
        <FormField v-slot="{ controlAttrs }" label="监听节点" name="batch-listen-node" :error="errors.fields.node_id" required>
          <NodeLookup v-model="nodeID" v-bind="controlAttrs" />
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="本地监听地址" name="batch-listen-address" :error="errors.fields.listen_address" required>
          <UiInput v-model.trim="listenAddress" v-bind="controlAttrs" placeholder="0.0.0.0 或 节点内网 IP" />
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="前置公网地址" name="batch-public-address" :error="errors.fields.address" hint="填写客户端连接的前置 IP 或域名。" required>
          <UiInput v-model.trim="address" v-bind="controlAttrs" placeholder="front.example.com" />
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="落地节点" name="batch-landing-node" :error="errors.fields.landing_node" :hint="landingError" required>
          <NodeLookup v-model="landingNodeID" v-bind="controlAttrs" />
        </FormField>
      </div>
      <div v-for="(row, index) in rows" :key="row.key" class="batch-row">
        <FormField v-slot="{ controlAttrs }" label="落地协议" :name="`batch-endpoint-${row.key}`" :error="errors.fields[`endpoint-${row.key}`]" required>
          <UiSelect v-model="row.endpoint_id" v-bind="controlAttrs" :options="endpointOptions" :disabled="landingLoading" placeholder="选择落地协议" />
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="监听端口" :name="`batch-port-${row.key}`" :error="errors.fields[`listen-${row.key}`]" required>
          <PortInput v-model="row.port" v-bind="controlAttrs" />
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="前置对外端口" :name="`batch-public-port-${row.key}`" :error="errors.fields[`public-${row.key}`]" required>
          <PortInput v-model="row.public_port" v-bind="controlAttrs" />
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="传输" :name="`batch-network-${row.key}`">
          <UiSelect v-model="row.network" v-bind="controlAttrs" :options="networkOptions" />
        </FormField>
        <UiButton type="button" variant="ghost" :aria-label="`删除第 ${index + 1} 条转发`" :disabled="rows.length === 1" @click="rows.splice(index, 1)">删除</UiButton>
      </div>
      <div class="batch-actions">
        <UiButton type="button" variant="secondary" :disabled="rows.length >= 100" @click="addRow">添加一行</UiButton>
        <UiButton type="button" variant="secondary" :disabled="!missingEndpoints.length || populatedRowCount + missingEndpoints.length > 100" @click="addEndpoints">填入落地协议及端口</UiButton>
      </div>
    </form>
    <template #footer="{ requestClose }">
      <UiButton type="button" variant="secondary" :disabled="saving" @click="requestClose">取消</UiButton>
      <UiButton type="submit" form="network-entry-batch-form" :loading="saving">保存并发布</UiButton>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { createNetworkEntriesBatch, fetchProtocolEndpoints, type NetworkEntryBatchPort, type ProtocolEndpointListItem } from '../api/client'
import { useFormErrors } from '../composables/useFormState'
import { isIntegerInRange } from '../utils/validation'
import PageAlert from './PageAlert.vue'
import FormField from './FormField.vue'
import ModalDialog from './ModalDialog.vue'
import NodeLookup from './NodeLookup.vue'
import PortInput from './PortInput.vue'
import UiButton from './UiButton.vue'
import UiInput from './UiInput.vue'
import UiSelect from './UiSelect.vue'

const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: []; saved: [count: number] }>()
const nodeID = ref(0)
const landingNodeID = ref(0)
const address = ref('')
const listenAddress = ref('0.0.0.0')
const rows = ref<(NetworkEntryBatchPort & { key: number })[]>([])
const endpoints = ref<{ id: number; name: string; port: number }[]>([])
const saving = ref(false)
const landingLoading = ref(false)
const errors = useFormErrors()
const formElement = ref<HTMLElement | null>(null)
const landingError = ref('')
const networkOptions = [{ label: 'TCP 与 UDP', value: 'tcp_udp' }, { label: '仅 TCP', value: 'tcp' }]
const endpointOptions = computed(() => endpoints.value.map(endpoint => ({ label: `${endpoint.name} · ${endpoint.port}`, value: endpoint.id })))
const emptyInitialRow = computed(() => rows.value.length === 1 && rows.value.every(row => !row.endpoint_id && !row.port && !row.public_port))
const populatedRowCount = computed(() => emptyInitialRow.value ? 0 : rows.value.length)
const missingEndpoints = computed(() => endpoints.value.filter(endpoint => !rows.value.some(row => row.endpoint_id === endpoint.id)))
let nextKey = 0

function addRow() {
  rows.value.push({ key: ++nextKey, endpoint_id: 0, port: 0, public_port: 0, network: 'tcp_udp' })
}

function addEndpoints() {
  if (emptyInitialRow.value) rows.value = []
  for (const endpoint of missingEndpoints.value) {
    rows.value.push({ key: ++nextKey, endpoint_id: endpoint.id, port: endpoint.port, public_port: endpoint.port, network: 'tcp_udp' })
  }
}

watch(() => props.open, open => {
  if (!open) return
  nodeID.value = 0
  landingNodeID.value = 0
  address.value = ''
  listenAddress.value = '0.0.0.0'
  errors.clear()
  rows.value = []
  addRow()
}, { immediate: true })

watch([landingNodeID, () => props.open], async ([id, open], _previous, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  endpoints.value = []
  landingError.value = ''
  landingLoading.value = false
  if (!open) return
  for (const row of rows.value) row.endpoint_id = 0
  if (!id) return
  landingLoading.value = true
  try {
    const items: ProtocolEndpointListItem[] = await fetchProtocolEndpoints(id, { signal: controller.signal })
    if (controller.signal.aborted) return
    endpoints.value = items.filter(item => item.is_active).map(item => ({ id: item.id, name: item.name, port: item.public_port || item.port }))
  } catch {
    if (!controller.signal.aborted) landingError.value = '落地协议加载失败，请重新选择落地节点。'
  } finally {
    if (!controller.signal.aborted) landingLoading.value = false
  }
})

watch(nodeID, () => errors.clear('node_id'))
watch(listenAddress, () => errors.clear('listen_address'))
watch(address, () => errors.clear('address'))
watch(landingNodeID, () => errors.clear('landing_node'))
watch(rows, () => {
  errors.clear('ports')
  for (const row of rows.value) {
    if (row.endpoint_id) errors.clear(`endpoint-${row.key}`)
    if (isIntegerInRange(row.port, 1, 65535)) errors.clear(`listen-${row.key}`)
    if (isIntegerInRange(row.public_port, 1, 65535)) errors.clear(`public-${row.key}`)
  }
}, { deep: true })

async function save() {
  if (saving.value) return
  const fields: Record<string, string> = {}
  if (!nodeID.value) fields.node_id = '请选择监听节点。'
  if (!listenAddress.value) fields.listen_address = '请输入本地监听地址。'
  if (!address.value) fields.address = '请输入前置公网地址。'
  if (!landingNodeID.value) fields.landing_node = '请选择落地节点。'
  for (const row of rows.value) {
    if (!row.endpoint_id) fields[`endpoint-${row.key}`] = '请选择落地协议。'
    if (!isIntegerInRange(row.port, 1, 65535)) fields[`listen-${row.key}`] = '请输入 1–65535 的端口。'
    if (!isIntegerInRange(row.public_port, 1, 65535)) fields[`public-${row.key}`] = '请输入 1–65535 的端口。'
  }
  if (!await errors.applyValidation(fields, formElement)) return
  saving.value = true
  try {
    const ports = rows.value.map(({ endpoint_id, port, public_port, network }) => ({ endpoint_id, port, public_port, network }))
    const entries = await createNetworkEntriesBatch({ node_id: nodeID.value, address: address.value, listen_address: listenAddress.value, ports })
    emit('saved', entries.length)
  } catch (cause) {
    await errors.applyApiError(cause, '批量创建失败，请重试。', formElement, { configuration: 'ports', node_id: 'node_id', listen_address: 'listen_address', address: 'address', ports: 'ports' })
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.batch-form { display: grid; gap: 16px; }
.batch-settings { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
.batch-row { display: grid; grid-template-columns: minmax(0, 2fr) repeat(3, minmax(0, 1fr)) auto; gap: 8px; align-items: end; }
.batch-actions { display: flex; flex-wrap: wrap; gap: 8px; }
@media (max-width: 680px) {
  .batch-settings, .batch-row { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .batch-row { border-top: 1px solid var(--line); padding-top: 12px; }
}
</style>
