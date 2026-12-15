<template>
  <ModalDialog
    :open="open"
    title="运行诊断"
    :description="nodeName ? `${nodeName} · 检查 Zero 协议服务与远程路由命中` : '检查 Zero 协议服务与远程路由命中'"
    size="lg"
    :busy="loading || traceLoading"
    fixed-body
    @close="emit('close')"
  >
    <div class="diagnostic-stack">
      <UiTabs
        v-model="activeTab"
        label="诊断模式"
        :items="[
          { value: 'status', label: '服务状态' },
          { value: 'trace', label: '路由诊断 (trace_route)' },
        ]"
      />

      <template v-if="activeTab === 'status'">
        <PageAlert v-if="error" tone="danger" title="运行诊断失败">{{ error }}</PageAlert>
        <PageAlert v-if="!canDiagnose" tone="warning" title="需要已验证的 SSH 或在线的 Zero 控制面">先完成节点 SSH 验证，或待节点建立 Zero 反向控制通道 / Connector 上报后再运行诊断。</PageAlert>

        <div v-if="loading" class="diagnostic-loading">
          <UiIcon name="activity" />
          <div><strong>正在检查运行状态</strong><span>确认控制通道、Zero 和 ZBoard 当前分配到该节点的协议服务。</span></div>
        </div>

        <template v-else-if="snapshot">
          <section class="diagnostic-summary">
            <div>
              <StatusBadge :tone="statusTone(snapshot.status)" :icon="snapshot.status === 'healthy' ? 'check' : 'alert'">
                {{ statusLabel(snapshot.status) }}
              </StatusBadge>
              <strong>{{ snapshot.status === 'healthy' ? '当前已分配服务运行正常' : '发现需要检查的服务状态' }}</strong>
              <span v-if="snapshot.source === 'control_link'" class="muted">诊断来源：Zero 反向控制通道（实时免 SSH）</span>
              <span v-else-if="snapshot.source === 'connector'" class="muted">诊断来源：Zero 事件遥测（免 SSH）</span>
            </div>
            <UiButton variant="secondary" size="sm" type="button" :disabled="!canDiagnose" @click="run">
              <UiIcon name="refresh" />重新诊断
            </UiButton>
          </section>

          <section class="diagnostic-facts" aria-label="节点运行状态">
            <div><span>SSH</span><StatusBadge :tone="statusTone(snapshot.checks.ssh)" :icon="snapshot.checks.ssh === 'healthy' ? 'check' : snapshot.checks.ssh === 'skipped' ? 'minus' : 'alert'">{{ statusLabel(snapshot.checks.ssh) }}</StatusBadge></div>
            <div><span>Zero</span><StatusBadge :tone="statusTone(snapshot.checks.zero)" :icon="snapshot.checks.zero === 'healthy' ? 'check' : 'alert'">{{ statusLabel(snapshot.checks.zero) }}</StatusBadge></div>
          </section>

          <section v-if="snapshot.control_link" class="diagnostic-section">
            <header><div><strong>反向控制链路遥测（HealthSnapshot.control_link）</strong></div></header>
            <dl class="trace-facts">
              <div><dt>阶段</dt><dd>{{ snapshot.control_link.phase || '—' }}</dd></div>
              <div><dt>协议 / URL</dt><dd class="mono">{{ snapshot.control_link.active_scheme || '—' }} · {{ snapshot.control_link.connected_url || '—' }}</dd></div>
              <div><dt>建连成功 / 尝试</dt><dd>{{ snapshot.control_link.successful_connects }} / {{ snapshot.control_link.connect_attempts }}</dd></div>
              <div><dt>断连 / 连续失败</dt><dd>{{ snapshot.control_link.disconnects }} / {{ snapshot.control_link.consecutive_failures }}</dd></div>
            </dl>
          </section>

          <section class="diagnostic-section">
            <header><div><strong>协议服务</strong><span>只检查 ZBoard 当前启用并分配到该节点的协议，不展示主机端口或其他宿主机信息。</span></div></header>
            <DataTable v-if="snapshot.protocols.length" caption="当前分配协议的运行状态" :row-count="snapshot.protocols.length" :min-width="520">
              <thead><tr><th class="table-primary-column">服务</th><th>协议</th><th>状态</th><th data-column-priority="2">说明</th></tr></thead>
              <tbody>
                <tr v-for="protocol in snapshot.protocols" :key="`${protocol.name}-${protocol.protocol}`">
                  <td class="table-primary-column"><strong>{{ protocol.name || protocolLabel(protocol.protocol) }}</strong></td>
                  <td>{{ protocolLabel(protocol.protocol) }}</td>
                  <td><StatusBadge :tone="statusTone(protocol.status)" :icon="protocol.status === 'healthy' ? 'check' : 'alert'">{{ statusLabel(protocol.status) }}</StatusBadge></td>
                  <td data-column-priority="2"><TableText :value="protocol.status === 'healthy' ? '运行正常' : reasonLabel(protocol.reason)" /></td>
                </tr>
              </tbody>
            </DataTable>
            <EmptyState v-else icon="activity" title="没有需要诊断的协议服务" description="当前节点没有启用的协议分配。" />
          </section>
        </template>

        <EmptyState v-else-if="canDiagnose && !error" icon="activity" title="尚未运行诊断" description="检查当前分配到该节点的 Zero 协议服务状态。">
          <template #actions><UiButton type="button" @click="run"><UiIcon name="activity" />运行诊断</UiButton></template>
        </EmptyState>
      </template>

      <template v-else>
        <PageAlert v-if="!canDiagnose" tone="warning" title="需要反向控制通道或已验证的 SSH">路由诊断需要通过反向控制通道或 SSH 控制套接字调用 Zero <code>diagnostics.trace_route</code>。</PageAlert>

        <form ref="traceRoot" id="trace-route-form" class="form-grid" novalidate @submit.prevent="runTrace">
          <PageAlert v-if="traceErrors.formError.value" class="field-full" tone="danger" title="路由诊断失败">{{ traceErrors.formError.value }}</PageAlert>
          <FormField v-slot="{ controlAttrs }" label="目标域名 / 主机（host）" name="trace-host" :error="traceErrors.fields.host">
            <UiInput v-model.trim="traceForm.host" v-bind="controlAttrs" placeholder="api.example.com" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="目标端口（port）" name="trace-port" :error="traceErrors.fields.port">
            <UiInput v-model.trim="traceForm.port" v-bind="controlAttrs" type="number" min="1" max="65535" placeholder="443" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="网络协议（network）" name="trace-network" :error="traceErrors.fields.network">
            <UiSelect v-model="traceForm.network" v-bind="controlAttrs" :options="[{ label: 'TCP', value: 'tcp' }, { label: 'UDP', value: 'udp' }]" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="入站标签（inbound）" name="trace-inbound" :error="traceErrors.fields.inbound">
            <UiInput v-model.trim="traceForm.inbound" v-bind="controlAttrs" placeholder="endpoint-1" />
          </FormField>

          <details class="field-full trace-optional" open>
            <summary>可选测试条件（SNI / 来源 MAC / 进程 / 零信任主体 / 解析 IP）</summary>
            <div class="form-grid" style="margin-top:10px">
              <FormField v-slot="{ controlAttrs }" label="SNI（sni）" name="trace-sni" :error="traceErrors.fields.sni">
                <UiInput v-model.trim="traceForm.sni" v-bind="controlAttrs" placeholder="payments.prod.internal" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="应用协议（app_protocol）" name="trace-app-protocol" :error="traceErrors.fields.app_protocol">
                <UiInput v-model.trim="traceForm.app_protocol" v-bind="controlAttrs" placeholder="tls / http / quic" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="来源 IP（source_ip）" name="trace-source-ip" :error="traceErrors.fields.source_ip">
                <UiInput v-model.trim="traceForm.source_ip" v-bind="controlAttrs" placeholder="192.168.1.50" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="来源端口（source_port）" name="trace-source-port" :error="traceErrors.fields.source_port">
                <UiInput v-model.trim="traceForm.source_port" v-bind="controlAttrs" type="number" min="1" max="65535" placeholder="54321" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="来源 MAC（source_mac）" name="trace-source-mac" :error="traceErrors.fields.source_mac">
                <UiInput v-model.trim="traceForm.source_mac" v-bind="controlAttrs" placeholder="aa:bb:cc:dd:ee:ff" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="已解析 IP（resolved_ips）" name="trace-resolved-ips" :error="traceErrors.fields.resolved_ips" hint="多个 IP 用逗号分隔。">
                <UiInput v-model.trim="traceForm.resolved_ips" v-bind="controlAttrs" placeholder="1.1.1.1, 2606:4700::1111" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="进程名称（process_name）" name="trace-process-name" :error="traceErrors.fields.process_name">
                <UiInput v-model.trim="traceForm.process_name" v-bind="controlAttrs" placeholder="curl" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="进程路径（process_path）" name="trace-process-path" :error="traceErrors.fields.process_path">
                <UiInput v-model.trim="traceForm.process_path" v-bind="controlAttrs" placeholder="/usr/bin/curl" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="进程 UID（process_uid）" name="trace-process-uid" :error="traceErrors.fields.process_uid">
                <UiInput v-model.trim="traceForm.process_uid" v-bind="controlAttrs" type="number" min="0" placeholder="1000" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="用户（user）" name="trace-user" :error="traceErrors.fields.user">
                <UiInput v-model.trim="traceForm.user" v-bind="controlAttrs" placeholder="alice" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="零信任主体（principal）" name="trace-principal" :error="traceErrors.fields.principal" full>
                <UiInput v-model.trim="traceForm.principal" v-bind="controlAttrs" placeholder="spiffe://prod.internal/ns/payments/sa/api" />
              </FormField>
            </div>
          </details>
        </form>

        <section v-if="traceResponse" class="diagnostic-section" data-testid="trace-route-result">
          <header>
            <div>
              <strong>路由诊断结果</strong>
              <span class="muted">执行通道：{{ traceResponse.source === 'control_link' ? '反向控制通道' : 'SSH 控制套接字' }}</span>
            </div>
            <StatusBadge tone="info">模式：{{ traceResponse.result.route_mode || '未知' }}</StatusBadge>
          </header>
          <dl class="trace-facts">
            <div><dt>路由模式（route_mode）</dt><dd class="mono">{{ traceResponse.result.route_mode || '—' }}</dd></div>
            <div><dt>命中动作 / 出站</dt><dd class="mono">{{ traceResponse.result.action || '—' }}<template v-if="traceResponse.result.outbound"> → {{ traceResponse.result.outbound }}</template></dd></div>
            <div><dt>是否命中 Bypass</dt><dd>{{ traceResponse.result.bypassed === true ? '是' : traceResponse.result.bypassed === false ? '否' : '—' }}</dd></div>
            <div><dt>命中规则索引</dt><dd>{{ traceResponse.result.matched_rule_index ?? '默认/未命中规则' }}</dd></div>
          </dl>
          <OutputBlock v-if="traceResponse.result.raw" :value="JSON.stringify(traceResponse.result.raw, null, 2)" label="原始诊断结果 JSON" :max-length="4000" />
        </section>
      </template>
    </div>

    <template #footer="{ requestClose }">
      <UiButton variant="secondary" type="button" :disabled="loading || traceLoading" @click="requestClose">关闭</UiButton>
      <UiButton v-if="activeTab === 'status'" type="button" :loading="loading" :disabled="!canDiagnose" @click="run"><UiIcon name="refresh" />{{ snapshot ? '重新诊断' : '运行诊断' }}</UiButton>
      <UiButton v-else form="trace-route-form" type="submit" :loading="traceLoading" :disabled="!canDiagnose" data-testid="submit-trace-route"><UiIcon name="search" />执行路由诊断</UiButton>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { useFormErrors } from '../composables/useFormState'
