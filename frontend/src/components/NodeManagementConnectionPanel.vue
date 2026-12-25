<template>
  <section class="node-mgmt-panel">
    <PageAlert v-if="error" tone="danger" title="操作失败">{{ error }}</PageAlert>
    <TransientFeedback :success="message" success-title="管理连接已更新" />

    <div v-if="loading" class="muted">正在加载节点管理连接配置与通道状态…</div>

    <UiButton v-else-if="loadFailed" variant="secondary" type="button" @click="load">重新加载</UiButton>
    <template v-else>
      <UiSection title="管理连接总览" variant="outlined">
        <div class="channel-grid" data-testid="management-channels-grid">
          <article v-for="ch in channels" :key="ch.channel" class="channel-card" :data-testid="`mgmt-channel-${ch.channel}`">
            <header class="channel-head">
              <div>
                <strong>{{ ch.title }}</strong>
                <span class="channel-initiator">{{ ch.initiator_label }}</span>
              </div>
              <StatusBadge :tone="channelBadgeTone(ch)">{{ channelBadgeLabel(ch) }}</StatusBadge>
            </header>
            <NodeEventDelivery v-if="ch.channel === 'event_webhook'" :delivery="managementView?.event_delivery" />
            <dl class="channel-facts">
              <div v-if="ch.channel !== 'event_webhook' || !managementView?.event_delivery">
                <dt>当前出口</dt>
                <dd>{{ ch.effective_exit }}</dd>
              </div>
              <div v-if="ch.configured_exit">
                <dt>{{ exitConfigLabel(ch) }}</dt>
                <dd>{{ ch.configured_exit }}</dd>
              </div>
              <div v-if="ch.last_success_at">
                <dt>{{ ch.channel === 'event_webhook' ? '面板最近收件' : '最近成功' }}</dt>
                <dd><TimeBadge :value="ch.last_success_at" /></dd>
              </div>
              <div v-if="ch.last_error">
                <dt>最近失败原因</dt>
                <dd class="error-inline">{{ ch.last_error }}</dd>
              </div>
            </dl>
            <p class="channel-note">{{ ch.note }}</p>
          </article>
        </div>

        <div class="rescue-bar" data-testid="ssh-rescue-status">
          <StatusBadge :tone="managementView?.ssh_rescue_available ? 'success' : 'warning'">
            {{ managementView?.ssh_rescue_available ? '独立 SSH/SCP 救援已就绪' : '未验证独立 SSH 救援' }}
          </StatusBadge>
          <span>{{ managementView?.ssh_rescue_summary || '独立 SSH/SCP 通道不受业务路由或反向控制代理影响。' }}</span>
        </div>
      </UiSection>

      <UiSection title="反向控制连接设置（决定节点如何联系面板）" variant="outlined">
        <div class="mgmt-stack">
          <PageAlert v-if="managementView?.reverse_control_detour_known && !managementView?.reverse_control_detour_ready" tone="warning" title="当前节点内核暂不支持反向控制代理出口">
            当前节点运行的 Zero 内核版本较旧，不支持为反向控制指定代理出口；可继续按直连模式工作，升级内核后即可启用代理出口。
          </PageAlert>

          <div class="form-grid">
            <FormField v-slot="{ controlAttrs }" label="连接出口策略" name="mgmt-detour-policy" hint="固定代理失败时不会静默回退为直连，也不会修改用户业务分流。" full>
              <UiSelect
                v-model="detourPolicy"
                v-bind="controlAttrs"
                data-testid="mgmt-detour-policy"
                :options="[
                  { label: '直连面板（默认）', value: 'direct' },
                  { label: '固定代理出口（失败不静默直连）', value: 'fixed_proxy' },
                ]"
              />
            </FormField>

            <template v-if="detourPolicy === 'fixed_proxy'">
              <FormField v-slot="{ controlAttrs }" label="代理来源方式" name="mgmt-detour-source" full>
                <UiSelect
                  v-model="detourSource"
                  v-bind="controlAttrs"
                  :options="[
                    { label: '从节点可用代理池选择（推荐，自动独立加载）', value: 'proxy_pool' },
                    { label: '手动指定已有出站或策略组标签', value: 'manual_tag' },
                  ]"
                />
              </FormField>

              <template v-if="detourSource === 'proxy_pool'">
                <FormField v-slot="{ controlAttrs }" label="选择代理池" name="mgmt-proxy-pool" required>
                  <UiSelect
                    v-model="selectedPoolId"
                    v-bind="controlAttrs"
                    data-testid="mgmt-proxy-pool-select"
                    :options="proxyPoolOptions"
                  />
                </FormField>
                <FormField v-if="selectedPool" v-slot="{ controlAttrs }" label="池内出口或策略组" name="mgmt-proxy-pool-target" hint="留空默认使用代理池默认出口；选择策略组可由组内故障切换保护。">
                  <UiSelect
                    v-model="selectedPoolTarget"
                    v-bind="controlAttrs"
                    :options="poolTargetOptions"
                  />
                </FormField>
              </template>

              <FormField v-else v-slot="{ controlAttrs }" label="出站或策略组标签" name="mgmt-detour-tag" hint="不可填写本机入站或 direct/reject（避免循环依赖）。" full>
                <UiInput v-model.trim="manualDetourTag" v-bind="controlAttrs" placeholder="例如 pool-1/auto 或 endpoint-1-egress" />
              </FormField>
            </template>

            <FormField label="连接后立即报告健康状态" full>
              <div class="check-field">
                <UiCheckbox v-model="announceHealth" data-testid="mgmt-announce-health" />
                <span>建连或重连后立即向面板报告节点版本与运行状态，无需等待定时轮询</span>
              </div>
            </FormField>

            <FormField v-slot="{ controlAttrs }" label="连接超时（秒）" name="mgmt-timeout-seconds" hint="默认 15 秒，范围 0.1–600 秒。">
              <UiInput
                v-model.number="connectTimeoutSeconds"
                v-bind="controlAttrs"
                data-testid="mgmt-timeout-seconds"
                type="number"
                step="0.5"
                min="0.1"
                max="600"
              />
            </FormField>

            <FormField v-slot="{ controlAttrs }" label="连接后自动推送事件" name="mgmt-subscribe-mode" hint="控制节点建连后自动向面板推送哪些运行时事件。">
              <UiSelect
                v-model="subscribeMode"
                v-bind="controlAttrs"
                data-testid="mgmt-subscribe-mode"
                :options="[
                  { label: '不自动订阅', value: 'none' },
                  { label: '订阅全部事件', value: 'all' },
                  { label: '指定事件', value: 'selected' },
                ]"
              />
            </FormField>

            <FormField v-if="subscribeMode === 'selected'" label="选择需要订阅的事件" full>
              <div class="event-chip-grid">
                <label v-for="evt in eventOptions" :key="evt" class="check-field">
                  <UiCheckbox
                    :model-value="selectedEvents.includes(evt)"
                    @update:model-value="toggleEvent(evt, $event)"
                  />
                  <span class="mono">{{ evt }}</span>
                </label>
              </div>
            </FormField>
          </div>

          <details class="advanced-details" data-testid="mgmt-advanced-details">
            <summary>高级技术视图（原始 api.control.connect 参数与通道遥测）</summary>
            <div class="mgmt-stack" style="margin-top:10px">
              <dl v-if="telemetry" class="channel-facts">
                <div><dt>phase</dt><dd class="mono">{{ telemetry.phase || '—' }}</dd></div>
                <div><dt>active_scheme</dt><dd class="mono">{{ telemetry.active_scheme || '—' }}</dd></div>
                <div><dt>connected_url</dt><dd class="mono">{{ telemetry.connected_url || '—' }}</dd></div>
                <div><dt>next_backoff_ms</dt><dd class="mono">{{ telemetry.next_backoff_ms ?? '—' }}</dd></div>
              </dl>
              <pre class="raw-preview">{{ rawControlLinkJson }}</pre>
            </div>
          </details>
        </div>
      </UiSection>

      <UiSection title="事件上报出口" variant="outlined">
        <div class="mgmt-stack">
          <FormField v-slot="{ controlAttrs }" label="上报方式" name="event-mode" hint="仅影响本节点的事件投递。下载、SSH/SCP 和业务分流各自独立。">
            <UiSelect v-model="eventMode" v-bind="controlAttrs" :options="[
              { label: '直连（默认）', value: 'direct' },
              { label: '跟随管理连接', value: 'follow_control' },
              { label: '指定代理池', value: 'fixed_proxy' },
            ]" />
          </FormField>
          <div v-if="eventMode === 'fixed_proxy'" class="form-grid">
            <FormField v-slot="{ controlAttrs }" label="已绑定代理池" name="event-pool" required>
              <UiSelect v-model="eventPoolId" v-bind="controlAttrs" :options="proxyPoolOptions" />
            </FormField>
            <FormField v-slot="{ controlAttrs }" label="池内出口或策略组" name="event-target">
              <UiSelect v-model="eventTarget" v-bind="controlAttrs" :options="targetOptions(eventPool)" :disabled="!eventPool" />
            </FormField>
          </div>
          <strong data-testid="event-resolution">解析结果 · {{ eventResolution }}</strong>
          <FormField v-if="eventProxy" v-slot="{ controlAttrs }" label="代理建连失败时允许直连" name="event-fallback" hint="默认关闭。证书、认证或 HTTP 响应失败时始终不回退。">
            <UiCheckbox v-model="eventFallback" v-bind="controlAttrs" />
          </FormField>
          <div class="mgmt-footer">
            <UiButton v-if="previousEvent" variant="ghost" type="button" :disabled="saving || testing" @click="restoreEvent(previousEvent)">恢复上次上报设置到草稿</UiButton>
            <UiButton variant="secondary" type="button" :disabled="saving || testing" data-testid="test-event" @click="runTest('event_webhook')">从节点测试上报</UiButton>
            <UiButton variant="secondary" type="button" :disabled="saving || testing" data-testid="preview-event" @click="preview">预览出口与影响</UiButton>
          </div>
          <p class="channel-note">通过已验证的 SSH 在节点运行独立探测，需要 Python 3。测试不会进入用户账单。</p>
          <PageAlert v-if="eventPreview" :tone="eventPreview.valid ? 'info' : 'danger'" :title="eventPreview.valid ? '发布预览' : '无法发布'">
            <p v-for="line in previewLines" :key="line">{{ line }}</p>
          </PageAlert>
          <p v-else-if="needsPreview" class="channel-note">保存前请预览目标和直连回退策略。</p>
        </div>
      </UiSection>

      <UiSection v-if="testResult" title="管理连接探测结果（已脱敏）" variant="outlined" data-testid="mgmt-test-result">
        <template #meta>
          <StatusBadge :tone="testResult.ok ? 'success' : 'warning'">
            {{ testResult.ok ? '探测通过' : '存在需关注项' }}
          </StatusBadge>
        </template>
        <ul class="test-step-list">
          <li v-for="step in testResult.steps" :key="step.key" class="test-step-row">
            <StatusBadge :tone="step.status === 'ok' ? 'success' : step.status === 'error' ? 'danger' : 'warning'">
              {{ step.status === 'ok' ? '正常' : step.status === 'error' ? '异常' : '提示' }}
            </StatusBadge>
            <div>
              <strong>{{ step.label }}</strong>
              <p>{{ step.detail }}</p>
            </div>
          </li>
        </ul>
      </UiSection>

      <div class="mgmt-footer">
        <UiButton variant="ghost" type="button" :disabled="saving || testing" @click="load">重置</UiButton>
        <UiButton variant="secondary" type="button" :loading="testing" :disabled="saving" data-testid="test-mgmt-connection" @click="runTest('reverse_control')">
          测试反向控制连接
        </UiButton>
        <UiButton variant="secondary" type="button" :disabled="saving || testing" data-testid="test-ssh-rescue" @click="runTest('ssh_rescue')">
          检查 SSH 救援通道
        </UiButton>
        <UiButton type="button" :loading="saving" :disabled="testing || (needsPreview && !eventPreview?.valid)" data-testid="save-mgmt-connection" @click="save">
          保存管理连接
        </UiButton>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  fetchNodeRoutePolicy,
  previewNodeRoutePolicy,
  type EventEgress,
  type RoutePolicyPreviewResponse,
  testNodeManagementConnection,
  updateNodeRoutePolicy,
  type ManagementConnectionChannel,
  type ManagementConnectionTestResponse,
  type NodeManagementConnectionsView,
  type RoutePolicyProxyPoolOption,
} from '../api/nodeDiagnostics'
import { normalizeApiErrorMessage } from '../utils/apiError'
import {
  CONTROL_LINK_EVENT_PRESETS,
  timeoutMsToSeconds,
  timeoutSecondsToMs,
  validateControlLinkConnectOptions,
  type ControlLinkConnectOptions,
  type ControlLinkSnapshot,
} from '../utils/zeroRoutePolicy'
import NodeEventDelivery from './NodeEventDelivery.vue'
import FormField from './FormField.vue'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import TimeBadge from './TimeBadge.vue'
import TransientFeedback from './TransientFeedback.vue'
import UiButton from './UiButton.vue'
import UiCheckbox from './UiCheckbox.vue'
import UiInput from './UiInput.vue'
import UiSection from './UiSection.vue'
import UiSelect from './UiSelect.vue'

