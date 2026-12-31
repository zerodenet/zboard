<template>
  <section class="node-policy-panel">
    <PageAlert v-if="error" tone="danger" title="校验或保存未通过">{{ error }}</PageAlert>
    <TransientFeedback :success="message" success-title="业务路由策略已更新" />

    <div v-if="loading" class="muted">正在加载节点业务分流与生效预览…</div>

    <template v-else>
      <div class="policy-context-bar">
        <span class="muted">仅控制用户业务流量，不影响管理连接与 SSH</span>
        <UiButton variant="ghost" size="sm" type="button" data-testid="jump-management-connection" @click="emit('open-management')">
          前往管理连接<UiIcon name="chevron" />
        </UiButton>
      </div>

      <UiSection title="分流概览" variant="outlined">
        <template #meta>
          <div class="overview-badges">
            <StatusBadge :tone="effectiveSummary?.evidence_mode === 'live_control_link' ? 'success' : 'warning'" data-testid="route-evidence-badge">
              {{ effectiveSummary?.evidence_mode === 'live_control_link' ? '配置预览（管理连接在线）' : '配置预览（节点未在线）' }}
            </StatusBadge>
            <StatusBadge v-if="publishStatus" :tone="publishStatusTone" data-testid="route-publish-status">
              {{ publishStatus.label }}
            </StatusBadge>
          </div>
        </template>

        <div class="policy-stack">
          <dl class="summary-facts">
            <div>
              <dt>默认出口</dt>
              <dd>{{ effectiveSummary?.default_egress_label || '直连' }}</dd>
            </div>
            <div>
              <dt>DNS 解析</dt>
              <dd>{{ dnsSummaryText }}</dd>
            </div>
            <div class="summary-facts-wide">
              <dt>匹配顺序</dt>
              <dd>{{ effectiveSummary?.rule_order_note || '自定义规则 → 入口绑定 → 默认出口' }}</dd>
            </div>
          </dl>

          <div class="system-bindings" data-testid="system-inbound-bindings">
            <header class="sub-head">
              <strong>系统入口绑定</strong>
              <span class="muted">{{ systemInbounds.length ? `${systemInbounds.length} 条 · 只读` : '暂无已启用入口' }}</span>
            </header>
            <ul v-if="systemInbounds.length" class="binding-list">
              <li v-for="item in systemInbounds" :key="item.tag" class="binding-row">
                <div class="binding-main">
                  <span class="binding-title">{{ item.label }}</span>
                  <span class="binding-meta mono">{{ item.tag }} · {{ item.listen }}</span>
                </div>
                <div class="binding-exit">
                  <span class="exit-arrow">→</span>
                  <strong>{{ item.system_egress_label }}</strong>
                </div>
              </li>
            </ul>
          </div>

          <div v-if="publishStatus && (publishStatus.state === 'queued' || publishStatus.state === 'reconciling' || publishStatus.state === 'failed' || publishStatus.state === 'applied')" class="publish-bar">
            <span v-if="publishStatus.last_error" class="error-inline">{{ publishStatus.last_error }}</span>
            <span v-else class="muted">由发布队列同步至节点</span>
            <UiButton as-child variant="ghost" size="sm">
              <RouterLink to="/admin/runtime-jobs?queue=node_publish">发布记录</RouterLink>
            </UiButton>
          </div>
        </div>
      </UiSection>

      <UiSection title="自定义规则" variant="outlined">
        <template #meta>
          <UiButton variant="secondary" size="sm" type="button" data-testid="add-route-rule" @click="addRouteRule">
            <UiIcon name="plus" />新增规则
          </UiButton>
        </template>

        <div class="policy-stack">
          <div class="template-bar" aria-label="快捷示例规则">
            <span class="template-label">快捷模板</span>
            <div class="template-actions">
              <UiButton variant="ghost" size="sm" type="button" data-testid="preset-inbound-pool" @click="applyPreset('inbound_pool')">
                入口走代理池
              </UiButton>
              <UiButton variant="ghost" size="sm" type="button" data-testid="preset-domain-direct" @click="applyPreset('domain_direct')">
                域名直连
              </UiButton>
              <UiButton variant="ghost" size="sm" type="button" data-testid="preset-reject-mac" @click="applyPreset('reject_mac')">
                屏蔽设备
              </UiButton>
              <UiButton
                v-if="lastPresetSnapshot"
                variant="secondary"
                size="sm"
                type="button"
                data-testid="undo-route-preset"
                @click="undoLastPreset"
              >
                撤销模板
              </UiButton>
            </div>
          </div>

          <div v-if="!routeRules.length" class="policy-empty-row">
            <strong>暂无自定义规则</strong>
            <span class="muted">{{ systemInbounds.length ? `${systemInbounds.length} 个入口按系统绑定转发，其余直连` : '未命中系统绑定时默认直连出站' }}</span>
          </div>

          <div v-else class="rule-list">
            <article v-for="(rule, index) in routeRules" :key="rule.uid" class="rule-card" :data-testid="`route-rule-${index}`">
              <header class="rule-card-head">
                <div class="rule-card-title">
                  <span class="rule-index">自定义 #{{ index + 1 }}</span>
                  <UiInput v-model.trim="rule.name" placeholder="规则说明（可选，仅在面板展示）" aria-label="规则说明" />
                </div>
                <div class="rule-card-actions">
                  <UiButton variant="ghost" size="sm" type="button" :disabled="index === 0" @click="moveRule(index, -1)">上移</UiButton>
                  <UiButton variant="ghost" size="sm" type="button" :disabled="index === routeRules.length - 1" @click="moveRule(index, 1)">下移</UiButton>
                  <UiButton variant="danger" size="sm" type="button" @click="removeRouteRule(index)">删除</UiButton>
                </div>
              </header>

              <div class="rule-flow-grid">
                <div class="rule-step">
                  <span class="step-badge">1. 哪些连接 / 满足什么条件</span>
                  <FormField v-if="rule.composite" label="复合条件（原样保留，不丢失嵌套结构）" full>
                    <code class="composite-condition">{{ JSON.stringify(rule.composite) }}</code>
                  </FormField>
                  <template v-else>
                    <FormField v-slot="{ controlAttrs }" label="匹配条件" :name="`rule-cond-type-${index}`">
                      <UiSelect v-model="rule.conditionType" v-bind="controlAttrs" :options="routeConditionSelectOptions" />
                    </FormField>

                    <FormField v-if="conditionMeta(rule.conditionType).inputKind === 'ip_version'" v-slot="{ controlAttrs }" label="目标 IP 版本">
                      <UiSelect v-model="rule.scalarValue" v-bind="controlAttrs" :options="[{ label: '仅 IPv4', value: '4' }, { label: '仅 IPv6', value: '6' }, { label: 'IPv4 与 IPv6', value: '4,6' }]" />
                    </FormField>
                    <FormField v-else-if="conditionMeta(rule.conditionType).inputKind === 'boolean'" v-slot="{ controlAttrs }" label="匹配状态">
                      <UiSelect v-model="rule.scalarValue" v-bind="controlAttrs" :options="[{ label: '是', value: 'true' }, { label: '否', value: 'false' }]" />
                    </FormField>
                    <FormField v-else-if="conditionMeta(rule.conditionType).inputKind === 'network'" v-slot="{ controlAttrs }" label="传输协议">
                      <UiSelect v-model="rule.valuesText" v-bind="controlAttrs" :options="[{ label: 'TCP', value: 'tcp' }, { label: 'UDP', value: 'udp' }, { label: 'TCP 与 UDP', value: 'tcp, udp' }]" />
                    </FormField>
                    <FormField v-else-if="rule.conditionType === 'inbound' && systemInbounds.length" v-slot="{ controlAttrs }" label="选择或填写入口标签" hint="多个入口可用逗号分隔">
                      <div class="input-with-picker">
                        <UiSelect
                          :model-value="systemInbounds.some(i => i.tag === rule.valuesText.trim()) ? rule.valuesText.trim() : ''"
                          :options="[{ label: '从当前节点入口快速填充…', value: '' }, ...systemInbounds.map(i => ({ label: `${i.label}（${i.tag}）`, value: i.tag }))]"
                          @update:model-value="val => { if (val) rule.valuesText = String(val) }"
                        />
                        <UiInput v-model="rule.valuesText" v-bind="controlAttrs" placeholder="例如 endpoint-1 或 entry-1" />
                      </div>
                    </FormField>
                    <FormField v-else v-slot="{ controlAttrs }" label="匹配内容（多个值用逗号或换行分隔）">
                      <UiInput
                        v-model="rule.valuesText"
                        v-bind="controlAttrs"
                        :placeholder="conditionMeta(rule.conditionType).placeholder"
                      />
                    </FormField>

                    <p v-if="conditionDependencyHint(rule.conditionType)" class="condition-hint">
                      {{ conditionDependencyHint(rule.conditionType) }}
                    </p>
                  </template>
                </div>

                <div class="rule-step">
                  <span class="step-badge">2. 命中后走哪里</span>
                  <FormField v-slot="{ controlAttrs }" label="分流去向" :name="`rule-action-type-${index}`">
                    <UiSelect
                      v-model="rule.actionType"
                      v-bind="controlAttrs"
                      :options="[
                        { label: '直连出站', value: 'direct' },
                        { label: '拒绝连接', value: 'reject' },
                        { label: '转发到指定代理池 / 出站', value: 'route' },
                      ]"
                    />
                  </FormField>

                  <FormField v-if="rule.actionType === 'route'" v-slot="{ controlAttrs }" label="目标代理出口" :error="ruleOutboundError(rule)">
                    <div class="input-with-picker">
                      <UiSelect
                        v-if="availableOutbounds.length"
                        :model-value="availableOutbounds.some(o => o.tag === rule.outbound.trim()) ? rule.outbound.trim() : ''"
                        :options="[{ label: '从当前节点可用代理出口选择…', value: '' }, ...availableOutbounds.map(o => ({ label: o.label, value: o.tag }))]"
                        @update:model-value="val => { if (val) rule.outbound = String(val) }"
                      />
                      <UiInput v-model.trim="rule.outbound" v-bind="controlAttrs" placeholder="例如 pool-1/auto 或 endpoint-1-egress" />
                    </div>
                  </FormField>
                </div>
              </div>
            </article>
          </div>

          <FormField
            v-if="needsAsnDatabase || asnDatabase"
            v-slot="{ controlAttrs }"
            label="ASN 数据库文件路径（节点本机路径）"
            name="policy-asn-db"
            :error="needsAsnDatabase && !asnDatabase.trim() ? '当前规则使用了 ASN 条件，请填写节点上的 MMDB 文件路径。' : ''"
            hint="例如 /var/lib/zerodenet/GeoLite2-ASN.mmdb；仅在使用 ASN 匹配条件时需要。"
            full
          >
            <UiInput v-model.trim="asnDatabase" v-bind="controlAttrs" placeholder="/var/lib/zerodenet/GeoLite2-ASN.mmdb" />
          </FormField>
        </div>
      </UiSection>

      <UiSection title="DNS 与域名分流" variant="outlined">
        <template #meta>
          <div class="section-inline-actions">
            <UiButton type="button" size="sm" variant="secondary" data-testid="add-dns-server" @click="addDnsServer">
              <UiIcon name="plus" />DNS 服务器
            </UiButton>
            <UiButton type="button" size="sm" variant="secondary" data-testid="add-dns-dispatch" @click="addDnsDispatch">
              <UiIcon name="plus" />域名分流
            </UiButton>
          </div>
        </template>
        <div class="policy-stack">

          <article v-for="(server, index) in dnsServers" :key="server.uid" class="rule-card">
            <div class="rule-card-head">
              <strong>DNS 服务器 #{{ index + 1 }}</strong>
              <UiButton variant="danger" size="sm" type="button" @click="dnsServers.splice(index, 1)">删除服务器</UiButton>
            </div>
            <div class="form-grid">
              <FormField v-slot="{ controlAttrs }" label="服务器名称" :name="`dns-tag-${index}`" required>
                <UiInput v-model.trim="server.tag" v-bind="controlAttrs" placeholder="internal-dns" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="解析方式" :name="`dns-type-${index}`">
                <UiSelect v-model="server.type" v-bind="controlAttrs" :options="[{ label: 'UDP DNS', value: 'udp' }, { label: '系统解析器', value: 'system' }]" />
              </FormField>
              <template v-if="server.type === 'udp'">
                <FormField v-slot="{ controlAttrs }" label="服务器 IP" :name="`dns-host-${index}`" required>
                  <UiInput v-model.trim="server.host" v-bind="controlAttrs" placeholder="192.0.2.53" />
                </FormField>
                <FormField v-slot="{ controlAttrs }" label="端口" :name="`dns-port-${index}`" required>
                  <UiInput v-model.number="server.port" v-bind="controlAttrs" type="number" min="1" max="65535" />
                </FormField>
              </template>
            </div>
          </article>

          <FormField v-if="dnsServers.length" v-slot="{ controlAttrs }" label="默认 DNS 服务器" name="dns-default" required>
            <UiSelect v-model="defaultServer" v-bind="controlAttrs" :options="serverOptions" />
          </FormField>

          <div v-if="dnsDispatchRules.length" class="rule-list">
            <article v-for="(item, index) in dnsDispatchRules" :key="item.uid" class="rule-card">
              <header class="rule-card-head">
                <div class="rule-card-title">
                  <span class="rule-index">DNS 分流 #{{ index + 1 }}</span>
                  <UiInput v-model.trim="item.name" placeholder="分流说明（可选）" aria-label="DNS 分流说明" />
                </div>
                <UiButton variant="danger" size="sm" type="button" @click="dnsDispatchRules.splice(index, 1)">删除</UiButton>
              </header>
              <div class="form-grid">
                <FormField v-if="item.composite" label="组合条件（原样保留）" full>
                  <code class="composite-condition">{{ JSON.stringify(item.composite) }}</code>
                </FormField>
                <FormField v-else v-slot="{ controlAttrs }" label="域名匹配方式">
                  <UiSelect v-model="item.conditionType" v-bind="controlAttrs" :options="dnsDispatchConditionOptions" />
                </FormField>
                <FormField v-slot="{ controlAttrs }" label="目标 DNS 服务器" required>
                  <UiSelect v-model="item.server" v-bind="controlAttrs" :options="serverOptions" />
                </FormField>
                <FormField v-if="!item.composite" v-slot="{ controlAttrs }" label="域名列表（逗号或换行分隔）" full>
                  <UiInput v-model="item.valuesText" v-bind="controlAttrs" :placeholder="conditionMeta(item.conditionType).placeholder" />
                </FormField>
              </div>
            </article>
          </div>
          <div v-else-if="!dnsServers.length" class="policy-empty-row">
            <span class="muted">未配置自定义 DNS，默认沿用系统解析器</span>
          </div>
          <p v-else class="muted" style="margin:0;font-size:12px">暂无按域名分流规则</p>
        </div>
      </UiSection>

      <UiSection v-if="previewResult" title="发布前影响预览" variant="outlined" data-testid="route-policy-preview-box">
        <template #meta>
          <StatusBadge :tone="previewResult.valid ? 'success' : 'danger'">
            {{ previewResult.valid ? '校验通过' : `发现 ${previewResult.validation_errors.length} 处需修正项` }}
          </StatusBadge>
        </template>
        <div class="policy-stack">
          <div v-if="previewResult.validation_errors.length" class="preview-errors">
            <strong>需要修正的位置：</strong>
            <ul>
              <li v-for="(issue, idx) in previewResult.validation_errors" :key="idx">
                <strong>[{{ issue.location }}]</strong> {{ issue.message }}
                <span v-if="issue.suggestion" class="muted">（建议：{{ issue.suggestion }}）</span>
              </li>
            </ul>
          </div>

          <div v-if="previewResult.warnings.length" class="preview-warnings">
            <p v-for="(warn, idx) in previewResult.warnings" :key="idx" class="muted">• {{ warn }}</p>
          </div>

          <div v-if="previewResult.changes.length">
            <strong>变更摘要：</strong>
            <ul class="preview-list">
              <li v-for="(chg, idx) in previewResult.changes" :key="idx">{{ chg }}</li>
            </ul>
          </div>

          <div class="impact-line">
            <span>影响范围：{{ previewResult.impact_scope.affects_business_routing ? '仅影响业务分流' : '无业务路由变更' }}</span>
            <span>· 管理连接：{{ previewResult.impact_scope.affects_management_connection ? '将同步调整' : '保持不变' }}</span>
            <span>· SSH 救援：保留不受影响</span>
          </div>

          <div v-if="previewResult.impact_scope.affected_inbounds.length" class="impact-line" data-testid="preview-affected-inbounds">
            <span>受影响入口：</span>
            <span v-for="tag in previewResult.impact_scope.affected_inbounds" :key="tag">{{ inboundDisplayName(tag) }}</span>
          </div>

          <div v-if="previewResult.effective_rule_order.length">
            <strong>最终匹配顺序预览：</strong>
            <ol class="preview-order-list">
              <li v-for="row in previewResult.effective_rule_order" :key="row.order">
                <StatusBadge :tone="row.source === 'custom' ? 'info' : row.source === 'system' ? 'neutral' : 'warning'">
                  {{ row.source === 'custom' ? '自定义' : row.source === 'system' ? '系统生成' : '默认出口' }}
                </StatusBadge>
                <span>{{ row.name }}：{{ row.condition }} → <strong>{{ row.action }}</strong></span>
              </li>
            </ol>
          </div>
        </div>
      </UiSection>

      <details class="advanced-details" data-testid="route-policy-advanced">
        <summary>高级视图（原始路由策略配置与技术字段）</summary>
        <div class="policy-stack" style="margin-top:10px">
          <FormField
            v-if="!needsAsnDatabase && !asnDatabase"
            v-slot="{ controlAttrs }"
            label="route.asn_database（可选 MMDB 路径）"
            name="policy-asn-db-adv"
            full
          >
            <UiInput v-model.trim="asnDatabase" v-bind="controlAttrs" placeholder="/var/lib/zerodenet/GeoLite2-ASN.mmdb" />
          </FormField>
          <pre class="raw-preview">{{ rawPolicyJson }}</pre>
        </div>
      </details>

      <div class="policy-footer">
        <UiButton variant="ghost" type="button" :disabled="saving || previewing" @click="load">重置</UiButton>
        <UiButton variant="secondary" type="button" :loading="previewing" :disabled="saving" data-testid="preview-node-policy" @click="runPreview">
          预览实际影响
        </UiButton>
        <UiButton type="button" :loading="saving" :disabled="previewing" data-testid="save-node-policy" @click="save">
          保存并发布到节点
        </UiButton>
      </div>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import {
  fetchNodeRoutePolicy,
  previewNodeRoutePolicy,
  updateNodeRoutePolicy,
  type RoutePolicyEffectiveSummary,
  type RoutePolicyPreviewResponse,
} from '../api/nodeDiagnostics'
import { normalizeApiErrorMessage } from '../utils/apiError'
import {
  ZERO_ROUTE_CONDITION_OPTIONS,
  conditionDependencyHint,
  conditionRequiresAsnDatabase,
  splitListInput,
  validateZeroRouteCondition,
  type NodeDNSDispatchRule,
  type NodeDNSServer,
  type NodeRoutePolicy,
  type NodeRouteRule,
  type ZeroRouteCondition,
  type ZeroRouteConditionType,
} from '../utils/zeroRoutePolicy'
import FormField from './FormField.vue'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import TransientFeedback from './TransientFeedback.vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import UiSection from './UiSection.vue'
import UiSelect from './UiSelect.vue'