import TableText from './TableText.vue'
import { computed, reactive, ref, watch } from 'vue'
import {
  runNodeDiagnostics,
  runNodeTraceRoute,
  type NodeDiagnosticReason,
  type NodeDiagnosticSnapshot,
  type NodeDiagnosticStatus,
  type TraceRouteParams,
  type TraceRouteResponse,
} from '../api/nodeDiagnostics'
import { normalizeApiErrorMessage } from '../utils/apiError'
import { splitListInput } from '../utils/zeroRoutePolicy'
import DataTable from './DataTable.vue'
import EmptyState from './EmptyState.vue'
import FormField from './FormField.vue'
import ModalDialog from './ModalDialog.vue'
import OutputBlock from './OutputBlock.vue'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import UiSelect from './UiSelect.vue'
import UiTabs from './UiTabs.vue'

const props = defineProps<{
  open: boolean
  nodeId: number
  nodeName?: string
  sshReady: boolean
  controlReady?: boolean
}>()
const emit = defineEmits<{ close: [] }>()
const canDiagnose = computed(() => Boolean(props.sshReady || props.controlReady))
const activeTab = ref<'status' | 'trace'>('status')
const loading = ref(false)
const error = ref('')
const snapshot = ref<NodeDiagnosticSnapshot | null>(null)
let requestSequence = 0

