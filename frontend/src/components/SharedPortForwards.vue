<template>
  <section class="stack">
    <PageHeader title="端口转发">
      <template #actions>
        <UiSelect v-model="period" :options="periodOptions" aria-label="流量统计周期" />
        <PageRefreshButton label="刷新端口转发" :loading="resource.loading.value" @click="resource.load()" />
        <UiButton type="button" @click="openEditor">批量创建</UiButton>
      </template>
    </PageHeader>
    <TransientFeedback :success="message" :error="actionError || resource.error.value" />
    <DataTable v-if="rows.length" caption="TCP/UDP 端口转发" :row-count="rows.length" :min-width="900">
      <thead><tr><th>监听节点</th><th>监听地址</th><th>转发目标</th><th>上行</th><th>下行</th><th>合计</th><th>状态</th><th>操作</th></tr></thead>
      <tbody>
        <tr v-for="row in rows" :key="row.id">
          <td>{{ row.node_name }}</td>
          <td><EndpointAddress :address="row.listen_address" :port="row.port" /></td>
          <td><EndpointAddress :address="row.target_address" :port="row.target_port" /></td>
          <td>{{ row.bytes_up == null ? '—' : formatBytes(row.bytes_up) }}</td>
          <td>{{ row.bytes_down == null ? '—' : formatBytes(row.bytes_down) }}</td>
          <td>{{ row.observed ? formatBytes((row.bytes_up ?? 0) + (row.bytes_down ?? 0)) : '暂无采集数据' }}</td>
          <td>
            <StatusBadge :tone="row.last_error ? 'danger' : row.pending ? 'warning' : row.enabled ? 'success' : 'neutral'">{{ row.last_error ? '发布失败' : row.pending ? '等待发布' : row.enabled ? '已启用' : '已停用' }}</StatusBadge>
            <small v-if="row.last_error" class="publish-error">{{ row.last_error }}</small>
          </td>
          <td><RowActions :label="`端口 ${row.port} 的操作`">
            <UiButton type="button" size="sm" variant="ghost" :disabled="busyID === row.id" @click="change(row, !row.enabled)">{{ row.enabled ? '停用' : '启用' }}</UiButton>
            <UiButton type="button" size="sm" variant="danger" :disabled="busyID === row.id" @click="remove(row)">删除</UiButton>
          </RowActions></td>
        </tr>
      </tbody>
    </DataTable>
    <EmptyState v-else-if="!resource.loading.value && !resource.error.value" title="还没有端口转发" description="选择监听节点，批量添加 TCP/UDP 端口映射。" />

    <ModalDialog :open="editing" :busy="saving" title="批量创建 TCP/UDP 转发" @close="editing = false">
      <form id="shared-port-forward-form" class="stack" novalidate @submit.prevent="submit">
        <p v-if="formError" class="publish-error" role="alert">{{ formError }}</p>
        <FormField v-slot="{ controlAttrs }" label="监听节点" name="port-forward-node" required><NodeLookup v-model="form.node_id" v-bind="controlAttrs" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="本地监听地址" name="port-forward-listen" required><UiInput v-model.trim="form.listen_address" v-bind="controlAttrs" placeholder="0.0.0.0 或节点内网 IP" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="目标来源" name="port-forward-source"><UiSelect v-model="form.source" v-bind="controlAttrs" :options="targetSources" /></FormField>
        <FormField v-if="form.source === 'node'" v-slot="{ controlAttrs }" label="目标节点" name="port-forward-target-node" required><NodeLookup v-model="form.target_node" v-bind="controlAttrs" @select="selectTargetNode" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="目标地址" name="port-forward-target" required><UiInput v-model.trim="form.target_address" v-bind="controlAttrs" :placeholder="form.source === 'local' ? '127.0.0.1' : '目标 IP 或域名'" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="端口映射" name="port-forward-mappings" hint="每行填写监听端口和目标端口，中间用空格分隔。支持端口段，例如 30001-30005 443-447。" required><UiTextarea v-model.trim="form.mappings" v-bind="controlAttrs" rows="5" placeholder="30001 443" /></FormField>
      </form>
      <template #footer="{ requestClose }">
        <UiButton type="button" variant="secondary" @click="requestClose">取消</UiButton>
        <UiButton type="submit" form="shared-port-forward-form" :loading="saving">保存并发布</UiButton>
      </template>
    </ModalDialog>
  </section>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref, watch } from 'vue'