interface EditableRouteRule {
  uid: number
  name: string
  conditionType: ZeroRouteConditionType
  composite?: ZeroRouteCondition
  valuesText: string
  scalarValue: string
  actionType: 'direct' | 'reject' | 'route'
  outbound: string
}

interface EditableDnsDispatchRule {
  uid: number
  name: string
  conditionType: ZeroRouteConditionType
  composite?: ZeroRouteCondition
  valuesText: string
  server: string
}

const props = defineProps<{ nodeId: number }>()
const emit = defineEmits<{ saved: []; 'open-management': [] }>()

const loading = ref(false)
const saving = ref(false)
const previewing = ref(false)
const error = ref('')
const message = ref('')
let nextUid = 1

const effectiveSummary = ref<RoutePolicyEffectiveSummary | null>(null)
const previewResult = ref<RoutePolicyPreviewResponse | null>(null)
const lastPresetSnapshot = ref<EditableRouteRule[] | null>(null)

const asnDatabase = ref('')
const routeRules = ref<EditableRouteRule[]>([])
const dnsServers = ref<{ uid: number; tag: string; type: 'udp' | 'system'; host: string; port: number }[]>([])
const defaultServer = ref('')
const dnsDispatchRules = ref<EditableDnsDispatchRule[]>([])

const systemInbounds = computed(() => effectiveSummary.value?.inbounds || [])
const availableOutbounds = computed(() => effectiveSummary.value?.available_outbounds || [])
const publishStatus = computed(() => effectiveSummary.value?.publish_status || null)
const publishStatusTone = computed(() => {
  switch (publishStatus.value?.state) {
    case 'applied': return 'success'
    case 'queued':
    case 'reconciling': return 'warning'
    case 'failed': return 'danger'
    default: return 'neutral'
  }
})
const serverOptions = computed(() => dnsServers.value.filter(s => s.tag).map(s => ({ label: s.tag, value: s.tag })))
const dnsSummaryText = computed(() => {
  if (!dnsServers.value.length) {
    return effectiveSummary.value?.dns_relation_note || '系统默认'
  }
  return `${dnsServers.value.length} 台（默认 ${defaultServer.value || '未选'}）· ${dnsDispatchRules.value.length} 条分流`
})

