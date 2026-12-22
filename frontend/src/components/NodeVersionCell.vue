<template>
  <div class="node-version-cell">
    <InfoPopover v-if="anomaly" :label="`${node.name} 内核异常详情`">
      <template #trigger="{ triggerProps }">
        <button
          type="button"
          class="kernel-anomaly-pill"
          :class="`is-${anomaly.tone}`"
          :aria-label="`内核状态：${anomaly.shortLabel}，查看详情`"
          v-bind="triggerProps"
        >
          <UiIcon :name="anomaly.icon" />
          <span>{{ anomaly.shortLabel }}</span>
        </button>
      </template>
      <template #default="{ close }">
        <div class="version-popover">
          <header class="version-popover-header">
            <strong>{{ anomaly.headline }}</strong>
            <StatusBadge :tone="anomaly.tone">{{ anomaly.shortLabel }}</StatusBadge>
          </header>
          <dl class="version-facts">
            <div><dt>当前 / 失败阶段</dt><dd>{{ anomaly.phaseLabel }}</dd></div>
            <div><dt>发生 / 检测时间</dt><dd class="mono">{{ anomaly.occurredText }}</dd></div>
            <div v-if="installedVersion"><dt>已安装版本</dt><dd class="mono">{{ installedVersion }}</dd></div>
            <div v-if="runningVersion"><dt>实际运行版本</dt><dd class="mono">{{ runningVersion }}</dd></div>
            <div v-if="desiredVersion"><dt>目标版本</dt><dd class="mono">{{ desiredVersion }}</dd></div>
          </dl>
          <div class="anomaly-block">
            <span class="anomaly-label">原因说明</span>
            <p class="anomaly-reason">{{ anomaly.reason }}</p>
          </div>
          <div class="anomaly-block">
            <span class="anomaly-label">业务影响</span>
            <p>{{ anomaly.impact }}</p>
          </div>
          <div class="anomaly-block">
            <span class="anomaly-label">下一步</span>
            <p>{{ anomaly.nextStep }}</p>
          </div>
          <div class="version-popover-actions">
            <UiButton variant="secondary" size="sm" type="button" @click="close(); $emit('openKernel')">前往内核处理</UiButton>
            <UiButton v-if="canDiagnose" variant="ghost" size="sm" type="button" @click="close(); $emit('openDiagnostics')">快速诊断</UiButton>
            <UiButton as-child variant="ghost" size="sm">
              <RouterLink :to="operationLogTo" @click="close()">查看操作记录</RouterLink>
            </UiButton>
          </div>
        </div>
      </template>
    </InfoPopover>

    <InfoPopover v-if="hasAnyVersion" :label="`${node.name} 完整内核版本信息`">
      <template #trigger="{ triggerProps }">
        <button
          type="button"
          class="kernel-version-trigger"
          :aria-label="`内核版本 ${primaryFullVersion}，查看完整构建号`"
          v-bind="triggerProps"
        >
          <span class="mono kernel-version-compact">{{ compactVersionLabel }}</span>
          <span v-if="compactBuildTag" class="mono kernel-build-chip">{{ compactBuildTag }}</span>
        </button>
      </template>
      <template #default="{ close }">
        <div class="version-popover">
          <header class="version-popover-header">
            <strong>内核版本核对</strong>
            <span v-if="node.kernel_impl" class="mono version-impl">{{ node.kernel_impl }}</span>
          </header>
          <dl class="version-facts">
            <div>
              <dt>实际运行</dt>
              <dd :class="runningVersion ? 'mono' : 'version-unknown'">
                {{ runningVersion || '未知（暂无实时运行证据）' }}
                <small v-if="runningSourceNote" class="version-source">{{ runningSourceNote }}</small>
              </dd>
            </div>
            <div>
              <dt>已安装</dt>
              <dd :class="installedVersion ? 'mono' : 'version-unknown'">
                {{ installedVersion || '未知（尚未检测到已安装版本）' }}
              </dd>
            </div>
            <div>
              <dt>目标版本</dt>
              <dd :class="desiredVersion ? 'mono' : 'version-unknown'">
                {{ desiredVersion || '未设定' }}
              </dd>
            </div>
          </dl>
          <div class="version-popover-actions">
            <UiButton variant="secondary" size="sm" type="button" @click="copyFullVersion">
              <UiIcon :name="copied ? 'check' : 'copy'" />{{ copied ? '已复制完整版本' : '复制完整构建号' }}
            </UiButton>
            <UiButton
              v-if="primaryFullVersion"
              variant="ghost"
              size="sm"
              type="button"
              @click="close(); $emit('filterVersion', primaryFullVersion)"
            >
              按此构建筛选
            </UiButton>
          </div>
          <span v-if="copyStatus" role="status" class="version-copy-status">{{ copyStatus }}</span>
        </div>
      </template>
    </InfoPopover>
    <span v-else-if="!anomaly" class="muted">未知</span>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink, type RouteLocationRaw } from 'vue-router'
