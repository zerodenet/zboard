<template>
  <section class="node-policy-panel">
    <PageAlert v-if="error" tone="danger" title="操作失败">{{ error }}</PageAlert>
    <PageAlert v-if="message" tone="success" title="策略已保存">{{ message }}</PageAlert>

    <div v-if="loading" class="muted">正在加载节点控制链路与路由策略…</div>

    <template v-else>
      <UiSection title="反向控制链路选项（api.control.connect）" variant="outlined">
        <div class="form-grid">
          <FormField label="建连主动推送健康状态（announce_health_on_connect）" full>
            <div class="check-field">
              <UiCheckbox v-model="controlLink.announce_health_on_connect" />
              <span>每次建连/重连立即推送 <code>id: null</code> 健康帧，控制面免轮询感知上线、版本与状态</span>
            </div>
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="连接超时（connect_timeout_ms）" name="policy-cl-timeout" hint="默认 15000 毫秒，必须大于 0。">
            <UiInput v-model.number="controlLink.connect_timeout_ms" v-bind="controlAttrs" type="number" min="1" max="600000" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="建连自动事件订阅（auto_subscribe_events）" name="policy-cl-sub-mode" hint="传空数组 [] 表示订阅全部事件；后续显式 subscribe 可平滑接管。">
            <UiSelect
              v-model="subscribeMode"
              v-bind="controlAttrs"
              :options="[
                { label: '不自动订阅（null）', value: 'none' },
                { label: '订阅全部事件（[]）', value: 'all' },
                { label: '按事件类型订阅', value: 'selected' },
              ]"
            />
          </FormField>
          <FormField v-if="subscribeMode === 'selected'" label="订阅事件类型" full>
            <div class="event-chip-grid">
              <label v-for="evt in CONTROL_LINK_EVENT_PRESETS" :key="evt" class="check-field">
                <UiCheckbox
                  :model-value="selectedEvents.includes(evt)"
                  @update:model-value="toggleEvent(evt, $event)"
                />
                <span class="mono">{{ evt }}</span>
              </label>
            </div>
          </FormField>
        </div>
      </UiSection>

      <UiSection title="路由策略编排（零信任 / MAC / 进程 / 地理 / ASN）" variant="outlined">
        <template #meta>
          <UiButton variant="secondary" size="sm" type="button" data-testid="add-route-rule" @click="addRouteRule">
            <UiIcon name="plus" />添加路由规则
          </UiButton>
        </template>
        <div class="policy-stack">
          <FormField
            v-slot="{ controlAttrs }"
            label="ASN 数据库路径（route.asn_database）"
            name="policy-asn-db"
            hint="使用 asn 条件时需在节点上提供 MMDB ASN 数据库路径，例如 /var/lib/zerodenet/GeoLite2-ASN.mmdb。"
            full
          >
            <UiInput v-model.trim="asnDatabase" v-bind="controlAttrs" placeholder="/var/lib/zerodenet/GeoLite2-ASN.mmdb" />
          </FormField>

          <EmptyState
            v-if="!routeRules.length"
            icon="activity"
            title="暂无节点自定义路由规则"
            description="支持零信任 principal / spiffe_trust_domain、局域网 source_mac、进程、domain_exact、ip_version、私网 IP、source_geoip 与 asn 条件。"
          />

          <div v-else class="rule-list">
            <article v-for="(rule, index) in routeRules" :key="rule.uid" class="rule-card">
              <header class="rule-card-head">
                <div class="rule-card-title">
                  <span class="rule-index">#{{ index + 1 }}</span>
                  <UiInput v-model.trim="rule.name" placeholder="规则备注（可选，不下发到内核）" aria-label="规则备注" />
                </div>
                <div class="rule-card-actions">
                  <UiButton variant="ghost" size="sm" type="button" :disabled="index === 0" @click="moveRule(index, -1)">上移</UiButton>
                  <UiButton variant="ghost" size="sm" type="button" :disabled="index === routeRules.length - 1" @click="moveRule(index, 1)">下移</UiButton>
                  <UiButton variant="danger" size="sm" type="button" @click="removeRouteRule(index)">删除</UiButton>
                </div>
              </header>
              <div class="form-grid">
                <FormField v-slot="{ controlAttrs }" label="匹配条件类型" :name="`rule-cond-type-${index}`">
                  <UiSelect v-model="rule.conditionType" v-bind="controlAttrs" :options="routeConditionSelectOptions" />
                </FormField>
                <FormField v-slot="{ controlAttrs }" label="命中动作" :name="`rule-action-type-${index}`">
                  <UiSelect
                    v-model="rule.actionType"
                    v-bind="controlAttrs"
                    :options="[
                      { label: '直连（direct）', value: 'direct' },
                      { label: '拒绝（reject）', value: 'reject' },
                      { label: '指定出站（route）', value: 'route' },
                    ]"
                  />
                </FormField>

                <FormField v-if="conditionMeta(rule.conditionType).inputKind === 'ip_version'" v-slot="{ controlAttrs }" label="IP 版本">
                  <UiSelect v-model="rule.scalarValue" v-bind="controlAttrs" :options="[{ label: 'IPv4 (4)', value: '4' }, { label: 'IPv6 (6)', value: '6' }]" />
                </FormField>
                <FormField v-else-if="conditionMeta(rule.conditionType).inputKind === 'boolean'" v-slot="{ controlAttrs }" label="匹配布尔值">
                  <UiSelect v-model="rule.scalarValue" v-bind="controlAttrs" :options="[{ label: '是（true）', value: 'true' }, { label: '否（false）', value: 'false' }]" />
                </FormField>
                <FormField v-else-if="conditionMeta(rule.conditionType).inputKind === 'network'" v-slot="{ controlAttrs }" label="网络层协议">
                  <UiSelect v-model="rule.valuesText" v-bind="controlAttrs" :options="[{ label: 'TCP', value: 'tcp' }, { label: 'UDP', value: 'udp' }, { label: 'TCP 与 UDP', value: 'tcp, udp' }]" />
                </FormField>
                <FormField v-else v-slot="{ controlAttrs }" :label="conditionMeta(rule.conditionType).inputKind === 'rule_set' ? '规则集 Tag' : '匹配值列表（逗号或换行分隔）'" full>
                  <UiInput
                    v-model="rule.valuesText"
                    v-bind="controlAttrs"
                    :placeholder="conditionMeta(rule.conditionType).placeholder"
                  />
                </FormField>

                <FormField v-if="rule.actionType === 'route'" v-slot="{ controlAttrs }" label="目标 Outbound Tag" full>
                  <UiInput v-model.trim="rule.outbound" v-bind="controlAttrs" placeholder="例如 endpoint-1-egress 或 direct" />
                </FormField>
              </div>
            </article>
          </div>
        </div>
      </UiSection>

      <UiSection title="DNS 分流规则（dns.dispatch）" variant="outlined">
        <template #meta>
          <UiButton variant="secondary" size="sm" type="button" data-testid="add-dns-dispatch" @click="addDnsDispatch">
            <UiIcon name="plus" />添加 DNS 分流
          </UiButton>
        </template>
        <div class="policy-stack">
          <p class="muted">Zero 约束：<code>dns.dispatch</code> 仅允许使用 <code>domain</code>、<code>domain_exact</code>、<code>domain_keyword</code>、<code>domain_regex</code> 以及非纯 CIDR <code>rule_set</code>。</p>
          <div v-if="dnsDispatchRules.length" class="rule-list">
            <article v-for="(item, index) in dnsDispatchRules" :key="item.uid" class="rule-card">
              <header class="rule-card-head">
                <div class="rule-card-title">
                  <span class="rule-index">DNS #{{ index + 1 }}</span>
                  <UiInput v-model.trim="item.name" placeholder="分流说明（可选）" aria-label="DNS 分流说明" />
                </div>
                <UiButton variant="danger" size="sm" type="button" @click="dnsDispatchRules.splice(index, 1)">删除</UiButton>
              </header>
              <div class="form-grid">
                <FormField v-slot="{ controlAttrs }" label="条件类型">
                  <UiSelect v-model="item.conditionType" v-bind="controlAttrs" :options="dnsDispatchConditionOptions" />
                </FormField>
                <FormField v-slot="{ controlAttrs }" label="目标 DNS Server Tag" required>
                  <UiInput v-model.trim="item.server" v-bind="controlAttrs" placeholder="例如 internal-dns" />
                </FormField>
                <FormField v-slot="{ controlAttrs }" :label="item.conditionType === 'rule_set' ? '非纯 CIDR 规则集 Tag' : '域名匹配值（逗号或换行分隔）'" full>
                  <UiInput v-model="item.valuesText" v-bind="controlAttrs" :placeholder="conditionMeta(item.conditionType).placeholder" />
                </FormField>
              </div>
            </article>
          </div>
          <EmptyState v-else icon="search" title="暂无 DNS 分流规则" description="按需为特定域名指定 Zero 节点 DNS 服务器。" />
        </div>
      </UiSection>

      <div class="policy-footer">
        <UiButton variant="secondary" type="button" :disabled="saving" @click="load">重置</UiButton>
        <UiButton type="button" :loading="saving" data-testid="save-node-policy" @click="save">保存并发布到节点</UiButton>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { fetchNodeRoutePolicy, updateNodeRoutePolicy } from '../api/nodeDiagnostics'
