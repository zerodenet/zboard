<template>
  <section class="standard-page">
    <PageHeader v-if="!editorOnly" :title="embedded ? '协议前置' : '前置转发服务'" :show-section-navigation="!embedded">
      <template #actions><PageRefreshButton label="刷新前置转发" :loading="loading" @click="load" /><UiButton variant="secondary" @click="openBatch">批量创建固定落地</UiButton><UiButton @click="edit()">创建入口</UiButton></template>
    </PageHeader>
    <TransientFeedback :success="message" :error="error" />
    <section v-if="!editorOnly" class="panel">
      <DataTable v-if="entries.length" caption="前置转发服务" :row-count="entries.length" :min-width="800">
        <thead><tr><th class="table-primary-column">入口名称</th><th data-column-priority="2">A 入口节点</th><th data-column-priority="2">B 落地协议</th><th>对外入口</th><th data-column-priority="3">转发路径</th><th data-column-priority="3">隧道流量</th><th>分配范围</th><th>状态</th><th class="table-action-column">操作</th></tr></thead>
        <tbody><tr v-for="entry in entries" :key="entry.id">
          <td class="table-primary-column"><strong>{{ entry.name }}</strong></td>
          <td data-column-priority="2"><TableText :value="entry.deployment_mode === 'external' ? '外部转发' : entry.node_name" /></td><td data-column-priority="2"><TableText :value="entry.endpoint_name" /></td>
          <td><EndpointAddress :address="entry.address" :port="entry.public_port" /></td>
          <td class="nowrap" data-column-priority="3">{{ entry.deployment_mode === 'external' ? '外部维护' : entry.proxy_pool_id ? '共享代理池' : entry.has_path ? '独立代理路径' : '直连落地' }}</td>
          <td class="nowrap" data-column-priority="3">{{ entry.deployment_mode === 'external' ? '外部维护' : entry.tunnel_observed ? `今日 ${formatCompactBytes(entry.tunnel_bytes_today)} · 累计 ${formatCompactBytes(entry.tunnel_bytes_total)}` : '暂无采样' }}</td>
          <td><TableText :value="entry.node_group_names?.join('、') || '未分配，不下发'" /></td>
          <td><StatusBadge :tone="entry.last_error ? 'danger' : entry.pending ? 'warning' : entry.enabled ? 'success' : 'neutral'">{{ entry.last_error ? '发布失败，等待重试' : entry.pending ? '等待发布' : entry.enabled ? '已启用' : '已停用' }}</StatusBadge><small v-if="entry.last_error" class="entry-error">{{ entry.last_error }}</small></td>
          <td class="table-action-column"><RowActions :label="`${entry.name} 的操作`"><UiButton size="sm" variant="ghost" @click="edit(entry)">编辑</UiButton><UiButton size="sm" variant="danger" @click="remove(entry)">删除</UiButton></RowActions></td>
        </tr></tbody>
      </DataTable>
      <EmptyState v-else title="还没有前置入口" description="登记外部入口，或由面板托管 A 的端口转发；握手和认证由父协议完成。" />
    </section>
    <ModalDialog :open="open" :title="editing ? '编辑前置转发服务' : '创建前置转发服务'" :busy="saving" initial-focus-selector="#entry-name" size="lg" @close="open = false">
      <div ref="formElement" class="modal-form">
        <p v-if="saveErrors.formError.value" class="entry-error" role="alert">{{ saveErrors.formError.value }}</p>
        <FormField label="入口名称" name="entry-name" :error="saveErrors.fields.name" v-slot="{ controlAttrs }" required><UiInput v-bind="controlAttrs" v-model.trim="form.name" maxlength="80" placeholder="例如：香港入口" /></FormField>
        <FormField label="部署方式" name="entry-mode" v-slot="{ controlAttrs }"><UiSelect v-bind="controlAttrs" v-model="form.deployment_mode" :options="[{label:'外部转发',value:'external'},{label:'面板托管',value:'managed'}]" /></FormField>
        <FormField v-if="form.deployment_mode === 'managed'" label="入口节点" name="entry-node" :error="saveErrors.fields.node_id" v-slot="{ controlAttrs }" required><NodeLookup v-bind="controlAttrs" v-model="form.node_id" @select="selectManagedNode" /></FormField>
        <FormField v-if="form.deployment_mode === 'managed'" label="本地监听地址" name="entry-listen-address" :error="saveErrors.fields.listen_address" v-slot="{ controlAttrs }" required><UiInput v-bind="controlAttrs" v-model.trim="form.listen_address" placeholder="0.0.0.0 或 ::" /></FormField>
        <FormField label="落地节点" name="entry-landing-node" v-slot="{ controlAttrs }" required><NodeLookup v-bind="controlAttrs" v-model="landingNode" /></FormField>
        <FormField label="落地协议" name="entry-endpoint" v-slot="{ controlAttrs }" required :error="endpointError || saveErrors.fields.endpoint_id"><UiSelect v-bind="controlAttrs" v-model="form.endpoint_id" :options="endpointOptions" :disabled="!landingNode || endpointLoading" :placeholder="endpointLoading ? '正在加载协议' : '选择落地协议'" /></FormField>
        <FormField label="客户端入口地址" name="entry-address" :error="saveErrors.fields.address" v-slot="{ controlAttrs }" required><UiInput v-bind="controlAttrs" v-model.trim="form.address" placeholder="entry.example.com" /></FormField>
        <FormField label="客户端入口端口" name="entry-public-port" :error="saveErrors.fields.public_port" v-slot="{ controlAttrs }" required><PortInput v-bind="controlAttrs" v-model="form.public_port" /></FormField>
        <FormField v-if="form.deployment_mode === 'managed'" label="本地监听端口" name="entry-listen-port" :error="saveErrors.fields.port" v-slot="{ controlAttrs }" required><PortInput v-bind="controlAttrs" v-model="form.port" /></FormField>
        <FormField label="传输" name="entry-network" :error="saveErrors.fields.network" v-slot="{ controlAttrs }"><UiSelect v-bind="controlAttrs" v-model="form.network" :options="[{label: 'TCP 与 UDP', value: 'tcp_udp'}, {label: '仅 TCP', value: 'tcp'}]" /></FormField>
        <FormField label="服务状态" name="entry-enabled" v-slot="{ controlAttrs }"><UiSelect v-bind="controlAttrs" v-model="form.enabled" :options="[{ label: '启用', value: true }, { label: '停用', value: false }]" /></FormField>
        <FormField v-if="form.deployment_mode === 'managed'" label="转发路径" name="entry-path" v-slot="{ controlAttrs }"><UiSelect v-bind="controlAttrs" v-model="pathMode" :options="pathOptions" /></FormField>
        <ProxyPoolSelectorField
          v-if="form.deployment_mode === 'managed' && pathMode === 'pool'"
          v-model:pool-id="poolID"
          v-model:selector="poolSelector"
          :require-udp="form.network !== 'tcp'"
          :error="saveErrors.fields.proxy_pool_id"
          :selector-error="saveErrors.fields.proxy_pool_selector"
          id-prefix="entry-egress"
        />
        <FormField label="关联节点组" full><NodeGroupMembershipEditor v-model="memberships" :can-add="form.enabled" /></FormField>
      </div>
      <template #footer><UiButton variant="secondary" @click="open = false">取消</UiButton><UiButton :loading="saving" @click="save">{{ form.deployment_mode === 'external' ? '保存入口' : '保存并发布' }}</UiButton></template>
    </ModalDialog>
    <NetworkEntryBatchDialog :open="batchOpen" @close="batchOpen = false" @saved="batchSaved" />
    <ResourceDeletionDialog :target="deletionTarget" kind="entry" @close="deletionTarget = null" @deleted="entryDeleted" />
  </section>
