<template>
  <section class="node-flows-panel">
    <PageAlert v-if="error" tone="danger" title="流观测读取失败">{{ error }}</PageAlert>
    <TransientFeedback :success="message" success-title="设备策略已更新" />
    <PageAlert v-if="snapshot?.partial" tone="warning" title="部分实时查询失败">当前列表可能不完整，请刷新后重试。</PageAlert>
    <PageAlert v-else-if="snapshot?.source === 'event_cache'" tone="warning" title="实时连接不可用">当前仅显示缓存事件，列表为空时仍可能有活跃连接。</PageAlert>

    <div class="flows-toolbar">
      <div class="flows-toolbar-meta">
        <StatusBadge :tone="sourceTone">{{ sourceLabel }}</StatusBadge>
        <span class="muted">
          活跃流 {{ snapshot?.active_flows.length ?? 0 }} · 近期流 {{ snapshot?.recent_flows.length ?? 0 }} · 局域网设备 {{ snapshot?.devices.length ?? 0 }}
        </span>
      </div>
      <div class="flows-toolbar-actions">
        <UiInput v-model.trim="macFilter" placeholder="按 MAC 过滤（aa:bb:cc:dd:ee:ff）" aria-label="按 MAC 过滤" @keydown.enter="load" />
        <UiButton variant="secondary" size="sm" type="button" :loading="loading" @click="load">
          <UiIcon name="refresh" />刷新
        </UiButton>
      </div>
    </div>

    <UiTabs
      v-model="viewTab"
      label="连接与设备视图"
      :items="[
        { value: 'devices', label: `局域网设备 (${snapshot?.devices.length ?? 0})` },
        { value: 'active', label: `活跃连接 (${snapshot?.active_flows.length ?? 0})` },
        { value: 'recent', label: `近期连接 (${snapshot?.recent_flows.length ?? 0})` },
      ]"
    />

    <div v-if="loading && !snapshot" class="muted">正在从节点读取流观测与设备视图…</div>

    <template v-else-if="viewTab === 'devices'">
      <DataTable v-if="snapshot?.devices.length" caption="按来源 MAC 聚合的局域网设备流量与策略视图" :row-count="snapshot.devices.length" :min-width="780">
        <thead>
          <tr>
            <th class="table-primary-column">设备 MAC</th>
            <th>来源 IP</th>
            <th>UID / 进程</th>
            <th class="numeric-column">活跃 / 近期流</th>
            <th class="numeric-column">上行 / 下行</th>
            <th>当前 MAC 策略</th>
            <th class="table-action-column">快速下发策略</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="device in snapshot.devices" :key="device.mac">
            <td class="table-primary-column"><code class="mono">{{ device.mac }}</code></td>
            <td><TableText :value="device.source_ips.join(', ') || '—'" /></td>
            <td>
              <span v-if="device.process_uids.length" class="mono">UID: {{ device.process_uids.join(', ') }}</span>
              <span v-if="device.process_names.length" class="muted"> · {{ device.process_names.join(', ') }}</span>
              <span v-if="!device.process_uids.length && !device.process_names.length" class="muted">—</span>
            </td>
            <td class="numeric-column">{{ device.active_flow_count }} / {{ device.recent_flow_count }}</td>
            <td class="numeric-column">{{ formatBytes(device.bytes_up) }} / {{ formatBytes(device.bytes_down) }}</td>
            <td>
              <div v-if="device.policy_actions.length" class="policy-tags">
                <StatusBadge v-for="action in device.policy_actions" :key="action" :tone="action === 'reject' ? 'danger' : action === 'direct' ? 'success' : 'info'">
                  {{ action }}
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
        description="当 Zero 节点上报包含 FlowSource.mac 的活跃/历史流快照或 flow.* 事件时，将自动按设备维度聚合流量并支持一键下发 source_mac 策略。"
      />
    </template>

    <template v-else>
      <DataTable
        v-if="currentFlows.length"
        :caption="viewTab === 'active' ? '节点当前活跃连接' : '节点近期连接记录'"
        :row-count="currentFlows.length"
        :min-width="820"
      >
        <thead>
          <tr>
            <th class="table-primary-column">来源 IP / MAC</th>
            <th>进程 / UID</th>
            <th>目标</th>
            <th>入站 / 出站</th>
            <th>身份</th>
            <th class="numeric-column">上行 / 下行</th>
            <th>状态</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="flow in currentFlows" :key="flow.flow_id">
            <td class="table-primary-column">
              <div class="flow-cell">
                <span class="mono">{{ formatEndpoint(flow.source?.ip, flow.source?.port) }}</span>
                <code v-if="flow.source?.mac" class="mac-pill">{{ flow.source.mac }}</code>
              </div>
            </td>
            <td>
              <div class="flow-cell">
                <span>{{ flow.source?.process_name || '—' }}</span>
                <span v-if="flow.source?.process_uid !== undefined && flow.source?.process_uid !== null" class="mono muted">UID {{ flow.source.process_uid }}</span>
              </div>
            </td>
            <td class="mono">{{ formatEndpoint(flow.destination?.domain || flow.destination?.host || flow.destination?.ip, flow.destination?.port) }}</td>
            <td>
              <div class="flow-cell">
                <span>{{ flow.inbound_tag || '—' }}</span>
                <span class="muted">→ {{ flow.outbound_tag || flow.rule_action || '—' }}</span>
              </div>
            </td>
            <td><TableText :value="flow.auth?.principal || flow.auth?.user || flow.auth?.principal_key || '—'" /></td>
            <td class="numeric-column">{{ formatBytes(flow.traffic?.bytes_up || 0) }} / {{ formatBytes(flow.traffic?.bytes_down || 0) }}</td>
            <td><StatusBadge :tone="flow.state === 'active' || flow.state === 'opening' ? 'success' : 'neutral'">{{ flow.state || '—' }}</StatusBadge></td>
          </tr>
        </tbody>
      </DataTable>
      <EmptyState
        v-else
        icon="activity"
        :title="viewTab === 'active' ? '当前没有活跃连接' : '暂无近期连接记录'"
        description="点击刷新可重新通过 Zero 反向控制链路或事件缓存拉取流快照。"
      />
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  fetchNodeFlows,
  fetchNodeRoutePolicy,
  updateNodeRoutePolicy,
  type NodeFlowsSnapshot,
} from '../api/nodeDiagnostics'
import { normalizeApiErrorMessage } from '../utils/apiError'
import { formatBytes } from '../utils/format'
import DataTable from './DataTable.vue'
import EmptyState from './EmptyState.vue'
import RowActions from './RowActions.vue'
import TransientFeedback from './TransientFeedback.vue'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import TableText from './TableText.vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import UiTabs from './UiTabs.vue'