import { normalizeApiErrorMessage } from '../utils/apiError'
import {
  CONTROL_LINK_EVENT_PRESETS,
  DEFAULT_CONTROL_LINK_TIMEOUT_MS,
  ZERO_ROUTE_CONDITION_OPTIONS,
  splitListInput,
  validateControlLinkConnectOptions,
  validateZeroRouteCondition,
  type ControlLinkConnectOptions,
  type NodeDNSDispatchRule,
  type NodeRouteRule,
  type ZeroRouteCondition,
  type ZeroRouteConditionType,
} from '../utils/zeroRoutePolicy'
import EmptyState from './EmptyState.vue'
import FormField from './FormField.vue'
import PageAlert from './PageAlert.vue'
import UiButton from './UiButton.vue'
import UiCheckbox from './UiCheckbox.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import UiSection from './UiSection.vue'
import UiSelect from './UiSelect.vue'

interface EditableRouteRule {
  uid: number
  name: string
  conditionType: ZeroRouteConditionType
  valuesText: string
  scalarValue: string
  actionType: 'direct' | 'reject' | 'route'
  outbound: string
}

interface EditableDnsDispatchRule {
  uid: number
  name: string
  conditionType: ZeroRouteConditionType
  valuesText: string
  server: string
}

const props = defineProps<{ nodeId: number }>()
const emit = defineEmits<{ saved: [] }>()

