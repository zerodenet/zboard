<template>
  <section class="stack">
    <DataWorkbench :total="resource.loaded.value ? rows.length : undefined" :loading="resource.loading.value" :refreshing="resource.refreshing.value">
      <template #filters>
        <WorkbenchFilterSelect v-model="period" :options="periodOptions" label="流量统计周期" :clearable="false" />
      </template>
      <template #actions>
        <PageRefreshButton label="刷新端口转发" :loading="resource.loading.value" @click="resource.load()" />
        <UiButton type="button" variant="secondary" @click="openEditor('batch')">批量创建</UiButton>
        <UiButton type="button" @click="openEditor('single')">创建转发</UiButton>
      </template>
      <TransientFeedback :success="message" :error="actionError || resource.error.value" />
      <TableSkeleton v-if="resource.loading.value && !resource.loaded.value" label="正在加载端口转发" :columns="forwardColumns.length" />
      <DataTable v-else-if="rows.length" caption="TCP/UDP 端口转发" :row-count="rows.length" :min-width="860" :columns="forwardColumns" :rows="rows">
        <template #cell-listen_address="{ row }"><EndpointAddress :address="row.listen_address" :port="row.port" /></template>
        <template #cell-target_address="{ row }"><EndpointAddress :address="row.target_address" :port="row.target_port" /></template>
        <template #cell-bytes_up="{ row }">{{ row.bytes_up == null ? '—' : formatBytes(row.bytes_up) }}</template>
        <template #cell-bytes_down="{ row }">{{ row.bytes_down == null ? '—' : formatBytes(row.bytes_down) }}</template>
        <template #cell-total="{ row }">{{ row.observed ? formatBytes((row.bytes_up ?? 0) + (row.bytes_down ?? 0)) : '暂无采集数据' }}</template>
        <template #cell-enabled="{ row }">
          <div class="forward-state">
            <UiSwitch :model-value="row.enabled" :disabled="busyIDs.has(row.id)" :aria-label="`${row.node_name} 端口 ${row.port} 转发`"
              :aria-describedby="busyIDs.has(row.id) || row.pending || row.last_error ? `port-forward-state-${row.id}` : undefined"
              @update:model-value="value => change(row, value)" />
            <small v-if="busyIDs.has(row.id)" :id="`port-forward-state-${row.id}`" class="forward-pending" role="status">正在保存</small>
            <div v-else-if="row.last_error" :id="`port-forward-state-${row.id}`" class="forward-publish-error">
              <small>发布失败</small>
              <TableText :value="row.last_error" />
            </div>
            <small v-else-if="row.pending" :id="`port-forward-state-${row.id}`" class="forward-pending" role="status">节点待发布</small>
          </div>
        </template>
        <template #cell-actions="{ row }">
          <RowActions :label="`端口 ${row.port} 的操作`">
            <UiButton type="button" size="sm" variant="ghost" :disabled="busyIDs.has(row.id)" @click="openEditor('single', row)">编辑</UiButton>
            <UiButton type="button" size="sm" variant="danger" :disabled="busyIDs.has(row.id)" @click="remove(row)">删除</UiButton>
          </RowActions>
        </template>
      </DataTable>
      <EmptyState v-else-if="!resource.error.value" title="还没有端口转发" description="选择监听节点，添加 TCP/UDP 端口映射。" />
    </DataWorkbench>

    <ModalDialog :open="editing" :busy="saving" :dirty="draft.dirty.value" :title="editorTitle" @close="editing = false">
      <form id="shared-port-forward-form" ref="formElement" class="stack" novalidate @submit.prevent="submit">
        <PageAlert v-if="errors.formError.value" tone="danger">{{ errors.formError.value }}</PageAlert>
        <FormField v-slot="{ controlAttrs }" label="监听节点" name="port-forward-node" :error="errors.fields.node_id" required>
          <UiInput v-if="editingRule" :value="editingRule.node_name" v-bind="controlAttrs" readonly />
          <NodeLookup v-else v-model="form.node_id" v-bind="controlAttrs" />
        </FormField>
        <div class="forward-fields" :class="{ 'forward-fields-single': mode === 'single' }">
          <FormField v-slot="{ controlAttrs }" label="本地监听地址" name="port-forward-listen" :error="errors.fields.listen_address" required><UiInput v-model.trim="form.listen_address" v-bind="controlAttrs" placeholder="0.0.0.0 或节点内网 IP" /></FormField>
          <FormField v-if="mode === 'single'" v-slot="{ controlAttrs }" label="监听端口" name="port-forward-listen-port" :error="errors.fields.port" required><PortInput v-model="form.port" v-bind="controlAttrs" /></FormField>
        </div>
        <FormField v-slot="{ controlAttrs }" label="目标来源" name="port-forward-source"><UiSelect v-model="form.source" v-bind="controlAttrs" :options="targetSources" /></FormField>
        <FormField v-if="form.source === 'node'" v-slot="{ controlAttrs }" label="目标节点" name="port-forward-target-node" :error="errors.fields.target_node" required><NodeLookup v-model="form.target_node" v-bind="controlAttrs" @select="selectTargetNode" /></FormField>
        <FormField v-if="targetNode" v-slot="{ controlAttrs }" label="目标候选" name="port-forward-target-candidate" :hint="protocolHint">
          <UiSelect :model-value="0" v-bind="controlAttrs" :options="targetCandidates" @update:model-value="applyTargetCandidate" />
        </FormField>
        <div class="forward-fields" :class="{ 'forward-fields-single': mode === 'single' || form.fixed_batch_target }">
          <FormField v-slot="{ controlAttrs }" label="目标地址" name="port-forward-target" :error="errors.fields.target_address" required>
            <UiInput v-model.trim="form.target_address" v-bind="controlAttrs" :placeholder="form.source === 'local' ? '127.0.0.1' : '目标 IP 或域名'" />
          </FormField>
          <FormField v-if="mode === 'single' || form.fixed_batch_target" v-slot="{ controlAttrs }" label="目标端口" name="port-forward-target-port" :error="errors.fields.target_port" required>
            <PortInput v-model="form.target_port" v-bind="controlAttrs" />
          </FormField>
        </div>
        <div v-if="mode === 'batch' && form.fixed_batch_target">
          <UiButton type="button" variant="ghost" size="sm" @click="form.fixed_batch_target = false">按映射填写目标端口</UiButton>
        </div>
        <section v-if="mode === 'batch'" class="batch-mappings" aria-labelledby="forward-mappings-heading">
          <div class="batch-mappings-header">
            <h3 id="forward-mappings-heading">端口映射</h3>
            <UiSegmentedControl v-model="form.batch_input" label="端口映射录入方式" :options="batchInputOptions" />
          </div>
          <template v-if="form.batch_input === 'groups'">
            <div v-for="(group, index) in form.groups" :key="group.id" class="batch-mapping-group">
              <div class="batch-mapping-fields">
                <FormField v-slot="{ controlAttrs }" :label="group.kind === 'range' ? '监听起始端口' : '监听端口'" :name="`forward-listen-port-${group.id}`">
                  <UiInput v-model.trim="group.listen" v-bind="controlAttrs" inputmode="numeric" placeholder="24310" />
                </FormField>
                <FormField v-if="group.kind === 'range'" v-slot="{ controlAttrs }" label="监听结束端口" :name="`forward-listen-end-${group.id}`">
                  <UiInput v-model.trim="group.listenEnd" v-bind="controlAttrs" inputmode="numeric" placeholder="24318" />
                </FormField>
                <FormField v-if="!form.fixed_batch_target" v-slot="{ controlAttrs }" :label="group.kind === 'range' && !group.fixedTarget ? '目标起始端口' : '目标端口'" :name="`forward-target-port-${group.id}`">
                  <UiInput v-model.trim="group.target" v-bind="controlAttrs" inputmode="numeric" placeholder="24311" />
                </FormField>
                <UiButton v-if="form.groups.length > 1 || group.kind === 'range'" type="button" variant="ghost" size="sm" icon :aria-label="`移除第 ${index + 1} 组端口`" @click="removeGroup(index)"><UiIcon name="close" /></UiButton>
              </div>
              <div v-if="group.kind === 'range'" class="batch-range-options">
                <FormField v-slot="{ controlAttrs }" label="取号间隔" :name="`forward-step-${group.id}`">
                  <UiSelect v-model="group.step" v-bind="controlAttrs" :options="stepOptions" />
                </FormField>
                <FormField v-if="group.step === 0" v-slot="{ controlAttrs }" label="自定义步长" :name="`forward-custom-step-${group.id}`">
                  <UiInput v-model.number="group.customStep" v-bind="controlAttrs" type="number" min="1" max="65535" step="1" />
                </FormField>
                <label v-if="!form.fixed_batch_target" class="batch-fixed-target">
                  <UiCheckbox v-model="group.fixedTarget" /> 使用同一个目标端口
                </label>
              </div>
            </div>
            <div class="batch-range-options">
              <UiButton type="button" variant="secondary" size="sm" @click="addGroup('pair')">添加一条</UiButton>
              <UiButton type="button" variant="secondary" size="sm" @click="addGroup('range')">添加端口段</UiButton>
            </div>
          </template>
          <FormField v-else v-slot="{ controlAttrs }" label="粘贴端口映射" name="port-forward-mappings" :hint="form.fixed_batch_target ? '每行一个监听端口或端口段。' : '每行一组监听端口和目标端口，支持空格或制表符分隔。'" required>
            <UiTextarea v-if="form.fixed_batch_target" v-model.trim="form.protocol_ports" v-bind="controlAttrs" rows="4" placeholder="24310-24318" />
            <UiTextarea v-else v-model.trim="form.mappings" v-bind="controlAttrs" rows="4" placeholder="24310 24311" />
          </FormField>
          <p v-if="errors.fields.mappings" class="batch-mapping-error" role="alert" tabindex="-1" data-form-error>{{ errors.fields.mappings }}</p>
          <details v-if="batchResult.mappings.length" class="batch-preview" open>
            <summary>映射预览 · {{ batchResult.mappings.length }} 条</summary>
            <ul aria-label="监听端口到目标端口">
              <li v-for="mapping in batchResult.mappings" :key="mapping.port">{{ mapping.port }} <span aria-hidden="true">→</span><span class="sr-only">转发到</span> {{ mapping.target_port }}</li>
            </ul>
          </details>
        </section>
      </form>
      <template #footer="{ requestClose }">
        <UiButton type="button" variant="secondary" @click="requestClose">取消</UiButton>
        <UiButton type="submit" form="shared-port-forward-form" :loading="saving" :disabled="Boolean(editingRule) && !draft.dirty.value">{{ editingRule?.enabled === false ? '保存修改' : '保存并发布' }}</UiButton>
      </template>
    </ModalDialog>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { changeSharedPortForward, createSharedPortForwards, fetchProtocolEndpoints, fetchSharedPortForwards, updateSharedPortForward, type AdminNodeListItem, type ProtocolEndpointListItem, type SharedPortForward } from '../api/client'
