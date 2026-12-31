<template>
  <section class="standard-page">
    <template v-if="!editorOpen">
    <PageHeader title="订阅模板">
      <template #actions>
        <PageRefreshButton label="刷新订阅模板" :loading="loading" @click="load" />
        <UiButton type="button" data-template-create @click="openCreate"><UiIcon name="plus" />新建模板</UiButton>
      </template>
    </PageHeader>

    <TransientFeedback :success="message" :error="error" success-title="模板操作已完成" error-title="模板操作失败" />

    <PageAlert v-if="templateDraftRecovery.message.value" tone="info" title="重新认证后的草稿">{{ templateDraftRecovery.message.value }}<UiButton variant="ghost" type="button" @click="templateDraftRecovery.restore()">重新检查草稿恢复</UiButton></PageAlert>
    <DataWorkbench :total="total" :loading="loading" :refreshing="refreshing">
      <template #filters>
        <WorkbenchFilterBar :active="Boolean(search || activeFilter)" @clear="resetFilters">
          <WorkbenchFilterInput v-model="search" label="搜索" placeholder="名称、链接标识或说明" @apply="applyFilters" />
          <WorkbenchFilterSelect v-model="activeFilter" label="可用状态" :options="activeOptions" @apply="applyFilters" />
        </WorkbenchFilterBar>
      </template>

      <TableSkeleton v-if="loading && !templates.length" label="正在加载订阅模板" :columns="7" />
      <DataTable v-else-if="templates.length" caption="订阅模板列表" :row-count="total" :min-width="980" table-class="template-table">
          <thead><tr><th class="table-primary-column">模板</th><th data-column-priority="2">链接参数</th><th data-column-priority="3">输出格式</th><th>状态</th><th class="numeric-column" data-column-priority="3">排序</th><th data-column-priority="2">更新时间</th><th class="table-action-column"><span class="sr-only">操作</span></th></tr></thead>
          <tbody><tr v-for="item in templates" :key="item.id">
            <td class="table-primary-column"><div class="cell-title"><EntityDetailButton :data-template-return="item.id" :label="`编辑模板 ${item.name}`" @click="openEdit(item)">{{ item.name }}</EntityDetailButton><TableText v-if="item.description" :value="item.description" /></div></td>
            <td data-column-priority="2"><TableText class="mono" :value="`?template=${item.slug}`" /></td>
            <td data-column-priority="3"><TableText :value="rendererLabel(item.renderer)" /></td>
            <td><UiSwitch :model-value="item.is_active" :aria-label="`启用模板 ${item.name}`" :aria-busy="statusChangingID === item.id || undefined" :title="item.renderer === 'unsupported' ? '请先选择支持的输出格式' : undefined" :disabled="Boolean(statusChangingID) || item.renderer === 'unsupported'" @update:model-value="value => toggleActive(item, value)" /></td>
            <td class="numeric-column" data-column-priority="3">{{ item.sort_order }}</td>
            <td data-column-priority="2"><TimeBadge :value="item.updated_at" /></td>
            <td class="table-action-column"><RowActions :label="`${item.name} 的操作`" :trigger-key="`template-${item.id}`">
              <UiButton variant="secondary" size="sm" type="button" :loading="editingID === item.id" :data-template-editor-trigger="item.id" @click="openEdit(item)"><UiIcon name="edit" />编辑</UiButton>
              <UiButton variant="danger" size="sm" type="button" :loading="deletingID === item.id" @click="remove(item)"><UiIcon name="trash" />删除</UiButton>
            </RowActions></td>
          </tr></tbody>
      </DataTable>
      <EmptyState v-else-if="!loading && !error" icon="audit" :title="search || activeFilter ? '没有匹配模板' : '还没有订阅格式'" :description="search || activeFilter ? '调整或清除筛选条件后重试。' : '尚未配置可供用户选择的订阅输出格式；请创建并选择一个系统支持的格式。'">
        <template v-if="!search && !activeFilter" #actions><UiButton type="button" data-template-create @click="openCreate"><UiIcon name="plus" />新建模板</UiButton></template>
      </EmptyState>
      <template #footer><TablePager :total="total" :offset="offset" :limit="limit" :loading="loading" @change="changePage" /></template>
    </DataWorkbench>

    </template>
    <section v-else class="template-workspace">
      <div class="template-workspace-heading">
        <PageHeader :show-section-navigation="false" :title="form.id ? form.name || '编辑订阅模板' : '新建订阅模板'">
          <template #actions><span v-if="editorState.dirty.value" class="muted">未保存</span><UiButton variant="secondary" :disabled="saving" @click="requestClose">返回列表</UiButton><UiButton form="subscription-template-form" type="submit" :loading="saving" :disabled="revisionConflict">校验并保存</UiButton></template>
        </PageHeader>
      </div>
      <UiTabs v-model="workspaceTab" class="template-workspace-mobile-tabs" :items="[{ label: '编辑', value: 'edit' }, { label: '预览', value: 'preview' }]" label="模板工作区" />
      <div class="template-editor-grid" :data-mobile-panel="workspaceTab">
      <form id="subscription-template-form" ref="formElement" class="template-editor" novalidate @submit.prevent="save">
        <fieldset :disabled="saving" class="template-editor-fields">
        <div v-if="form.id" class="editor-meta">
          <StatusBadge tone="neutral" icon="history">版本 {{ form.revision }}</StatusBadge>
          <TimeBadge :value="form.updated_at" />
        </div>
        <div v-if="revisionConflict" class="editor-conflict">
          <PageAlert tone="warning" title="模板已在其他会话更新">当前草稿基于旧版本，继续覆盖会丢失其他管理员的修改。请重新加载最新版本后再编辑。</PageAlert>
          <UiButton variant="secondary" size="sm" type="button" :loading="editingID === form.id" @click="reloadEditor"><UiIcon name="refresh" />重新加载最新版本</UiButton>
        </div>
        <PageAlert v-if="editorErrors.formError.value" tone="danger" title="无法保存模板">{{ editorErrors.formError.value }}</PageAlert>
        <section class="editor-section" aria-labelledby="template-basic-title">
          <header class="editor-section-heading">
            <div><strong id="template-basic-title">基本信息</strong></div>
          </header>
          <div class="form-grid">
            <FormField label="模板名称" name="template-name" :error="editorErrors.fields.name" required>
              <template #default="{ controlAttrs }"><UiInput v-model.trim="form.name" v-bind="controlAttrs" maxlength="80" placeholder="例如：Clash" /></template>
            </FormField>
            <FormField label="链接标识" name="template-slug" :error="editorErrors.fields.slug" hint="仅小写字母、数字和单个连字符；会写入订阅 URL。" required>
              <template #default="{ controlAttrs }"><UiInput v-model.trim="form.slug" v-bind="controlAttrs" maxlength="80" pattern="[a-z0-9]+(?:-[a-z0-9]+)*" placeholder="例如：clash" /></template>
            </FormField>
            <FormField label="说明" name="template-description" :error="editorErrors.fields.description">
              <template #default="{ controlAttrs }"><UiInput v-model.trim="form.description" v-bind="controlAttrs" maxlength="255" placeholder="例如：适用于 Clash Meta 和 Mihomo" /></template>
            </FormField>
            <FormField label="排序" name="template-sort-order" :error="editorErrors.fields.sort_order" hint="数字越小越靠前。">
              <template #default="{ controlAttrs }"><UiNumberInput v-model="form.sort_order" v-bind="controlAttrs" inputmode="numeric" /></template>
            </FormField>
            <label class="check-field field-full"><UiCheckbox v-model="form.is_active" /><span><strong>允许用户选择</strong><br /><small class="field-hint">停用后已有带此参数的链接会返回未找到。</small></span></label>
          </div>
        </section>

        <section class="editor-section" aria-labelledby="template-output-title">
          <header class="editor-section-heading">
            <div><strong id="template-output-title">输出方式</strong></div>
          </header>
          <TemplateOutputModePicker v-model="form.renderer" />

          <PageAlert v-if="!selectedOutput" tone="warning" title="模板不可用">请选择支持的输出格式。</PageAlert>
          <SubscriptionTemplateCustomizer v-if="selectedOutput?.mode === 'full'" v-model="form.customization" :renderer="form.renderer" :error="editorErrors.fields['template-customization']" @raw-error="rawCustomizationError = $event" @select-group="focusedPreviewGroup = $event" />

        </section>

        </fieldset>
      </form>
      <aside class="template-preview-pane">
        <div class="template-preview-source">
          <FormField v-slot="{ controlAttrs }" label="预览样本" name="template-preview-source"><UiSelect v-model="sampleMode" v-bind="controlAttrs" :options="[{ label: '示例节点', value: 'example' }, { label: '实际订阅', value: 'subscription' }]" /></FormField>
          <AdminOrderLookup v-if="sampleMode === 'subscription'" v-model="sampleSubscription" label="订阅样本" input-id="template-preview-subscription" placeholder="搜索用户邮箱或套餐" :disabled="!app.isAdmin" :fetch-page="fetchPreviewSubscriptions" />
        </div>
        <SubscriptionTemplatePreview :preview="previewResult" :loading="previewing" :stale="previewStale" :error="livePreview.error.value" :invalid="previewInvalid" :focus-group="focusedPreviewGroup" @retry="runPreview" />
      </aside>
      </div>
    </section>
  </section>