import type { AdminNodeListItem } from '../api/client'
import { formatExactDateTime } from '../utils/format'
import {
  compactZeroBuildTag,
  compactZeroVersion,
  normalizeFullZeroVersion,
  sanitizeKernelError,
} from '../utils/zeroVersion'
import StatusBadge from './StatusBadge.vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import InfoPopover from './ui/InfoPopover.vue'

const props = defineProps<{
  node: AdminNodeListItem
  operationLogTo: RouteLocationRaw
}>()

defineEmits<{
  filterVersion: [version: string]
  openKernel: []
  openDiagnostics: []
}>()

const copied = ref(false)
const copyStatus = ref('')

const installedVersion = computed(() => normalizeFullZeroVersion(props.node.kernel_state?.installed_version))
const desiredVersion = computed(() => normalizeFullZeroVersion(props.node.kernel_state?.desired_version))

const runningInfo = computed(() => {
  if (props.node.control_link_online && props.node.control_link_version) {
    return {
      version: normalizeFullZeroVersion(props.node.control_link_version),
      source: '反向控制实时上报',
    }
  }
  if (props.node.connector_online && props.node.version) {
    return {
      version: normalizeFullZeroVersion(props.node.version),
      source: '节点心跳上报',
    }
  }
  if (props.node.kernel_state?.service_status === 'active' && props.node.kernel_state?.installed_version && props.node.kernel_state?.last_detected_at) {
    return {
      version: normalizeFullZeroVersion(props.node.kernel_state.installed_version),
      source: '最近一次检测确认运行',
    }
  }
  return { version: '', source: '' }
})

const runningVersion = computed(() => runningInfo.value.version)
const runningSourceNote = computed(() => runningInfo.value.source)

const primaryFullVersion = computed(
  () => runningVersion.value || installedVersion.value || desiredVersion.value || '',
)
const hasAnyVersion = computed(() => Boolean(primaryFullVersion.value))
const compactVersionLabel = computed(() => compactZeroVersion(primaryFullVersion.value) || primaryFullVersion.value)
const compactBuildTag = computed(() => compactZeroBuildTag(primaryFullVersion.value))

watch(primaryFullVersion, () => {
  copied.value = false
  copyStatus.value = ''
})

async function copyFullVersion() {
  const value = primaryFullVersion.value
  if (!value) return
  try {
    await navigator.clipboard.writeText(value)
    copied.value = true
    copyStatus.value = `已复制 ${value}`
  } catch {
    copied.value = false
    copyStatus.value = '复制失败，请手动选中上方完整构建号复制。'
  }
}

const canDiagnose = computed(() =>
  Boolean(props.node.ssh_verified_at || props.node.connector_online || props.node.control_link_online),
)

