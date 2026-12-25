<template>
  <section class="node-flows-panel">
    <PageAlert v-if="error" tone="danger" title="读取连接记录失败">{{ error }}</PageAlert>
    <PageAlert v-if="policyError" tone="danger" title="设备策略更新失败">{{ policyError }}</PageAlert>
    <TransientFeedback :success="message" success-title="设备策略已更新" />
    <PageAlert v-if="snapshot?.partial" tone="warning" title="部分实时查询失败">{{ snapshot.failed?.map(key => failures[key]).join('、') || '当前列表可能不完整' }}，请刷新后重试。</PageAlert>
    <PageAlert v-if="snapshot?.source === 'event_cache'" tone="warning" title="实时连接不可用">当前仅显示控制面事件缓存，列表为空时仍可能有活跃连接。手动刷新可尝试 SSH 查询。</PageAlert>

    <div class="flows-toolbar">
      <div v-if="snapshot" class="flows-toolbar-meta">
        <StatusBadge :tone="sourceTone">{{ sourceLabel }}</StatusBadge>
        <span v-if="snapshot.captured_at" class="flows-captured-at muted">
          {{ snapshot.source === 'event_cache' ? '缓存读取于' : '采集于' }} <TimeBadge :value="snapshot.captured_at" kind="heartbeat" />
        </span>
      </div>
      <UiButton variant="secondary" size="sm" type="button" :loading="loading" @click="load(true)">
        <UiIcon name="refresh" />刷新
      </UiButton>
    </div>

    <section class="flow-overview" aria-label="节点业务概况">
      <div class="flow-summary">
        <strong>节点活跃 {{ current?.stats?.active_sessions ?? '未知' }}</strong>
        <strong>已识别订阅 {{ counts ? Object.keys(counts).length : '未知' }}</strong>
        <strong>业务 {{ rateText(current?.stats) }}</strong>
      </div>
      <div class="flow-summary muted">
        <span>反向控制 {{ current?.control_online == null ? '未知' : current.control_online ? '已连接' : '离线' }}</span>
        <span>业务活动 {{ activity }}</span>
        <span>监听 {{ current?.listeners ? current.listeners.ready + '/' + current.listeners.total + ' 就绪' : '待核对' }}</span>
        <UiButton size="sm" variant="ghost" type="button" @click="emit('diagnose')">运行诊断</UiButton>
      </div>
      <div class="flow-path muted">
        <span>最后完整查询成功 <TimeBadge v-if="lastSuccess" :value="lastSuccess" kind="heartbeat" /><template v-else>暂无</template></span>
        <span v-if="snapshot?.last_event">最近业务事件 <TimeBadge :value="snapshot.last_event" kind="heartbeat" /></span>
        <span v-if="error && snapshot">保留上次读数，当前状态未知</span>
      </div>
      <details v-if="counts && (Object.keys(counts).length || snapshot?.unresolved_flows)">
        <summary>订阅并发 · 完整身份快照<span v-if="snapshot?.unresolved_flows"> · 未归属 {{ snapshot.unresolved_flows }} 条</span></summary>
        <div class="flow-path concurrency">
          <span v-for="(count, id) in counts" :key="id">订阅 #{{ id }} · {{ count }} 条</span>
        </div>
      </details>
      <details>
        <summary>近期采样 · 本页自 {{ started }} 起 · 保留最近 12 条</summary>
        <div v-for="(sample, i) in samples" :key="i">{{ sample }}</div>
      </details>
      <span class="muted">内核业务上下行按字节/秒统计，与网卡收发不同。首个窗口的零值不能证明空闲。明细仅代表当前样本，不作全节点排行。</span>
    </section>

    <UiTabs
      v-if="snapshot"
      v-model="viewTab"
      label="连接与设备视图"
      :items="[
        { value: 'active', label: cached ? '缓存连接' : '活跃连接', count: filteredActiveFlows.length },
        { value: 'recent', label: '近期连接', count: filteredRecentFlows.length },
        { value: 'devices', label: '局域网设备', count: devices.length },
      ]"
    />

    <div v-if="snapshot" class="flows-toolbar">
      <UiSegmentedControl
        v-if="viewTab !== 'devices'"
        v-model="groupMode"
        label="连接展示方式"
        density="compact"
        :options="[
          { value: 'subscription', label: '按订阅' },
          { value: 'route', label: '按线路' },
          { value: 'single', label: '逐条查看' },
        ]"
      />
      <WorkbenchFilterBar label="连接与设备筛选" :active="hasActiveFilters" @clear="clearFilters">
        <template v-if="viewTab !== 'devices'">
          <WorkbenchFilterInput v-model="userFilter" label="搜索" placeholder="用户、账号 ID、来源 IP 或目标" />
          <WorkbenchFilterSelect v-model="inboundFilter" label="线路" :options="inboundFilterOptions" />
          <WorkbenchFilterInput v-model="subscriptionFilter" label="订阅" field-label="按订阅编号筛选" placeholder="输入订阅编号" inputmode="numeric" />
        </template>
        <WorkbenchFilterInput v-if="devices.length || macFilter" v-model="macFilter" label="MAC" placeholder="aa:bb:cc:dd:ee:ff" />
      </WorkbenchFilterBar>
    </div>

    <div v-if="loading && !snapshot" class="muted">正在读取节点的连接和设备…</div>
    <template v-else-if="snapshot && viewTab === 'devices'">
      <DataTable v-if="devices.length" caption="按来源 MAC 聚合的局域网设备流量与策略视图" :row-count="devices.length" :min-width="0">
        <thead>
          <tr>
            <th class="table-primary-column">设备 MAC / IP</th>
            <th>流量与连接</th>
            <th>当前策略</th>
            <th class="table-action-column">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="device in devices" :key="device.mac">
            <td class="table-primary-column">
              <div class="flow-cell">
                <code class="mono">{{ device.mac }}</code>
                <span class="muted">{{ device.source_ips.join(', ') || '未记录来源 IP' }}</span>
                <span v-if="device.process_uids.length || device.process_names.length" class="muted flow-sub">
                  进程上下文：{{ [device.process_uids.length ? `UID: ${device.process_uids.join(', ')}` : '', device.process_names.join(', ')].filter(Boolean).join(' · ') }}
                </span>
              </div>
            </td>
            <td>
              <div class="flow-cell">
                <span>↑ {{ formatBytes(device.bytes_up) }} / ↓ {{ formatBytes(device.bytes_down) }}</span>
                <span class="muted">活跃 {{ device.active_flow_count }} · 近期 {{ device.recent_flow_count }}</span>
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

    <template v-else-if="snapshot">
      <div class="flow-summary muted" aria-live="polite">
        <span>明细已识别 {{ subscriptionCount }} 个订阅 · {{ visibleFlows.length }} 条连接</span>
        <span>{{ groupMode === 'single' ? '按快照顺序' : '按样本连接数排序' }} · 每类最多 {{ snapshotLimit }} 条</span>
      </div>
      <div v-if="rows.length" class="flow-groups">
        <div class="flow-grid flow-heading" aria-hidden="true">
          <span>{{ groupMode === 'route' ? '线路' : '用户 / 订阅' }}</span>
          <span>{{ groupMode === 'route' ? '归属与来源' : '线路与来源' }}</span>
          <span>样本速率 / 累计</span>
          <span>连接</span>
        </div>
        <article v-for="(row, index) in rows" :key="row.key" class="flow-group">
          <div class="flow-grid flow-main">
            <div class="flow-cell">
              <template v-if="groupMode === 'route'">
                <strong><TableText :value="routeTitle(row.first)" /></strong>
                <span class="muted">{{ routeMeta(row.first, row.multipleExits) }}</span>
              </template>
              <template v-else-if="row.identity.status === 'resolved' || row.identity.status === 'revoked'">
                <RouterLink v-if="row.identity.user_id" class="flow-entity-link" :to="{ path: '/admin/users', query: { user: String(row.identity.user_id) } }">{{ row.identity.account_alias || '账号 #' + row.identity.user_id }}</RouterLink>
                <strong v-else>{{ row.identity.account_alias || row.identity.label }}</strong>
                <div class="flow-sub-links">
                  <RouterLink v-if="row.identity.subscription_id" class="flow-sub-link" :to="{ path: '/admin/subscriptions', query: { subscription: String(row.identity.subscription_id) } }">订阅 #{{ row.identity.subscription_id }}</RouterLink>
                  <span v-if="row.identity.plan_name" class="muted">{{ row.identity.plan_name }}</span>
                </div>
              </template>
              <template v-else>
                <StatusBadge :tone="identityTone(row.identity.status)">{{ row.identity.label }}</StatusBadge>
                <span class="muted">{{ identityShortHint(row.identity) }}</span>
              </template>
              <StatusBadge v-if="row.credentialStates.has('rotated')" tone="warning">已轮换凭据</StatusBadge>
              <StatusBadge v-if="row.credentialStates.has('revoked')" tone="danger">已撤销凭据</StatusBadge>
              <StatusBadge v-if="row.credentialStates.has('expired')" tone="neutral">已过期凭据</StatusBadge>
            </div>
            <div class="flow-cell">
              <strong v-if="groupMode === 'route'">{{ row.subscriptions ? '已识别 ' + row.subscriptions + ' 个订阅' : row.identity.status === 'unauthenticated_forward' ? '仅转发，本机未认证用户' : '未识别订阅' }}</strong>
              <strong v-else-if="row.routes > 1">{{ row.routes }} 条线路</strong>
              <strong v-else><TableText :value="routeTitle(row.first)" /></strong>
              <span v-if="row.sources > 1" class="muted">{{ row.sources }} 个来源 IP</span>
              <TableText v-else-if="row.first.source_match?.kind === 'known_node' && row.members.length === 1" :value="row.first.source_match.label" />
              <TableText v-else-if="row.sources" class="muted mono" :value="row.firstIP" />
              <span v-else class="muted">来源未上报</span>
              <span v-if="row.members.length === 1 && groupMode === 'subscription'" class="muted">出站 {{ outboundName(row.first.route?.outbound_label || row.first.outbound_tag || row.first.rule_action) }}</span>
              <RouterLink v-if="row.routes === 1 && row.first.route?.landing_node_id" class="flow-sub-link" :to="{ path: '/admin/nodes', query: { node: String(row.first.route.landing_node_id), tab: 'flows' } }">查看落地节点「{{ row.first.route.landing_node_name || '#' + row.first.route.landing_node_id }}」</RouterLink>
              <span v-if="row.ruleMissing" class="flow-warn-note">规则已变更或删除</span>
              <span v-if="row.landingMissing" class="muted">未匹配到面板落地节点</span>
            </div>
            <div class="flow-cell flow-bytes">
              <template v-if="activeLive">
                <strong v-if="groupMode === 'subscription' && row.identity.subscription_id && counts?.[row.identity.subscription_id] != null">订阅并发 {{ counts[row.identity.subscription_id] }}</strong>
                <span v-else>样本 {{ row.members.length }} 条</span>
                <span>当前样本</span>
                <span v-for="part in sampleRate(row.members).split(' · ')" :key="part">{{ part }}</span>
              </template>
              <span class="muted">累计流量</span>
              <template v-if="row.up != null && row.down != null">
                <span>↓ {{ formatBytes(row.down) }}</span>
                <span class="muted">↑ {{ formatBytes(row.up) }}</span>
              </template>
              <span v-else class="muted">数据不全</span>
            </div>
            <UiButton variant="ghost" size="sm" type="button" :aria-expanded="expandedKey === row.key" :aria-controls="expandedKey === row.key ? panelId + index : undefined" @click="expandedKey = expandedKey === row.key ? '' : row.key">
              {{ expandedKey === row.key ? '收起' : row.members.length === 1 ? '详情' : row.members.length + ' 条' }}
              <UiIcon :name="expandedKey === row.key ? 'chevron-up' : 'chevron-down'" />
            </UiButton>
          </div>
          <div v-if="groupMode === 'single' && expandedKey !== row.key" class="single-target">
            <StatusBadge :tone="flowStateTone(row.first.state)">{{ flowStateLabel(row.first.state) }}</StatusBadge>
            <TableText :value="destination(row.first)" />
          </div>
          <section v-if="expandedKey === row.key" :id="panelId + index" class="flow-details" aria-label="连接明细">
            <div v-for="flow in row.members" :key="flow.flow_id" class="flow-record">
              <div class="flow-path">
                <StatusBadge :tone="flowStateTone(flow.state)">{{ flowStateLabel(flow.state) }}</StatusBadge>
                <strong>{{ groupMode === 'route' ? resolvedIdentity(flow).label : routeTitle(flow) }}</strong>
                <span class="muted">{{ routeMeta(flow) }}</span>
                <span v-if="activeLive">{{ sampleRate([flow]) }}</span>
                <span v-if="row.members.length > 1 && flow.traffic" class="flow-record-bytes">↓ {{ formatBytes(flow.traffic.bytes_down) }} · ↑ {{ formatBytes(flow.traffic.bytes_up) }}</span>
              </div>
              <div class="flow-endpoints">
                <span>来源 <code>{{ endpointHost(flow.source?.ip) }}<span v-if="flow.source?.ip && flow.source.port" class="flow-port">:{{ flow.source.port }}</span></code></span>
                <span>目标 <code>{{ endpointHost(targetHost(flow)) }}<span v-if="targetHost(flow) && targetPort(flow)" class="flow-port">:{{ targetPort(flow) }}</span></code></span>
              </div>
              <details :open="row.members.length === 1">
                <summary>诊断信息</summary>
                  <dl class="flow-detail-grid">
                    <div>
                      <dt>身份判定说明</dt>
                      <dd>
                        {{ resolvedIdentity(flow).reason || resolvedIdentity(flow).label }}
                        <span v-if="resolvedIdentity(flow).identifier_hint" class="muted mono"> · 脱敏标识 {{ resolvedIdentity(flow).identifier_hint }}</span>
                      </dd>
                    </div>
                    <div>
                      <dt>用户 / 订阅</dt>
                      <dd>
                        <RouterLink v-if="subscriptionKey(flow)" class="flow-sub-link" :to="{ path: '/admin/subscriptions', query: { subscription: String(flow.identity?.subscription_id) } }">{{ resolvedIdentity(flow).label }}</RouterLink>
                        <span v-else>{{ resolvedIdentity(flow).label }}</span>
                      </dd>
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
              </details>
            </div>
          </section>
        </article>
      </div>
      <EmptyState
        v-else
        icon="activity"
        :title="unavailable ? '本次明细读取失败' : cached && !hasActiveFilters ? (viewTab === 'active' ? '缓存中没有活跃记录，当前状态未知' : '缓存中没有近期记录') : hasActiveFilters ? '没有符合筛选条件的连接' : (viewTab === 'active' ? '快照中没有活跃连接' : '快照中没有近期连接')"
        :description="hasActiveFilters ? '尝试清空或放宽用户、订阅、入站或 MAC 筛选条件。' : '刷新可获取新的连接快照。'"
      />
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { RouterLink } from 'vue-router'
import {
  fetchNodeRoutePolicy,
  updateNodeRoutePolicy,
  type FlowIdentity,
  type FlowIdentityStatus,
  type FlowRecord,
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
import UiSegmentedControl from './UiSegmentedControl.vue'
import WorkbenchFilterBar from './WorkbenchFilterBar.vue'
import WorkbenchFilterInput from './WorkbenchFilterInput.vue'
import WorkbenchFilterSelect from './WorkbenchFilterSelect.vue'
import TableText from './TableText.vue'
import { groupFlows, inboundKey, subscriptionKey } from './nodeFlowGroups'
import { rateText, sampleRate } from './nodeFlowRates'
import { useNodeFlowSnapshot } from './useNodeFlowSnapshot'
import UiTabs from './UiTabs.vue'

const props = defineProps<{ nodeId: number }>()
const emit = defineEmits<{ policyUpdated: []; diagnose: [] }>()


const policyError = ref('')
const message = ref('')
const macFilter = ref('')
const userFilter = ref('')
const subscriptionFilter = ref('')
const inboundFilter = ref('')
const viewTab = ref<'active' | 'recent' | 'devices'>('active')

const policyBusyMac = ref('')
const panelId = useId()
const groupMode = ref('subscription')
const expandedKey = ref('')
const snapshotLimit = 100
const { snapshot, loading, error, load, samples, started, lastSuccess } = useNodeFlowSnapshot(() => props.nodeId, snapshotLimit)
const cached = computed(() => snapshot.value?.source === 'event_cache')
const activeLive = computed(() => !error.value && !cached.value && viewTab.value === 'active')
const failures: Record<string, string> = {
  active_flows: '活跃明细', recent_flows: '近期明细', principal_flows: '身份并发',
  stats: '业务统计', health: '监听健康', instance: '实例切换',
}
const current = computed(() => error.value ? null : snapshot.value)
const counts = computed(() => current.value?.subscription_counts)
const unavailable = computed(() => !cached.value && snapshot.value?.failed?.includes(viewTab.value + '_flows'))
const activity = computed(() => {
  if (error.value) return '当前待核对'
  const data = snapshot.value
  if (cached.value) return data?.last_event ? '有历史事件，当前待核对' : '当前待核对'
  if (!data?.stats) return data?.active_flows.length ? '有活跃明细' : '待核对'
  if (data.stats.upload_bps || data.stats.download_bps) return '采样有流量'
  return data.stats.active_sessions ? '有连接' : '采集时无活跃连接'
})
const devices = computed(() => (snapshot.value?.devices || []).filter(d => matchesMac(d.mac)))
const hasActiveFilters = computed(() => Boolean(macFilter.value ||
  (viewTab.value !== 'devices' && (userFilter.value || subscriptionFilter.value || inboundFilter.value))))

function matchesMac(mac?: string) {
  return !macFilter.value || mac?.toLowerCase().replace(/-/g, ':') === macFilter.value.toLowerCase().replace(/-/g, ':')
}

const inboundFilterOptions = computed(() => {
  const seen = new Map<string, string>()
  const all = [...(snapshot.value?.active_flows || []), ...(snapshot.value?.recent_flows || [])]
  for (const flow of all) {
    const tag = inboundKey(flow)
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
  if (inboundFilter.value && inboundKey(flow) !== inboundFilter.value) return false
  const subRaw = subscriptionFilter.value.trim()
  if (subRaw) {
    const subID = resolvedIdentity(flow).subscription_id
    if (!subID || String(subID) !== subRaw) return false
  }
  const userNeedle = userFilter.value.trim().toLowerCase()
  if (userNeedle) {
    const id = resolvedIdentity(flow)
    const haystack = [
      flow.source?.ip,
      destination(flow),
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
  return matchesMac(flow.source?.mac)
}

const filteredActiveFlows = computed(() => (snapshot.value?.active_flows || []).filter(matchesLocalFilters))
const filteredRecentFlows = computed(() => (snapshot.value?.recent_flows || []).filter(matchesLocalFilters))
const visibleFlows = computed(() =>
  viewTab.value === 'active' ? filteredActiveFlows.value : filteredRecentFlows.value,
)

const rows = computed(() => groupFlows(visibleFlows.value, groupMode.value)
  .map(row => ({ ...row, identity: resolvedIdentity(row.first) })))
const subscriptionCount = computed(() => new Set(visibleFlows.value.map(subscriptionKey).filter(Boolean)).size)
watch([viewTab, groupMode, userFilter, inboundFilter, subscriptionFilter, macFilter], () => { expandedKey.value = '' })

const sourceTone = computed<'success' | 'info' | 'neutral'>(() => {
  if (error.value || snapshot.value?.partial) return 'neutral'
  if (snapshot.value?.source === 'control_link') return 'success'
  if (snapshot.value?.source === 'ssh_control_socket') return 'info'
  return 'neutral'
})

const sourceLabel = computed(() => {
  if (error.value) return '上次结果 · 已过期'
  if (snapshot.value?.source === 'control_link') return '实时来源：反向控制通道'
  if (snapshot.value?.source === 'ssh_control_socket') return '实时来源：SSH 查询'
  return '来源：面板缓存'
})

function resolvedIdentity(flow: FlowRecord): FlowIdentity {
  if (flow.identity) return flow.identity
  const tag = inboundKey(flow) || ''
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
  return inboundName(inboundKey(flow))
}

function outboundName(value?: string): string {
  switch (value) {
    case 'direct': return '直连'
    case 'reject': return '拒绝'
    case 'proxy': return '代理'
    default: return value ? '其他（见详情）' : '未上报'
  }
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

function endpointHost(host?: string) {
  if (!host) return '未上报'
  return host.includes(':') && !host.startsWith('[') ? '[' + host + ']' : host
}

function targetHost(flow: FlowRecord) {
  const target = flow.destination
  return target?.domain || target?.host || target?.ip || flow.route?.target_address
}

function targetPort(flow: FlowRecord) {
  return flow.destination?.port || flow.route?.target_port
}

function destination(flow: FlowRecord) {
  const host = targetHost(flow)
  return host && targetPort(flow) ? endpointHost(host) + ':' + targetPort(flow) : endpointHost(host)
}

function routeMeta(flow: FlowRecord, multipleExits = false) {
  const exit = outboundName(flow.route?.outbound_label || flow.outbound_tag || flow.rule_action)
  return [flow.route?.protocol?.toUpperCase(), flow.route?.listen_port,
    multipleExits ? '多个出站' : '出站 ' + exit].filter(Boolean).join(' · ')
}

function filterByDevice(mac: string) {
  clearFilters()
  macFilter.value = mac
  viewTab.value = 'active'
}

function clearFilters() {
  macFilter.value = ''
  userFilter.value = ''
  subscriptionFilter.value = ''
  inboundFilter.value = ''
}

async function applyDeviceMacRule(mac: string, action: 'direct' | 'reject') {
  if (!props.nodeId || policyBusyMac.value) return
  policyBusyMac.value = mac
  policyError.value = ''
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
    policyError.value = normalizeApiErrorMessage(cause, `为设备 ${mac} 下发 source_mac 策略失败。`)
  } finally {
    policyBusyMac.value = ''
  }
}

watch(() => props.nodeId, () => {
  policyError.value = ''
  message.value = ''
  clearFilters()
  expandedKey.value = ''
  viewTab.value = 'active'
})
</script>

<style scoped>
.node-flows-panel {
  display: grid;
  gap: 12px;
  min-width: 0;
  container-type: inline-size;
  grid-template-columns: minmax(0, 1fr);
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
.flow-overview { display: grid; gap: 8px; background: var(--surface-soft); padding: 12px; border-radius: 8px; font-size: 12px; overflow-wrap: anywhere; }
.flow-overview strong { font-size: 14px; font-variant-numeric: tabular-nums; }
.flow-overview summary { cursor: pointer; color: var(--text-secondary); }
.concurrency { max-height: 160px; overflow: auto; margin-top: 8px; }
.flows-captured-at {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.node-flows-panel :deep(.ui-tabs) { margin-inline: 0; }
.flow-port { white-space: nowrap; overflow-wrap: normal; }
.single-target { display: flex; align-items: center; gap: 8px; padding: 0 12px 10px; font-size: 12px; }
.single-target :deep(.status-badge) { flex-shrink: 0; }
.flows-toolbar :deep(.workbench-stripe-filters) { flex: 0 1 auto; }
.flow-summary, .flow-path, .flow-endpoints, .flow-sub-links {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 10px;
  font-size: 12px;
}
.flow-summary { justify-content: space-between; }
.flow-groups { border-block: 1px solid var(--border); font-size: 13px; }
.flow-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.3fr) minmax(0, 1fr) 104px 80px;
  align-items: center;
  gap: 12px;
  padding: 12px;
}
.flow-heading { background: var(--surface-soft); font-size: 12px; color: var(--text-secondary); font-weight: 500; padding-block: 9px; }
.flow-heading span:nth-child(3), .flow-bytes { text-align: right; }
.flow-heading span:last-child { text-align: center; }
.flow-group + .flow-group { border-top: 1px solid var(--border); }
.flow-main:hover { background: var(--surface-hover); }
.flow-cell { min-width: 0; display: grid; grid-template-columns: minmax(0, 1fr); gap: 4px; }
.flow-cell .muted, .flow-warn-note { font-size: 12px; }
.flow-cell :deep(.status-badge) { width: fit-content; max-width: 100%; white-space: normal; }
.flow-entity-link, .flow-cell strong { font-weight: 600; color: var(--text-strong); }
.flow-entity-link, .flow-cell strong, .flow-sub-links { overflow-wrap: anywhere; }
.flow-sub-link { font-size: 12px; color: var(--primary); }
.flow-entity-link:hover, .flow-sub-link:hover { text-decoration: underline; }
.flow-warn-note { color: var(--warning); }
.flow-bytes, .flow-record-bytes { font-size: 12px; font-variant-numeric: tabular-nums; white-space: nowrap; }
.flow-details { background: var(--surface-soft); padding-inline: 14px; }
.flow-record { padding-block: 12px; display: grid; grid-template-columns: minmax(0,1fr); gap: 8px; overflow-wrap: anywhere; }
.flow-record + .flow-record { border-top: 1px solid var(--border); }
.flow-record-bytes { margin-left: auto; }
.flow-endpoints { align-items: baseline; gap: 6px 18px; }
.flow-endpoints code { color: var(--text-strong); }
.flow-record summary { font-size: 12px; cursor: pointer; color: var(--text-secondary); }
.flow-detail-grid { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 10px 16px; margin: 12px 0 0; font-size: 12px; }
.flow-detail-grid dt { color: var(--muted); }
.flow-detail-grid dd { margin: 3px 0 0; }
.policy-tags { display: flex; gap: 4px; flex-wrap: wrap; }
@container (max-width: 560px) {
  .flow-heading { display: none; }
  .flow-main { grid-template-columns: minmax(0, 1fr) auto; gap: 8px; padding: 12px 4px; }
  .flow-bytes { grid-column: 2; grid-row: 1; }
  .flow-main > :deep(button) { justify-self: end; }
  .flow-detail-grid { grid-template-columns: minmax(0, 1fr); }
  .flow-record-bytes { margin-left: 0; }
}
</style>