const needsAsnDatabase = computed(() => routeRules.value.some(rule => {
  if (rule.composite) return conditionRequiresAsnDatabase(rule.composite)
  return rule.conditionType === 'asn'
}))

let formRevision = 0
watch([asnDatabase, defaultServer, dnsServers, routeRules, dnsDispatchRules], () => {
  formRevision += 1
  previewResult.value = null
}, { deep: true })

const routeConditionSelectOptions = computed(() =>
  ZERO_ROUTE_CONDITION_OPTIONS.filter(opt => opt.value !== 'rule_set').map(opt => ({
    label: `[${opt.category}] ${opt.label}`,
    value: opt.value,
  })),
)
const dnsDispatchConditionOptions = computed(() =>
  ZERO_ROUTE_CONDITION_OPTIONS.filter(opt => opt.dnsDispatchAllowed && opt.value !== 'rule_set').map(opt => ({
    label: opt.label,
    value: opt.value,
  })),
)

function conditionMeta(type: ZeroRouteConditionType) {
  return ZERO_ROUTE_CONDITION_OPTIONS.find(opt => opt.value === type) || ZERO_ROUTE_CONDITION_OPTIONS[0]
}

function inboundDisplayName(tag: string) {
  const hit = systemInbounds.value.find(item => item.tag === tag)
  return hit ? `${hit.label}（${hit.listen}）` : tag
}

