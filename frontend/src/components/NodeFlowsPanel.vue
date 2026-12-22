<template>
  <section class="node-flows-panel">
    <PageAlert v-if="error" tone="danger" title="读取连接记录失败">{{ error }}</PageAlert>
    <TransientFeedback :success="message" success-title="设备策略已更新" />
    <PageAlert v-if="snapshot?.partial" tone="warning" title="部分实时查询失败">当前列表可能不完整，请刷新后重试。</PageAlert>
    <PageAlert v-else-if="snapshot?.source === 'event_cache'" tone="warning" title="实时连接不可用">当前仅显示控制面事件缓存，列表为空时仍可能有活跃连接。</PageAlert>

    <div class="flows-toolbar">
      <div class="flows-toolbar-meta">
        <StatusBadge :tone="sourceTone">{{ sourceLabel }}</StatusBadge>
        <span v-if="snapshot?.captured_at" class="flows-captured-at muted">
          采集于 <TimeBadge :value="snapshot.captured_at" kind="heartbeat" />
        </span>
        <span class="muted">
          活跃 {{ snapshot?.active_flows.length ?? 0 }} · 近期 {{ snapshot?.recent_flows.length ?? 0 }} · 设备 {{ snapshot?.devices.length ?? 0 }}
        </span>
      </div>
      <div class="flows-toolbar-actions">
        <UiButton variant="secondary" size="sm" type="button" :loading="loading" @click="load">
          <UiIcon name="refresh" />刷新
        </UiButton>
      </div>
    </div>

    <div class="flows-filter-row" role="region" aria-label="连接与设备筛选">
      <UiInput
        v-if="viewTab !== 'devices'"
        v-model.trim="userFilter"
        placeholder="按用户别名 / 账号 ID 筛选"
        aria-label="按用户筛选"
        @keydown.enter="load"
      />
      <UiInput
        v-if="viewTab !== 'devices'"
        v-model.trim="subscriptionFilter"
        placeholder="订阅编号（如 42）"
        aria-label="按订阅编号筛选"
        @keydown.enter="load"
      />
      <UiSelect
        v-if="viewTab !== 'devices'"
        v-model="inboundFilter"
        aria-label="按入站筛选"
        :options="inboundFilterOptions"
      />
      <UiInput
        v-model.trim="macFilter"
        placeholder="按 MAC 过滤（aa:bb:cc:dd:ee:ff）"
        aria-label="按 MAC 过滤"
        @keydown.enter="load"
      />
      <div class="flows-filter-buttons">
        <UiButton variant="secondary" size="sm" type="button" :loading="loading" @click="load">筛选</UiButton>
        <UiButton v-if="hasActiveFilters" variant="ghost" size="sm" type="button" @click="clearFilters">清空</UiButton>
      </div>
    </div>

    <UiTabs
      v-model="viewTab"
      label="连接与设备视图"
      :items="[
        { value: 'active', label: `活跃连接 (${filteredActiveCount})` },
        { value: 'recent', label: `近期连接 (${filteredRecentCount})` },
        { value: 'devices', label: `局域网设备 (${snapshot?.devices.length ?? 0})` },
      ]"
    />

    <div v-if="loading && !snapshot" class="muted">正在读取节点的连接和设备…</div>

    <template v-else-if="viewTab === 'devices'">
      <DataTable v-if="snapshot?.devices.length" caption="按来源 MAC 聚合的局域网设备流量与策略视图" :row-count="snapshot.devices.length" :min-width="0">
        <thead>
          <tr>
            <th class="table-primary-column">设备 MAC / IP</th>
            <th>流量与连接</th>
            <th>当前策略</th>
            <th class="table-action-column">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="device in snapshot.devices" :key="device.mac">
            <td class="table-primary-column">
              <div class="flow-cell">
                <code class="mono">{{ device.mac }}</code>
                <span class="muted flow-sub">{{ device.source_ips.join(', ') || '未记录来源 IP' }}</span>
                <span v-if="device.process_uids.length || device.process_names.length" class="muted flow-sub">
                  进程上下文：{{ [device.process_uids.length ? `UID: ${device.process_uids.join(', ')}` : '', device.process_names.join(', ')].filter(Boolean).join(' · ') }}
                </span>
              </div>
            </td>
            <td>
              <div class="flow-cell">
                <span>↑ {{ formatBytes(device.bytes_up) }} / ↓ {{ formatBytes(device.bytes_down) }}</span>
                <span class="muted flow-sub">活跃 {{ device.active_flow_count }} · 近期 {{ device.recent_flow_count }}</span>
              </div>
            </td>
            <td>
              <div v-if="device.policy_actions.length" class="policy-tags">
                <StatusBadge v-for="action in device.policy_actions" :key="action" :tone="action === 'reject' ? 'danger' : action === 'direct' ? 'success' : 'info'">
                  {{ outboundName(action) }}
                </StatusBadge>
              </div>
              <span v-else class="muted">默认规则</span>
            </td>
            <td class="table-action-column">
              <RowActions :label="`${device.mac} 设备策略`" :trigger-key="`device-${device.mac}`">
                <template #primary>
                  <UiButton variant="ghost" size="sm" type="button" @click="filterByDevice(device.mac)">查看流</UiButton>
                </template>
                <UiButton variant="secondary" size="sm" type="button" :loading="policyBusyMac === device.mac" @click="applyDeviceMacRule(device.mac, 'direct')">直连</UiButton>
                <UiButton variant="danger" size="sm" type="button" :loading="policyBusyMac === device.mac" @click="applyDeviceMacRule(device.mac, 'reject')">拒绝</UiButton>
              </RowActions>
            </td>
          </tr>
        </tbody>
      </DataTable>
      <EmptyState
        v-else
        icon="nodes"
        title="暂未观测到带来源 MAC 的局域网设备"
        description="当 Zero 节点上报包含来源 MAC 的活跃或历史连接时，将自动按设备聚合流量并支持一键下发来源 MAC 策略。"
      />
    </template>

    <template v-else>
      <DataTable
        v-if="visibleFlows.length"
        :caption="viewTab === 'active' ? '节点当前活跃连接（优先展示用户/订阅、线路、来源、流量与状态）' : '节点近期连接记录（优先展示用户/订阅、线路、来源、流量与状态）'"
        :row-count="visibleFlows.length"
        :min-width="0"
        table-class="flows-compact-table"
      >
        <thead>
          <tr>
            <th class="table-primary-column">用户 / 订阅</th>
            <th>线路</th>
            <th>来源</th>
            <th>流量与状态</th>
            <th class="table-action-column"><span class="sr-only">详情</span></th>
          </tr>
        </thead>
        <tbody>
          <template v-for="flow in visibleFlows" :key="flow.flow_id">
            <tr :class="{ 'is-expanded': isExpanded(flow.flow_id) }">
              <td class="table-primary-column">
                <div class="flow-cell">
                  <template v-if="resolvedIdentity(flow).status === 'resolved' || resolvedIdentity(flow).status === 'revoked'">
                    <div class="flow-identity-line">
                      <RouterLink
                        v-if="resolvedIdentity(flow).user_id"
                        class="flow-entity-link"
                        :to="{ path: '/admin/users', query: { user: String(resolvedIdentity(flow).user_id) } }"
                      >{{ resolvedIdentity(flow).account_alias || `账号 #${resolvedIdentity(flow).user_id}` }}</RouterLink>
                      <strong v-else>{{ resolvedIdentity(flow).account_alias || resolvedIdentity(flow).label }}</strong>
                      <StatusBadge v-if="resolvedIdentity(flow).credential_state === 'rotated'" tone="warning">已轮换凭据</StatusBadge>
                      <StatusBadge v-else-if="resolvedIdentity(flow).credential_state === 'revoked'" tone="danger">已撤销凭据</StatusBadge>
                      <StatusBadge v-else-if="resolvedIdentity(flow).credential_state === 'expired'" tone="neutral">已过期凭据</StatusBadge>
                    </div>
                    <div class="flow-sub-links">
                      <RouterLink
                        v-if="resolvedIdentity(flow).subscription_id"
                        class="flow-sub-link"
                        :to="{ path: '/admin/subscriptions', query: { subscription: String(resolvedIdentity(flow).subscription_id) } }"
                      >订阅 #{{ resolvedIdentity(flow).subscription_id }}</RouterLink>
                      <span v-if="resolvedIdentity(flow).plan_name" class="muted">{{ resolvedIdentity(flow).plan_name }}</span>
                    </div>
                  </template>
                  <template v-else>
                    <div class="flow-identity-line">
                      <StatusBadge :tone="identityTone(resolvedIdentity(flow).status)">
                        {{ resolvedIdentity(flow).label }}
                      </StatusBadge>
                    </div>
                    <span class="muted flow-sub">{{ identityShortHint(resolvedIdentity(flow)) }}</span>
                  </template>
                </div>
              </td>

              <td>
                <div class="flow-cell">
                  <div class="flow-route-title">
                    <strong>{{ routeTitle(flow) }}</strong>
                    <span v-if="flow.route?.protocol" class="flow-proto-pill">{{ flow.route.protocol.toUpperCase() }}</span>
                  </div>
                  <span v-if="routeSubtitle(flow)" class="muted flow-sub mono">{{ routeSubtitle(flow) }}</span>
                  <div v-if="flow.route?.landing_node_id" class="flow-sub-links">
                    <RouterLink
                      class="flow-sub-link"
                      :to="{ path: '/admin/nodes', query: { node: String(flow.route.landing_node_id), tab: 'flows' } }"
                    >查看落地节点「{{ flow.route.landing_node_name || `#${flow.route.landing_node_id}` }}」</RouterLink>
                  </div>
                  <span v-else-if="flow.route?.rule_missing" class="flow-warn-note">规则已变更或删除</span>
                  <span v-else-if="flow.route?.landing_missing" class="muted flow-sub">未匹配到面板落地节点</span>
                </div>
              </td>

              <td>
                <div class="flow-cell">
                  <span class="mono flow-source-ip">{{ formatEndpoint(flow.source?.ip, flow.source?.port) }}</span>
                  <span v-if="flow.source_match?.kind === 'known_node'" class="flow-node-match-pill" :title="flow.source_match.note">
                    {{ flow.source_match.label }}
                  </span>
                  <span v-else-if="flow.source?.mac" class="muted flow-sub mono">{{ flow.source.mac }}</span>
                </div>
              </td>

              <td>
                <div class="flow-cell">
                  <span class="flow-bytes mono">↑ {{ formatBytes(flow.traffic?.bytes_up || 0) }} / ↓ {{ formatBytes(flow.traffic?.bytes_down || 0) }}</span>
                  <div class="flow-state-row">
                    <StatusBadge :tone="flowStateTone(flow.state)">{{ flowStateLabel(flow.state) }}</StatusBadge>
                  </div>
                </div>
              </td>

              <td class="table-action-column">
                <UiButton
                  variant="ghost"
                  size="sm"
                  type="button"
                  :aria-expanded="isExpanded(flow.flow_id)"
                  :aria-controls="`flow-detail-${flow.flow_id}`"
                  @click="toggleExpand(flow.flow_id)"
                >
                  {{ isExpanded(flow.flow_id) ? '收起' : '详情' }}
                </UiButton>
              </td>
            </tr>

            <tr v-if="isExpanded(flow.flow_id)" :id="`flow-detail-${flow.flow_id}`" class="flow-detail-row">
              <td colspan="5">
                <div class="flow-detail-card">
                  <dl class="flow-detail-grid">
                    <div>
                      <dt>身份判定说明</dt>
                      <dd>
                        {{ resolvedIdentity(flow).reason || resolvedIdentity(flow).label }}
                        <span v-if="resolvedIdentity(flow).identifier_hint" class="muted mono"> · 脱敏标识 {{ resolvedIdentity(flow).identifier_hint }}</span>
                      </dd>
                    </div>
                    <div>
                      <dt>目标地址</dt>
                      <dd class="mono">{{ formatEndpoint(flow.destination?.domain || flow.destination?.host || flow.destination?.ip, flow.destination?.port) }}</dd>
                    </div>
                    <div>
                      <dt>原始入站 / 出站标签</dt>
                      <dd class="mono">{{ flow.inbound_tag || '—' }} → {{ flow.outbound_tag || flow.rule_action || '—' }}</dd>
                    </div>
                    <div v-if="flow.source_match?.note">
                      <dt>来源节点说明</dt>
                      <dd>{{ flow.source_match.note }}</dd>
                    </div>
                    <div>
                      <dt>宿主机进程上下文（非面板用户 ID）</dt>
                      <dd>
                        <template v-if="flow.source?.process_name || flow.source?.process_uid != null || flow.source?.process_path">
                          <span>{{ flow.source?.process_name || '未知进程' }}</span>
                          <span v-if="flow.source?.process_uid != null" class="mono muted"> · UID {{ flow.source.process_uid }}</span>
                          <span v-if="flow.source?.process_path" class="mono muted"> · {{ flow.source.process_path }}</span>
                        </template>
                        <span v-else class="muted">未上报</span>
                      </dd>
                    </div>
                    <div>
                      <dt>来源 MAC / 网络</dt>
                      <dd class="mono">{{ [flow.source?.mac || '无 MAC', flow.network ? flow.network.toUpperCase() : ''].filter(Boolean).join(' · ') }}</dd>
                    </div>
                    <div>
                      <dt>连接 ID</dt>
                      <dd class="mono">{{ flow.flow_id }}</dd>
                    </div>
                    <div>
                      <dt>起止时间</dt>
                      <dd>
                        <TimeBadge v-if="flow.started_at_unix_ms" :value="new Date(flow.started_at_unix_ms).toISOString()" mode="exact" />
                        <span v-else class="muted">—</span>
                        <template v-if="flow.closed_at_unix_ms">
                          <span> 至 </span>
                          <TimeBadge :value="new Date(flow.closed_at_unix_ms).toISOString()" mode="exact" />
                        </template>
                      </dd>
                    </div>
                  </dl>
                </div>
              </td>
            </tr>
          </template>
        </tbody>
      </DataTable>
      <EmptyState
        v-else
        icon="activity"
        :title="hasActiveFilters ? '没有符合筛选条件的连接' : (viewTab === 'active' ? '当前没有活跃连接' : '暂无近期连接记录')"
        :description="hasActiveFilters ? '尝试清空或放宽用户、订阅、入站或 MAC 筛选条件。' : '点击刷新可重新通过 Zero 反向控制通道或事件缓存拉取连接快照。'"
      />
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import {
  fetchNodeFlows,
  fetchNodeRoutePolicy,
  updateNodeRoutePolicy,
  type FlowIdentity,
  type FlowIdentityStatus,
  type FlowRecord,
  type NodeFlowsSnapshot,
} from '../api/nodeDiagnostics'
import { normalizeApiErrorMessage } from '../utils/apiError'
import { formatBytes } from '../utils/format'
import DataTable from './DataTable.vue'
import EmptyState from './EmptyState.vue'
import PageAlert from './PageAlert.vue'
import RowActions from './RowActions.vue'
import StatusBadge from './StatusBadge.vue'
import TimeBadge from './TimeBadge.vue'
import TransientFeedback from './TransientFeedback.vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import UiSelect from './UiSelect.vue'
import UiTabs from './UiTabs.vue'