</template>

<script setup lang="ts">
import TableText from '../components/TableText.vue'
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import { createSubscriptionTemplate, deleteSubscriptionTemplate, fetchSubscriptionTemplate, fetchSubscriptionTemplatesPage, fetchSubscriptionsPage, updateSubscriptionTemplate, type SubscriptionRenderer, type SubscriptionTemplate, type SubscriptionTemplateCustomization } from '../api/client'
import DataTable from '../components/DataTable.vue'
import TableSkeleton from '../components/TableSkeleton.vue'
import DataWorkbench from '../components/DataWorkbench.vue'
import EmptyState from '../components/EmptyState.vue'
import FormField from '../components/FormField.vue'
import SubscriptionTemplatePreview from '../components/SubscriptionTemplatePreview.vue'
import AdminOrderLookup from '../components/AdminOrderLookup.vue'
import UiTabs from '../components/UiTabs.vue'
import UiSelect from '../components/UiSelect.vue'
import { useAppStore } from '../stores/app'
import { useSubscriptionTemplatePreview } from '../composables/useSubscriptionTemplatePreview'
import type { AssignmentChoice } from '../utils/adminOrderAssignment'
import PageAlert from '../components/PageAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import RowActions from '../components/RowActions.vue'
import StatusBadge from '../components/StatusBadge.vue'
import UiSwitch from '../components/UiSwitch.vue'
import EntityDetailButton from '../components/EntityDetailButton.vue'
import SubscriptionTemplateCustomizer from '../components/SubscriptionTemplateCustomizer.vue'
import TablePager from '../components/TablePager.vue'
import TemplateOutputModePicker from '../components/TemplateOutputModePicker.vue'
import TimeBadge from '../components/TimeBadge.vue'
import TransientFeedback from '../components/TransientFeedback.vue'
import UiIcon from '../components/UiIcon.vue'
import UiNumberInput from '../components/UiNumberInput.vue'
import WorkbenchFilterBar from '../components/WorkbenchFilterBar.vue'
import WorkbenchFilterInput from '../components/WorkbenchFilterInput.vue'
import WorkbenchFilterSelect from '../components/WorkbenchFilterSelect.vue'
import { useDirtyForm, useFormErrors, useUnsavedChangesGuard } from '../composables/useFormState'
import { useRemoteTable } from '../composables/useRemoteTable'
import { confirmAction } from '../utils/feedback'
import { preserveAdminReturnTo } from '../utils/navigation'
import {
  defaultSubscriptionCustomization,
  normalizeSubscriptionCustomization,
  subscriptionPolicyGroupTypeOptions,
  subscriptionPolicyGroupDefaultTarget,
  subscriptionPolicyGroupIncludesDirect,
  subscriptionPolicyGroupIncludesReject,
  subscriptionRendererSupportsPolicyConfig,
  subscriptionRendererSupportsRuntimeNetwork,
  subscriptionTemplateOutput,
  subscriptionTemplateOutputOptions,
  type SupportedSubscriptionRenderer,
} from '../utils/subscriptionTemplateEditor'
import { collectFieldErrors, isHttpUrl, isIntegerInRange, isOneOf, isSlug, isUtf8LengthInRange } from '../utils/validation'
import { useReauthenticationDraft } from '../composables/useReauthenticationDraft'
import { templateRecoveryFields, templateRecoveryCustomization, restoreTemplateCustomization, templateURLReferenceOrigin, subscriptionTemplateRecoveryDraft, type TemplateRecoveryFields } from '../utils/subscriptionEditorRecovery'