import { useDirtyForm, useFormErrors } from '../composables/useFormState'
import { useRemoteResource } from '../composables/useRemoteResource'
import { confirmAction } from '../utils/feedback'
import { formatBytes } from '../utils/format'
import { expandPortForwardGroups, parsePortForwardMappings, type PortForwardGroup, type PortForwardMapping } from '../utils/portForwardBatch'
import { isIntegerInRange } from '../utils/validation'
import DataTable, { type DataTableColumn } from './DataTable.vue'
import DataWorkbench from './DataWorkbench.vue'
import EmptyState from './EmptyState.vue'
import EndpointAddress from './EndpointAddress.vue'
import FormField from './FormField.vue'
import ModalDialog from './ModalDialog.vue'
import NodeLookup from './NodeLookup.vue'
import PageAlert from './PageAlert.vue'
import PageRefreshButton from './PageRefreshButton.vue'
import PortInput from './PortInput.vue'
import RowActions from './RowActions.vue'
import TableSkeleton from './TableSkeleton.vue'
import TableText from './TableText.vue'
import TransientFeedback from './TransientFeedback.vue'
import UiButton from './UiButton.vue'
import UiCheckbox from './UiCheckbox.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import UiSegmentedControl from './UiSegmentedControl.vue'
import UiSelect from './UiSelect.vue'
import UiSwitch from './UiSwitch.vue'
import UiTextarea from './UiTextarea.vue'
import WorkbenchFilterSelect from './WorkbenchFilterSelect.vue'