</template>
<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { fetchNetworkEntries, saveNetworkEntry, deleteNetworkEntry, fetchProtocolEndpoints, type AdminNodeListItem, type NetworkEntry, type ProtocolEndpointNodeGroupMembership } from '../api/client'
import NetworkEntryBatchDialog from '../components/NetworkEntryBatchDialog.vue'
import ProxyPoolSelectorField from '../components/ProxyPoolSelectorField.vue'
import ResourceDeletionDialog from '../components/ResourceDeletionDialog.vue'
import PageRefreshButton from '../components/PageRefreshButton.vue'
import DataTable from '../components/DataTable.vue'
import EmptyState from '../components/EmptyState.vue'
import EndpointAddress from '../components/EndpointAddress.vue'
import FormField from '../components/FormField.vue'
import ModalDialog from '../components/ModalDialog.vue'
import NodeLookup from '../components/NodeLookup.vue'
import PageHeader from '../components/PageHeader.vue'
import RowActions from '../components/RowActions.vue'
import StatusBadge from '../components/StatusBadge.vue'
import TableText from '../components/TableText.vue'
import TransientFeedback from '../components/TransientFeedback.vue'
import UiButton from '../components/UiButton.vue'
import PortInput from '../components/PortInput.vue'
import UiInput from '../components/UiInput.vue'
import UiSelect from '../components/UiSelect.vue'
import NodeGroupMembershipEditor from '../components/NodeGroupMembershipEditor.vue'
import { useFormErrors } from '../composables/useFormState'
import { formatCompactBytes } from '../utils/format'
import {buildProtocolNodeGroupMembershipChanges} from '../utils/protocolNodeGroupMembership'
const props=withDefaults(defineProps<{embedded?:boolean;editorOnly?:boolean}>(),{embedded:false,editorOnly:false})
const emit=defineEmits<{saved:[]}>()
const entries = ref<NetworkEntry[]>([]), loading = ref(false), saving = ref(false), open = ref(false)
const error = ref(''), message = ref(''), endpointError = ref(''), endpointLoading = ref(false)
const editing = ref<NetworkEntry | null>(null), landingNode = ref(0), endpointOptions = ref<{label: string; value: number}[]>([])
const form = reactive({deployment_mode: 'external' as 'external' | 'managed', network: 'tcp_udp', name: '', node_id: 0, endpoint_id: 0, address: '', listen_address: '0.0.0.0', port: 10000, public_port: 10000, enabled: true})
const formElement = ref<HTMLElement | null>(null)
const saveErrors = useFormErrors()
const entryFields = Object.fromEntries(['name', 'node_id', 'listen_address', 'endpoint_id', 'address', 'public_port', 'port', 'network', 'proxy_pool_id', 'proxy_pool_selector'].map(field => [field, field]))
const pathMode = ref('direct')
const poolID=ref(0),poolSelector=ref('')
const memberships=ref<ProtocolEndpointNodeGroupMembership[]>([]),originalMemberships=ref<ProtocolEndpointNodeGroupMembership[]>([])
const pathOptions = computed(() => [...(editing.value?.has_path ? [{label: '保留现有代理路径', value: 'keep'}] : []), {label: '直连落地', value: 'direct'}, {label: '使用共享代理池', value: 'pool'}])