type EditableRenderer = SubscriptionRenderer | SupportedSubscriptionRenderer

const route = useRoute()
const router = useRouter()
const activeOptions = [{ label: '全部状态', value: '' }, { label: '用户可选', value: 'true' }, { label: '已停用', value: 'false' }]
const supportedRenderers = subscriptionTemplateOutputOptions.map(option => option.value)
const allowedPageSizes = [25, 50, 100]
const initialLimit = Number(route.query.limit)
const limit = ref(allowedPageSizes.includes(initialLimit) ? initialLimit : 50)
const offset = ref((Math.max(1, Number(route.query.page) || 1) - 1) * limit.value)
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const activeFilter = ref(typeof route.query.active === 'string' ? route.query.active : '')
const emptyForm = () => ({ id: 0, name: '', slug: '', description: '', renderer: 'clash' as EditableRenderer, customization: defaultSubscriptionCustomization('clash'), content_type: 'application/yaml' as SubscriptionTemplate['content_type'], is_active: true, sort_order: 0, revision: 0, created_at: '', updated_at: '' })
const saving = ref(false), editorOpen = ref(false)
const app = useAppStore()
const workspaceTab = ref('edit'), sampleMode = ref('example'), sampleSubscription = ref<AssignmentChoice | null>(null)
const focusedPreviewGroup = ref('')
const editingID = ref(0), deletingID = ref(0), statusChangingID = ref(0)
const message = ref('')
const editorRouteKey = ref(typeof route.query.template === 'string' ? route.query.template : '')
const revisionConflict = ref(false)
const rawCustomizationError = ref('')
const templateRecoveryReady = ref(false)
const templateRecoveryBaseline = ref<TemplateRecoveryFields | null>(null)
let templateOriginalRenderer: EditableRenderer = 'clash'
let templateOriginalCustomization = defaultSubscriptionCustomization('clash')
const templateRetainedURLOrigins = new Map<EditableRenderer, SubscriptionTemplateCustomization>()
const formElement = ref<HTMLElement | null>(null)
const form = reactive(emptyForm())
const rendererDrafts = new Map<EditableRenderer, SubscriptionTemplateCustomization>()
let suppressRendererDraftSwitch = false
const editorState = useDirtyForm(() => form)
useUnsavedChangesGuard(
  () => editorOpen.value && editorState.dirty.value,
  () => editorState.confirmDiscard({
    title: '放弃订阅模板修改？',
    message: '离开订阅模板后，尚未保存的名称、状态和输出格式将丢失。',
    confirmText: '离开页面',
  }),
)
const editorErrors = useFormErrors()
const templateFieldMap: Record<string, string> = { name: 'name', slug: 'slug', description: 'description', renderer: 'renderer', customization: 'template-customization', sort_order: 'sort_order' }
const previewInvalid = computed(() => rawCustomizationError.value || (sampleMode.value === 'subscription' && !sampleSubscription.value ? '请选择订阅样本。' : validateCustomizationDraft(form.renderer as EditableRenderer, form.customization)))
const livePreview = useSubscriptionTemplatePreview({
  enabled: computed(() => editorOpen.value && Boolean(app.isAdmin) && !app.reauthRequired),
  identity: computed(() => `${app.user?.id || 0}:${app.sessionEpoch || 0}:${app.token || ''}:${Boolean(app.isAdmin)}`),
  request: computed(() => ({ renderer: form.renderer as SubscriptionRenderer, customization: form.customization, live: true, full_content: true, ...(sampleMode.value === 'subscription' && sampleSubscription.value ? { subscription_id: sampleSubscription.value.id } : {}) })),
  invalid: previewInvalid,
})
const previewResult = livePreview.result, previewing = livePreview.loading, previewStale = livePreview.stale
watch([editorOpen, () => form.id], () => { sampleMode.value = 'example'; sampleSubscription.value = null; workspaceTab.value = 'edit'; focusedPreviewGroup.value = '' })
watch(() => `${app.user?.id || 0}:${app.sessionEpoch || 0}:${Boolean(app.isAdmin)}`, () => { sampleMode.value = 'example'; sampleSubscription.value = null })
watch(() => `${app.user?.id || 0}:${Boolean(app.isAdmin)}`, (_identity, previous) => {
  if (!previous || !editorOpen.value) return
  detailRequestSequence++
  editorOpen.value = false; editorRouteKey.value = ''
  Object.assign(form, emptyForm()); editorState.markClean()
}, { flush: 'sync' })
async function fetchPreviewSubscriptions(query: string, offset: number, signal: AbortSignal) {
  const page = await fetchSubscriptionsPage({ q: query || undefined, status: 'active', quota: 'available', offset, limit: 25 }, { signal })
  return { total: page.total, items: page.items.map(item => ({ id: item.id, label: `${item.user_email} · ${item.plan_name} · ${item.sku_name} #${item.id}` })) }
}
const selectedOutput = computed(() => subscriptionTemplateOutput(form.renderer))
for (const field of Object.keys(templateFieldMap)) {
  if (field === 'customization') continue
  watch(() => form[field as keyof typeof form], () => editorErrors.clear(field))
}
watch(() => JSON.stringify(form.customization), () => editorErrors.clear('template-customization'))
let detailRequestSequence = 0
const { items: templates, total, loading, refreshing, error, load, hasLoaded: templateListLoaded } = useRemoteTable<SubscriptionTemplate>({
  offset,
  limit,
  fetchPage: ({ signal }) => fetchSubscriptionTemplatesPage({ q: search.value || undefined, active: activeFilter.value === '' ? undefined : activeFilter.value === 'true', offset: offset.value, limit: limit.value }, { signal }),
  errorMessage: (cause: any) => cause?.response?.data?.message || '订阅模板加载失败。',
  onOffsetCorrected: () => syncURL(true),
})

