<template>
  <section class="standard-page">
    <PageHeader title="DNS 解析">
      <template #actions>
        <PageRefreshButton label="刷新 DNS 解析" :loading="loading || refreshing" @click="refreshAll" />
        <UiButton type="button" :disabled="!activeDNSAccounts.length" @click="openCreateDNS"><UiIcon name="plus" />添加解析</UiButton>
      </template>
    </PageHeader>
    <TransientFeedback :success="message" :error="error" success-title="操作已提交" error-title="操作失败" />

    <PageAlert v-if="createDraftRecovery.message.value || editDraftRecovery.message.value" tone="info" title="重新认证后的草稿">
      {{ createDraftRecovery.message.value || editDraftRecovery.message.value }}
      <UiButton type="button" variant="ghost" @click="createDraftRecovery.restore(); editDraftRecovery.restore()">重新检查草稿恢复</UiButton>
    </PageAlert>
    <PageAlert v-if="createRecoveryBlocked || editRecoveryBlocked" tone="warning" title="草稿需要重新核对">已保留普通输入和原版本，但当前资源已变化或不可用，不能直接保存或同步。请关闭后重新打开并核对服务器内容；接管已有记录需重新确认。</PageAlert>

    <DataWorkbench :total="total" :loading="loading" :refreshing="refreshing">
      <template #filters>
        <WorkbenchFilterBar :active="Boolean(search || statusFilter)" @clear="clearFilters">
          <WorkbenchFilterInput v-model="search" label="搜索" placeholder="域名" @apply="applyFilters" />
          <WorkbenchFilterSelect v-model="statusFilter" label="同步状态" :options="statusOptions" @apply="applyFilters" />
        </WorkbenchFilterBar>
      </template>
      <TableSkeleton v-if="(loading || refreshing) && !records.length" label="正在加载 DNS 解析" :columns="7" />
      <DataTable v-else-if="records.length" caption="面板托管的 DNS 解析" :row-count="total" :min-width="980">
        <thead><tr><th class="table-primary-column">域名</th><th data-column-priority="2">目标节点</th><th data-column-priority="2">供应商</th><th>状态</th><th data-column-priority="3">公共解析</th><th data-column-priority="2">同步时间</th><th class="table-action-column"><span class="sr-only">操作</span></th></tr></thead>
        <tbody><tr v-for="record in records" :key="record.id">
          <td class="table-primary-column"><div class="cell-title"><strong>{{ record.record_type }} {{ record.domain_name }}</strong><EndpointAddress :address="record.record_value" /><span>TTL {{ record.ttl === 1 ? '自动' : record.ttl }}<template v-if="record.proxied"> · Cloudflare 代理</template></span></div></td>
          <td data-column-priority="2"><RouterLink class="table-secondary-text" v-overflow-title="record.node_name || `VPS #${record.node_id}`" :to="`/admin/nodes?node=${record.node_id}`">{{ record.node_name || `VPS #${record.node_id}` }}</RouterLink></td>
          <td data-column-priority="2"><TableText :value="record.provider_name" /></td>
          <td><StatusBadge :tone="dnsTone(record.status)">{{ dnsStatus(record.status) }}</StatusBadge><small v-if="syncErrors[record.id] || record.last_error" class="row-error" v-overflow-title="syncErrors[record.id] || record.last_error" role="status">{{ syncErrors[record.id] || record.last_error }}</small></td>
          <td data-column-priority="3">
            <StatusBadge v-if="record.public_resolved" tone="success">已观察到</StatusBadge>
            <span v-else-if="awaitingPublicDNS(record)" class="muted-value">自动核验中</span>
            <span v-else class="muted-value">—</span>
          </td>
          <td data-column-priority="2"><TimeBadge v-if="record.last_synced_at" :value="record.last_synced_at" mode="relative" /><span v-else class="muted-value">尚未同步</span></td>
          <td class="table-action-column">
            <RowActions :label="`${record.record_type} ${record.domain_name} 的操作`" :trigger-key="`dns-${record.id}`">
              <UiButton size="sm" variant="ghost" :disabled="record.status === 'syncing' || record.status === 'deleting'" @click="openEdit(record)"><UiIcon name="edit" />编辑</UiButton>
              <UiButton size="sm" variant="ghost" :loading="operatingRecord === record.id" :disabled="record.status === 'syncing' || record.status === 'deleting'" @click="syncRecord(record)"><UiIcon name="refresh" />同步</UiButton>
              <UiButton as-child variant="ghost" size="sm"><RouterLink :to="{ path: '/admin/certificates', query: { dns_domain: record.domain_name, dns_node: record.node_id, dns_provider: record.provider_account_id } }"><UiIcon name="shield" />申请证书</RouterLink></UiButton>
              <UiButton size="sm" variant="danger" :disabled="record.status === 'syncing'" @click="openDelete(record)"><UiIcon name="trash" />删除</UiButton>
            </RowActions>
          </td>
        </tr></tbody>
      </DataTable>
      <EmptyState v-else-if="!error" class="dns-empty-state" icon="nodes" :title="search || statusFilter ? '没有匹配的解析记录' : '还没有 DNS 解析'" :description="search || statusFilter ? '调整搜索词或同步状态后重试。' : '添加解析后，可以在这里查看同步和公共解析状态。'">
        <template #actions><UiButton v-if="search || statusFilter" type="button" variant="secondary" size="sm" @click="clearFilters">清除筛选</UiButton><UiButton v-else as-child variant="secondary" size="sm"><RouterLink to="/admin/providers">管理供应商账户</RouterLink></UiButton></template>
      </EmptyState>
      <template #footer><TablePager :total="total" :offset="offset" :limit="limit" :loading="loading" @change="changePage" /></template>
    </DataWorkbench>

    <ModalDialog :open="dnsOpen" title="添加 DNS 解析" description="选择节点后可使用推荐地址，也可以自行填写。" :busy="savingDNS" :dirty="createState.dirty.value" @close="closeCreateDNS">
      <form id="dns-create-form" ref="createFormElement" class="modal-form" novalidate @submit.prevent="createDNS">
        <PageAlert v-if="createErrors.formError.value" tone="danger" title="无法添加解析" class="field-full">{{ createErrors.formError.value }}</PageAlert>
        <FormField v-slot="{ controlAttrs }" label="供应商账户" name="dns-provider" :error="createErrors.fields.provider_account_id" required><UiSelect v-model.number="dnsForm.provider_account_id" v-bind="controlAttrs" :options="accountOptions" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="目标节点" name="dns-node" :error="createErrors.fields.node_id" required>
          <NodeLookup v-model="dnsForm.node_id" v-bind="controlAttrs" />
          <div class="address-discovery-toolbar">
            <UiButton type="button" size="sm" variant="ghost" :loading="createAddressLoading" :disabled="!dnsForm.node_id" @click="loadCreateAddressCandidates"><UiIcon name="refresh" />重新读取节点地址</UiButton>
          </div>
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="完整域名" name="dns-domain" hint="例如 edge.example.com" :error="createErrors.fields.domain_name" required full><UiInput v-model.trim="dnsForm.domain_name" v-bind="controlAttrs" placeholder="edge.example.com" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="IPv4 地址（A）" name="dns-ipv4" hint="IPv4、IPv6 至少填写一个。" :error="createErrors.fields.ipv4_value">
          <UiInput v-model.trim="dnsForm.ipv4_value" v-bind="controlAttrs" placeholder="例如 1.1.1.1" @update:model-value="markCreateAddressEdited('ipv4')" />
          <div v-if="createAddressCandidates?.ipv4.length" class="address-candidates" aria-label="IPv4 地址候选">
            <UiButton variant="secondary" size="sm" v-for="candidate in createAddressCandidates.ipv4" :key="candidate.address" type="button" class="address-candidate" @click="applyCreateCandidate('ipv4', candidate.address)"><span class="address-candidate-content">
              <span>{{ candidate.address }}</span><small>{{ nodeAddressCandidateSourceLabel(candidate.source) }}</small>
            </span></UiButton>
          </div>
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="IPv6 地址（AAAA）" name="dns-ipv6" hint="同时填写时会创建两条记录。" :error="createErrors.fields.ipv6_value">
          <UiInput v-model.trim="dnsForm.ipv6_value" v-bind="controlAttrs" placeholder="例如 2606:4700:4700::1111" @update:model-value="markCreateAddressEdited('ipv6')" />
          <div v-if="createAddressCandidates?.ipv6.length" class="address-candidates" aria-label="IPv6 地址候选">
            <UiButton variant="secondary" size="sm" v-for="candidate in createAddressCandidates.ipv6" :key="candidate.address" type="button" class="address-candidate" @click="applyCreateCandidate('ipv6', candidate.address)"><span class="address-candidate-content">
              <span>{{ candidate.address }}</span><small>{{ nodeAddressCandidateSourceLabel(candidate.source) }}</small>
            </span></UiButton>
          </div>
        </FormField>
        <div v-if="createAddressError || createAddressCandidates" class="address-discovery-feedback field-full" :class="{ 'is-error': createAddressError }" role="status">
          <p v-if="createAddressError">{{ createAddressError }}</p>
          <template v-else-if="createAddressCandidates">
            <p v-if="!createAddressCandidates.ipv4.length && !createAddressCandidates.ipv6.length">未发现可公开路由的节点地址，请手动填写。</p>
            <p v-else>已按节点字段、DNS 解析和已验证 SSH 网卡地址生成候选。点击候选可明确替换输入值。</p>
            <ul v-if="createAddressCandidates.warnings?.length"><li v-for="warning in createAddressCandidates.warnings" :key="warning">{{ warning }}</li></ul>
          </template>
        </div>
        <FormField v-slot="{ controlAttrs }" label="TTL" name="dns-ttl" hint="1 为自动；手动设置需为 60–86400 秒。" :error="createErrors.fields.ttl"><UiNumberInput v-model="dnsForm.ttl" v-bind="controlAttrs" :min="1" :max="86400" /></FormField>
        <FormField label="Cloudflare 代理"><label class="check-field"><UiCheckbox v-model="dnsForm.proxied" /><span>启用橙云代理</span></label></FormField>
        <FormField label="已有记录处理" full><label class="check-field"><UiCheckbox v-model="dnsForm.takeover_existing" /><span>若远端已有同名记录，明确接管并更新</span></label></FormField>
      </form>
      <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" @click="requestClose">取消</UiButton><UiButton type="submit" form="dns-create-form" :loading="savingDNS" :disabled="createRecoveryBlocked || !draftWritable">创建并同步</UiButton></template>
    </ModalDialog>

    <ModalDialog :open="editOpen" title="编辑 DNS 解析" description="现有记录值不会被自动覆盖；可按需读取节点候选并明确选择替换。" :busy="savingEdit" :dirty="editState.dirty.value" @close="closeEditDNS">
      <form id="dns-edit-form" ref="editFormElement" class="modal-form" novalidate @submit.prevent="saveEdit">
        <PageAlert v-if="editErrors.formError.value" tone="danger" title="无法保存解析" class="field-full">{{ editErrors.formError.value }}</PageAlert>
        <FormField label="解析记录" full><UiInput :model-value="`${editForm.record_type} ${editForm.domain_name}`" disabled /></FormField>
        <FormField v-slot="{ controlAttrs }" label="目标节点" name="edit-dns-node" :error="editErrors.fields.node_id" required>
          <NodeLookup v-model="editForm.node_id" v-bind="controlAttrs" />
          <div class="address-discovery-toolbar">
            <UiButton type="button" size="sm" variant="ghost" :loading="editAddressLoading" :disabled="!editForm.node_id" @click="loadEditAddressCandidates"><UiIcon name="refresh" />读取节点地址</UiButton>
          </div>
        </FormField>
        <FormField v-slot="{ controlAttrs }" :label="editForm.record_type === 'AAAA' ? 'IPv6 地址' : 'IPv4 地址'" name="edit-dns-address" :error="editErrors.fields.record_value" required>
          <UiInput v-model.trim="editForm.record_value" v-bind="controlAttrs" />
          <div v-if="editAddressCandidateItems.length" class="address-candidates" :aria-label="`${editForm.record_type} 地址候选`">
            <UiButton variant="secondary" size="sm" v-for="candidate in editAddressCandidateItems" :key="candidate.address" type="button" class="address-candidate" @click="editForm.record_value = candidate.address"><span class="address-candidate-content">
              <span>{{ candidate.address }}</span><small>{{ nodeAddressCandidateSourceLabel(candidate.source) }}</small>
            </span></UiButton>
          </div>
        </FormField>
        <div v-if="editAddressError || editAddressCandidates" class="address-discovery-feedback field-full" :class="{ 'is-error': editAddressError }" role="status">
          <p v-if="editAddressError">{{ editAddressError }}</p>
          <template v-else-if="editAddressCandidates">
            <p v-if="!editAddressCandidateItems.length">未发现与 {{ editForm.record_type }} 匹配的公开地址候选，当前记录值保持不变。</p>
            <p v-else>当前记录值保持不变；点击候选后才会替换。</p>
            <ul v-if="editAddressCandidates.warnings?.length"><li v-for="warning in editAddressCandidates.warnings" :key="warning">{{ warning }}</li></ul>
          </template>
        </div>
        <FormField v-slot="{ controlAttrs }" label="TTL" name="edit-dns-ttl" hint="1 为自动；手动设置需为 60–86400 秒。" :error="editErrors.fields.ttl"><UiNumberInput v-model="editForm.ttl" v-bind="controlAttrs" :min="1" :max="86400" /></FormField>
        <FormField label="Cloudflare 代理"><label class="check-field"><UiCheckbox v-model="editForm.proxied" /><span>启用橙云代理</span></label></FormField>
      </form>
      <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" @click="requestClose">取消</UiButton><UiButton type="submit" form="dns-edit-form" :loading="savingEdit" :disabled="editRecoveryBlocked || !draftWritable">保存并同步</UiButton></template>
    </ModalDialog>

    <ModalDialog :open="Boolean(deleteTarget)" title="删除 DNS 解析" description="删除面板管理记录，保留供应商上的解析。" size="sm" :busy="deletingRecord" initial-focus-selector="#dns-delete-cancel" @close="closeDelete">
      <p v-if="deleteTarget" class="delete-dns-target">{{ deleteTarget.record_type }} {{ deleteTarget.domain_name }}</p>
      <PageAlert v-if="deleteError" tone="danger" title="无法删除 DNS 解析">
        {{ deleteError }}
        <template v-if="deleteBlockedByNode && deleteTarget" #actions>
          <UiButton as-child size="sm" variant="secondary">
            <RouterLink :to="{ path: '/admin/nodes', query: { deletion: deleteTarget.node_id, return_to: route.fullPath } }">查看节点删除进度</RouterLink>
          </UiButton>
        </template>
      </PageAlert>
      <template #footer>
        <UiButton id="dns-delete-cancel" type="button" variant="secondary" :disabled="deletingRecord" @click="closeDelete">取消</UiButton>
        <UiButton type="button" variant="danger" :loading="deletingRecord" @click="removeRecord">{{ deleteError ? '重试删除' : '确认删除' }}</UiButton>
      </template>
    </ModalDialog>
  </section>