const phaseLabels: Record<string, string> = {
  idle: '空闲',
  queued: '排队中',
  detecting: '环境检测',
  resolving_release: '解析发布版本',
  preparing_connector_credential: '准备连接凭证',
  downloading: '下载与校验制品',
  staging: '暂存并切换二进制',
  notifying_maintenance: '下发维护通知',
  maintenance_accepted: '节点已接收任务',
  maintenance_running: '节点执行升级中',
  awaiting_verification: '等待新连接健康验收',
  outcome_unknown: '维护结果待核对',
  verifying: '健康验收',
  waiting_connector_event: '等待节点事件',
  waiting_heartbeat: '等待心跳确认',
  completed: '已完成',
  rolled_back: '已自动回滚到旧版本',
  rollback_failed: '自动回滚未确认',
  awaiting_configuration: '等待配置核对',
  configuration_deferred: '配置待适配',
}

interface AnomalyInfo {
  shortLabel: string
  headline: string
  tone: 'warning' | 'danger' | 'neutral'
  icon: 'alert' | 'clock' | 'minus'
  phaseLabel: string
  occurredText: string
  reason: string
  impact: string
  nextStep: string
}

const anomaly = computed<AnomalyInfo | null>(() => {
  const state = props.node.kernel_state
  const status = state?.status || (props.node.control_link_online ? 'healthy' : 'unknown')
  if (status === 'healthy') return null

  const phase = state?.phase || 'idle'
  const phaseLabel = phaseLabels[phase] || phase
  const occurredAt = state?.updated_at || state?.last_detected_at || null
  const occurredText = occurredAt ? formatExactDateTime(occurredAt) : '未知（尚未产生检测记录）'
  const sanitizedError = sanitizeKernelError(state?.last_error)
  const stillRunningOld = Boolean(
    props.node.control_link_online ||
    props.node.connector_online ||
    state?.service_status === 'active',
  )

  if (status === 'rollback_failed') {
    return {
      shortLabel: '回滚未确认',
      headline: '自动回滚未确认，已暂停维护',
      tone: 'danger',
      icon: 'alert',
      phaseLabel,
      occurredText,
      reason: sanitizedError || '升级失败且自动回滚未能确认恢复健康，已锁定该节点的后续维护操作。',
      impact: stillRunningOld ? '节点可能仍处于不稳定或降级状态，新升级与配置发布已暂停。' : '当前服务可能不可用，且新的升级与配置下发已暂停。',
      nextStep: '请登录宿主机确认 Zero 运行状态并执行 sudo zboard-zero-manage repair-confirm，再在内核页点击「确认已修复并复检」。',
    }
  }

  if (phase === 'outcome_unknown') {
    return {
      shortLabel: '维护待核对',
      headline: '上次维护结果待核对',
      tone: 'warning',
      icon: 'clock',
      phaseLabel,
      occurredText,
      reason: sanitizedError || '维护通知确认或验收连接中断，尚缺最终执行回执。',
      impact: stillRunningOld ? '节点当前仍有连接活动，但在核对完成前不会重复派发新任务。' : '无法确认当前服务是否已恢复，后续维护已暂停。',
      nextStep: '进入「内核」分区点击「核对维护结果」，按原操作号复核宿主机实际状态。',
    }
  }

  if (status === 'failed') {
    if (stillRunningOld) {
      return {
        shortLabel: '升级失败·旧版运行',
        headline: '上次升级失败，旧版本仍运行',
        tone: 'warning',
        icon: 'alert',
        phaseLabel,
        occurredText,
        reason: sanitizedError || '目标版本切换或验收未通过，已保留或回退至旧版本继续运行。',
        impact: '旧版本内核仍在正常承载流量，当前业务未中断，但目标版本尚未生效。',
        nextStep: '查看脱敏错误与操作记录排查原因后，可在「内核」分区重试升级或检查下载源连通性。',
      }
    }
    return {
      shortLabel: '当前服务不可用',
      headline: '内核操作失败，当前服务不可用',
      tone: 'danger',
      icon: 'alert',
      phaseLabel,
      occurredText,
      reason: sanitizedError || '安装或升级失败，且未检测到运行中的 Zero 服务。',
      impact: '该节点当前无法正常承载协议流量，需要尽快恢复。',
      nextStep: props.node.ssh_verified_at
        ? '请前往「内核」分区执行修复/回滚，或运行快速诊断。'
        : '当前未验证 SSH 且反向控制离线，请在宿主机运行 sudo zboard-zero-manage start 或重新验证 SSH 后修复。',
    }
  }

  if (status === 'degraded') {
    const down = state?.service_status === 'inactive' || state?.service_status === 'failed'
    return {
      shortLabel: down ? '当前服务不可用' : '运行异常',
      headline: down ? '当前服务不可用' : 'Zero 内核运行异常',
      tone: 'danger',
      icon: 'alert',
      phaseLabel,
      occurredText,
      reason: sanitizedError || (down ? '检测到 Zero 服务已停止或启动失败。' : '服务进程或本地控制通道未通过健康检查。'),
      impact: down ? '该节点当前无法转发协议流量。' : '节点可能存在部分监听器失效或控制通道异常。',
      nextStep: down
        ? '请通过已验证 SSH 执行修复，或在宿主机启动 zero.service。'
        : '建议先运行「快速诊断」定位具体协议或控制通道问题。',
    }
  }

  if (status === 'reconciling') {
    return {
      shortLabel: '配置待核对',
      headline: '配置发布结果待核对',
      tone: 'warning',
      icon: 'clock',
      phaseLabel,
      occurredText,
      reason: sanitizedError || '正在核对节点实际生效的配置哈希与发布回执。',
      impact: '节点继续按当前运行配置工作，核对完成前不会覆盖现有凭证。',
      nextStep: '稍后刷新或进入「内核」分区查看配置发布任务。',
    }
  }

  if (status === 'apply_failed') {
    return {
      shortLabel: '配置应用失败',
      headline: '最新配置未生效',
      tone: 'danger',
      icon: 'alert',
      phaseLabel,
      occurredText,
      reason: sanitizedError || '节点拒绝或未能应用最新下发的协议/路由配置。',
      impact: stillRunningOld ? '节点通常仍保留旧配置运行，但最新修改尚未生效。' : '节点服务可能未按预期监听，需立即检查。',
      nextStep: '查看操作记录中的错误详情并修正配置后重新发布。',
    }
  }

  if (status === 'publishing') {
    return {
      shortLabel: '发布中',
      headline: '正在发布配置或维护任务',
      tone: 'warning',
      icon: 'clock',
      phaseLabel,
      occurredText,
      reason: '后台任务正在向节点同步配置或执行变更。',
      impact: '短暂同步期间现有连接通常保持不断，完成后将自动更新状态。',
      nextStep: '等待后台任务结束，或前往「内核」分区查看实时进度。',
    }
  }

  if (status === 'not_installed') {
    return {
      shortLabel: '未安装',
      headline: '尚未安装 Zero 内核',
      tone: 'warning',
      icon: 'minus',
      phaseLabel,
      occurredText,
      reason: '检测确认宿主机尚未安装 Zero 二进制或 systemd 服务。',
      impact: '节点尚不能承载任何协议服务。',
      nextStep: '进入「内核」分区使用一键安装命令或通过已验证 SSH 自动安装。',
    }
  }

  if (status === 'unsupported') {
    return {
      shortLabel: '制品不兼容',
      headline: '当前制品与宿主机环境不兼容',
      tone: 'warning',
      icon: 'alert',
      phaseLabel,
      occurredText,
      reason: sanitizedError || '宿主机架构、glibc/musl 或 systemd 环境与所选发布制品不匹配。',
      impact: '无法自动安装或升级当前所选版本。',
      nextStep: '在「内核」分区查看运行环境，选择兼容版本或改用本地上传。',
    }
  }

  // status === 'unknown'
  const missingChecks: string[] = []
  if (!props.node.control_link_online) missingChecks.push('实时反向控制健康帧')
  if (!state?.last_detected_at) missingChecks.push('SSH 或远端内核检测')
  return {
    shortLabel: '状态未知',
    headline: '内核状态未知（缺少检查证据）',
    tone: 'neutral',
    icon: 'minus',
    phaseLabel,
    occurredText,
    reason: `当前缺少 ${missingChecks.join('与') || '有效运行检测'}，无法确认宿主机内核是否健康。`,
    impact: props.node.connector_online
      ? '节点上报仍在线，但尚缺完整内核运行态与磁盘版本核验。'
      : '尚无法确认该节点内核运行状态。',
    nextStep: props.node.ssh_verified_at || props.node.control_link_online
      ? '进入「内核」分区点击「检测内核」补齐检查证据。'
      : '先通过一键安装命令接入反向控制通道，或配置并验证 SSH 后执行检测。',
  }
})
</script>