const props = defineProps<{ nodeId: number }>()
const emit = defineEmits<{ policyUpdated: [] }>()

const loading = ref(false)
const error = ref('')
const message = ref('')
const macFilter = ref('')
const userFilter = ref('')
const subscriptionFilter = ref('')
const inboundFilter = ref('')
const viewTab = ref<'active' | 'recent' | 'devices'>('active')
const snapshot = ref<NodeFlowsSnapshot | null>(null)
const policyBusyMac = ref('')
const expandedFlowIDs = ref<Record<string, boolean>>({})

const hasActiveFilters = computed(() =>
  Boolean(macFilter.value || userFilter.value || subscriptionFilter.value || inboundFilter.value),
)

const inboundFilterOptions = computed(() => {
  const seen = new Map<string, string>()
  const all = [...(snapshot.value?.active_flows || []), ...(snapshot.value?.recent_flows || [])]
  for (const flow of all) {
    const tag = flow.inbound_tag?.trim()
    if (!tag || seen.has(tag)) continue
    seen.set(tag, routeTitle(flow))
  }
  if (inboundFilter.value && !seen.has(inboundFilter.value)) {
    seen.set(inboundFilter.value, inboundName(inboundFilter.value))
  }
  return [
    { label: '全部入站 / 线路', value: '' },
    ...Array.from(seen.entries()).map(([value, label]) => ({ value, label })),
  ]
})