const loading = ref(false)
const saving = ref(false)
const error = ref('')
const message = ref('')
let nextUid = 1

const controlLink = reactive({
  connect_timeout_ms: DEFAULT_CONTROL_LINK_TIMEOUT_MS,
  announce_health_on_connect: true,
})
const subscribeMode = ref<'none' | 'all' | 'selected'>('none')
const selectedEvents = ref<string[]>(['config.changed', 'flow.completed'])
const asnDatabase = ref('')
const routeRules = ref<EditableRouteRule[]>([])
const dnsDispatchRules = ref<EditableDnsDispatchRule[]>([])

const routeConditionSelectOptions = computed(() =>
  ZERO_ROUTE_CONDITION_OPTIONS.map(opt => ({
    label: `[${opt.category}] ${opt.label}`,
    value: opt.value,
  })),
)
const dnsDispatchConditionOptions = computed(() =>
  ZERO_ROUTE_CONDITION_OPTIONS.filter(opt => opt.dnsDispatchAllowed).map(opt => ({
    label: opt.label,
    value: opt.value,
  })),
)

function conditionMeta(type: ZeroRouteConditionType) {
  return ZERO_ROUTE_CONDITION_OPTIONS.find(opt => opt.value === type) || ZERO_ROUTE_CONDITION_OPTIONS[0]
}