const traceLoading = ref(false)
const traceErrors = useFormErrors()
const traceRoot = ref<HTMLFormElement | null>(null)
let traceSequence = 0
const traceResponse = ref<TraceRouteResponse | null>(null)
const traceForm = reactive({
  host: '',
  port: '443',
  network: 'tcp' as 'tcp' | 'udp',
  inbound: '',
  sni: '',
  source_ip: '',
  source_port: '',
  source_mac: '',
  app_protocol: '',
  process_name: '',
  process_path: '',
  process_uid: '',
  user: '',
  principal: '',
  resolved_ips: '',
})

for (const key of Object.keys(traceForm) as (keyof typeof traceForm)[]) {
  watch(() => traceForm[key], () => {
    traceErrors.clear(key)
    if (key === 'sni') traceErrors.clear('host')
    traceResponse.value = null
    traceSequence++
    traceLoading.value = false
  })
}

watch(() => [props.open, props.nodeId] as const, ([open, nodeId], previous) => {
  traceSequence++
  traceLoading.value = false
  if (!open || !nodeId) return
  if (!previous || !previous[0] || previous[1] !== nodeId) {
    activeTab.value = 'status'
    snapshot.value = null
    error.value = ''
    traceResponse.value = null
    traceErrors.clear()
    if (canDiagnose.value) void run()
  }
}, { immediate: true })