function matchesLocalFilters(flow: FlowRecord): boolean {
  if (inboundFilter.value && flow.inbound_tag?.trim() !== inboundFilter.value) return false
  const subRaw = subscriptionFilter.value.trim()
  if (subRaw) {
    const subID = resolvedIdentity(flow).subscription_id
    if (!subID || String(subID) !== subRaw) return false
  }
  const userNeedle = userFilter.value.trim().toLowerCase()
  if (userNeedle) {
    const id = resolvedIdentity(flow)
    const haystack = [
      id.account_alias,
      id.label,
      id.plan_name,
      id.user_id != null ? String(id.user_id) : '',
      id.subscription_id != null ? String(id.subscription_id) : '',
    ]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    if (!haystack.includes(userNeedle)) return false
  }
  const macNeedle = macFilter.value.trim().toLowerCase()
  if (macNeedle) {
    if ((flow.source?.mac || '').toLowerCase() !== macNeedle) return false
  }
  return true
}

const filteredActiveFlows = computed(() => (snapshot.value?.active_flows || []).filter(matchesLocalFilters))
const filteredRecentFlows = computed(() => (snapshot.value?.recent_flows || []).filter(matchesLocalFilters))
const filteredActiveCount = computed(() => filteredActiveFlows.value.length)
const filteredRecentCount = computed(() => filteredRecentFlows.value.length)
const visibleFlows = computed(() =>
  viewTab.value === 'active' ? filteredActiveFlows.value : filteredRecentFlows.value,
)