function originalForRenderer(renderer: EditableRenderer) {
  return templateRetainedURLOrigins.get(renderer) || (renderer === templateOriginalRenderer ? templateOriginalCustomization : defaultSubscriptionCustomization(renderer))
}
function readTemplateRecoveryDraft() {
  if (rawCustomizationError.value) return undefined
  const fields = templateRecoveryFields(form, originalForRenderer(form.renderer as EditableRenderer), true)
  const drafts = new Map(rendererDrafts)
  drafts.set(form.renderer as EditableRenderer, form.customization)
  const stored = [...drafts].map(([renderer, customization]) => ({ renderer, customization: templateRecoveryCustomization(customization, originalForRenderer(renderer), true) }))
  if (!fields || stored.some(item => !item.customization) || (form.id && !templateRecoveryBaseline.value)) return undefined
  return { id: form.id, revision: form.revision, fields, baseline: templateRecoveryBaseline.value, rendererDrafts: stored }
}
const templateDraftRecovery = useReauthenticationDraft({
  scope: 'admin.subscription-templates.editor', permission: 'admin', ready: () => templateRecoveryReady.value && templateListLoaded.value && !editingID.value,
  // An unsafe open editor must fail capture, never look like an absent draft.
  read: () => editorOpen.value ? readTemplateRecoveryDraft() || { blocked: true } : null,
  sanitize: subscriptionTemplateRecoveryDraft,
  restore: async (value, context) => {
    const target = typeof route.query.template === 'string' ? route.query.template : ''
    if (target && target !== (value.id ? String(value.id) : 'new')) return false
    let fresh: SubscriptionTemplate | undefined
    if (value.id) {
      try { fresh = await fetchSubscriptionTemplate(value.id) }
      catch (cause: any) { if (cause?.response?.status !== 404) throw cause }
      if (!context.isCurrent()) return false
    }
    if (!context.isCurrent()) return false
    const normalized = fresh ? normalizeSubscriptionCustomization(fresh.renderer, fresh.customization) : defaultSubscriptionCustomization(value.fields.renderer as EditableRenderer)
    const current = fresh ? templateRecoveryFields({ ...fresh, customization: normalized }, normalized, true) : undefined
    const conflict = value.id > 0 && (!fresh || fresh.id !== value.id || fresh.revision !== value.revision || JSON.stringify(current) !== JSON.stringify(value.baseline))
    templateOriginalRenderer = (fresh?.renderer || value.fields.renderer) as EditableRenderer
    templateOriginalCustomization = cloneCustomization(normalized)
    templateRetainedURLOrigins.clear()
    for (const entry of value.rendererDrafts) templateRetainedURLOrigins.set(entry.renderer as EditableRenderer, templateURLReferenceOrigin(entry.customization, originalForRenderer(entry.renderer as EditableRenderer)))
    templateRetainedURLOrigins.set(value.fields.renderer as EditableRenderer, templateURLReferenceOrigin(value.fields.customization, originalForRenderer(value.fields.renderer as EditableRenderer)))
    ++detailRequestSequence
    suppressRendererDraftSwitch = true
    Object.assign(form, { ...emptyForm(), ...fresh, ...value.fields, id: value.id, revision: value.revision,
      customization: restoreTemplateCustomization(value.fields.customization, originalForRenderer(value.fields.renderer as EditableRenderer)) })
    suppressRendererDraftSwitch = false
    rendererDrafts.clear()
    for (const entry of value.rendererDrafts) rendererDrafts.set(entry.renderer as EditableRenderer, restoreTemplateCustomization(entry.customization, originalForRenderer(entry.renderer as EditableRenderer)))
    rendererDrafts.set(form.renderer as EditableRenderer, cloneCustomization(form.customization))
    templateRecoveryBaseline.value = value.baseline
    rawCustomizationError.value = ''; editorErrors.clear(); revisionConflict.value = conflict

    editorRouteKey.value = value.id ? String(value.id) : 'new'; editorOpen.value = true
  },
})

async function syncURL(replace = false) {
  const page = Math.floor(offset.value / limit.value) + 1
  const location = { query: { ...preserveAdminReturnTo(route.query.return_to), ...(search.value ? { q: search.value } : {}), ...(activeFilter.value ? { active: activeFilter.value } : {}), ...(page > 1 ? { page: String(page) } : {}), ...(limit.value !== 50 ? { limit: String(limit.value) } : {}), ...(editorRouteKey.value ? { template: editorRouteKey.value } : {}) } }
  await (replace ? router.replace(location) : router.push(location))
}

async function applyFilters() { offset.value = 0; await syncURL(); await load() }
async function resetFilters() { search.value = ''; activeFilter.value = ''; await applyFilters() }
async function changePage(value: { offset: number; limit: number }) { offset.value = value.offset; limit.value = value.limit; await syncURL(); await load() }
let listScrollY = 0, returnTemplateID = 0
async function restoreListFocus() {
  await nextTick()
  window.scrollTo({ top: listScrollY })
  const target = document.querySelector<HTMLElement>(returnTemplateID ? `[data-template-return="${returnTemplateID}"]` : '[data-template-create]')
  target?.focus({ preventScroll: true })
}
async function openCreate() { listScrollY = window.scrollY; returnTemplateID = 0; await router.push({ query: { ...route.query, template: 'new' } }) }
async function openEdit(item: SubscriptionTemplate) { listScrollY = window.scrollY; returnTemplateID = item.id; await router.push({ query: { ...route.query, template: String(item.id) } }) }