</template>

<script setup lang="ts">
import { vOverflowTitle } from '../directives/overflowTitle'
import EndpointAddress from '../components/EndpointAddress.vue'
import TableText from '../components/TableText.vue'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch, nextTick } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  createManagedDNSRecord,
  deleteManagedDNSRecord,
  fetchManagedDNSRecordsPage,
  fetchNodeAddressCandidates,
  fetchNodesPage,
  fetchProviderAccounts,
  syncManagedDNSRecord,
  updateManagedDNSRecord,
  type ManagedDNSRecord,
  type NodeAddressCandidate,
  type NodeAddressCandidates,
  type ProviderAccount,
} from '../api/client'
import DataTable from '../components/DataTable.vue'
import TableSkeleton from '../components/TableSkeleton.vue'
import DataWorkbench from '../components/DataWorkbench.vue'
import EmptyState from '../components/EmptyState.vue'
import FormField from '../components/FormField.vue'
import ModalDialog from '../components/ModalDialog.vue'
import NodeLookup from '../components/NodeLookup.vue'
import PageAlert from '../components/PageAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import PageRefreshButton from '../components/PageRefreshButton.vue'
import RowActions from '../components/RowActions.vue'
import StatusBadge from '../components/StatusBadge.vue'
import TablePager from '../components/TablePager.vue'
import TimeBadge from '../components/TimeBadge.vue'
import TransientFeedback from '../components/TransientFeedback.vue'
import UiButton from '../components/UiButton.vue'
import UiCheckbox from '../components/UiCheckbox.vue'
import UiIcon from '../components/UiIcon.vue'
import UiInput from '../components/UiInput.vue'
import UiNumberInput from '../components/UiNumberInput.vue'
import UiSelect from '../components/UiSelect.vue'
import WorkbenchFilterBar from '../components/WorkbenchFilterBar.vue'
import WorkbenchFilterInput from '../components/WorkbenchFilterInput.vue'
import WorkbenchFilterSelect from '../components/WorkbenchFilterSelect.vue'
import { useDirtyForm, useFormErrors, useUnsavedChangesGuard } from '../composables/useFormState'
import { normalizeApiErrorMessage } from '../utils/apiError'
import { preserveAdminReturnTo } from '../utils/navigation'
import { collectFieldErrors, isIntegerInRange } from '../utils/validation'
import {
  applyRecommendedNodeAddress,
  clearPreviousSuggestedAddress,
  nodeAddressCandidateSourceLabel,
} from '../utils/managedDNSAddressSuggestions'