const sourceTone = computed<'success' | 'info' | 'neutral'>(() => {
  if (snapshot.value?.source === 'control_link') return 'success'
  if (snapshot.value?.source === 'ssh_control_socket') return 'info'
  return 'neutral'
})

const sourceLabel = computed(() => {
  if (snapshot.value?.source === 'control_link') return '实时来源：反向控制通道'
  if (snapshot.value?.source === 'ssh_control_socket') return '实时来源：SSH 查询'
  return '来源：面板缓存'
})

function resolvedIdentity(flow: FlowRecord): FlowIdentity {
  if (flow.identity) return flow.identity
  const tag = (flow.inbound_tag || '').trim()
  if (/^(?:port-forward|entry)-\d+$/.test(tag)) {
    return {
      status: 'unauthenticated_forward',
      label: '仅转发，本机未认证用户',
      reason: '该连接经由四层端口转发或入口转发进入，当前节点只做转发，用户可能在落地节点认证。',
    }
  }
  if (!flow.auth?.principal_key && !flow.auth?.principal && !flow.auth?.user) {
    return {
      status: 'kernel_unreported',
      label: '内核未上报身份',
      reason: '连接记录未包含内核上报的认证标识。',
    }
  }
  return {
    status: 'credential_unmatched',
    label: '凭据未匹配',
    reason: '未在当前节点匹配到面板订阅凭据。',
  }
}