const props = defineProps<{ nodeId: number; telemetry?: ControlLinkSnapshot | null }>()
const emit = defineEmits<{ saved: [] }>()

const loading = ref(false)
const saving = ref(false)
const testing = ref(false)
const error = ref('')
const message = ref('')

const managementView = ref<NodeManagementConnectionsView | null>(null)
const proxyPools = ref<RoutePolicyProxyPoolOption[]>([])
const testResult = ref<ManagementConnectionTestResponse | null>(null)

const detourPolicy = ref<'direct' | 'fixed_proxy'>('direct')
const detourSource = ref<'proxy_pool' | 'manual_tag'>('proxy_pool')
const selectedPoolId = ref<string>('')
const selectedPoolTarget = ref<string>('')
const manualDetourTag = ref('')
const announceHealth = ref(true)
const connectTimeoutSeconds = ref(15)
const subscribeMode = ref<'none' | 'all' | 'selected'>('none')
const selectedEvents = ref<string[]>(['config.changed', 'flow.completed'])

const channels = computed(() => managementView.value?.channels || [])
const eventOptions = computed(() => Array.from(new Set([...CONTROL_LINK_EVENT_PRESETS, ...selectedEvents.value])))

const proxyPoolOptions = computed(() => {
  if (!proxyPools.value.length) return [{ label: '当前节点暂无可用代理池', value: '' }]
  return [{ label: '请选择代理池…', value: '' }, ...proxyPools.value.map(p => ({ label: `${p.name}（#${p.id}）`, value: String(p.id) }))]
})