const period = ref('month')
const periodOptions = [{ label: '本月（UTC）', value: 'month' }, { label: '今日（UTC）', value: 'today' }, { label: '累计', value: 'all' }]
const forwardColumns: DataTableColumn[] = [
  { key: 'node_name', label: '监听节点', primary: true },
  { key: 'listen_address', label: '监听地址' },
  { key: 'target_address', label: '转发目标' },
  { key: 'bytes_up', label: '上行', align: 'right', priority: 2 },
  { key: 'bytes_down', label: '下行', align: 'right', priority: 2 },
  { key: 'total', label: '合计', align: 'right' },
  { key: 'enabled', label: '状态', width: '180px' },
  { key: 'actions', label: '操作', action: true },
]
const targetSources = [{ label: '手填地址', value: 'address' }, { label: 'ZBoard 节点', value: 'node' }, { label: '监听节点本机', value: 'local' }]
const batchInputOptions = [{ label: '填写端口', value: 'groups' }, { label: '粘贴映射', value: 'paste' }]
const stepOptions = [
  { label: '连续取号', value: 1 },
  { label: '每隔 1 个端口', value: 2 },
  { label: '每隔 2 个端口', value: 3 },
  { label: '自定义', value: 0 },
]
const resource = useRemoteResource<SharedPortForward[]>({
  initial: () => [],
  fetch: ({ signal }) => fetchSharedPortForwards(period.value, { signal }),
  errorMessage: '端口转发加载失败。',
})
const { data: rows } = resource
let groupID = 0
function newGroup(kind: 'pair' | 'range' = 'pair') {
  return { id: ++groupID, kind, listen: '', listenEnd: '', target: '', step: 1, customStep: 2, fixedTarget: false }
}
const emptyForm = () => ({
  node_id: 0, listen_address: '0.0.0.0', port: 0, source: 'address', target_node: 0, fixed_batch_target: false,
  target_address: '', target_port: 0, batch_input: 'groups', groups: [newGroup()], mappings: '', protocol_ports: '',
})
const form = reactive(emptyForm())
const draft = useDirtyForm(() => form)
const busyIDs = reactive(new Set<number>())
const editing = ref(false)
const editingRule = ref<SharedPortForward>()
const mode = ref<'single' | 'batch'>('single')
const editorTitle = computed(() => editingRule.value ? '编辑 TCP/UDP 转发' : mode.value === 'batch' ? '批量创建 TCP/UDP 转发' : '创建 TCP/UDP 转发')
const saving = ref(false)
const message = ref('')
const actionError = ref('')
const errors = useFormErrors()
const formElement = ref<HTMLElement | null>(null)
const protocols = ref<ProtocolEndpointListItem[]>([])
const protocolHint = ref('')
const protocolTargets = computed(() => protocols.value.map(endpoint => ({
  id: endpoint.id,
  label: endpoint.name,
  address: endpoint.address,
  port: endpoint.public_port || endpoint.port,
})).filter(endpoint => endpoint.address && endpoint.port > 0 && endpoint.port <= 65535))
const selectedTargetNode = ref<AdminNodeListItem | null>(null)
const targetNode = computed(() => editing.value && form.source === 'node' ? form.target_node : 0)
const targetCandidates = computed(() => {
  const address = selectedTargetNode.value?.id === targetNode.value ? selectedTargetNode.value.address : ''
  return [
    { label: '选择地址或协议', value: 0 },
    ...(address ? [{ label: `节点地址 · ${address}`, value: 'node-address' }] : []),
    ...protocolTargets.value.map(endpoint => ({ label: `${endpoint.label} · ${formatEndpointAddress(endpoint.address, endpoint.port)}`, value: endpoint.id })),
  ]
})
const batchResult = computed<{ mappings: PortForwardMapping[]; error?: string }>(() => {
  if (mode.value !== 'batch') return { mappings: [] }
  const port = form.fixed_batch_target ? form.target_port : undefined
  if (form.fixed_batch_target && !isIntegerInRange(form.target_port, 1, 65535)) return { mappings: [] }
  try {
    const mappings = form.batch_input === 'paste'
      ? parsePortForwardMappings(form.fixed_batch_target ? form.protocol_ports : form.mappings, form.target_address, port)
      : expandPortForwardGroups(form.groups.map(toPortRange), form.target_address, port)
    return { mappings }
  } catch (cause) {
    return { mappings: [], error: cause instanceof Error ? cause.message : '请输入有效的端口映射。' }
  }
})