function identityTone(status: FlowIdentityStatus): 'info' | 'warning' | 'danger' | 'neutral' {
  if (status === 'unauthenticated_forward') return 'info'
  if (status === 'credential_unmatched' || status === 'ambiguous' || status === 'shared') return 'warning'
  if (status === 'revoked') return 'danger'
  return 'neutral'
}

function identityShortHint(identity: FlowIdentity): string {
  switch (identity.status) {
    case 'unauthenticated_forward':
      return '用户可能在落地节点认证'
    case 'kernel_unreported':
      return '无法确认是哪位用户'
    case 'credential_unmatched':
      return '未匹配到本机订阅凭据'
    case 'ambiguous':
    case 'shared':
      return identity.matched_count ? `匹配 ${identity.matched_count} 条记录，不做猜测` : '多条记录匹配，不做猜测'
    case 'unauthorized':
      return '当前权限不展示账号详情'
    default:
      return ''
  }
}

function inboundName(tag?: string): string {
  const match = /^(port-forward|entry|endpoint)-(\d+)$/.exec(tag || '')
  if (!match) return tag ? '其他入站' : '入站未上报'
  const name = match[1] === 'port-forward' ? '端口转发' : match[1] === 'entry' ? '转发入口' : '协议服务'
  return name + ' #' + match[2]
}