const selectedPool = computed(() => proxyPools.value.find(p => String(p.id) === selectedPoolId.value) || null)

function targetOptions(pool: RoutePolicyProxyPoolOption | null) {
  if (!pool) return [{ label: '使用代理池默认出口', value: '' }]
  const list = [{ label: `使用代理池默认出口（${pool.default_target || '默认'}）`, value: '' }]
  for (const grp of pool.groups) {
    list.push({ label: `策略组 · ${grp.tag}（${grp.type}）`, value: grp.tag })
  }
  for (const node of pool.outbounds) {
    list.push({ label: `出站 · ${node.tag}（${node.protocol || 'proxy'}）`, value: node.tag })
  }
  return list
}

const poolTargetOptions = computed(() => targetOptions(selectedPool.value))
const eventMode = ref<EventEgress['mode']>('direct')
const eventPoolId = ref('')
const eventTarget = ref('')
const eventFallback = ref(false)
const eventPreview = ref<RoutePolicyPreviewResponse>()
const savedControl = ref('')
const loadFailed = ref(false)
const savedEvent = ref<EventEgress>({ mode: 'direct' })
const previousEvent = ref<EventEgress>()
const eventPool = computed(() => proxyPools.value.find(p => String(p.id) === eventPoolId.value) || null)
const following = computed(() => eventMode.value === 'follow_control')
const eventProxy = computed(() => eventMode.value === 'fixed_proxy' || (following.value && detourPolicy.value === 'fixed_proxy'))
const eventResolution = computed(() => {
  if (!eventProxy.value) return following.value ? '直连（管理连接未配置代理）' : '直连'
  if (following.value && detourSource.value === 'manual_tag') return manualDetourTag.value || '请填写控制出口'
  const pool = following.value ? selectedPool.value : eventPool.value
  const target = following.value ? selectedPoolTarget.value : eventTarget.value
  if (!pool) return '请重新选择已绑定的代理池'
  if (target && !targetOptions(pool).some(o => o.value === target)) return '池内目标失效，请重新选择'
  return `${pool.name} → ${target || pool.default_target || '待校验'}`
})
const eventDraft = computed<EventEgress>(() => ({
  mode: eventMode.value,
  ...(eventMode.value === 'fixed_proxy' ? {
    pool_id: Number(eventPoolId.value),
    ...(eventTarget.value ? { selector: JSON.stringify({ mode: 'target', target: eventTarget.value }) } : {}),
  } : {}),
  ...(eventMode.value !== 'direct' && eventFallback.value ? { fallback_direct: true } : {}),
}))
const controlChanged = computed(() => savedControl.value !== JSON.stringify(buildControlLinkPayload()))
const eventChanged = computed(() => JSON.stringify(eventDraft.value) !== JSON.stringify(savedEvent.value))
const needsPreview = computed(() => eventChanged.value || (following.value && controlChanged.value))
const previewLines = computed(() => {
  const p = eventPreview.value
  return p ? [...p.validation_errors.map(v => v.message), ...p.changes, ...p.warnings] : []
})