import { useAppStore } from '../stores/app'
import { useReauthenticationDraft } from '../composables/useReauthenticationDraft'
import { dnsCreateRecoveryDraft, dnsEditRecoveryDraft, dnsEditDraftFields, providerDraftBaseline, sameProviderDraftBaseline, type DNSEditDraftFields, type ProviderDraftBaseline } from '../utils/managedAssetsReauthenticationDraftSchemas'

const route = useRoute()
const router = useRouter()
function queryLimit(value: unknown) { const parsed = Number(value); return [25, 50, 100].includes(parsed) ? parsed : 50 }
function queryPage(value: unknown) { const parsed = Number(value); return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : 1 }
const search = ref(typeof route.query.q === 'string' ? route.query.q : '')
const statusFilter = ref(typeof route.query.status === 'string' ? route.query.status : '')
const accounts = ref<ProviderAccount[]>([])
const records = ref<ManagedDNSRecord[]>([])
const total = ref(0)
const limit = ref(queryLimit(route.query.limit))
const offset = ref((queryPage(route.query.page) - 1) * limit.value)
const loading = ref(false)
const refreshing = ref(false)
const error = ref('')
const message = ref('')
const dnsOpen = ref(false)
const savingDNS = ref(false)
const operatingRecord = ref(0)
const syncErrors = ref<Record<number, string>>({})
const deleteTarget = ref<ManagedDNSRecord | null>(null)
const deletingRecord = ref(false)
const deleteError = ref('')
const deleteBlockedByNode = ref(false)
const editOpen = ref(false)
const savingEdit = ref(false)
const editForm = reactive({ id: 0, provider_account_id: 0, node_id: 0, domain_name: '', record_type: 'A' as 'A' | 'AAAA', record_value: '', ttl: 1, proxied: false, revision: 0 })
const dnsForm = reactive({ provider_account_id: 0, node_id: 0, domain_name: '', ipv4_value: '', ipv6_value: '', ttl: 1, proxied: false, takeover_existing: false })
const createFormElement = ref<HTMLElement | null>(null)
const editFormElement = ref<HTMLElement | null>(null)
const createErrors = useFormErrors()
const editErrors = useFormErrors()
const createState = useDirtyForm(() => dnsForm)
const editState = useDirtyForm(() => editForm)
useUnsavedChangesGuard(
  () => dnsOpen.value && createState.dirty.value || editOpen.value && editState.dirty.value,
  () => dnsOpen.value ? createState.confirmDiscard() : editState.confirmDiscard(),
)
for (const field of ['provider_account_id', 'node_id', 'domain_name', 'ipv4_value', 'ipv6_value', 'ttl'] as const) watch(() => dnsForm[field], () => createErrors.clear(field))
for (const field of ['node_id', 'record_value', 'ttl'] as const) watch(() => editForm[field], () => editErrors.clear(field))
const activeDNSAccounts = computed(() => accounts.value.filter(item => item.status === 'active' && item.capabilities.includes('dns.records')))
const accountOptions = computed(() => activeDNSAccounts.value.map(item => ({ label: item.name, value: item.id })))
const statusOptions = [
  { label: '全部状态', value: '' },
  { label: '待同步', value: 'pending' },
  { label: '同步中', value: 'syncing' },
  { label: '已同步', value: 'active' },
  { label: '存在漂移', value: 'drifted' },
  { label: '同步失败', value: 'failed' },
  { label: '待完成删除', value: 'deleting' },
]
const createAddressCandidates = ref<NodeAddressCandidates | null>(null)
const createAddressLoading = ref(false)
const createAddressError = ref('')
const editAddressCandidates = ref<NodeAddressCandidates | null>(null)
const editAddressLoading = ref(false)
const editAddressError = ref('')
const editAddressCandidateItems = computed<NodeAddressCandidate[]>(() => editForm.record_type === 'AAAA' ? editAddressCandidates.value?.ipv6 || [] : editAddressCandidates.value?.ipv4 || [])
const createAddressState = reactive({ ipv4Manual: false, ipv6Manual: false, ipv4Suggested: '', ipv6Suggested: '' })
let pollTimer: ReturnType<typeof setInterval> | undefined
let createAddressController: AbortController | null = null
let editAddressController: AbortController | null = null
let createAddressRequest = 0
let editAddressRequest = 0