function routeTitle(flow: FlowRecord): string {
  const route = flow.route
  if (route?.rule_name) return route.rule_name
  if (route?.label && route.label !== flow.inbound_tag && route.kind !== 'unknown') return route.label
  return inboundName(flow.inbound_tag)
}

function outboundName(value?: string): string {
  switch (value) {
    case 'direct': return '直连'
    case 'reject': return '拒绝'
    case 'proxy': return '代理'
    default: return value ? '其他（见详情）' : '未上报'
  }
}

function routeSubtitle(flow: FlowRecord): string {
  const parts: string[] = []
  if (flow.route?.listen_port) parts.push(`:${flow.route.listen_port}`)
  const targetHost = flow.route?.target_address || flow.destination?.domain || flow.destination?.host || flow.destination?.ip
  const targetPort = flow.route?.target_port || flow.destination?.port
  if (targetHost) parts.push(`→ ${formatEndpoint(targetHost, targetPort)}`)
  const outbound = flow.route?.outbound_label || flow.outbound_tag || flow.rule_action
  parts.push('出站 ' + outboundName(outbound))
  return parts.join(' · ')
}

function flowStateLabel(state?: string): string {
  const map: Record<string, string> = {
    active: '活跃',
    opening: '建立中',
    closed: '已关闭',
    completed: '已完成',
  }
  return map[state || ''] || '未知'
}

function flowStateTone(state?: string): 'success' | 'info' | 'neutral' {
  if (state === 'active') return 'success'
  if (state === 'opening') return 'info'
  return 'neutral'
}

function formatEndpoint(host?: string, port?: number) {
  if (!host) return '—'
  return port ? `${host}:${port}` : host
}

function isExpanded(flowID: string): boolean {
  return Boolean(expandedFlowIDs.value[flowID])
}

function toggleExpand(flowID: string) {
  expandedFlowIDs.value = {
    ...expandedFlowIDs.value,
    [flowID]: !expandedFlowIDs.value[flowID],
  }
}

function filterByDevice(mac: string) {
  macFilter.value = mac
  viewTab.value = 'active'
  void load()
}

function clearFilters() {
  macFilter.value = ''
  userFilter.value = ''
  subscriptionFilter.value = ''
  inboundFilter.value = ''
  void load()
}

async function load() {
  if (!props.nodeId) return
  loading.value = true
  error.value = ''
  try {
    const subID = /^\d+$/.test(subscriptionFilter.value) ? Number(subscriptionFilter.value) : undefined
    snapshot.value = await fetchNodeFlows(props.nodeId, {
      limit: 100,
      mac: macFilter.value || undefined,
      inbound: inboundFilter.value || undefined,
      user: userFilter.value || undefined,
      subscription_id: subID && subID > 0 ? subID : undefined,
    })
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, '读取节点连接与设备视图失败。')
  } finally {
    loading.value = false
  }
}

async function applyDeviceMacRule(mac: string, action: 'direct' | 'reject') {
  if (!props.nodeId || policyBusyMac.value) return
  policyBusyMac.value = mac
  error.value = ''
  message.value = ''
  try {
    const current = await fetchNodeRoutePolicy(props.nodeId)
    const rules = (current.route_policy?.rules || []).filter(rule => {
      if (rule.condition?.type !== 'source_mac') return true
      const vals = Array.isArray(rule.condition.values) ? rule.condition.values.map(v => String(v).toLowerCase()) : []
      return !(vals.length === 1 && vals[0] === mac.toLowerCase())
    })
    rules.unshift({
      name: `LAN 设备 ${mac} (${action})`,
      condition: { type: 'source_mac', values: [mac] },
      action: { type: action },
    })
    const result = await updateNodeRoutePolicy(props.nodeId, {
      route_policy: {
        ...current.route_policy,
        rules,
        dns_dispatch: current.route_policy?.dns_dispatch || [],
      },
    })
    message.value = result.publish_queued
      ? `设备 ${mac} 的 ${action} 策略已保存并加入发布队列。`
      : `设备 ${mac} 的 ${action} 策略已保存，未加入发布队列。`
    emit('policyUpdated')
    await load()
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, `为设备 ${mac} 下发 source_mac 策略失败。`)
  } finally {
    policyBusyMac.value = ''
  }
}

