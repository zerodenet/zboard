<template>
  <section class="standard-page">
    <PageHeader title="权限组">
      <template #actions><PageRefreshButton label="刷新权限组" :loading="loading" @click="refresh" /><UiButton type="button" @click="openCreate"><UiIcon name="plus" />创建权限组</UiButton></template>
    </PageHeader>

    <TransientFeedback :success="message" :error="error" success-title="权限组已更新" error-title="权限组操作失败" />

    <PageAlert v-if="groupDraftRecovery.message.value" tone="info" title="登录后草稿恢复">{{ groupDraftRecovery.message.value }}<template #actions><UiButton variant="ghost" type="button" @click="groupDraftRecovery.restore()">重新检查草稿恢复</UiButton></template></PageAlert>

    <DataWorkbench :total="total" :loading="loading" :refreshing="refreshing">
      <template #filters><WorkbenchFilterBar :active="Boolean(search || enabledFilter || groupID)" :active-count="Number(Boolean(search)) + Number(Boolean(enabledFilter)) + Number(Boolean(groupID))" @clear="clearFilters"><WorkbenchFilterInput v-model="search" label="搜索" field-label="权限组名称或代码" placeholder="名称、代码或说明" @apply="applyFilters" /><UiButton v-if="groupID" variant="ghost" size="sm" type="button" @click="clearGroupFilter">权限组 #{{ groupID }}<UiIcon name="close" /></UiButton><WorkbenchFilterSelect v-model="enabledFilter" label="启用状态" :options="enabledOptions" @apply="applyFilters" /></WorkbenchFilterBar></template>
      <TableSkeleton v-if="loading && !groups.length" label="正在加载权限组" :columns="7" />
      <DataTable v-else-if="groups.length" caption="权限组列表；成员数量直接展示，完整成员仅在编辑时按需加载" :row-count="total" :min-width="900" table-class="group-table" :columns="groupColumns" :rows="groups">
        <template #cell-name="{ row: group }"><div class="cell-title"><EntityDetailButton @click="openEdit(group)">{{ group.name }}</EntityDetailButton><TableText v-if="group.description" :value="group.description" /></div></template>
        <template #cell-code="{ row: group }"><TableText class="mono" :value="group.code" /></template>
        <template #cell-is_enabled="{ row: group }">
          <UiSwitch
            :model-value="Boolean(group.is_enabled)"
            :disabled="statusBusy.has(group.id) || Boolean(editingID)"
            :aria-label="`启用权限组 ${group.name}`"
            :aria-busy="statusBusy.has(group.id) || undefined"
            @update:model-value="toggleGroupStatus(group, Boolean($event))"
          />
        </template>
        <template #cell-protocol_endpoint_count="{ row: group }"><RouterLink :to="withAdminReturnTo('/admin/protocols', route.fullPath, { group: String(group.id) })">{{ (group.protocol_endpoint_count || 0) + (group.network_entry_count || 0) }} 个服务</RouterLink></template>
        <template #cell-plan_count="{ row: group }">{{ group.plan_count || 0 }}</template>
        <template #cell-updated_at="{ row: group }"><TimeBadge :value="group.updated_at" /></template>
        <template #cell-actions="{ row: group }">
          <div class="group-row-actions">
            <UiButton variant="secondary" size="sm" type="button" :loading="editingID === group.id" :disabled="Boolean(editingID)" @click="openEdit(group)"><UiIcon name="edit" />编辑</UiButton>
            <UiButton variant="danger" size="sm" type="button" :disabled="Boolean(editingID)" @click="deletingGroup = { id: group.id, name: group.name }"><UiIcon name="trash" />删除</UiButton>
          </div>
        </template>
      </DataTable>
      <EmptyState v-else-if="!error" icon="nodes" title="没有匹配的权限组" description="调整筛选条件，或创建第一个权限组。"><template #actions><UiButton  type="button" @click="openCreate"><UiIcon name="plus" />创建权限组</UiButton></template></EmptyState>
      <template #footer><TablePager :total="total" :offset="offset" :limit="limit" :loading="loading" @change="changePage" /></template>
    </DataWorkbench>

    <ModalDialog :open="editorOpen" :dirty="editorState.dirty.value" :title="form.id ? '编辑权限组' : '创建权限组'" :description="form.id ? undefined : '创建后可添加服务，再启用权限组。'" :size="form.id ? 'xl' : 'sm'" :busy="saving" @close="closeEditor">
      <form id="node-group-form" ref="formElement" :class="{ 'group-editor': form.id }" novalidate @submit.prevent="save">
        <section class="group-fields">
          <PageAlert v-if="revisionConflict" tone="warning" title="权限组已在其他会话更新">
            当前草稿基于旧版本，继续覆盖会丢失其他管理员的成员或字段修改。请重新加载最新版本后再编辑。
            <template #actions><UiButton variant="secondary" size="sm" type="button" :loading="editingID === form.id" @click="reloadEditor"><UiIcon name="refresh" />重新加载最新版本</UiButton></template>
          </PageAlert>
          <PageAlert v-if="editorErrors.formError.value" tone="danger" title="无法保存权限组">{{ editorErrors.formError.value }}</PageAlert>
          <FormField v-slot="{ controlAttrs }" label="权限组名称" name="node-group-name" :error="editorErrors.fields.name" required><UiInput v-model.trim="form.name" v-bind="controlAttrs" placeholder="例如：香港标准线路" /></FormField>
          <UiButton v-if="!form.id" class="group-optional-toggle" variant="ghost" size="sm" type="button" :aria-expanded="optionalFieldsOpen" aria-controls="node-group-optional-fields" @click="optionalFieldsOpen = !optionalFieldsOpen">{{ optionalFieldsOpen ? '收起代码和说明' : '填写代码或说明（可选）' }}</UiButton>
          <div v-show="form.id || optionalFieldsOpen" id="node-group-optional-fields" class="group-optional-fields">
            <FormField v-slot="{ controlAttrs }" label="代码" name="node-group-code" :error="editorErrors.fields.code" :hint="form.id ? '' : '留空自动生成。'"><UiInput v-model.trim="form.code" v-bind="controlAttrs" :readonly="Boolean(form.id)" placeholder="hong-kong-standard" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="用途说明" name="node-group-description" :error="editorErrors.fields.description"><UiTextarea v-model.trim="form.description" v-bind="controlAttrs" rows="3" maxlength="255" /></FormField>
          </div>
          <FormField v-if="form.id" v-slot="{ controlAttrs }" label="启用权限组" name="node-group-enabled" :error="editorErrors.fields.is_enabled">
            <div class="group-enabled-field">
              <UiCheckbox v-model="form.is_enabled" v-bind="controlAttrs" />
              <StatusBadge :tone="form.is_enabled ? 'success' : 'neutral'">{{ form.is_enabled ? '已启用' : '已停用' }}</StatusBadge>
            </div>
          </FormField>
        </section>
        <section v-if="form.id" class="group-members">
          <FormField
            v-slot="{ controlAttrs }"
            label="协议服务"
            name="node-group-endpoints"
            :error="editorErrors.fields.protocol_endpoint_ids || editorErrors.fields.network_entry_ids"
            hint="选择要向该权限组交付的协议服务。"
            full
          >
            <UnifiedServiceMultiLookup
              v-model:endpoint-ids="form.protocol_endpoint_ids"
              v-model:entry-ids="form.network_entry_ids"
              v-bind="controlAttrs"
            />
          </FormField>
        </section>
      </form>
      <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" :disabled="saving" @click="requestClose">取消</UiButton><UiButton form="node-group-form" type="submit" :loading="saving" :disabled="revisionConflict">{{ form.id ? '保存权限组' : '创建权限组' }}</UiButton></template>
    </ModalDialog>
    <ResourceDeletionDialog :target="deletingGroup" kind="node-group" @close="deletingGroup = null" @deleted="onGroupDeleted" />
  </section>