function toggleEvent(evt: string, checked: boolean) {
  const set = new Set(selectedEvents.value)
  if (checked) set.add(evt); else set.delete(evt)
  selectedEvents.value = Array.from(set)
}

function addRouteRule() {
  routeRules.value.push({
    uid: nextUid++,
    name: '',
    conditionType: 'principal',
    valuesText: '',
    scalarValue: '4',
    actionType: 'reject',
    outbound: '',
  })
}

function moveRule(index: number, delta: -1 | 1) {
  const target = index + delta
  if (target < 0 || target >= routeRules.value.length) return
  const list = routeRules.value.slice()
  const [item] = list.splice(index, 1)
  list.splice(target, 0, item)
  routeRules.value = list
}

function removeRouteRule(index: number) {
  routeRules.value.splice(index, 1)
}

function addDnsDispatch() {
  dnsDispatchRules.value.push({
    uid: nextUid++,
    name: '',
    conditionType: 'domain',
    valuesText: '',
    server: '',
  })
}

function fromWireCondition(cond: ZeroRouteCondition): { type: ZeroRouteConditionType; valuesText: string; scalarValue: string } {
  const type = (cond?.type || 'domain') as ZeroRouteConditionType
  if (type === 'ip_version') {
    return { type, valuesText: '', scalarValue: String(cond.value ?? 4) }
  }
  if (type === 'ip_is_private' || type === 'source_ip_is_private') {
    return { type, valuesText: '', scalarValue: String(cond.value !== false) }
  }
  if (type === 'rule_set') {
    return { type, valuesText: String(cond.tag || (Array.isArray(cond.values) ? cond.values[0] : '') || ''), scalarValue: '' }
  }
  return {
    type,
    valuesText: Array.isArray(cond.values) ? cond.values.join(', ') : '',
    scalarValue: '',
  }
}

function toWireCondition(type: ZeroRouteConditionType, valuesText: string, scalarValue: string): ZeroRouteCondition {
  const meta = conditionMeta(type)
  if (meta.inputKind === 'ip_version') {
    return { type, value: Number(scalarValue) === 6 ? 6 : 4 }
  }
  if (meta.inputKind === 'boolean') {
    return { type, value: scalarValue !== 'false' }
  }
  if (meta.inputKind === 'rule_set') {
    return { type, tag: valuesText.trim() }
  }
  if (meta.inputKind === 'uint32') {
    const nums = splitListInput(valuesText).map(v => Number(v))
    return { type, values: nums }
  }
  return { type, values: splitListInput(valuesText) }
}