watch(() => props.nodeId, () => {
  macFilter.value = ''
  userFilter.value = ''
  subscriptionFilter.value = ''
  inboundFilter.value = ''
  expandedFlowIDs.value = {}
  void load()
}, { immediate: true })
</script>

<style scoped>
.node-flows-panel {
  display: grid;
  gap: 12px;
  min-width: 0;
  container-type: inline-size;
}
.flows-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}
.flows-toolbar-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 12px;
}
.flows-captured-at {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.flows-toolbar-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
.flows-filter-row {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 8px;
  align-items: center;
}
.flows-filter-buttons {
  display: flex;
  align-items: center;
  gap: 6px;
}
.flow-cell {
  display: grid;
  gap: 3px;
  min-width: 0;
}
.flow-identity-line,
.flow-route-title,
.flow-sub-links,
.flow-state-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.flow-entity-link {
  color: var(--text-strong);
  font-weight: 600;
  text-decoration: none;
  overflow-wrap: anywhere;
}
.flow-entity-link:hover {
  color: var(--primary);
  text-decoration: underline;
}
.flow-sub-link {
  color: var(--primary);
  font-size: 12px;
  text-decoration: none;
}
.flow-sub-link:hover {
  text-decoration: underline;
}
.flow-sub {
  font-size: 11px;
  overflow-wrap: anywhere;
}
.flow-proto-pill {
  padding: 0 5px;
  border-radius: 4px;
  font-size: 11px;
  font-weight: 600;
  color: var(--text-secondary);
  background: var(--surface-soft);
  border: 1px solid var(--border);
}
.flow-node-match-pill {
  display: inline-flex;
  align-items: center;
  width: fit-content;
  padding: 1px 6px;
  border-radius: 999px;
  font-size: 11px;
  color: var(--info);
  background: color-mix(in srgb, var(--info) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--info) 26%, transparent);
}
.flow-warn-note {
  font-size: 11px;
  color: var(--warning);
}
.flow-source-ip,
.flow-bytes {
  font-size: 12px;
  overflow-wrap: anywhere;
}
.flow-traffic-state {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 6px;
}
.flow-detail-row td {
  background: var(--surface-soft);
  padding: 12px 14px;
}
.flow-detail-card {
  min-width: 0;
}
.flow-detail-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px 16px;
  margin: 0;
  font-size: 12px;
}
.flow-detail-grid > div {
  display: grid;
  gap: 3px;
  min-width: 0;
}
.flow-detail-grid dt {
  color: var(--muted);
  font-size: 11px;
}
.flow-detail-grid dd {
  margin: 0;
  color: var(--text-body);
  overflow-wrap: anywhere;
}
.policy-tags {
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
}
:deep(.flows-compact-table) {
  width: 100%;
  table-layout: fixed;
}
:deep(.flows-compact-table th),
:deep(.flows-compact-table td) {
  vertical-align: top;
  overflow-wrap: anywhere;
}
@container (max-width: 520px) {
  .flows-filter-row {
    grid-template-columns: 1fr;
  }
  .flow-detail-grid {
    grid-template-columns: 1fr;
  }
  :deep(.flows-compact-table) {
    table-layout: auto;
  }
  :deep(.flows-compact-table thead) {
    display: none;
  }
  :deep(.flows-compact-table tbody tr) {
    display: grid;
    grid-template-columns: 1fr;
    gap: 8px;
    padding: 10px 12px;
    border-bottom: 1px solid var(--border);
  }
  :deep(.flows-compact-table tbody td) {
    padding: 0;
    border: 0;
  }
}
</style>