function ruleOutboundError(rule: EditableRouteRule): string {
  if (rule.actionType !== 'route') return ''
  const target = rule.outbound.trim()
  if (!target) return '请选择或填写目标代理出口。'
  if (availableOutbounds.value.length && !availableOutbounds.value.some(o => o.tag === target)) {
    return `出口 "${target}" 不在当前节点已加载的代理出口列表中，请确认后再发布。`
  }
  return ''
}

function addDnsServer() {
  dnsServers.value.push({ uid: nextUid++, tag: '', type: 'udp', host: '', port: 53 })
}

function addRouteRule() {
  previewResult.value = null
  routeRules.value.push({
    uid: nextUid++,
    name: '',
    conditionType: 'domain',
    valuesText: '',
    scalarValue: '4',
    actionType: 'direct',
    outbound: '',
  })
}

function applyPreset(kind: 'inbound_pool' | 'domain_direct' | 'reject_mac') {
  lastPresetSnapshot.value = routeRules.value.map(item => ({ ...item }))
  previewResult.value = null
  if (kind === 'inbound_pool') {
    const firstInbound = systemInbounds.value[0]?.tag || 'endpoint-1'
    const firstOutbound = availableOutbounds.value[0]?.tag || ''
    routeRules.value.push({
      uid: nextUid++,
      name: '示例：指定入口走代理池',
      conditionType: 'inbound',
      valuesText: firstInbound,
      scalarValue: '4',
      actionType: firstOutbound ? 'route' : 'direct',
      outbound: firstOutbound,
    })
  } else if (kind === 'domain_direct') {
    routeRules.value.push({
      uid: nextUid++,
      name: '示例：特定域名直连',
      conditionType: 'domain',
      valuesText: 'example.com, internal.corp',
      scalarValue: '4',
      actionType: 'direct',
      outbound: '',
    })
  } else {
    routeRules.value.push({
      uid: nextUid++,
      name: '示例：屏蔽指定局域网设备',
      conditionType: 'source_mac',
      valuesText: 'aa:bb:cc:dd:ee:ff',
      scalarValue: '4',
      actionType: 'reject',
      outbound: '',
    })
  }
}