async function addGroup(kind: 'pair' | 'range') {
  const first = form.groups[0]
  const replaceEmptyRow = kind === 'range' && form.groups.length === 1 && first.kind === 'pair' && !first.listen && !first.target
  const group = newGroup(kind)
  if (replaceEmptyRow) form.groups[0] = group
  else form.groups.push(group)
  await nextTick()
  formElement.value?.querySelector<HTMLElement>(`#forward-listen-port-${group.id}`)?.focus()
}

function removeGroup(index: number) {
  if (form.groups.length === 1) form.groups[0] = newGroup()
  else form.groups.splice(index, 1)
}

function toPortRange(group: ReturnType<typeof newGroup>): PortForwardGroup {
  const { listen, listenEnd, target } = group
  const listenPort = /^\d+$/.test(listen) ? listen : ''
  const targetPort = /^\d+$/.test(target) ? target : ''
  if (group.kind === 'pair') return { listen: listenPort, target: targetPort, step: 1 }
  const lastTarget = Number(targetPort) + Number(listenEnd) - Number(listenPort)
  return {
    listen: /^\d+$/.test(listenEnd) ? `${listenPort}-${listenEnd}` : '',
    target: !targetPort || group.fixedTarget ? targetPort : `${targetPort}-${lastTarget}`,
    step: group.step || group.customStep,
  }
}