import { changeSharedPortForward, createSharedPortForwards, fetchSharedPortForwards, type AdminNodeListItem, type SharedPortForward } from '../api/client'
import { useRemoteResource } from '../composables/useRemoteResource'
import { confirmAction } from '../utils/feedback'
import { formatBytes } from '../utils/format'
import { parsePortForwardMappings } from '../utils/portForwardBatch'
import DataTable from './DataTable.vue'
import EmptyState from './EmptyState.vue'
import EndpointAddress from './EndpointAddress.vue'
import FormField from './FormField.vue'
import ModalDialog from './ModalDialog.vue'
import NodeLookup from './NodeLookup.vue'
import PageHeader from './PageHeader.vue'
import PageRefreshButton from './PageRefreshButton.vue'
import RowActions from './RowActions.vue'
import StatusBadge from './StatusBadge.vue'
import TransientFeedback from './TransientFeedback.vue'
import UiButton from './UiButton.vue'
import UiInput from './UiInput.vue'
import UiSelect from './UiSelect.vue'
import UiTextarea from './UiTextarea.vue'

const period = ref('month')
const periodOptions = [{ label: '本月（UTC）', value: 'month' }, { label: '今日（UTC）', value: 'today' }, { label: '累计', value: 'all' }]
const targetSources = [{ label: '外部地址', value: 'address' }, { label: 'ZBoard 节点', value: 'node' }, { label: '监听节点本机', value: 'local' }]
const resource = useRemoteResource<SharedPortForward[]>({
  initial: () => [],
  fetch: ({ signal }) => fetchSharedPortForwards(period.value, { signal }),
  errorMessage: '端口转发加载失败。',
})
const { data: rows } = resource
const form = reactive({ node_id: 0, listen_address: '0.0.0.0', source: 'address', target_node: 0, target_address: '', mappings: '' })
const busyID = ref(0)
const editing = ref(false)
const saving = ref(false)
const message = ref('')
const actionError = ref('')
const formError = ref('')

function openEditor() {
  Object.assign(form, { node_id: 0, listen_address: '0.0.0.0', source: 'address', target_node: 0, target_address: '', mappings: '' })
  formError.value = ''
  editing.value = true
}

watch(() => form.source, source => {
  form.target_node = 0
  form.target_address = source === 'local' ? '127.0.0.1' : ''
})
watch(period, () => { void resource.load() })
onMounted(() => { void resource.load() })

function selectTargetNode(node: AdminNodeListItem | null) {
  if (form.source === 'node') form.target_address = node?.address || ''
}

async function submit() {
  if (saving.value) return
  formError.value = ''
  if (!form.node_id || !form.listen_address || !form.target_address || (form.source === 'node' && !form.target_node)) {
    formError.value = '请填写监听节点、监听地址和目标地址。'
    return
  }
  saving.value = true
  try {
    const mappings = parsePortForwardMappings(form.mappings, form.target_address)
    await createSharedPortForwards({ node_id: form.node_id, listen_address: form.listen_address, mappings })
    editing.value = false
    message.value = `已创建 ${mappings.length} 条转发，等待配置发布。`
    await resource.load()
  } catch (cause: any) {
    formError.value = cause?.response?.data?.message || cause?.message || '端口转发保存失败。'
  } finally {
    saving.value = false
  }
}

async function change(row: SharedPortForward, enabled?: boolean) {
  busyID.value = row.id
  actionError.value = ''
  try {
    await changeSharedPortForward(row.id, enabled)
    message.value = '配置已保存，等待节点发布。'
    await resource.load()
  } catch (cause: any) {
    actionError.value = cause?.response?.data?.message || '端口转发修改失败。'
  } finally {
    busyID.value = 0
  }
}

async function remove(row: SharedPortForward) {
  if (await confirmAction({ title: `删除端口 ${row.port} 的转发`, message: '节点发布配置后将撤除该监听。', confirmText: '删除', tone: 'danger' })) {
    await change(row)
  }
}
</script>

<style scoped>
.publish-error { display: block; color: var(--danger); overflow-wrap: anywhere; }
</style>