const draftApp = useAppStore()
const draftOwner = draftApp.user.id
const draftWritable = computed(() => Boolean(draftApp.token) && !draftApp.reauthRequired && draftApp.isAdmin && draftApp.user.id === draftOwner)
const recoveryReady = ref(false)
const recoveringDNS = ref(false)
const createRecoveryBlocked = ref(false), editRecoveryBlocked = ref(false)
const createProviderBaseline = ref<ProviderDraftBaseline | null | undefined>(undefined)
const editProviderBaseline = ref<ProviderDraftBaseline | null>(null)
const editDraftBaseline = ref<DNSEditDraftFields | null>(null)
let draftGeneration = 0
watch(() => [dnsOpen.value, editOpen.value, JSON.stringify(dnsForm), JSON.stringify(editForm)], () => { draftGeneration++ }, { flush: 'sync' })
watch(() => dnsForm.provider_account_id, value => {
  if (!recoveringDNS.value) createProviderBaseline.value = providerDraftBaseline(accounts.value.find(item => item.id === value)) || null
}, { flush: 'sync' })
async function recoveredDNSResources(nodeID: number) {
  const [providers, nodes] = await Promise.all([fetchProviderAccounts(), nodeID ? fetchNodesPage({ nodeId: nodeID, limit: 1 }) : Promise.resolve({ items: [] })])
  return { providers, nodeExists: nodeID === 0 || nodes.items.some(item => item.id === nodeID && item.lifecycle_status !== 'deleting') }
}
function recoveredDNSProvider(original: ProviderDraftBaseline | null, providers: ProviderAccount[], id: number) {
  if (!id) return true
  const fresh = providers.find(item => item.id === id)
  return fresh?.status === 'active' && fresh.capabilities.includes('dns.records') && sameProviderDraftBaseline(original, fresh)
}
const createDraftRecovery = useReauthenticationDraft({
  scope: 'admin.dns.create', permission: 'admin', ready: () => recoveryReady.value && !savingDNS.value && !savingEdit.value,
  read: () => dnsOpen.value && !savingDNS.value ? { fields: dnsForm, provider: createProviderBaseline.value === undefined ? providerDraftBaseline(accounts.value.find(item => item.id === dnsForm.provider_account_id)) || null : createProviderBaseline.value } : null,
  sanitize: dnsCreateRecoveryDraft,
  restore: async (value, { isCurrent }) => {
    const generation = draftGeneration
    createRecoveryBlocked.value = true
    const fresh = await recoveredDNSResources(value.fields.node_id)
    if (!isCurrent() || generation !== draftGeneration) throw new Error('DNS editor changed during recovery')
    recoveringDNS.value = true
    createRecoveryBlocked.value = !fresh.nodeExists || !recoveredDNSProvider(value.provider, fresh.providers, value.fields.provider_account_id)
    accounts.value = fresh.providers
    resetCreateAddressState()
    Object.assign(dnsForm, value.fields, { takeover_existing: false })
    // Recovered addresses are intentional text, never replace them by an SSH
    // discovery/read triggered by the node watcher.
    Object.assign(createAddressState, { ipv4Manual: true, ipv6Manual: true })
    createProviderBaseline.value = value.provider
    dnsOpen.value = true
    createErrors.clear()
    await nextTick()
    recoveringDNS.value = false
  },
})
const editDraftRecovery = useReauthenticationDraft({
  scope: 'admin.dns.edit', permission: 'admin', ready: () => recoveryReady.value && !savingDNS.value && !savingEdit.value,
  read: () => editOpen.value && !savingEdit.value && editDraftBaseline.value ? { id: editForm.id, revision: editForm.revision, baseline: editDraftBaseline.value, fields: editForm, provider: editProviderBaseline.value } : null,
  sanitize: dnsEditRecoveryDraft,
  restore: async (value, { isCurrent }) => {
    const generation = draftGeneration
    editRecoveryBlocked.value = true
    const [fresh, page] = await Promise.all([recoveredDNSResources(value.fields.node_id), fetchManagedDNSRecordsPage({ q: value.baseline.domain_name, limit: 200 })])
    if (!isCurrent() || generation !== draftGeneration) throw new Error('DNS editor changed during recovery')
    const current = page.items.find(item => item.id === value.id)
    editRecoveryBlocked.value = !current || current.revision !== value.revision || JSON.stringify(dnsEditDraftFields(current)) !== JSON.stringify(value.baseline) || ['syncing', 'deleting'].includes(current.status) || !fresh.nodeExists || !recoveredDNSProvider(value.provider, fresh.providers, value.fields.provider_account_id)
    editAddressController?.abort(); editAddressRequest++
    accounts.value = fresh.providers
    editDraftBaseline.value = value.baseline
    editProviderBaseline.value = value.provider
    Object.assign(editForm, value.fields, { id: value.id, revision: value.revision })
    editAddressCandidates.value = null
    editAddressError.value = ''
    editOpen.value = true
    editErrors.clear()
  },
})
watch(() => draftApp.user.id, actor => {
  if (actor === draftOwner) return
  createAddressController?.abort(); editAddressController?.abort(); createAddressRequest++; editAddressRequest++
  dnsOpen.value = false; editOpen.value = false
  deleteTarget.value = null; deletingRecord.value = false; deleteError.value = ''; deleteBlockedByNode.value = false
  syncErrors.value = {}
  createRecoveryBlocked.value = false; editRecoveryBlocked.value = false
  createProviderBaseline.value = undefined; editProviderBaseline.value = null; editDraftBaseline.value = null
  Object.assign(dnsForm, { provider_account_id: 0, node_id: 0, domain_name: '', ipv4_value: '', ipv6_value: '', ttl: 1, proxied: false, takeover_existing: false })
  Object.assign(editForm, { id: 0, provider_account_id: 0, node_id: 0, domain_name: '', record_type: 'A', record_value: '', ttl: 1, proxied: false, revision: 0 })
  records.value = []; accounts.value = []; total.value = 0; error.value = ''; message.value = ''
}, { flush: 'sync' })