async function run() {
  if (!props.nodeId || !canDiagnose.value || loading.value) return
  const sequence = ++requestSequence
  loading.value = true
  error.value = ''
  try {
    const result = await runNodeDiagnostics(props.nodeId)
    if (sequence === requestSequence) snapshot.value = result
  } catch (cause: any) {
    if (sequence === requestSequence) error.value = normalizeApiErrorMessage(cause, '节点运行诊断失败，请确认 SSH 和 Zero 服务。')
  } finally {
    if (sequence === requestSequence) loading.value = false
  }
}

async function runTrace() {
  if (!props.nodeId || !canDiagnose.value || traceLoading.value) return
  const sequence = ++traceSequence
  traceResponse.value = null
  const problems: Record<string, string> = {}
  if (!traceForm.host.trim() && !traceForm.sni.trim()) {
    problems.host = '请填写目标主机或 SNI。'
  }
  for (const key of ['port', 'source_port', 'process_uid'] as const) {
    const raw = traceForm[key].trim()
    const min = key === 'process_uid' ? 0 : 1
    const max = key === 'process_uid' ? 4294967295 : 65535
    if (raw && (!/^\d+$/.test(raw) || Number(raw) < min || Number(raw) > max)) {
      problems[key] = `请输入 ${min} 到 ${max} 之间的整数。`
    }
  }
  if (!await traceErrors.applyValidation(problems, traceRoot) || sequence !== traceSequence) return
  const params: TraceRouteParams = {}
  if (traceForm.host.trim()) params.host = traceForm.host.trim()
  if (traceForm.port.trim()) params.port = Number(traceForm.port)
  if (traceForm.network) params.network = traceForm.network
  if (traceForm.inbound.trim()) params.inbound = traceForm.inbound.trim()
  if (traceForm.sni.trim()) params.sni = traceForm.sni.trim()
  if (traceForm.source_ip.trim()) params.source_ip = traceForm.source_ip.trim()
  if (traceForm.source_port.trim()) params.source_port = Number(traceForm.source_port)
  if (traceForm.source_mac.trim()) params.source_mac = traceForm.source_mac.trim()
  if (traceForm.app_protocol.trim()) params.app_protocol = traceForm.app_protocol.trim()
  if (traceForm.process_name.trim()) params.process_name = traceForm.process_name.trim()
  if (traceForm.process_path.trim()) params.process_path = traceForm.process_path.trim()
  if (traceForm.process_uid.trim()) params.process_uid = Number(traceForm.process_uid)
  if (traceForm.user.trim()) params.user = traceForm.user.trim()
  if (traceForm.principal.trim()) params.principal = traceForm.principal.trim()
  const resolved = splitListInput(traceForm.resolved_ips)
  if (resolved.length) params.resolved_ips = resolved

  traceLoading.value = true
  try {
    const result = await runNodeTraceRoute(props.nodeId, params)
    if (sequence === traceSequence) traceResponse.value = result
  } catch (cause: any) {
    if (sequence === traceSequence) await traceErrors.applyApiError(cause, '远程路由诊断失败，请检查参数或节点控制通道状态。', traceRoot)
  } finally {
    if (sequence === traceSequence) traceLoading.value = false
  }
}