function restoreEvent(value: EventEgress) {
  eventMode.value = value.mode
  eventPoolId.value = value.pool_id ? String(value.pool_id) : ''
  eventFallback.value = Boolean(value.fallback_direct)
  eventTarget.value = value.selector ? JSON.parse(value.selector)?.target || '' : ''
}

watch(eventPoolId, () => { eventTarget.value = '' }, { flush: 'sync' })
watch(eventMode, () => { eventFallback.value = false }, { flush: 'sync' })
watch(eventProxy, value => { if (!value) eventFallback.value = false }, { flush: 'sync' })

function managementDraft() {
  const control = buildControlLinkPayload()
  if (controlChanged.value && !control.payload) {
    error.value = control.validationError || '请检查管理连接。'
    return
  }
  if (eventMode.value === 'fixed_proxy' && !eventPool.value) {
    error.value = '请选择已绑定的上报代理池。'
    return
  }
  return {
    ...(controlChanged.value ? { control_link: control.payload } : {}),
    ...(eventChanged.value ? { event_egress: eventDraft.value } : {}),
  }
}

async function preview() {
  error.value = ''
  eventPreview.value = undefined
  const payload = managementDraft()
  if (!payload) return
  const requested = revision
  testing.value = true
  try {
    const result = await previewNodeRoutePolicy(props.nodeId, { ...payload, event_egress: eventDraft.value })
    if (requested === revision) eventPreview.value = result
  } catch (cause) {
    if (requested === revision) error.value = normalizeApiErrorMessage(cause, '上报出口预览失败。')
  } finally {
    testing.value = false
  }
}