function awaitingPublicDNS(record: ManagedDNSRecord) {
  return !record.public_resolved && Boolean(record.last_synced_at) && ['active', 'drifted'].includes(record.status)
}
function dnsStatus(status: string) { return ({ pending: '待同步', syncing: '同步中', active: '已同步', drifted: '存在漂移', failed: '同步失败', deleting: '待完成删除' } as Record<string, string>)[status] || status }
function dnsTone(status: string): 'success' | 'warning' | 'danger' | 'neutral' { return status === 'active' ? 'success' : status === 'failed' ? 'danger' : status === 'syncing' || status === 'drifted' ? 'warning' : 'neutral' }
function openCreateDNS() { createRecoveryBlocked.value = false; createProviderBaseline.value = undefined; createErrors.clear(); createState.markClean(); dnsOpen.value = true; if (dnsForm.node_id) void loadCreateAddressCandidates() }
function closeCreateDNS() { createRecoveryBlocked.value = false; createProviderBaseline.value = undefined; createAddressController?.abort(); dnsOpen.value = false; Object.assign(dnsForm, { provider_account_id: 0, node_id: 0, domain_name: '', ipv4_value: '', ipv6_value: '', ttl: 1, proxied: false, takeover_existing: false }); resetCreateAddressState(); createErrors.clear() }
function closeEditDNS() { editAddressController?.abort(); editAddressRequest++; editOpen.value = false; editErrors.clear() }
function resetCreateAddressState() {
  createAddressController?.abort()
  createAddressRequest++
  createAddressCandidates.value = null
  createAddressError.value = ''
  Object.assign(createAddressState, { ipv4Manual: false, ipv6Manual: false, ipv4Suggested: '', ipv6Suggested: '' })
}
function markCreateAddressEdited(family: 'ipv4' | 'ipv6') {
  if (family === 'ipv4') Object.assign(createAddressState, { ipv4Manual: true, ipv4Suggested: '' })
  else Object.assign(createAddressState, { ipv6Manual: true, ipv6Suggested: '' })
}
function applyCreateCandidate(family: 'ipv4' | 'ipv6', address: string) {
  if (family === 'ipv4') {
    dnsForm.ipv4_value = address
    Object.assign(createAddressState, { ipv4Manual: true, ipv4Suggested: '' })
  } else {
    dnsForm.ipv6_value = address
    Object.assign(createAddressState, { ipv6Manual: true, ipv6Suggested: '' })
  }
}