function formatEndpointAddress(address: string, port: number) {
  const host = address.includes(':') && !address.startsWith('[') ? `[${address}]` : address
  return `${host}:${port}`
}

function openEditor(nextMode: 'single' | 'batch', row?: SharedPortForward) {
  mode.value = nextMode
  editingRule.value = row
  Object.assign(form, emptyForm())
  if (row) {
    form.node_id = row.node_id
    form.listen_address = row.listen_address
    form.port = row.port
    form.target_address = row.target_address
    form.target_port = row.target_port
  }
  errors.clear()
  draft.markClean()
  editing.value = true
}

watch(() => form.source, source => {
  form.target_node = 0
  selectedTargetNode.value = null
  if (source === 'local') form.target_address = '127.0.0.1'
}, { flush: 'sync' })
watch(() => form.node_id, () => errors.clear('node_id'))
watch(() => form.listen_address, () => errors.clear('listen_address'))
watch(() => form.target_node, () => errors.clear('target_node'))
watch(() => form.target_address, () => errors.clear('target_address'))
watch(() => form.port, () => errors.clear('port'))
watch(() => form.target_port, () => errors.clear('target_port'))
watch(batchResult, () => errors.clear('mappings'))
watch(targetNode, async (nodeId, _, onCleanup) => {
  protocols.value = []
  protocolHint.value = ''
  if (!nodeId) return
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  protocolHint.value = '正在加载节点协议…'
  try {
    const items: ProtocolEndpointListItem[] = await fetchProtocolEndpoints(nodeId, { signal: controller.signal })
    if (controller.signal.aborted) return
    protocols.value = items.filter(item => item.node_id === nodeId && item.is_active && item.service_kind !== 'forward')
    protocolHint.value = protocolTargets.value.length ? '' : '该节点暂无可选的已启用协议。'
  } catch {
    if (!controller.signal.aborted) protocolHint.value = '节点协议加载失败，可手填地址和端口。'
  }
})
watch(period, () => { void resource.load() })
onMounted(() => { void resource.load() })

function selectTargetNode(node: AdminNodeListItem | null) {
  selectedTargetNode.value = node
}

function applyTargetCandidate(value: number | string) {
  if (value === 'node-address') {
    const node = selectedTargetNode.value
    if (node?.id === targetNode.value) form.target_address = node.address || ''
    return
  }
  const endpoint = protocolTargets.value.find(item => item.id === value)
  if (!endpoint) return
  form.target_address = endpoint.address
  form.target_port = endpoint.port
  if (mode.value === 'batch') form.fixed_batch_target = true
}