function channelBadgeTone(ch: ManagementConnectionChannel): 'success' | 'warning' | 'danger' | 'neutral' {
  if (ch.channel === 'event_webhook') return managementView.value?.event_delivery?.reason ? 'warning' : 'neutral'
  if (ch.channel === 'reverse_control' && ch.online === true && isPendingExit(ch)) return 'warning'
  if (ch.online === true) return 'success'
  if (ch.last_error) return 'danger'
  if (ch.detour_support === 'unsupported') return 'warning'
  return 'neutral'
}

function reverseExitState(ch: ManagementConnectionChannel): 'direct' | 'fixed_proxy' | 'legacy_direct' | 'pending_confirmation' {
  if (ch.effective_exit_state === 'direct'
    || ch.effective_exit_state === 'fixed_proxy'
    || ch.effective_exit_state === 'legacy_direct'
    || ch.effective_exit_state === 'pending_confirmation') {
    return ch.effective_exit_state
  }
  if (ch.effective_exit?.includes('待确认')) return 'pending_confirmation'
  if (ch.detour_policy === 'fixed_proxy') {
    if (ch.detour_support === 'supported') return 'fixed_proxy'
    if (ch.detour_support === 'unsupported') return 'legacy_direct'
    return 'pending_confirmation'
  }
  return 'direct'
}