function rendererLabel(renderer: SubscriptionRenderer | string) {
  return subscriptionTemplateOutput(renderer as EditableRenderer)?.label || '旧格式（需转换）'
}

async function loadEditor(id: number) {
  const sequence = ++detailRequestSequence
  editingID.value = id; error.value = ''
  try {
    const detail = await fetchSubscriptionTemplate(id)
    if (sequence !== detailRequestSequence) return
    suppressRendererDraftSwitch = true
    Object.assign(form, { ...detail, customization: normalizeSubscriptionCustomization(detail.renderer, detail.customization) })
    suppressRendererDraftSwitch = false
    templateOriginalRenderer = form.renderer as EditableRenderer
    templateOriginalCustomization = cloneCustomization(form.customization)
    templateRetainedURLOrigins.clear()
    templateRecoveryBaseline.value = form.id ? templateRecoveryFields(form, form.customization, true) || null : null
    rendererDrafts.clear()
    rendererDrafts.set(form.renderer as EditableRenderer, cloneCustomization(form.customization))
    rawCustomizationError.value = ''
    editorState.markClean(); editorErrors.clear(); revisionConflict.value = false
    editorOpen.value = true
  } catch (e: any) {
    if (sequence === detailRequestSequence) error.value = e?.response?.data?.message || '订阅模板详情加载失败。'
  } finally {
    if (sequence === detailRequestSequence) editingID.value = 0
  }
}

async function syncEditorFromRoute() {
  const target = typeof route.query.template === 'string' ? route.query.template : ''
  editorRouteKey.value = target
  if (!target) {
    detailRequestSequence++
    editorOpen.value = false; editingID.value = 0; revisionConflict.value = false
    return
  }
  if (target === 'new') {
    if (editorOpen.value && form.id === 0) return
    suppressRendererDraftSwitch = true
    Object.assign(form, emptyForm())
    suppressRendererDraftSwitch = false
    templateOriginalRenderer = form.renderer as EditableRenderer
    templateOriginalCustomization = cloneCustomization(form.customization)
    templateRetainedURLOrigins.clear()
    templateRecoveryBaseline.value = form.id ? templateRecoveryFields(form, form.customization, true) || null : null
    rendererDrafts.clear()
    rendererDrafts.set(form.renderer as EditableRenderer, cloneCustomization(form.customization))
    rawCustomizationError.value = ''
    editorState.markClean(); editorErrors.clear()
    revisionConflict.value = false; editorOpen.value = true
    return
  }
  const id = Number(target)
  if (!Number.isInteger(id) || id <= 0) {
    editorRouteKey.value = ''
    await syncURL(true)
    return
  }
  if (editorOpen.value && form.id === id) return
  await loadEditor(id)
}

async function closeEditor() {
  if (saving.value) return
  editorState.markClean(); editorOpen.value = false; editorRouteKey.value = ''
  revisionConflict.value = false; await syncURL(); await restoreListFocus()
}

async function reloadEditor() {
  if (!form.id) return
  await loadEditor(form.id)
}

async function runPreview() { await livePreview.refresh() }
async function requestClose() {
  if (saving.value || !await editorState.confirmDiscard()) return
  await closeEditor()
}

async function save() {
  if (saving.value || revisionConflict.value) return
  form.name = form.name.trim()
  form.slug = form.slug.trim().toLowerCase()
  form.description = form.description.trim()
  if (subscriptionRendererSupportsPolicyConfig(form.renderer as EditableRenderer)) {
    for (const group of form.customization.policy_groups) {
      group.id = group.id.trim().toLowerCase()
      group.name = group.name.trim()
      group.include_pattern = (group.include_pattern || '').trim()
      group.exclude_pattern = (group.exclude_pattern || '').trim()
      group.probe_url = (group.probe_url || '').trim()
    }
    for (const rule of form.customization.rule_sets) {
      if (!rule.rule_set_id) {
        rule.tag = (rule.tag || '').trim()
        rule.url = (rule.url || '').trim()
      }
    }
  }
  const customizationError = rawCustomizationError.value || validateCustomizationDraft(form.renderer as EditableRenderer, form.customization)
  const fields = collectFieldErrors({
    name: !isUtf8LengthInRange(form.name, 1, 80, true) && '模板名称需包含 1 到 80 个 UTF-8 字节。',
    slug: !isSlug(form.slug, 80) && '链接标识只能包含小写字母、数字和单个连字符，且不能超过 80 个 UTF-8 字节。',
    description: !isUtf8LengthInRange(form.description, 0, 255) && '模板说明不能超过 255 个 UTF-8 字节。',
    renderer: !isOneOf(form.renderer, supportedRenderers) && '请选择系统支持的订阅输出格式。',
    'template-customization': customizationError,
    sort_order: !isIntegerInRange(form.sort_order, Number.MIN_SAFE_INTEGER, Number.MAX_SAFE_INTEGER) && '排序必须为整数。',
  })
  if (Object.keys(fields).length) { workspaceTab.value = 'edit'; await nextTick() }
  const valid = await editorErrors.applyValidation(fields, formElement, '请更正标记字段后再校验模板。')
  if (!valid) return
  saving.value = true; message.value = ''
  const sequence = detailRequestSequence, actor = `${app.user?.id || 0}:${app.token || ''}`
  const sameEditor = () => editorOpen.value && sequence === detailRequestSequence && actor === `${app.user?.id || 0}:${app.token || ''}`
  try {
    const payload = { name: form.name, slug: form.slug, description: form.description, renderer: form.renderer as SubscriptionRenderer, customization: cloneCustomization(form.customization), is_active: form.is_active, sort_order: Number(form.sort_order || 0), ...(form.id ? { expected_revision: form.revision } : {}) }
    if (form.id) await updateSubscriptionTemplate(form.id, payload); else await createSubscriptionTemplate(payload)
    if (!sameEditor()) return
    editorState.markClean(); editorOpen.value = false; editorRouteKey.value = ''; revisionConflict.value = false
    message.value = '订阅模板格式和输出配置已保存。'; await syncURL(true); await load(); await restoreListFocus()
  } catch (e: any) {
    if (!sameEditor()) return
    if (e?.response?.status === 409) {
      revisionConflict.value = true
    } else {
      workspaceTab.value = 'edit'; await nextTick()
      await editorErrors.applyApiError(e, '订阅模板保存失败，请检查表单内容。', formElement, templateFieldMap)
    }
  }
  finally { saving.value = false }
}