async function syncURL(replace = false) {
  const page = Math.floor(offset.value / limit.value) + 1
  const query = {
    ...preserveAdminReturnTo(route.query.return_to),
    ...(search.value ? { q: search.value } : {}),
    ...(statusFilter.value ? { status: statusFilter.value } : {}),
    ...(page > 1 ? { page: String(page) } : {}),
    ...(limit.value !== 50 ? { limit: String(limit.value) } : {}),
  }
  await (replace ? router.replace({ query }) : router.push({ query }))
}
async function applyFilters() { offset.value = 0; await syncURL(); await refreshAll() }
async function clearFilters() { search.value = ''; statusFilter.value = ''; await applyFilters() }

async function refreshAll() {
  refreshing.value = true
  error.value = ''
  try {
    const token = draftApp.token, actor = draftApp.user.id, epoch = draftApp.sessionEpoch
    const [providerAccounts, page] = await Promise.all([fetchProviderAccounts(), fetchManagedDNSRecordsPage({ offset: offset.value, limit: limit.value, q: search.value || undefined, status: statusFilter.value || undefined })])
    if (token !== draftApp.token || actor !== draftApp.user.id || epoch !== draftApp.sessionEpoch || actor !== draftOwner) return
    accounts.value = providerAccounts
    records.value = page.items
    total.value = page.total
    if (page.total > 0 && offset.value >= page.total) {
      offset.value = Math.floor((page.total - 1) / limit.value) * limit.value
      await syncURL(true)
      await refreshAll()
    }
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || 'DNS 解析数据加载失败。'
  } finally {
    loading.value = false
    refreshing.value = false
  }
}
async function loadCreateAddressCandidates() {
  const nodeID = dnsForm.node_id
  if (!nodeID) return
  createAddressController?.abort()
  const controller = new AbortController()
  const request = ++createAddressRequest
  createAddressController = controller
  createAddressLoading.value = true
  createAddressError.value = ''
  try {
    const result = await fetchNodeAddressCandidates(nodeID, { signal: controller.signal })
    if (request !== createAddressRequest || nodeID !== dnsForm.node_id) return
    createAddressCandidates.value = result
    const nextIPv4 = applyRecommendedNodeAddress(dnsForm.ipv4_value, createAddressState.ipv4Manual, result.recommended_ipv4)
    const nextIPv6 = applyRecommendedNodeAddress(dnsForm.ipv6_value, createAddressState.ipv6Manual, result.recommended_ipv6)
    if (nextIPv4 !== dnsForm.ipv4_value) { dnsForm.ipv4_value = nextIPv4; createAddressState.ipv4Suggested = nextIPv4 }
    if (nextIPv6 !== dnsForm.ipv6_value) { dnsForm.ipv6_value = nextIPv6; createAddressState.ipv6Suggested = nextIPv6 }
  } catch (cause: any) {
    if (request === createAddressRequest && !controller.signal.aborted) {
      createAddressCandidates.value = null
      createAddressError.value = cause?.response?.data?.message || '节点地址读取失败，请手动填写或稍后重试。'
    }
  } finally {
    if (request === createAddressRequest) createAddressLoading.value = false
  }
}
async function loadEditAddressCandidates() {
  const nodeID = editForm.node_id
  if (!nodeID) return
  editAddressController?.abort()
  const controller = new AbortController()
  const request = ++editAddressRequest
  editAddressController = controller
  editAddressLoading.value = true
  editAddressError.value = ''
  try {
    const result = await fetchNodeAddressCandidates(nodeID, { signal: controller.signal })
    if (request !== editAddressRequest || nodeID !== editForm.node_id) return
    editAddressCandidates.value = result
  } catch (cause: any) {
    if (request === editAddressRequest && !controller.signal.aborted) {
      editAddressCandidates.value = null
      editAddressError.value = cause?.response?.data?.message || '节点地址读取失败，当前记录值保持不变。'
    }
  } finally {
    if (request === editAddressRequest) editAddressLoading.value = false
  }
}
async function createDNS() {
  if (!draftWritable.value || createRecoveryBlocked.value) { createErrors.set({}, '草稿尚未通过当前资源核对，不能创建或同步。请关闭后重新选择资源。'); return }
  draftGeneration++
  const valid = await createErrors.applyValidation(collectFieldErrors({
    provider_account_id: !dnsForm.provider_account_id && '请选择供应商账户。',
    node_id: !dnsForm.node_id && '请选择目标节点。',
    domain_name: !dnsForm.domain_name.trim() && '请输入完整域名。',
    ipv4_value: !dnsForm.ipv4_value.trim() && !dnsForm.ipv6_value.trim() && '请至少填写一个 IPv4 或 IPv6 地址。',
    ttl: dnsForm.ttl !== 1 && !isIntegerInRange(dnsForm.ttl, 60, 86400) && 'TTL 应为自动（1）或 60–86400 秒。',
  }), createFormElement, '')
  if (!valid || !draftWritable.value || createRecoveryBlocked.value) return
  savingDNS.value = true
  error.value = ''
  message.value = ''
  try {
    const records = [
      ...(dnsForm.ipv4_value ? [{ record_type: 'A' as const, record_value: dnsForm.ipv4_value }] : []),
      ...(dnsForm.ipv6_value ? [{ record_type: 'AAAA' as const, record_value: dnsForm.ipv6_value }] : []),
    ]
    await createManagedDNSRecord({ ...dnsForm, records })
    dnsOpen.value = false
    Object.assign(dnsForm, { provider_account_id: 0, node_id: 0, domain_name: '', ipv4_value: '', ipv6_value: '', ttl: 1, proxied: false, takeover_existing: false })
    resetCreateAddressState()
    message.value = 'DNS 记录已创建，同步后会在后台自动核验公共解析。'
    await refreshAll()
  } catch (cause: any) {
    await createErrors.applyApiError(cause, 'DNS 记录创建失败。', createFormElement, {
      provider_account_id: 'provider_account_id', node_id: 'node_id', domain_name: 'domain_name', ttl: 'ttl',
      'records.0.record_value': dnsForm.ipv4_value ? 'ipv4_value' : 'ipv6_value',
      'records.1.record_value': 'ipv6_value',
    })
  } finally {
    savingDNS.value = false
  }
}
async function syncRecord(record: ManagedDNSRecord) {
  operatingRecord.value = record.id
  delete syncErrors.value[record.id]
  try {
    const takeover = record.status === 'failed' && record.last_error.includes('明确选择接管')
    await syncManagedDNSRecord(record.id, takeover)
    message.value = `${record.domain_name} 已开始同步。`
    await refreshAll()
  } catch (cause: any) {
    syncErrors.value[record.id] = normalizeApiErrorMessage(cause, 'DNS 同步启动失败。')
  } finally {
    operatingRecord.value = 0
  }
}
function openEdit(record: ManagedDNSRecord) {
  editRecoveryBlocked.value = false
  editDraftBaseline.value = dnsEditDraftFields(record) || null
  editProviderBaseline.value = providerDraftBaseline(accounts.value.find(item => item.id === record.provider_account_id)) || null
  editAddressController?.abort()
  editAddressCandidates.value = null
  editAddressError.value = ''
  Object.assign(editForm, { id: record.id, provider_account_id: record.provider_account_id, node_id: record.node_id, domain_name: record.domain_name, record_type: record.record_type, record_value: record.record_value, ttl: record.ttl, proxied: record.proxied, revision: record.revision })
  editErrors.clear()
  editState.markClean()
  editOpen.value = true
}
async function saveEdit() {
  if (!draftWritable.value || editRecoveryBlocked.value) { editErrors.set({}, '当前草稿基于旧版本或资源不可用，不能直接覆盖。请关闭后重新打开核对。'); return }
  draftGeneration++
  const valid = await editErrors.applyValidation(collectFieldErrors({
    node_id: !editForm.node_id && '请选择目标节点。',
    record_value: !editForm.record_value.trim() && '请输入解析地址。',
    ttl: editForm.ttl !== 1 && !isIntegerInRange(editForm.ttl, 60, 86400) && 'TTL 应为自动（1）或 60–86400 秒。',
  }), editFormElement, '')
  if (!valid || !draftWritable.value || editRecoveryBlocked.value) return
  savingEdit.value = true
  error.value = ''
  message.value = ''
  try {
    await updateManagedDNSRecord(editForm.id, { provider_account_id: editForm.provider_account_id, node_id: editForm.node_id, domain_name: editForm.domain_name, record_type: editForm.record_type, record_value: editForm.record_value, ttl: editForm.ttl, proxied: editForm.proxied, expected_revision: editForm.revision })
    editOpen.value = false
    message.value = `${editForm.domain_name} 已更新并开始同步。`
    await refreshAll()
  } catch (cause: any) {
    await editErrors.applyApiError(cause, 'DNS 记录更新失败。', editFormElement, { node_id: 'node_id', record_value: 'record_value', ttl: 'ttl' })
  } finally {
    savingEdit.value = false
  }
}
function openDelete(record: ManagedDNSRecord) {
  deleteError.value = ''
  deleteBlockedByNode.value = false
  deleteTarget.value = record
}
function closeDelete() {
  if (!deletingRecord.value) deleteTarget.value = null
}
async function removeRecord() {
  const record = deleteTarget.value
  if (!record || deletingRecord.value) return
  const actor = draftApp.user.id
  deletingRecord.value = true
  deleteError.value = ''
  deleteBlockedByNode.value = false
  message.value = ''
  try {
    await deleteManagedDNSRecord(record.id)
    if (actor !== draftApp.user.id) return
    delete syncErrors.value[record.id]
    deleteTarget.value = null
    message.value = `${record.record_type} ${record.domain_name} 的面板记录已删除，供应商解析保留。`
    await refreshAll()
  } catch (cause: any) {
    if (actor !== draftApp.user.id) return
    const blockers = cause?.response?.data?.data?.blockers
    deleteBlockedByNode.value = Number(blockers?.node_retirement) > 0
    if (deleteBlockedByNode.value) {
      deleteError.value = '这条记录关联着尚未完成或待核验的节点删除任务。'
    } else if (blockers?.resource_active || blockers?.unconfirmed_operations || blockers?.unverified_jobs) {
      deleteError.value = '这条记录的同步或核验任务正在处理，或执行结果待确认。'
    } else {
      deleteError.value = normalizeApiErrorMessage(cause, 'DNS 记录删除失败。')
    }
  } finally {
    if (actor === draftApp.user.id) deletingRecord.value = false
  }
}
async function changePage(next: { offset: number; limit: number }) {
  offset.value = next.offset
  limit.value = next.limit
  await syncURL()
  await refreshAll()
}