function isPendingExit(ch: ManagementConnectionChannel): boolean {
  return ch.channel === 'reverse_control' && reverseExitState(ch) === 'pending_confirmation'
}

function exitConfigLabel(ch: ManagementConnectionChannel): string {
  if (isPendingExit(ch)) return '配置的新出口（待确认）'
  if (ch.channel === 'reverse_control' && reverseExitState(ch) === 'legacy_direct') return '配置出口（旧内核未启用）'
  return '配置出口'
}

function channelBadgeLabel(ch: ManagementConnectionChannel): string {
  if (ch.channel === 'reverse_control') {
    if (!ch.online) return '未在线'
    switch (reverseExitState(ch)) {
      case 'pending_confirmation':
        return '在线 · 新出口待确认'
      case 'legacy_direct':
        return '在线 · 直连（旧版兼容）'
      case 'fixed_proxy':
        return '在线 · 固定代理'
      default:
        return '在线 · 直连'
    }
  }
  if (ch.channel === 'event_webhook') {
    if (managementView.value?.event_delivery?.unknown) return '投递状态未知'
    return ch.online ? '近期已收到事件' : '投递待确认'
  }
  return ch.detour_support === 'panel_managed' ? '面板与独立通道管理' : '已配置'
}

function toggleEvent(evt: string, checked: boolean) {
  const set = new Set(selectedEvents.value)
  if (checked) set.add(evt); else set.delete(evt)
  selectedEvents.value = Array.from(set)
}

function buildControlLinkPayload(): { payload?: ControlLinkConnectOptions; validationError?: string } {
  if (subscribeMode.value === 'selected' && !selectedEvents.value.length) {
    return { validationError: '请至少选择一种订阅事件，或切换为「不自动订阅」。' }
  }
  const timeoutMS = timeoutSecondsToMs(connectTimeoutSeconds.value)
  const payload: ControlLinkConnectOptions = {
    connect_timeout_ms: timeoutMS,
    announce_health_on_connect: Boolean(announceHealth.value),
    auto_subscribe_events: subscribeMode.value === 'none'
      ? null
      : subscribeMode.value === 'all'
        ? []
        : selectedEvents.value.slice(),
    detour_policy: detourPolicy.value,
  }
  if (detourPolicy.value === 'fixed_proxy') {
    if (detourSource.value === 'proxy_pool') {
      const poolID = Number(selectedPoolId.value)
      if (!Number.isInteger(poolID) || poolID <= 0) {
        return { validationError: '请选择用于反向控制的代理池，或切换为直连模式。' }
      }
      payload.detour_proxy_pool_id = poolID
      if (selectedPoolTarget.value.trim()) {
        payload.detour_proxy_pool_selector = JSON.stringify({ mode: 'target', target: selectedPoolTarget.value.trim() })
      }
    } else {
      payload.detour = manualDetourTag.value.trim()
    }
  }
  const err = validateControlLinkConnectOptions(payload)
  if (err) return { validationError: err }
  return { payload }
}