async function remove(item: SubscriptionTemplate) {
  if (!await confirmAction({ title: '删除订阅模板', message: `删除“${item.name}”后，使用 ?template=${item.slug} 的订阅链接会立即失效。`, confirmText: '确认删除', tone: 'danger' })) return
  deletingID.value = item.id; error.value = ''; message.value = ''
  try { await deleteSubscriptionTemplate(item.id); message.value = '订阅模板已删除。'; await load() }
  catch (e: any) { error.value = e?.response?.data?.message || '订阅模板删除失败。' }
  finally { deletingID.value = 0 }
}

async function toggleActive(item: SubscriptionTemplate, enabled: boolean) {
  if (statusChangingID.value || item.renderer === 'unsupported' || item.is_active === enabled) return
  statusChangingID.value = item.id
  error.value = ''
  message.value = ''
  try {
    if (!enabled && !await confirmAction({ title: '停用订阅模板', message: `停用“${item.name}”后，用户将不能再选择或使用 ?template=${item.slug}。`, confirmText: '确认停用', tone: 'danger' })) return
    const detail = await fetchSubscriptionTemplate(item.id)
    await updateSubscriptionTemplate(item.id, {
      name: detail.name,
      slug: detail.slug,
      description: detail.description,
      renderer: detail.renderer,
      customization: detail.customization,
      is_active: enabled,
      sort_order: detail.sort_order,
      expected_revision: detail.revision,
    })
    message.value = enabled ? '订阅模板已启用。' : '订阅模板已停用。'
    await load()
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '订阅模板状态更新失败。'
  } finally {
    statusChangingID.value = 0
  }
}

watch(() => route.fullPath, async () => {
  const nextSearch = typeof route.query.q === 'string' ? route.query.q : ''
  const nextActive = typeof route.query.active === 'string' ? route.query.active : ''
  const rawLimit = Number(route.query.limit)
  const nextLimit = allowedPageSizes.includes(rawLimit) ? rawLimit : 50
  const nextOffset = (Math.max(1, Number(route.query.page) || 1) - 1) * nextLimit
  const listChanged = nextSearch !== search.value || nextActive !== activeFilter.value || nextLimit !== limit.value || nextOffset !== offset.value
  if (listChanged) {
    search.value = nextSearch; activeFilter.value = nextActive; limit.value = nextLimit; offset.value = nextOffset; await load()
  }
  await syncEditorFromRoute()
})

watch(() => form.renderer, (next, previous) => {
  if (suppressRendererDraftSwitch || next === previous || !supportedRenderers.includes(next as any)) return
  if (supportedRenderers.includes(previous as any)) rendererDrafts.set(previous as EditableRenderer, cloneCustomization(form.customization))
  const nextDraft = rendererDrafts.get(next as EditableRenderer)
  form.customization = nextDraft ? cloneCustomization(nextDraft) : defaultSubscriptionCustomization(next as EditableRenderer)
  rawCustomizationError.value = ''
}, { flush: 'sync' })

onBeforeRouteUpdate(async (to, from) => {
  const nextEditor = typeof to.query.template === 'string' ? to.query.template : ''
  const currentEditor = typeof from.query.template === 'string' ? from.query.template : ''
  if (nextEditor === currentEditor || !editorOpen.value || !editorState.dirty.value) return true
  return confirmAction({
    title: '放弃未保存的模板修改？',
    message: '切换或关闭模板编辑器后，当前草稿将丢失。',
    confirmText: '放弃修改',
    tone: 'danger',
  })
})

onMounted(async () => { await load(); await syncEditorFromRoute(); templateRecoveryReady.value = true })

function cloneCustomization(value: SubscriptionTemplateCustomization): SubscriptionTemplateCustomization {
  return JSON.parse(JSON.stringify(value))
}