function undoLastPreset() {
  if (!lastPresetSnapshot.value) return
  routeRules.value = lastPresetSnapshot.value
  lastPresetSnapshot.value = null
  previewResult.value = null
}

function moveRule(index: number, delta: -1 | 1) {
  const target = index + delta
  if (target < 0 || target >= routeRules.value.length) return
  const list = routeRules.value.slice()
  const [item] = list.splice(index, 1)
  list.splice(target, 0, item)
  routeRules.value = list
  previewResult.value = null
}

function removeRouteRule(index: number) {
  routeRules.value.splice(index, 1)
  previewResult.value = null
}

function addDnsDispatch() {
  previewResult.value = null
  dnsDispatchRules.value.push({
    uid: nextUid++,
    name: '',
    conditionType: 'domain',
    valuesText: '',
    server: defaultServer.value || serverOptions.value[0]?.value || '',
  })
}

function compositeCondition(cond: ZeroRouteCondition) {
  return ['all', 'any', 'not'].includes(cond.type) ? cond : undefined
}

function fromWireCondition(cond: ZeroRouteCondition): { type: ZeroRouteConditionType; valuesText: string; scalarValue: string } {
  const type = (cond?.type || 'domain') as ZeroRouteConditionType
  if (type === 'ip_version') {
    return { type, valuesText: '', scalarValue: cond.values?.length ? [...new Set(cond.values)].sort().join(',') : String(cond.value ?? 4) }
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
    return { type, values: scalarValue.split(',').map(Number) }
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

function buildRoutePolicyPayload(): { policy?: NodeRoutePolicy; validationError?: string } {
  const servers: Record<string, NodeDNSServer> = Object.create(null)
  for (let i = 0; i < dnsServers.value.length; i++) {
    const server = dnsServers.value[i]
    if (!server.tag || servers[server.tag]) {
      return { validationError: `DNS 服务器 #${i + 1} 的名称不能为空或重复。` }
    }
    if (server.type === 'udp' && (!server.host || !Number.isInteger(server.port) || server.port < 1 || server.port > 65535)) {
      return { validationError: `DNS 服务器 #${i + 1}（${server.tag}）必须填写有效 IP 与端口（1–65535）。` }
    }
    servers[server.tag] = server.type === 'system' ? { type: 'system' } : { type: 'udp', host: server.host, port: server.port }
  }
  if ((dnsServers.value.length || dnsDispatchRules.value.length) && !servers[defaultServer.value]) {
    return { validationError: '请先添加 DNS 服务器并选择默认服务器。' }
  }

  const compiledRules: NodeRouteRule[] = []
  for (let i = 0; i < routeRules.value.length; i++) {
    const item = routeRules.value[i]
    const cond = item.composite ?? toWireCondition(item.conditionType, item.valuesText, item.scalarValue)
    const condErr = validateZeroRouteCondition(cond, { nodePolicy: true })
    if (condErr) {
      return { validationError: `自定义规则 #${i + 1} 条件有误：${condErr}` }
    }
    if (conditionRequiresAsnDatabase(cond) && !asnDatabase.value.trim()) {
      return { validationError: `自定义规则 #${i + 1} 使用了 ASN 条件，请在下方填写节点上的 ASN 数据库文件路径。` }
    }
    if (item.actionType === 'route' && !item.outbound.trim()) {
      return { validationError: `自定义规则 #${i + 1} 选择指定代理出口时，必须选择或填写目标出口。` }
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
    if (!servers[item.server.trim()]) {
      return { validationError: `DNS 分流规则 #${i + 1} 引用了未定义的 DNS 服务器，请先在上方选择有效服务器。` }
    }
    const cond = item.composite ?? toWireCondition(item.conditionType, item.valuesText, '')
    const condErr = validateZeroRouteCondition(cond, { dnsDispatch: true, nodePolicy: true })
    if (condErr) {
      return { validationError: `DNS 分流规则 #${i + 1} 条件有误：${condErr}` }
    }
    compiledDispatch.push({
      ...(item.name ? { name: item.name } : {}),
      condition: cond,
      server: item.server.trim(),
    })
  }

  return {
    policy: {
      ...(asnDatabase.value ? { asn_database: asnDatabase.value } : {}),
      rules: compiledRules,
      ...(dnsServers.value.length ? { dns_servers: servers, dns_default_server: defaultServer.value } : {}),
      dns_dispatch: compiledDispatch,
    },
  }
}

const rawPolicyJson = computed(() => {
  const built = buildRoutePolicyPayload()
  if (built.policy) return JSON.stringify(built.policy, null, 2)
  return JSON.stringify({ pending_validation: built.validationError || '' }, null, 2)
})

async function load() {
  if (!props.nodeId) return
  loading.value = true
  error.value = ''
  message.value = ''
  previewResult.value = null
  lastPresetSnapshot.value = null
  try {
    const data = await fetchNodeRoutePolicy(props.nodeId)
    effectiveSummary.value = data.effective_summary || null
    const rp = data.route_policy || { rules: [], dns_dispatch: [] }
    asnDatabase.value = rp.asn_database || ''
    defaultServer.value = rp.dns_default_server ?? ''
    dnsServers.value = Object.entries(rp.dns_servers ?? {}).map(([tag, server]) => ({
      uid: nextUid++,
      tag,
      type: server.type,
      host: server.type === 'udp' ? server.host : '',
      port: server.type === 'udp' ? server.port ?? 53 : 53,
    }))
    routeRules.value = (rp.rules || []).map(rule => {
      const parsed = fromWireCondition(rule.condition)
      return {
        uid: nextUid++,
        name: rule.name || '',
        conditionType: parsed.type,
        composite: compositeCondition(rule.condition),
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
        composite: compositeCondition(item.condition),
        valuesText: parsed.valuesText,
        server: item.server || '',
      }
    })
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, '加载节点业务路由策略失败。')
  } finally {
    loading.value = false
  }
}

async function runPreview() {
  if (!props.nodeId || previewing.value) return
  error.value = ''
  message.value = ''
  const built = buildRoutePolicyPayload()
  if (built.validationError || !built.policy) {
    error.value = built.validationError || '路由策略校验失败。'
    return
  }
  previewing.value = true
  const revision = formRevision
  try {
    const result = await previewNodeRoutePolicy(props.nodeId, {
      route_policy: built.policy,
    })
    if (revision !== formRevision) {
      previewResult.value = null
      return
    }
    previewResult.value = result
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, '生成发布前影响预览失败。')
  } finally {
    previewing.value = false
  }
}

async function save() {
  if (!props.nodeId || saving.value) return
  error.value = ''
  message.value = ''
  const built = buildRoutePolicyPayload()
  if (built.validationError || !built.policy) {
    error.value = built.validationError || '路由策略校验失败。'
    return
  }
  saving.value = true
  try {
    // Strictly send ONLY route_policy so saving business routing NEVER overwrites control_link!
    const res = await updateNodeRoutePolicy(props.nodeId, {
      route_policy: built.policy,
    })
    if (res.effective_summary) effectiveSummary.value = res.effective_summary
    previewResult.value = null
    lastPresetSnapshot.value = null
    message.value = res.publish_queued
      ? '业务路由策略已保存并加入发布队列（未改动管理连接）。'
      : '业务路由策略已保存（节点未启用或暂未自动发布）。'
    emit('saved')
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, '保存节点业务路由策略失败。')
  } finally {
    saving.value = false
  }
}