const rawControlLinkJson = computed(() => {
  const built = buildControlLinkPayload()
  if (built.payload) return JSON.stringify(built.payload, null, 2)
  return JSON.stringify({ pending_validation: built.validationError || '' }, null, 2)
})

let loadGeneration = 0
async function load() {
  const generation = ++loadGeneration
  if (!props.nodeId) return
  loading.value = true
  loadFailed.value = false
  error.value = ''
  message.value = ''
  testResult.value = null
  try {
    const data = await fetchNodeRoutePolicy(props.nodeId)
    if (generation !== loadGeneration) return
    managementView.value = data.management_connections || null
    proxyPools.value = data.effective_summary?.available_proxy_pools || []
    const cl = data.control_link
    connectTimeoutSeconds.value = timeoutMsToSeconds(cl?.connect_timeout_ms)
    announceHealth.value = cl?.announce_health_on_connect ?? true
    if (!cl || cl.auto_subscribe_events === undefined || cl.auto_subscribe_events === null) {
      subscribeMode.value = 'none'
      selectedEvents.value = ['config.changed', 'flow.completed']
    } else if (cl.auto_subscribe_events.length === 0) {
      subscribeMode.value = 'all'
      selectedEvents.value = []
    } else {
      subscribeMode.value = 'selected'
      selectedEvents.value = cl.auto_subscribe_events.slice()
    }
    const inferredPolicy = cl?.detour_policy
      || ((cl?.detour_proxy_pool_id && cl.detour_proxy_pool_id > 0) || cl?.detour ? 'fixed_proxy' : 'direct')
    detourPolicy.value = inferredPolicy === 'fixed_proxy' ? 'fixed_proxy' : 'direct'
    if (cl?.detour_proxy_pool_id && cl.detour_proxy_pool_id > 0) {
      detourSource.value = 'proxy_pool'
      selectedPoolId.value = String(cl.detour_proxy_pool_id)
      try {
        const parsedSel = cl.detour_proxy_pool_selector ? JSON.parse(cl.detour_proxy_pool_selector) : null
        selectedPoolTarget.value = parsedSel?.mode === 'target' ? String(parsedSel.target || '') : ''
      } catch {
        selectedPoolTarget.value = ''
      }
      manualDetourTag.value = ''
    } else if (cl?.detour) {
      detourSource.value = 'manual_tag'
      manualDetourTag.value = cl.detour
      selectedPoolId.value = ''
      selectedPoolTarget.value = ''
    } else {
      detourSource.value = 'proxy_pool'
      selectedPoolId.value = ''
      selectedPoolTarget.value = ''
      manualDetourTag.value = ''
    }
    restoreEvent(data.event_egress || { mode: 'direct' })
    savedEvent.value = eventDraft.value
    savedControl.value = JSON.stringify(buildControlLinkPayload())
    eventPreview.value = undefined
  } catch (cause: any) {
    if (generation !== loadGeneration) return
    loadFailed.value = true
    error.value = normalizeApiErrorMessage(cause, '加载节点管理连接配置失败。')
  } finally {
    if (generation === loadGeneration) loading.value = false
  }
}

let revision = 0
watch([() => props.nodeId, detourPolicy, detourSource, selectedPoolId, selectedPoolTarget,
  eventMode, eventPoolId, eventTarget, eventFallback, manualDetourTag, announceHealth, connectTimeoutSeconds, subscribeMode, selectedEvents], () => {
  revision++
  eventPreview.value = undefined
  testResult.value = null
  message.value = ''
}, { deep: true, flush: 'sync' })