const props = defineProps<{ nodeId: number }>()
const emit = defineEmits<{ policyUpdated: [] }>()

const loading = ref(false)
const error = ref('')
const message = ref('')
const macFilter = ref('')
const viewTab = ref<'devices' | 'active' | 'recent'>('devices')
const snapshot = ref<NodeFlowsSnapshot | null>(null)
const policyBusyMac = ref('')

const currentFlows = computed(() =>
  viewTab.value === 'active' ? (snapshot.value?.active_flows || []) : (snapshot.value?.recent_flows || []),
)

const sourceTone = computed<'success' | 'info' | 'neutral'>(() => {
  if (snapshot.value?.source === 'control_link') return 'success'
  if (snapshot.value?.source === 'ssh_control_socket') return 'info'
  return 'neutral'
})

const sourceLabel = computed(() => {
  if (snapshot.value?.source === 'control_link') return '实时来源：反向控制通道'
  if (snapshot.value?.source === 'ssh_control_socket') return '实时来源：SSH 控制套接字'
  return '来源：控制面事件流缓存'
})

function formatEndpoint(host?: string, port?: number) {
  if (!host) return '—'
  return port ? `${host}:${port}` : host
}

function filterByDevice(mac: string) {
  macFilter.value = mac
  viewTab.value = 'active'
  void load()
}

async function load() {
  if (!props.nodeId) return
  loading.value = true
  error.value = ''
  try {
    snapshot.value = await fetchNodeFlows(props.nodeId, {
      limit: 100,
      mac: macFilter.value || undefined,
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
  void load()
}, { immediate: true })
</script>

<style scoped>
.node-flows-panel { display: grid; gap: 14px; }
.flows-toolbar { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; }
.flows-toolbar-meta { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.flows-toolbar-actions { display: flex; align-items: center; gap: 8px; }
.flow-cell { display: grid; gap: 2px; }
.mac-pill { font-size: 11px; color: var(--muted); }
.policy-tags { display: flex; gap: 4px; flex-wrap: wrap; }
</style>