watch(() => props.nodeId, () => { void load() }, { immediate: true })
</script>

<style scoped>
.node-policy-panel { display: grid; gap: 14px; }
.policy-context-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 12px;
  border: 1px dashed var(--line-dashed);
  border-radius: var(--radius-card);
  font-size: 12px;
}
.overview-badges { display: flex; flex-wrap: wrap; gap: 6px; align-items: center; }
.policy-stack { display: grid; gap: 12px; }
.summary-facts {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px 16px;
  margin: 0;
  padding-bottom: 10px;
  border-bottom: 1px dashed var(--line-subtle);
}
.summary-facts > div { display: grid; gap: 2px; min-width: 0; }
.summary-facts-wide { grid-column: 1 / -1; }
.summary-facts dt { font-size: 12px; color: var(--muted-foreground); }
.summary-facts dd { margin: 0; font-size: 13px; color: var(--foreground); font-weight: 500; }
.system-bindings { display: grid; gap: 6px; }
.sub-head { display: flex; align-items: baseline; justify-content: space-between; gap: 8px; font-size: 12px; }
.sub-head strong { font-size: 13px; font-weight: 600; color: var(--foreground); }
.binding-list { list-style: none; margin: 0; padding: 0; display: grid; }
.binding-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; padding: 8px 0; }
.binding-row + .binding-row { border-top: 1px dashed var(--line-subtle); }
.binding-main { display: grid; gap: 2px; min-width: 160px; }
.binding-title { font-weight: 500; font-size: 13px; color: var(--foreground); }
.binding-meta { font-size: 12px; color: var(--muted-foreground); }
.binding-exit { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; font-size: 12px; color: var(--foreground); }
.exit-arrow { color: var(--muted-foreground); }
.publish-bar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; padding-top: 8px; border-top: 1px dashed var(--line-subtle); font-size: 12px; }
.error-inline { color: var(--danger); font-size: 12px; }
.template-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 10px; }
.template-label { font-size: 12px; color: var(--muted-foreground); }
.template-actions { display: flex; flex-wrap: wrap; gap: 4px; }
.policy-empty-row {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 10px;
  padding: 12px 14px;
  border: 1px dashed var(--line-subtle);
  border-radius: 8px;
  font-size: 12px;
}
.policy-empty-row strong { font-size: 13px; font-weight: 500; color: var(--foreground); }
.rule-list { display: grid; gap: 10px; }
.rule-card { display: grid; gap: 10px; padding: 12px 14px; border: 1px dashed var(--line-dashed); border-radius: var(--radius-card); background: var(--card); }
.rule-card-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
.rule-card-title { display: flex; align-items: center; gap: 8px; flex: 1; min-width: 180px; }
.rule-card-actions { display: flex; align-items: center; gap: 4px; }
.rule-index { font-size: 12px; font-weight: 600; color: var(--muted-foreground); white-space: nowrap; }
.rule-flow-grid { display: grid; gap: 10px; }
.rule-step { display: grid; gap: 8px; padding: 10px 12px; border-radius: 8px; border: 1px dashed var(--line-subtle); background: var(--surface-subtle); }
.step-badge { font-size: 12px; font-weight: 600; color: var(--muted-foreground); }
.input-with-picker { display: grid; gap: 6px; }
.condition-hint { margin: 0; font-size: 12px; color: var(--muted-foreground); }
.composite-condition { display: block; white-space: pre-wrap; overflow-wrap: anywhere; }
.section-inline-actions { display: flex; flex-wrap: wrap; gap: 6px; }
.preview-errors { padding: 10px 12px; border-radius: 8px; border: 1px solid var(--danger); font-size: 13px; }
.preview-errors ul, .preview-list, .preview-order-list { margin: 6px 0 0; padding-left: 18px; display: grid; gap: 4px; font-size: 13px; }
.preview-order-list { list-style: none; padding-left: 0; }
.preview-order-list li { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.impact-line { display: flex; flex-wrap: wrap; gap: 8px; font-size: 12px; color: var(--muted-foreground); }
.advanced-details { padding: 10px 12px; border: 1px dashed var(--line-dashed); border-radius: 8px; }
.advanced-details summary { cursor: pointer; font-size: 12px; font-weight: 500; color: var(--muted-foreground); }
.raw-preview { margin: 0; padding: 10px; border-radius: 6px; background: var(--surface-soft); font-size: 12px; overflow: auto; max-height: 240px; }
.policy-footer { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
</style>