function statusLabel(value: NodeDiagnosticStatus) {
  if (value === 'skipped') return '免 SSH 跳过'
  return value === 'healthy' ? '正常' : '异常'
}

function statusTone(value: NodeDiagnosticStatus): 'success' | 'danger' | 'neutral' {
  if (value === 'skipped') return 'neutral'
  return value === 'healthy' ? 'success' : 'danger'
}

function protocolLabel(value: string) {
  const labels: Record<string, string> = {
    shadowsocks: 'Shadowsocks',
    hysteria2: 'Hysteria2',
    anytls: 'AnyTLS',
    tuic: 'TUIC v5',
    trojan: 'Trojan',
    vless: 'VLESS',
    vmess: 'VMess',
    mieru: 'Mieru',
  }
  return labels[value?.toLowerCase()] || value || '未知协议'
}

function reasonLabel(reason?: NodeDiagnosticReason) {
  switch (reason) {
    case 'ssh_unavailable': return 'SSH 通道不可用'
    case 'zero_unavailable': return 'Zero 服务不可用'
    case 'listener_unavailable': return '服务监听异常'
    case 'publish_pending': return '等待配置下发完成'
    case 'config_invalid': return '服务配置异常'
    case 'not_checked': return '未完成检查'
    default: return '运行状态异常'
  }
}
</script>

<style scoped>
.diagnostic-stack{display:grid;gap:14px;min-width:0}
.diagnostic-loading{min-height:150px;display:flex;align-items:center;justify-content:center;gap:12px;color:var(--muted)}
.diagnostic-loading>.ui-icon{width:26px;height:26px;color:var(--primary)}
.diagnostic-loading>div{display:grid;gap:4px}.diagnostic-loading strong{color:var(--text-strong);font-size:12px}.diagnostic-loading span{max-width:520px;font-size: 12px;line-height:1.55}
.diagnostic-summary{display:flex;align-items:flex-start;justify-content:space-between;gap:14px;padding:13px;border:1px solid var(--line);border-radius:10px;background:var(--surface-soft)}
.diagnostic-summary>div{display:grid;justify-items:start;gap:6px}.diagnostic-summary strong{color:var(--text-strong);font-size:12px}
.diagnostic-facts{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px}
.diagnostic-facts>div{display:flex;align-items:center;justify-content:space-between;gap:10px;padding:11px;border:1px solid var(--line);border-radius:9px;background:var(--surface)}
.diagnostic-facts span{color:var(--muted);font-size: 12px}
.diagnostic-section{display:grid;gap:10px}.diagnostic-section>header{display:flex;align-items:flex-start;justify-content:space-between;gap:10px;padding-bottom:8px;border-bottom:1px solid var(--line)}
.diagnostic-section>header>div{display:grid;gap:3px}.diagnostic-section>header strong{color:var(--text-strong);font-size:11px}.diagnostic-section>header span{color:var(--muted);font-size: 12px;line-height:1.5}
.trace-optional{padding:10px 12px;border:1px solid var(--line);border-radius:9px;background:var(--surface-soft)}
.trace-optional summary{cursor:pointer;font-size:12px;font-weight:600;color:var(--text-strong)}
.trace-facts{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px;margin:0}
.trace-facts>div{display:grid;gap:2px;padding:9px 11px;border:1px solid var(--line);border-radius:8px;background:var(--surface)}
.trace-facts dt{font-size:11px;color:var(--muted)}.trace-facts dd{margin:0;font-size:12px;color:var(--text-strong);word-break:break-all}
@media(max-width:640px){.diagnostic-summary{align-items:stretch;flex-direction:column}.diagnostic-facts,.trace-facts{grid-template-columns:1fr}}
</style>