function failure(cause: any) { const data = cause?.response?.data; const fields = data?.error?.fields; return [data?.message || cause?.message || '操作失败。', ...Object.values(fields || {})].join(' ') }
async function load() { loading.value = true; error.value = ''; try { entries.value = await fetchNetworkEntries() } catch(cause) { error.value = failure(cause) } finally { loading.value = false } }
let selectionSequence = 0
watch(landingNode, async id => {
  const sequence = ++selectionSequence; endpointOptions.value = []; endpointError.value = ''; form.endpoint_id = 0
  endpointLoading.value = Boolean(id)
  if (!id) return
  try { const rows = await fetchProtocolEndpoints(id); if(sequence !== selectionSequence) return; endpointOptions.value = rows.filter((row: any) => row.is_active).map((row: any) => ({label: row.name, value: row.id})); if(editing.value && endpointOptions.value.some(row => row.value === editing.value?.endpoint_id)) form.endpoint_id = editing.value.endpoint_id }
  catch(cause) { if(sequence === selectionSequence) endpointError.value = failure(cause) }
  finally { if(sequence === selectionSequence) endpointLoading.value = false }
})
function selectManagedNode(node: AdminNodeListItem | null) {
  if (!node || editing.value || form.deployment_mode !== 'managed') return
  if (!form.address) form.address = node.address || ''
  if (form.listen_address === '0.0.0.0' || form.listen_address === '::') {
    form.listen_address = node.address?.includes(':') ? '::' : '0.0.0.0'
  }
}
watch(() => form.deployment_mode, () => saveErrors.clear())
for (const field of ['name', 'node_id', 'listen_address', 'endpoint_id', 'address', 'public_port', 'port', 'network'] as const) {
  watch(() => form[field], () => saveErrors.clear(field))
}
watch(poolID, () => saveErrors.clear('proxy_pool_id'))
watch(poolSelector, () => saveErrors.clear('proxy_pool_selector'))
function edit(entry?: NetworkEntry) {
  editing.value = entry || null; landingNode.value = entry?.landing_node_id || 0; saveErrors.clear(); pathMode.value = entry?.proxy_pool_id ? 'pool' : entry?.has_path ? 'keep' : 'direct';poolID.value=entry?.proxy_pool_id||0;poolSelector.value=entry?.proxy_pool_selector||'';memberships.value=(entry?.node_group_memberships||[]).map(item=>({...item}));originalMemberships.value=memberships.value.map(item=>({...item}))
  Object.assign(form, entry ? {deployment_mode: entry.deployment_mode || 'managed', network: entry.network || 'tcp_udp', name: entry.name, node_id: entry.node_id, endpoint_id: entry.endpoint_id, address: entry.address, listen_address: entry.listen_address || '0.0.0.0', port: entry.port, public_port: entry.public_port, enabled: entry.enabled} : {deployment_mode: 'external', network: 'tcp_udp', name: '', node_id: 0, endpoint_id: 0, address: '', listen_address: '0.0.0.0', port: 10000, public_port: 10000, enabled: true})
  open.value = true
}
async function save() {
  saving.value = true; saveErrors.clear()
  try {
    const { node_id, port, listen_address, ...shared } = form
    const payload: Record<string, unknown> = {
      ...shared,
      revision: editing.value?.revision || 0,
      parent_protocol_id: form.endpoint_id,
      node_group_membership_changes: buildProtocolNodeGroupMembershipChanges(originalMemberships.value, memberships.value),
    }
    if (shared.deployment_mode === 'external') {
      Object.assign(payload, { node_id: 0, port: shared.public_port, proxy_pool_id: 0, proxy_pool_selector: '', path_config: {} })
    } else {
      Object.assign(payload, { node_id, port, listen_address })
      if (pathMode.value === 'direct') Object.assign(payload, { path_config: {}, proxy_pool_id: 0, proxy_pool_selector: '' })
      if (pathMode.value === 'pool') {
        if (!poolID.value) throw new Error('请选择共享代理池。')
        Object.assign(payload, { path_config: {}, proxy_pool_id: poolID.value, proxy_pool_selector: poolSelector.value || '' })
      }
    }
    await saveNetworkEntry(editing.value?.id || 0, payload); open.value = false; message.value = '已保存服务和节点组关联。'; emit('saved'); if(!props.editorOnly) await load()
  } catch (cause) {
    const result = await saveErrors.applyApiError(cause, failure(cause), formElement, entryFields)
    if (!Object.keys(result.fields).length) saveErrors.formError.value = failure(cause)
  } finally { saving.value = false }
}
const batchOpen = ref(false)
function openBatch() { batchOpen.value = true }
async function batchSaved(count: number) {
  batchOpen.value = false
  message.value = `已创建 ${count} 条托管转发，等待配置发布。`
  emit('saved')
  if (!props.editorOnly) await load()
}
const deletionTarget = ref<NetworkEntry | null>(null)
function remove(entry: NetworkEntry) { deletionTarget.value = entry }
async function entryDeleted() {
  deletionTarget.value = null
  message.value = '入口已删除，历史账本保留；运行配置撤除结果请查看发布任务。'
  emit('saved'); if (!props.editorOnly) await load()
}

defineExpose({edit,load,remove})
// The combined page loads a bounded forward projection itself.
onMounted(()=>{if(!props.editorOnly) void load()})
</script>
<style scoped>
.modal-form{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}.modal-form>p{grid-column:1/-1}.modal-form :deep(.form-field-full){grid-column:1/-1}@media(max-width:640px){.modal-form{grid-template-columns:1fr}}.standard-page,.panel{min-width:0;max-width:100%}.panel{overflow:hidden}.path-input{width:100%;font-family:monospace;padding:12px;border:1px solid var(--line);border-radius:8px;resize:vertical}.entry-error{color:var(--danger);overflow-wrap:anywhere}pre{white-space:pre-wrap;overflow-wrap:anywhere}.nowrap{white-space:nowrap}
</style>