watch(() => route.fullPath, async () => {
  const nextLimit = queryLimit(route.query.limit)
  const nextSearch = typeof route.query.q === 'string' ? route.query.q : ''
  const nextStatus = typeof route.query.status === 'string' ? route.query.status : ''
  const nextOffset = (queryPage(route.query.page) - 1) * nextLimit
  if (nextSearch !== search.value || nextStatus !== statusFilter.value || nextOffset !== offset.value || nextLimit !== limit.value) {
    search.value = nextSearch
    statusFilter.value = nextStatus
    limit.value = nextLimit
    offset.value = nextOffset
    await refreshAll()
  }
})

watch(() => dnsForm.node_id, (nodeID, previousNodeID) => {
  if (nodeID === previousNodeID || recoveringDNS.value) return
  createAddressCandidates.value = null
  createAddressError.value = ''
  dnsForm.ipv4_value = clearPreviousSuggestedAddress(dnsForm.ipv4_value, createAddressState.ipv4Suggested, createAddressState.ipv4Manual)
  dnsForm.ipv6_value = clearPreviousSuggestedAddress(dnsForm.ipv6_value, createAddressState.ipv6Suggested, createAddressState.ipv6Manual)
  createAddressState.ipv4Suggested = ''
  createAddressState.ipv6Suggested = ''
  if (dnsOpen.value && nodeID) void loadCreateAddressCandidates()
})
watch(() => editForm.node_id, (nodeID, previousNodeID) => {
  if (nodeID === previousNodeID) return
  editAddressController?.abort()
  editAddressCandidates.value = null
  editAddressError.value = ''
})