function validateCustomizationDraft(renderer: EditableRenderer, customization: SubscriptionTemplateCustomization) {
  if (!subscriptionRendererSupportsPolicyConfig(renderer)) return ''
  if (customization.version !== 3) return '订阅模板配置版本无效。'
  if (!['rule', 'global', 'direct'].includes(customization.mode)) return '运行模式必须是规则、全局代理或全部直连。'
  if (customization.mixed_enabled && !isIntegerInRange(Number(customization.mixed_port), 1, 65535)) return '本地混合入站端口必须在 1 到 65535 之间。'
  if (customization.system_proxy && renderer !== 'sing-box') return '只有 sing-box 支持自动设置系统 HTTP 代理。'
  if (customization.system_proxy && !customization.mixed_enabled) return '自动设置系统 HTTP 代理需要先启用本地混合代理。'
  if (!customization.mixed_enabled && !customization.tun.enabled) return '本地混合代理与 TUN 不能同时关闭。'
  const runtimeError = validateRuntimeCustomization(renderer, customization)
  if (runtimeError) return runtimeError
  if (!customization.policy_groups.length || customization.policy_groups.length > 16) return '策略组数量需在 1 到 16 个之间。'
  const supportedTypes = new Set(subscriptionPolicyGroupTypeOptions(renderer).map(option => option.value))
  const groupIDs = new Set<string>()
  const groupNames = new Set<string>()
  for (const [index, group] of customization.policy_groups.entries()) {
    if (!/^[a-z][a-z0-9-]{0,31}$/.test(group.id)) return `第 ${index + 1} 个策略组标识只能使用小写字母、数字和连字符。`
    if (groupIDs.has(group.id)) return `第 ${index + 1} 个策略组标识重复。`
    groupIDs.add(group.id)
    const name = group.name.trim()
    if (!name || Array.from(name).length > 64 || /[\r\n\t]/.test(name)) return `第 ${index + 1} 个策略组名称需包含 1 到 64 个字符且不能包含控制字符。`
    if (['direct', 'reject', 'block'].includes(name.toLowerCase())) return `第 ${index + 1} 个策略组名称使用了系统保留名称。`
    if (renderer === 'clash' && name.includes(',')) return `第 ${index + 1} 个 Clash 策略组名称不能包含逗号。`
    if (groupNames.has(name.toLowerCase())) return `第 ${index + 1} 个策略组名称重复。`
    groupNames.add(name.toLowerCase())
    if (!supportedTypes.has(group.type)) return `第 ${index + 1} 个策略组类型不受当前输出格式支持。`
    if (new TextEncoder().encode(group.include_pattern || '').length > 256 || new TextEncoder().encode(group.exclude_pattern || '').length > 256) return `第 ${index + 1} 个策略组节点正则不能超过 256 字节。`
    if (group.type === 'urltest' || group.type === 'fallback') {
      if (!isHttpUrl(group.probe_url || '')) return `第 ${index + 1} 个策略组检测地址无效。`
      if ((renderer === 'zero' || renderer === 'znet-sink') && !String(group.probe_url).startsWith('http://')) return `第 ${index + 1} 个 Zero 策略组检测地址必须使用 HTTP。`
      if (!isIntegerInRange(Number(group.interval), 60, 86400)) return `第 ${index + 1} 个策略组检测间隔需在 60 秒到 24 小时之间。`
    }
    if (group.type === 'urltest' && !isIntegerInRange(Number(group.tolerance || 0), 0, 10000)) return `第 ${index + 1} 个策略组延迟容差需在 0 到 10000 毫秒之间。`
  }
  if (!groupIDs.has(customization.main_group)) return '请选择有效的主策略组。'
  for (const [index, group] of customization.policy_groups.entries()) {
    const included = new Set(group.include_groups || [])
    if (included.has(group.id)) return `第 ${index + 1} 个策略组不能包含自身。`
    if ([...included].some(id => !groupIDs.has(id))) return `第 ${index + 1} 个策略组包含了不存在的策略组。`
    const target = subscriptionPolicyGroupDefaultTarget(group)
    if (group.default_group && group.default_target && group.default_target !== `group:${group.default_group}`) return `第 ${index + 1} 个策略组新旧默认配置冲突。`
    if (target && (group.type !== 'select' || !(target === 'direct' ? subscriptionPolicyGroupIncludesDirect(group) : target === 'reject' ? renderer !== 'sing-box' && subscriptionPolicyGroupIncludesReject(group) : target.startsWith('group:') && included.has(target.slice(6))))) return `第 ${index + 1} 个策略组默认选中项必须在成员列表中。`
  }
  if (hasPolicyGroupCycle(customization)) return '策略组之间不能形成循环引用。'
  if (!isValidSubscriptionTarget(customization.final, groupIDs, false)) return '最终路由必须指向现有策略组或直连。'
  if (customization.rule_sets.length > 64) return '规则集最多允许 64 个。'
  const tags = new Set<string>()
  const references = new Set<number>()
  for (const [index, rule] of customization.rule_sets.entries()) {
    if (!isValidSubscriptionTarget(rule.target, groupIDs, true)) return `第 ${index + 1} 个规则集出站目标无效。`
    if (rule.rule_set_id) {
      if (!Number.isInteger(rule.rule_set_id) || rule.rule_set_id <= 0) return `第 ${index + 1} 个规则集引用无效。`
      if (references.has(rule.rule_set_id)) return `第 ${index + 1} 个规则集引用重复。`
      references.add(rule.rule_set_id)
      continue
    }
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test((rule.tag || '').trim())) return `第 ${index + 1} 个快捷远端标识格式不正确。`
    const tag = (rule.tag || '').trim().toLowerCase()
    if (tags.has(tag)) return `第 ${index + 1} 个规则集标识重复。`
    tags.add(tag)
    if (!isHttpUrl(rule.url || '') || (rule.url || '').length > 2048) return `第 ${index + 1} 个规则集下载地址无效。`
    if (!isIntegerInRange(Number(rule.interval), 60, 604800)) return `第 ${index + 1} 个规则集更新间隔需在 60 秒到 7 天之间。`
    if (renderer === 'clash' && rule.format === 'mrs' && rule.behavior === 'classical') return `第 ${index + 1} 个规则集的 MRS 格式不支持经典规则。`
  }
  if (new TextEncoder().encode(customization.advanced_source || '').length > 131072) return '高级配置不能超过 128 KiB。'
  return ''
}