</template>

<script setup lang="ts">
import TableText from '../components/TableText.vue'
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { createNodeGroup, fetchNodeGroupDetail, fetchNodeGroupsPage, updateNodeGroup, type NodeGroupSummary } from '../api/client'
import DataTable from '../components/DataTable.vue'
import type { DataTableColumn } from '../components/DataTable.vue'
import TableSkeleton from '../components/TableSkeleton.vue'
import DataWorkbench from '../components/DataWorkbench.vue'
import EmptyState from '../components/EmptyState.vue'
import EntityDetailButton from '../components/EntityDetailButton.vue'
import UnifiedServiceMultiLookup from '../components/UnifiedServiceMultiLookup.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import PageAlert from '../components/PageAlert.vue'
import StatusBadge from '../components/StatusBadge.vue'
import ResourceDeletionDialog from '../components/ResourceDeletionDialog.vue'
import TablePager from '../components/TablePager.vue'
import TransientFeedback from '../components/TransientFeedback.vue'
import UiIcon from '../components/UiIcon.vue'
import UiSwitch from '../components/UiSwitch.vue'
import WorkbenchFilterBar from '../components/WorkbenchFilterBar.vue'
import WorkbenchFilterInput from '../components/WorkbenchFilterInput.vue'
import WorkbenchFilterSelect from '../components/WorkbenchFilterSelect.vue'
import { useDirtyForm, useFormErrors, useUnsavedChangesGuard } from '../composables/useFormState'
import { useReauthenticationDraft } from '../composables/useReauthenticationDraft'
import { nodeGroupBaseline, nodeGroupRecovery } from '../utils/nodeGroupRecovery'
import { useRemoteTable } from '../composables/useRemoteTable'
import { confirmAction } from '../utils/feedback'
import { preserveAdminReturnTo, withAdminReturnTo } from '../utils/navigation'
import { trackAdminTask } from '../utils/taskTracker'
import { collectFieldErrors, isBlank, isSlug, isUtf8LengthInRange } from '../utils/validation'