<style scoped>
.node-version-cell {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.kernel-version-trigger {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 100%;
  padding: 2px 6px;
  margin: -2px 0;
  border: 1px solid transparent;
  border-radius: 6px;
  background: transparent;
  color: var(--text-secondary);
  font: inherit;
  cursor: pointer;
}
.kernel-version-trigger:hover {
  color: var(--text-strong);
  background: var(--surface-hover);
  border-color: var(--border);
}
.kernel-version-trigger:focus-visible,
.kernel-anomaly-pill:focus-visible {
  outline: 2px solid var(--ring);
  outline-offset: 2px;
}
.kernel-version-compact {
  font-size: 12px;
  font-weight: 500;
  color: var(--text-strong);
  white-space: nowrap;
}
.kernel-build-chip {
  font-size: 11px;
  padding: 0 5px;
  border-radius: 4px;
  color: var(--muted);
  background: var(--surface-soft);
  border: 1px solid var(--border);
  white-space: nowrap;
}
.kernel-anomaly-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 2px 7px;
  border-radius: 999px;
  border: 1px solid transparent;
  font-size: 11px;
  font-weight: 600;
  line-height: 1.4;
  white-space: nowrap;
  cursor: pointer;
}
.kernel-anomaly-pill.is-warning {
  color: var(--warning);
  background: color-mix(in srgb, var(--warning) 12%, transparent);
  border-color: color-mix(in srgb, var(--warning) 28%, transparent);
}
.kernel-anomaly-pill.is-danger {
  color: var(--danger);
  background: color-mix(in srgb, var(--danger) 12%, transparent);
  border-color: color-mix(in srgb, var(--danger) 28%, transparent);
}
.kernel-anomaly-pill.is-neutral {
  color: var(--muted);
  background: var(--surface-soft);
  border-color: var(--border);
}
.version-popover {
  display: grid;
  gap: 10px;
}
.version-popover-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  color: var(--text-strong);
}
.version-impl {
  font-size: 11px;
  color: var(--muted);
}
.version-facts {
  display: grid;
  gap: 6px;
  margin: 0;
}
.version-facts > div {
  display: grid;
  grid-template-columns: 88px minmax(0, 1fr);
  gap: 8px;
  align-items: start;
}
.version-facts dt {
  color: var(--muted);
}
.version-facts dd {
  margin: 0;
  color: var(--text-strong);
  overflow-wrap: anywhere;
  user-select: text;
}
.version-unknown {
  color: var(--muted);
}
.version-source {
  display: block;
  margin-top: 2px;
  font-family: inherit;
  font-size: 11px;
  color: var(--muted);
}
.anomaly-block {
  display: grid;
  gap: 2px;
}
.anomaly-label {
  font-size: 11px;
  font-weight: 600;
  color: var(--muted);
}
.anomaly-block p {
  margin: 0;
  color: var(--text-body);
  overflow-wrap: anywhere;
}
.anomaly-reason {
  color: var(--text-strong);
}
.version-popover-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.version-copy-status {
  font-size: 11px;
  color: var(--success);
}
</style>