async function runTest(target: 'reverse_control' | 'ssh_rescue' | 'event_webhook') {
  if (!props.nodeId || testing.value) return
  error.value = ''
  const event = target === 'event_webhook' ? managementDraft() : undefined
  if (target === 'event_webhook' && !event) return
  let controlLinkPayload: ControlLinkConnectOptions | undefined
  if (target === 'reverse_control') {
    const built = buildControlLinkPayload()
    if (built.validationError || !built.payload) {
      error.value = built.validationError || '管理连接配置校验失败。'
      return
    }
    controlLinkPayload = built.payload
  }
  const requested = revision
  testResult.value = null
  testing.value = true
  try {
    const result = await testNodeManagementConnection(props.nodeId, {
      target,
      ...event,
      ...(target === 'event_webhook' ? { event_egress: eventDraft.value } : {}),
      ...(controlLinkPayload ? { control_link: controlLinkPayload } : {}),
    })
    if (requested === revision) testResult.value = result
  } catch (cause: any) {
    if (requested !== revision) return
    error.value = normalizeApiErrorMessage(cause, '执行管理连接探测失败。')
  } finally {
    testing.value = false
  }
}

async function save() {
  if (!props.nodeId || saving.value || testing.value) return
  error.value = ''
  message.value = ''
  const draft = managementDraft()
  if (!draft || (needsPreview.value && !eventPreview.value?.valid)) return
  if (!draft.control_link && !draft.event_egress) {
    message.value = '设置未变化。'
    return
  }
  const nodeId = props.nodeId
  const control = JSON.stringify(buildControlLinkPayload())
  const requested = revision
  saving.value = true
  try {
    const res = await updateNodeRoutePolicy(nodeId, draft)
    if (props.nodeId !== nodeId) return
    if (draft.event_egress) {
      previousEvent.value = savedEvent.value
      savedEvent.value = draft.event_egress
    }
    savedControl.value = control
    eventPreview.value = undefined
    if (requested !== revision) { emit('saved'); return }
    if (res.management_connections) managementView.value = res.management_connections
    message.value = res.publish_queued
      ? '管理连接配置已保存并加入发布队列（未改动业务分流与 SSH 救援通道）。'
      : '管理连接配置已保存。'
    emit('saved')
  } catch (cause: any) {
    if (props.nodeId !== nodeId) return
    eventPreview.value = undefined
    error.value = normalizeApiErrorMessage(cause, '保存管理连接配置失败。')
  } finally {
    saving.value = false
  }
}

watch(() => props.nodeId, () => { previousEvent.value = undefined; void load() }, { immediate: true })
</script>

<style scoped>
.node-mgmt-panel { display: grid; gap: 14px; }
.mgmt-stack { display: grid; gap: 12px; }
.channel-grid { display: grid; gap: 10px; }
.channel-card { display: grid; gap: 8px; padding: 12px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface-soft); }
.channel-head { display: flex; flex-wrap: wrap; align-items: flex-start; justify-content: space-between; gap: 8px; }
.channel-head > div { display: grid; gap: 2px; }
.channel-initiator { font-size: 12px; color: var(--muted); }
.channel-facts { display: grid; gap: 6px; margin: 0; font-size: 13px; }
.channel-facts dt { font-size: 12px; color: var(--muted); }
.channel-facts dd { margin: 0; }
.channel-note { margin: 0; font-size: 12px; color: var(--muted); }
.rescue-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 10px; padding-top: 10px; border-top: 1px dashed var(--line); font-size: 12px; color: var(--muted); }
.event-chip-grid { display: flex; flex-wrap: wrap; gap: 10px 16px; }
.error-inline { color: var(--danger); font-size: 12px; overflow-wrap: anywhere; }
.advanced-details { padding: 10px 12px; border: 1px solid var(--line); border-radius: 8px; }
.advanced-details summary { cursor: pointer; font-size: 13px; font-weight: 500; }
.raw-preview { margin: 0; padding: 10px; border-radius: 6px; background: var(--surface-soft); font-size: 12px; overflow: auto; max-height: 220px; }
.test-step-list { list-style: none; margin: 0; padding: 0; display: grid; gap: 8px; }
.test-step-row { display: flex; align-items: flex-start; gap: 10px; padding: 8px 10px; border-radius: 8px; background: var(--surface-soft); font-size: 13px; }
.test-step-row p { margin: 2px 0 0; font-size: 12px; color: var(--muted); }
.mgmt-footer { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
</style>