const route = useRoute()
const groupColumns: DataTableColumn[] = [
  { key: 'name', label: '权限组', primary: true },
  { key: 'code', label: '代码', priority: 2 },
  { key: 'is_enabled', label: '状态' },
  { key: 'protocol_endpoint_count', label: '服务数', align: 'right' },
  { key: 'plan_count', label: '套餐数', align: 'right', priority: 3 },
  { key: 'updated_at', label: '更新时间', priority: 2 },
  { key: 'actions', label: '操作', action: true },
]
const router = useRouter()
const search = ref(String(route.query.q || ''))
const groupID = ref(Number(route.query.group) || 0)
const enabledFilter = ref(String(route.query.enabled || ''))
const allowedPageSizes = [25, 50, 100]
const initialLimit = Number(route.query.limit)
const limit = ref(allowedPageSizes.includes(initialLimit) ? initialLimit : 50)
const offset = ref((Math.max(1, Number(route.query.page) || 1) - 1) * limit.value)
const saving = ref(false), editorOpen = ref(false)
const editingID = ref(0)
const statusBusy = reactive(new Set<number>())
const deletingGroup = ref<{ id: number; name: string } | null>(null)
const message = ref('')
const formElement = ref<HTMLElement | null>(null)
const originalEndpointIDs = ref<number[]>([])
const originalEntryIDs = ref<number[]>([])
const revisionConflict = ref(false)
const optionalFieldsOpen = ref(false)
const originalGroupBaseline = ref('')
let groupEditorGeneration = 0
const emptyForm = () => ({ id: 0, name: '', code: '', description: '', is_enabled: false, revision: 0, protocol_endpoint_ids: [] as number[], network_entry_ids: [] as number[] })
const form = reactive(emptyForm())
const hasMembers = computed(() => Boolean(form.protocol_endpoint_ids.length || form.network_entry_ids.length))
const editorState = useDirtyForm(() => form)
useUnsavedChangesGuard(
  () => editorOpen.value && editorState.dirty.value,
  () => editorState.confirmDiscard({
    title: '放弃权限组修改？',
    message: '离开权限组管理后，尚未保存的字段和端点成员调整将丢失。',
    confirmText: '离开页面',
  }),
)
const editorErrors = useFormErrors()
const nodeGroupFieldMap: Record<string, string> = { name: 'name', code: 'code', description: 'description', is_enabled: 'is_enabled', protocol_endpoint_ids: 'protocol_endpoint_ids', network_entry_ids: 'network_entry_ids', node_group_membership_changes: 'is_enabled' }
watch(() => Boolean(editorErrors.fields.code || editorErrors.fields.description), invalid => {
  if (invalid) optionalFieldsOpen.value = true
})
for (const [source, field] of [
  [() => form.name, 'name'], [() => form.code, 'code'], [() => form.description, 'description'],
  [() => [...form.network_entry_ids], 'network_entry_ids'], [() => form.is_enabled, 'is_enabled'], [() => [...form.protocol_endpoint_ids], 'protocol_endpoint_ids'],
] as Array<[() => unknown, string]>) watch(source, () => editorErrors.clear(field))
const enabledOptions = [{ label: '全部状态', value: '' }, { label: '已启用', value: 'true' }, { label: '已停用', value: 'false' }]
const { items: groups, total, loading, refreshing, error, load: refresh } = useRemoteTable<any>({
  offset,
  limit,
  fetchPage: ({ signal }) => fetchNodeGroupsPage({ groupId: groupID.value || undefined, q: search.value || undefined, enabled: enabledFilter.value === '' ? undefined : enabledFilter.value === 'true', offset: offset.value, limit: limit.value }, { signal }),
  errorMessage: (cause: any) => cause?.response?.data?.message || '权限组加载失败。',
  onOffsetCorrected: () => syncURL(true),
})