onMounted(async () => {
  loading.value = true
  await refreshAll()
  recoveryReady.value = true
  pollTimer = setInterval(() => {
    if (refreshing.value) return
    if (records.value.some(item => item.status === 'pending' || item.status === 'syncing' || awaitingPublicDNS(item))) {
      void refreshAll()
    }
  }, 5000)
})
onBeforeUnmount(() => {
  if (pollTimer) clearInterval(pollTimer)
  createAddressController?.abort()
  editAddressController?.abort()
})
</script>

<style scoped>
.delete-dns-target { margin: 0; overflow-wrap: anywhere; }
.dns-empty-state { min-height: 180px; padding: 28px; }
.row-error { display: block; max-width: 260px; margin-top: 4px; color: var(--danger); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.muted-value { color: var(--muted); }
.modal-form { display: grid; grid-template-columns: 1fr 1fr; gap: 15px; padding: 20px; }
.modal-form > :deep(.field-full), .modal-form > .field-full { grid-column: 1 / -1; }
.check-field { min-height: var(--control-height); display: flex; align-items: center; gap: 8px; }
.address-discovery-toolbar { display: flex; justify-content: flex-end; margin-top: 7px; }
.address-candidates { display: grid; gap: 6px; margin-top: 8px; }
.address-candidate { width: 100%; }
.address-candidate-content { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 6px 12px; width: 100%; text-align: left; }

.address-candidate span { min-width: 0; overflow-wrap: anywhere; font-family: var(--font-mono); font-size: 11px; }
.address-candidate small { flex: 0 0 auto; color: var(--muted); font-size:12px; }
.address-discovery-feedback { padding: 10px 12px; border: 1px solid var(--line); border-radius: 9px; color: var(--muted); background: var(--surface-soft); font-size: 11px; }
.address-discovery-feedback.is-error { border-color: color-mix(in srgb, var(--danger) 35%, var(--line)); color: var(--danger); background: var(--danger-soft); }
.address-discovery-feedback p { margin: 0; }
.address-discovery-feedback ul { display: grid; gap: 3px; margin: 6px 0 0; padding-left: 18px; }
@media (max-width: 720px) {
  .modal-form { grid-template-columns: 1fr; }
  .modal-form > * { grid-column: 1; }
}
</style>