async function submit() {
  if (saving.value || (editingRule.value && !draft.dirty.value)) return
  const fields: Record<string, string> = {}
  if (!form.node_id) fields.node_id = '请选择监听节点。'
  if (!form.listen_address) fields.listen_address = '请输入本地监听地址。'
  if (form.source === 'node' && !form.target_node) fields.target_node = '请选择目标节点。'
  if (!form.target_address) fields.target_address = '请输入目标地址。'
  let mappings: PortForwardMapping[]
  if (mode.value === 'batch') {
    mappings = batchResult.value.mappings
    if (form.fixed_batch_target && !isIntegerInRange(form.target_port, 1, 65535)) fields.target_port = '请输入 1–65535 的目标端口。'
    if (batchResult.value.error) fields.mappings = batchResult.value.error
  } else {
    const targetPort = form.target_port
    if (!isIntegerInRange(form.port, 1, 65535)) fields.port = '请输入 1–65535 的监听端口。'
    if (!isIntegerInRange(targetPort, 1, 65535)) fields.target_port = '请输入 1–65535 的目标端口。'
    mappings = [{ port: form.port, target_address: form.target_address, target_port: targetPort }]
  }
  if (!await errors.applyValidation(fields, formElement)) return
  saving.value = true
  try {
    if (editingRule.value) {
      await updateSharedPortForward(editingRule.value.id, { listen_address: form.listen_address, ...mappings[0] })
      message.value = editingRule.value.enabled ? '已保存修改。节点发布状态见列表。' : '已保存修改，规则仍处于停用状态。'
    } else {
      await createSharedPortForwards({ node_id: form.node_id, listen_address: form.listen_address, mappings })
      message.value = `已创建 ${mappings.length} 条转发，等待配置发布。`
    }
    draft.markClean()
    editing.value = false
    await resource.load()
  } catch (cause) {
    await errors.applyApiError(cause, '端口转发保存失败。', formElement)
  } finally {
    saving.value = false
  }
}

async function change(row: SharedPortForward, enabled?: boolean) {
  if (busyIDs.has(row.id) || enabled === row.enabled) return
  busyIDs.add(row.id)
  actionError.value = ''
  try {
    await changeSharedPortForward(row.id, enabled)
    message.value = '配置已保存，等待节点发布。'
    await resource.load()
  } catch (cause: any) {
    actionError.value = cause?.response?.data?.message || '端口转发修改失败。'
  } finally {
    busyIDs.delete(row.id)
  }
}

async function remove(row: SharedPortForward) {
  if (await confirmAction({ title: `删除端口 ${row.port} 的转发`, message: '节点发布配置后将撤除该监听。', confirmText: '删除', tone: 'danger' })) {
    await change(row)
  }
}
</script>

<style scoped>
.forward-state { display: flex; align-items: center; gap: 8px; }
.forward-state :deep(.ui-switch) { flex-shrink: 0; }
.forward-pending { color: var(--muted-foreground); white-space: nowrap; }
.forward-publish-error { min-width: 0; max-width: 128px; color: var(--destructive); }
.forward-fields { display: grid; gap: 12px; }
.batch-mappings { display: grid; gap: 12px; border-top: 1px solid var(--line-soft); padding-top: 16px; }
.batch-mappings-header { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; }
.batch-mappings-header h3 { margin: 0; font-size: 14px; font-weight: 600; }
.batch-mapping-group { display: grid; gap: 8px; }
.batch-mapping-fields { display: flex; flex-wrap: wrap; gap: 8px; align-items: end; }
.batch-mapping-fields :deep(.form-field) { flex: 1 1 108px; min-width: 0; }
.batch-range-options { display: flex; flex-wrap: wrap; align-items: end; gap: 8px 12px; }
.batch-fixed-target { display: inline-flex; align-items: center; gap: 8px; min-height: 36px; }
.batch-mapping-error { margin: 0; color: var(--destructive); }
.batch-preview { padding: 8px 12px; border: 1px solid var(--line-soft); border-radius: 8px; }
.batch-preview summary { cursor: pointer; font-weight: 500; }
.batch-preview ul { display: grid; grid-template-columns: repeat(auto-fill, minmax(124px, 1fr)); gap: 4px 12px; max-height: 128px; overflow: auto; list-style: none; margin: 8px 0 0; padding: 0; font-variant-numeric: tabular-nums; }
@media (min-width: 480px) {
  .forward-fields-single { grid-template-columns: minmax(0, 2fr) minmax(0, 1fr); }
}
</style>