const groupDraftRecovery = useReauthenticationDraft({
  scope: 'admin.node-groups.editor', permission: 'admin', ready: () => !saving.value,
  read: () => editorOpen.value ? { entityID: form.id, revision: form.revision, baseline: originalGroupBaseline.value, originalEndpointIDs: originalEndpointIDs.value, originalEntryIDs: originalEntryIDs.value, fields: form } : null,
  sanitize: nodeGroupRecovery,
  async restore(draft, context) {
    if (editorOpen.value || editingID.value) return false
    const generation = groupEditorGeneration
    const detail = draft.entityID ? await fetchNodeGroupDetail(draft.entityID) : undefined
    if (!context.isCurrent() || generation !== groupEditorGeneration || editorOpen.value || editingID.value || (draft.entityID > 0 && detail?.id !== draft.entityID)) return false
    // Never pair an old membership draft with a newly fetched revision.
    Object.assign(form, emptyForm(), { id: draft.entityID, revision: draft.revision }, draft.entityID ? draft.fields : {
      name: draft.fields.name, code: draft.fields.code, description: draft.fields.description,
    })
    optionalFieldsOpen.value = Boolean(form.code || form.description)
    originalEndpointIDs.value = [...draft.originalEndpointIDs]
    originalEntryIDs.value = [...draft.originalEntryIDs]
    originalGroupBaseline.value = draft.baseline
    revisionConflict.value = Boolean(detail && (detail.revision !== draft.revision || nodeGroupBaseline(detail) !== draft.baseline))
    editorErrors.clear()
    if (revisionConflict.value) editorErrors.formError.value = '草稿保留原版本及成员基线；服务器已变化，请重新加载后再编辑。'
    editorOpen.value = true
  },
})
function generatedGroupCode(name: string) { const slug = name.toLowerCase().trim().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 40); return slug || `group-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}` }
async function syncURL(replace = false) { const page = Math.floor(offset.value / limit.value) + 1; const location = { query: { ...preserveAdminReturnTo(route.query.return_to), ...(groupID.value ? { group: String(groupID.value) } : {}), ...(search.value ? { q: search.value } : {}), ...(enabledFilter.value ? { enabled: enabledFilter.value } : {}), ...(page > 1 ? { page: String(page) } : {}), ...(limit.value !== 50 ? { limit: String(limit.value) } : {}) } }; await (replace ? router.replace(location) : router.push(location)) }
async function applyFilters() { offset.value = 0; await syncURL(); await refresh() }
async function clearGroupFilter() { groupID.value = 0; await applyFilters() }
async function clearFilters() { groupID.value = 0; search.value = ''; enabledFilter.value = ''; await applyFilters() }
async function changePage(value: { offset: number; limit: number }) { offset.value = value.offset; limit.value = value.limit; await syncURL(); await refresh() }
function openCreate() { groupEditorGeneration++; Object.assign(form, emptyForm()); originalEndpointIDs.value = []; originalEntryIDs.value = []; revisionConflict.value = false; originalGroupBaseline.value = ''; optionalFieldsOpen.value = false; editorState.markClean(); editorErrors.clear(); editorOpen.value = true }
async function toggleGroupStatus(group: NodeGroupSummary, enabled: boolean) {
  if (statusBusy.has(group.id) || editingID.value) return
  statusBusy.add(group.id)
  error.value = ''
  message.value = ''
  try {
    const detail = await fetchNodeGroupDetail(group.id)
    const result = await updateNodeGroup(group.id, {
      name: detail.name,
      code: detail.code,
      description: detail.description || '',
      is_enabled: enabled,
      expected_revision: detail.revision,
      protocol_endpoint_ids: [...(detail.protocol_endpoint_ids || [])],
      network_entry_ids: [...(detail.network_entry_ids || [])],
    })
    if (result.reconcile_task) trackAdminTask(result.reconcile_task)
    message.value = `权限组「${group.name}」已${enabled ? '启用' : '停用'}。`
    await refresh()
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '权限组状态更新失败，请重试。'
  } finally {
    statusBusy.delete(group.id)
  }
}
async function openEdit(group: NodeGroupSummary) {
  if (editingID.value) return
  groupEditorGeneration++
  editingID.value = group.id
  error.value = ''
  try {
    const detail = await fetchNodeGroupDetail(group.id)
    Object.assign(form, {
      id: detail.id,
      name: detail.name,
      code: detail.code,
      description: detail.description || '',
      is_enabled: Boolean(detail.is_enabled),
      revision: detail.revision,
      protocol_endpoint_ids: [...(detail.protocol_endpoint_ids || [])],
      network_entry_ids: [...(detail.network_entry_ids || [])],
    })
    originalGroupBaseline.value = nodeGroupBaseline(detail)
    originalEndpointIDs.value = [...(detail.protocol_endpoint_ids || [])]
    originalEntryIDs.value = [...(detail.network_entry_ids || [])]
    revisionConflict.value = false
    editorState.markClean()
    editorErrors.clear()
    editorOpen.value = true
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '权限组详情加载失败，请稍后重试。'
  } finally {
    editingID.value = 0
  }
}
async function reloadEditor() {
  if (!form.id || editingID.value) return
  editingID.value = form.id
  try {
    const detail = await fetchNodeGroupDetail(form.id)
    Object.assign(form, {
      id: detail.id,
      name: detail.name,
      code: detail.code,
      description: detail.description || '',
      is_enabled: Boolean(detail.is_enabled),
      revision: detail.revision,
      protocol_endpoint_ids: [...(detail.protocol_endpoint_ids || [])],
      network_entry_ids: [...(detail.network_entry_ids || [])],
    })
    originalGroupBaseline.value = nodeGroupBaseline(detail)
    originalEndpointIDs.value = [...(detail.protocol_endpoint_ids || [])]
    originalEntryIDs.value = [...(detail.network_entry_ids || [])]
    revisionConflict.value = false
    editorErrors.clear()
    editorState.markClean()
  } catch (cause: any) {
    editorErrors.formError.value = cause?.response?.data?.message || '权限组最新版本加载失败，请稍后重试。'
  } finally {
    editingID.value = 0
  }
}
function closeEditor() { if (!saving.value) editorOpen.value = false }
async function save() {
  if (saving.value) return
  if (revisionConflict.value) { editorErrors.formError.value = '草稿基于旧版本，请重新加载后再编辑。'; return }
	form.name = form.name.trim()
	form.code = form.code.trim().toLowerCase()
	form.description = form.description.trim()
	const valid = await editorErrors.applyValidation(collectFieldErrors({
		name: !form.name ? '请输入权限组名称。' : !isUtf8LengthInRange(form.name, 1, 80, true) && '权限组名称太长，请缩短后保存。',
		code: !isBlank(form.code) && !isSlug(form.code, 80) && '代码只能包含小写字母、数字和单个连字符，且不能超过 80 个 UTF-8 字节。',
		description: !isUtf8LengthInRange(form.description, 0, 255) && '用途说明不能超过 255 个 UTF-8 字节。',
	}), formElement, '')
	if (!valid) return
	const nextEndpointIDs = new Set(form.protocol_endpoint_ids)
	const nextEntryIDs = new Set(form.network_entry_ids)
	const removedEndpointCount = form.id ? originalEndpointIDs.value.filter(id => !nextEndpointIDs.has(id)).length + originalEntryIDs.value.filter(id => !nextEntryIDs.has(id)).length : 0
	if (removedEndpointCount > 0 && !await confirmAction({
		title: `从权限组移除 ${removedEndpointCount} 个服务？`,
		message: '保存后，引用该权限组的套餐和订阅将立即停止交付这些协议服务，并触发相关凭证与节点配置对齐。',
		confirmText: '确认保存变更',
		tone: 'danger',
	})) return
	saving.value = true; error.value = ''; message.value = ''
	try {
		const details = { name: form.name, code: form.code || generatedGroupCode(form.name), description: form.description }
		const result = form.id ? await updateNodeGroup(form.id, {
			...details, is_enabled: form.is_enabled, protocol_endpoint_ids: form.protocol_endpoint_ids,
			network_entry_ids: form.network_entry_ids, expected_revision: form.revision,
		}) : await createNodeGroup({ ...details, is_enabled: false })
		if (result.reconcile_task) trackAdminTask(result.reconcile_task)
		editorOpen.value = false
		message.value = result.reconcile_task ? '权限组已保存，正在同步服务。' : form.id ? '权限组已保存。' : '权限组已创建。添加服务后可启用。'
		await refresh()
	}
	catch (e: any) {
		if (e?.response?.status === 409 || e?.response?.status === 428) {
			revisionConflict.value = true
			editorErrors.formError.value = '服务器版本已变化。请重新加载当前权限组，确认最新成员和字段后再保存。'
		} else {
			await editorErrors.applyApiError(e, '权限组保存失败，请检查表单内容。', formElement, nodeGroupFieldMap)
		}
	}
  finally { saving.value = false }
}
async function onGroupDeleted() {
  const removedID = deletingGroup.value?.id
  deletingGroup.value = null
  if (removedID && form.id === removedID) editorOpen.value = false
  message.value = '权限组已删除，关联套餐与节点配置已自动解绑并排队同步。'
  await refresh()
}
watch(() => route.fullPath, async () => { const nextSearch = String(route.query.q || ''), nextEnabled = String(route.query.enabled || ''); const rawLimit = Number(route.query.limit), nextLimit = allowedPageSizes.includes(rawLimit) ? rawLimit : 50, nextOffset = (Math.max(1, Number(route.query.page) || 1) - 1) * nextLimit; if (nextSearch !== search.value || nextEnabled !== enabledFilter.value || nextLimit !== limit.value || nextOffset !== offset.value) { search.value = nextSearch; enabledFilter.value = nextEnabled; limit.value = nextLimit; offset.value = nextOffset; await refresh() } })
onMounted(refresh)
</script>

<style scoped>
.group-row-actions { display: inline-flex; align-items: center; gap: 6px; }
.group-enabled-field { display: inline-flex; align-items: center; gap: 10px; }
:deep(.group-table code) { color: var(--code-text); background: var(--code-soft); padding: 3px 6px; border-radius: 5px; }
.group-editor { display: grid; grid-template-columns: minmax(280px,.7fr) minmax(0,1.3fr); gap: 20px; }
.group-fields, .group-optional-fields, .group-members { display: grid; align-content: start; gap: 14px; min-width: 0; }
.group-optional-toggle { justify-self: start; }
.group-members { padding-inline-start: 20px; border-inline-start: 1px dashed var(--line-dashed); }
@media (max-width: 850px) {
  .group-editor { grid-template-columns: 1fr; }
  .group-members { padding: 16px 0 0; border-inline-start: 0; border-top: 1px dashed var(--line-dashed); }
}
</style>