async function load() {
  if (!props.nodeId) return
  loading.value = true
  error.value = ''
  message.value = ''
  try {
    const data = await fetchNodeRoutePolicy(props.nodeId)
    const cl = data.control_link
    controlLink.connect_timeout_ms = cl?.connect_timeout_ms || DEFAULT_CONTROL_LINK_TIMEOUT_MS
    controlLink.announce_health_on_connect = cl?.announce_health_on_connect ?? true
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
    const rp = data.route_policy || { rules: [], dns_dispatch: [] }
    asnDatabase.value = rp.asn_database || ''
    routeRules.value = (rp.rules || []).map(rule => {
      const parsed = fromWireCondition(rule.condition)
      return {
        uid: nextUid++,
        name: rule.name || '',
        conditionType: parsed.type,
        valuesText: parsed.valuesText,
        scalarValue: parsed.scalarValue || (parsed.type === 'ip_version' ? '4' : 'true'),
        actionType: rule.action?.type || 'direct',
        outbound: rule.action?.outbound || '',
      }
    })
    dnsDispatchRules.value = (rp.dns_dispatch || []).map(item => {
      const parsed = fromWireCondition(item.condition)
      return {
        uid: nextUid++,
        name: item.name || '',
        conditionType: parsed.type,
        valuesText: parsed.valuesText,
        server: item.server || '',
      }
    })
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, '加载节点路由策略失败。')
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!props.nodeId || saving.value) return
  error.value = ''
  message.value = ''

  const clPayload: ControlLinkConnectOptions = {
    connect_timeout_ms: Number(controlLink.connect_timeout_ms),
    announce_health_on_connect: Boolean(controlLink.announce_health_on_connect),
    auto_subscribe_events: subscribeMode.value === 'none'
      ? null
      : subscribeMode.value === 'all'
        ? []
        : selectedEvents.value.slice(),
  }
  const clErr = validateControlLinkConnectOptions(clPayload)
  if (clErr) {
    error.value = clErr
    return
  }

  const compiledRules: NodeRouteRule[] = []
  for (let i = 0; i < routeRules.value.length; i++) {
    const item = routeRules.value[i]
    const cond = toWireCondition(item.conditionType, item.valuesText, item.scalarValue)
    const condErr = validateZeroRouteCondition(cond)
    if (condErr) {
      error.value = `第 ${i + 1} 条路由规则校验失败：${condErr}`
      return
    }
    if (item.actionType === 'route' && !item.outbound.trim()) {
      error.value = `第 ${i + 1} 条路由规则选择 route 动作时必须填写目标 outbound`
      return
    }
    compiledRules.push({
      ...(item.name ? { name: item.name } : {}),
      condition: cond,
      action: item.actionType === 'route'
        ? { type: 'route', outbound: item.outbound.trim() }
        : { type: item.actionType },
    })
  }

  const compiledDispatch: NodeDNSDispatchRule[] = []
  for (let i = 0; i < dnsDispatchRules.value.length; i++) {
    const item = dnsDispatchRules.value[i]
    if (!item.server.trim()) {
      error.value = `第 ${i + 1} 条 DNS 分流规则必须填写目标 DNS Server Tag`
      return
    }
    const cond = toWireCondition(item.conditionType, item.valuesText, '')
    const condErr = validateZeroRouteCondition(cond, { dnsDispatch: true })
    if (condErr) {
      error.value = `第 ${i + 1} 条 DNS 分流规则校验失败：${condErr}`
      return
    }
    compiledDispatch.push({
      ...(item.name ? { name: item.name } : {}),
      condition: cond,
      server: item.server.trim(),
    })
  }

  saving.value = true
  try {
    const res = await updateNodeRoutePolicy(props.nodeId, {
      control_link: clPayload,
      route_policy: {
        ...(asnDatabase.value ? { asn_database: asnDatabase.value } : {}),
        rules: compiledRules,
        dns_dispatch: compiledDispatch,
      },
    })
    message.value = res.publish_queued
      ? '节点控制链路与路由策略已保存，已加入配置发布队列。'
      : '节点控制链路与路由策略已保存。'
    emit('saved')
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, '保存节点路由策略失败。')
  } finally {
    saving.value = false
  }
}

watch(() => props.nodeId, () => { void load() }, { immediate: true })
</script>

<style scoped>
.node-policy-panel { display: grid; gap: 14px; }
.policy-stack { display: grid; gap: 12px; }
.event-chip-grid { display: flex; flex-wrap: wrap; gap: 10px 16px; }
.rule-list { display: grid; gap: 10px; }
.rule-card { display: grid; gap: 10px; padding: 12px; border: 1px solid var(--line); border-radius: 10px; background: var(--surface-soft); }
.rule-card-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; }
.rule-card-title { display: flex; align-items: center; gap: 8px; flex: 1; min-width: 200px; }
.rule-card-actions { display: flex; align-items: center; gap: 4px; }
.rule-index { font-size: 12px; font-weight: 600; color: var(--muted); white-space: nowrap; }
.policy-footer { display: flex; justify-content: flex-end; gap: 8px; }
</style>