function validateRuntimeCustomization(renderer: EditableRenderer, customization: SubscriptionTemplateCustomization) {
  const supportsRuntimeNetwork = subscriptionRendererSupportsRuntimeNetwork(renderer)
  if ((customization.dns.enabled || customization.tun.enabled) && !supportsRuntimeNetwork) return '当前输出格式不支持可视化 DNS 或 TUN 配置。'
  if (customization.tun.enabled) {
    const addresses = customization.tun.addresses.map(value => value.trim()).filter(Boolean)
    if (!addresses.length || addresses.length > 2 || addresses.some(value => !isCIDR(value))) return 'TUN 必须配置一到两个有效 CIDR 地址。'
    if (!isIntegerInRange(Number(customization.tun.mtu), 576, 9000)) return 'TUN MTU 必须在 576 到 9000 之间。'
    if (customization.tun.dns_hijack && !customization.dns.enabled) return 'TUN DNS 劫持需要先启用 DNS。'
  }
  if (!customization.dns.enabled) return ''
  if (!customization.dns.servers.length || customization.dns.servers.length > 8) return 'DNS 服务器数量必须在 1 到 8 个之间。'
  const tags = new Set<string>()
  for (const [index, server] of customization.dns.servers.entries()) {
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(server.tag)) return `第 ${index + 1} 个 DNS 服务器标识无效。`
    if (tags.has(server.tag.toLowerCase())) return `第 ${index + 1} 个 DNS 服务器标识重复。`
    tags.add(server.tag.toLowerCase())
    if (!['system', 'udp', 'tcp', 'doh', 'dot', 'doq'].includes(server.type)) return `第 ${index + 1} 个 DNS 服务器类型无效。`
    if ((renderer === 'zero' || renderer === 'znet-sink') && server.type === 'tcp') return 'Zero 当前不支持 TCP DNS，请选择 UDP、DoH、DoT 或 DoQ。'
    if (server.type !== 'system' && (!isIPAddress(server.host || '') || !isIntegerInRange(Number(server.port), 1, 65535))) return `第 ${index + 1} 个 DNS 服务器地址或端口无效。`
    if (server.type === 'doh' && !(server.path || '').startsWith('/')) return `第 ${index + 1} 个 DoH 路径必须以 / 开头。`
  }
  if (!tags.has(customization.dns.default_server.toLowerCase())) return '默认 DNS 服务器不存在。'
  if (customization.dns.cache_enabled && !isIntegerInRange(Number(customization.dns.cache_capacity), 1, 65536)) return 'DNS 缓存容量必须在 1 到 65536 之间。'
  if (customization.dns.fake_ip_enabled && (!isCIDR(customization.dns.fake_ipv4_range) || (customization.dns.fake_ipv6_range && !isCIDR(customization.dns.fake_ipv6_range)))) return 'Fake-IP 地址池必须使用有效 CIDR。'
  return ''
}

function isIPAddress(value: string) {
  if (/^(?:\d{1,3}\.){3}\d{1,3}$/.test(value)) return value.split('.').every(part => Number(part) >= 0 && Number(part) <= 255)
  return value.includes(':') && /^[0-9a-f:]+$/i.test(value)
}

function isCIDR(value: string) {
  const [address, prefix, ...rest] = value.trim().split('/')
  if (rest.length || prefix === undefined || !/^\d+$/.test(prefix)) return false
  const size = isIPAddress(address) && address.includes(':') ? 128 : isIPAddress(address) ? 32 : -1
  return size > 0 && Number(prefix) >= 0 && Number(prefix) <= size
}

function isValidSubscriptionTarget(target: string, groupIDs: Set<string>, allowReject: boolean) {
  if (target === 'direct') return true
  if (allowReject && target === 'reject') return true
  return target.startsWith('group:') && groupIDs.has(target.slice(6))
}

function hasPolicyGroupCycle(customization: SubscriptionTemplateCustomization) {
  const graph = new Map(customization.policy_groups.map(group => [group.id, group.include_groups || []]))
  const state = new Map<string, number>()
  const visit = (id: string): boolean => {
    if (state.get(id) === 1) return true
    if (state.get(id) === 2) return false
    state.set(id, 1)
    for (const child of graph.get(id) || []) {
      if (visit(child)) return true
    }
    state.set(id, 2)
    return false
  }
  return [...graph.keys()].some(visit)
}
</script>

<style scoped>
.template-workspace { min-width: 0; }
.template-workspace-heading { position: sticky; top: 64px; z-index: 20; padding: 8px 0 16px; background: var(--workspace-background); }
.template-workspace-heading :deep(.page-header) { margin-bottom: 0; align-items: center; flex-wrap: wrap; }
.template-workspace-heading :deep(.page-header > div:first-child) { min-width: 0; flex: 1; }
.template-workspace-heading :deep(h1) { font-size: 24px; overflow-wrap: anywhere; }
.template-workspace-heading :deep(.page-actions) { flex: none; flex-wrap: wrap; }
.template-workspace-mobile-tabs { display: none; }
.template-editor-grid { display: grid; grid-template-columns: minmax(0, 1.4fr) minmax(360px, 1fr); align-items: start; gap: 24px; min-width: 0; }
.template-editor-fields { margin: 0; padding: 20px; min-width: 0; border: 1px dashed var(--line-dashed); border-radius: var(--radius-card); background: var(--card); display: grid; gap: 24px; }
.template-preview-pane { position: sticky; top: 150px; max-height: calc(100dvh - 170px); overflow: auto; min-width: 0; display: grid; gap: 12px; }
.template-preview-source { display: grid; gap: 12px; padding: 16px; border: 1px dashed var(--line-dashed); border-radius: var(--radius-card); background: var(--card); }
@media(max-width:1100px) {
  .template-workspace-mobile-tabs { display: block; margin-bottom: 16px; }
  .template-editor-grid { display: block; }
  .template-editor-grid[data-mobile-panel='edit'] > .template-preview-pane, .template-editor-grid[data-mobile-panel='preview'] > .template-editor { display: none; }
  .template-preview-pane { position: static; max-height: none; overflow: visible; }
  .template-editor-fields { padding: 16px; }
}
:deep(.template-table code){color:var(--code-text);background:var(--code-soft);padding:3px 6px;border-radius:5px}
.template-editor{display:grid;gap:18px}
.editor-meta{display:flex;flex-wrap:wrap;align-items:center;gap:8px}
.editor-conflict{display:grid;grid-template-columns:minmax(0,1fr) auto;align-items:center;gap:10px}
.editor-conflict .page-alert{margin:0}
.editor-section{display:grid;gap:12px}
.editor-section-heading{display:flex;align-items:flex-start;justify-content:space-between;gap:12px;padding-bottom:9px;border-bottom:1px dashed var(--line-dashed)}
.editor-section-heading>div{display:grid;gap:3px}
.editor-section-heading strong{color:var(--text-strong);font-size:12px}
.editor-section-heading span{color:var(--muted);font-size:12px;line-height:1.5}
@media(max-width:700px) {
  .template-workspace-heading :deep(.page-header) { align-items: stretch; gap: 12px; }
  .template-workspace-heading :deep(.page-header > div:first-child) { flex: auto; width: 100%; text-align: left; }
  .template-workspace-heading :deep(.page-actions) { justify-content: flex-start; align-self: stretch; }
}
@media(max-width:900px){.editor-conflict{grid-template-columns:1fr;align-items:start}}
</style>
