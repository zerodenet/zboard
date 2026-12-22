<template>
  <div class="node-signal-strip" :aria-label="stripAriaLabel">
    <InfoPopover :label="`${node.name} 节点上报状态`">
      <template #trigger="{ triggerProps }">
        <button
          type="button"
          class="node-signal-icon"
          :class="connectorClass"
          :aria-label="`节点上报：${connectorStatusLabel}`"
          v-bind="triggerProps"
        >
          <UiIcon :name="node.connector_online ? 'wifi' : node.connector_last_seen_at ? 'alert' : 'minus'" />
        </button>
      </template>
      <template #default="{ close }">
        <div class="signal-popover">
          <header class="signal-popover-header">
            <strong>节点上报</strong>
            <StatusBadge :tone="connectorTone">{{ connectorStatusLabel }}</StatusBadge>
          </header>
          <dl class="signal-facts">
            <div>
              <dt>最近确认</dt>
              <dd class="mono">{{ connectorConfirmedText }}</dd>
            </div>
            <div v-if="connectorHeartbeat.skewedFuture">
              <dt>时钟提醒</dt>
              <dd class="signal-warning">{{ connectorHeartbeat.note }}</dd>
            </div>
          </dl>
          <p class="signal-impact">{{ connectorImpact }}</p>
          <div class="signal-actions">
            <UiButton variant="ghost" size="sm" type="button" @click="close(); $emit('openDetail', 'overview')">查看连接详情</UiButton>
          </div>
        </div>
      </template>
    </InfoPopover>

    <InfoPopover :label="`${node.name} 反向控制状态`">
      <template #trigger="{ triggerProps }">
        <button
          type="button"
          class="node-signal-icon"
          :class="node.control_link_online ? 'is-success' : 'is-muted'"
          :aria-label="`反向控制：${controlLinkStatusLabel}`"
          v-bind="triggerProps"
        >
          <UiIcon name="link" />
        </button>
      </template>
      <template #default="{ close }">
        <div class="signal-popover">
          <header class="signal-popover-header">
            <strong>反向控制通道</strong>
            <StatusBadge :tone="node.control_link_online ? 'success' : 'neutral'">{{ controlLinkStatusLabel }}</StatusBadge>
          </header>
          <dl class="signal-facts">
            <div>
              <dt>最近确认</dt>
              <dd class="mono">{{ controlLinkConfirmedText }}</dd>
            </div>
            <div v-if="node.control_link_phase">
              <dt>链路阶段</dt>
              <dd class="mono">{{ node.control_link_phase }}</dd>
            </div>
          </dl>
          <p class="signal-impact">{{ controlLinkImpact }}</p>
          <div class="signal-actions">
            <UiButton variant="ghost" size="sm" type="button" @click="close(); $emit('openDetail', 'overview')">查看链路状态</UiButton>
          </div>
        </div>
      </template>
    </InfoPopover>

    <InfoPopover :label="`${node.name} SSH 通道状态`">
      <template #trigger="{ triggerProps }">
        <button
          type="button"
          class="node-signal-icon"
          :class="sshClass"
          :aria-label="`SSH 通道：${sshStatusLabel}`"
          v-bind="triggerProps"
        >
          <UiIcon name="key" />
        </button>
      </template>
      <template #default="{ close }">
        <div class="signal-popover">
          <header class="signal-popover-header">
            <strong>SSH 通道</strong>
            <StatusBadge :tone="sshTone">{{ sshStatusLabel }}</StatusBadge>
          </header>
          <dl class="signal-facts">
            <div>
              <dt>最近验证</dt>
              <dd class="mono">{{ sshConfirmedText }}</dd>
            </div>
          </dl>
          <p class="signal-impact">{{ sshImpact }}</p>
          <div class="signal-actions">
            <UiButton variant="ghost" size="sm" type="button" @click="close(); $emit('openDetail', 'overview')">前往 SSH 配置 / 验证</UiButton>
          </div>
        </div>
      </template>
    </InfoPopover>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { AdminNodeListItem } from '../api/client'
import { formatExactDateTime, formatHeartbeatTime } from '../utils/format'
import StatusBadge from './StatusBadge.vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import InfoPopover from './ui/InfoPopover.vue'

const props = defineProps<{ node: AdminNodeListItem }>()
defineEmits<{ openDetail: [section: 'overview' | 'kernel' | 'credentials'] }>()

const connectorHeartbeat = computed(() => formatHeartbeatTime(props.node.connector_last_seen_at))
const connectorStatusLabel = computed(() =>
  props.node.connector_online ? '在线' : props.node.connector_last_seen_at ? '离线' : '未连接',
)
const connectorClass = computed(() =>
  props.node.connector_online ? 'is-success' : props.node.connector_last_seen_at ? 'is-warning' : 'is-muted',
)
const connectorTone = computed<'success' | 'warning' | 'neutral'>(() =>
  props.node.connector_online ? 'success' : props.node.connector_last_seen_at ? 'warning' : 'neutral',
)
const connectorConfirmedText = computed(() =>
  props.node.connector_last_seen_at
    ? `${connectorHeartbeat.value.label}（${connectorHeartbeat.value.exact}）`
    : '尚未收到上报',
)
const connectorImpact = computed(() => {
  if (props.node.connector_online && !props.node.control_link_online) {
    return '节点仍在正常上报心跳与流量；即使反向控制通道未建立，节点上报依然有效，不代表节点离线。'
  }
  if (props.node.connector_online) {
    return '节点心跳与流量上报正常。'
  }
  if (props.node.connector_last_seen_at) {
    return '已超过在线窗口未收到节点上报；若反向控制仍在线可排查上报通道，否则请检查节点网络或服务状态。'
  }
  return '尚未收到该节点的上报记录，请先安装内核并激活连接凭证。'
})

const controlLinkStatusLabel = computed(() => (props.node.control_link_online ? '在线' : '未建立'))
const controlLinkConfirmedAt = computed(
  () => props.node.control_link_health_updated_at || props.node.control_link_connected_at || null,
)
const controlLinkConfirmedText = computed(() =>
  controlLinkConfirmedAt.value ? formatExactDateTime(controlLinkConfirmedAt.value) : '暂无活跃会话',
)
const controlLinkImpact = computed(() => {
  if (props.node.control_link_online) {
    return props.node.maintenance_notify_supported
      ? '免 SSH 实时管控、流观测、配置热下发与内核升级均已就绪。'
      : '免 SSH 实时管控、流观测与配置下发已就绪；当前内核版本暂不支持免 SSH 升级，升级需通过 SSH 或一键安装命令。'
  }
  if (props.node.connector_online) {
    return '反向控制未建立，但节点上报仍在线，不代表节点离线；当前无法执行免 SSH 实时观测和热管控。'
  }
  return '反向控制通道未建立，无法通过长连接下发配置或执行实时诊断；可等待节点重连或使用 SSH 排查。'
})

const sshStatusLabel = computed(() =>
  props.node.ssh_verified_at ? '曾验证' : props.node.ssh_configured ? '待验证' : '未配置',
)
const sshClass = computed(() =>
  props.node.ssh_verified_at ? 'is-success' : props.node.ssh_configured ? 'is-warning' : 'is-muted',
)
const sshTone = computed<'success' | 'warning' | 'neutral'>(() =>
  props.node.ssh_verified_at ? 'success' : props.node.ssh_configured ? 'warning' : 'neutral',
)
const sshConfirmedText = computed(() =>
  props.node.ssh_verified_at ? formatExactDateTime(props.node.ssh_verified_at) : props.node.ssh_configured ? '尚未完成首次验证' : '未配置 SSH',
)
const sshImpact = computed(() => {
  if (props.node.ssh_verified_at) {
    return '历史 SSH 握手与主机指纹校验曾通过；注意：曾验证记录不能代替当前连通性测试，执行紧急维护前建议重新验证 SSH。'
  }
  if (props.node.ssh_configured) {
    return '已保存 SSH 连接信息，但尚未完成连通性与主机指纹验证，暂不能用于安装内核、终端登录或启用 BBR。'
  }
  return '未配置 SSH；日常管控可依赖反向控制通道，但内核停止、回滚锁定或启用 BBR 时无法远程接入宿主机。'
})

const stripAriaLabel = computed(
  () => `节点上报${connectorStatusLabel.value}，反向控制${controlLinkStatusLabel.value}，SSH ${sshStatusLabel.value}`,
)
</script>

<style scoped>
.node-signal-strip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.node-signal-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border-radius: 7px;
  font-size: 13px;
  border: 1px solid transparent;
  cursor: pointer;
  transition: background-color 140ms ease, border-color 140ms ease, opacity 140ms ease;
}
.node-signal-icon:focus-visible {
  outline: 2px solid var(--ring);
  outline-offset: 2px;
}
.node-signal-icon.is-success {
  color: var(--success);
  background: color-mix(in srgb, var(--success) 12%, transparent);
  border-color: color-mix(in srgb, var(--success) 24%, transparent);
}
.node-signal-icon.is-warning {
  color: var(--warning);
  background: color-mix(in srgb, var(--warning) 13%, transparent);
  border-color: color-mix(in srgb, var(--warning) 28%, transparent);
}
.node-signal-icon.is-muted {
  color: var(--muted);
  background: transparent;
  border-color: var(--border);
  opacity: 0.72;
}
.node-signal-icon:hover {
  opacity: 1;
}
.signal-popover {
  display: grid;
  gap: 10px;
}
.signal-popover-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  color: var(--text-strong);
}
.signal-facts {
  display: grid;
  gap: 4px;
  margin: 0;
}
.signal-facts > div {
  display: flex;
  justify-content: space-between;
  gap: 10px;
}
.signal-facts dt {
  color: var(--muted);
  white-space: nowrap;
}
.signal-facts dd {
  margin: 0;
  color: var(--text-strong);
  text-align: right;
  overflow-wrap: anywhere;
}
.signal-warning {
  color: var(--warning);
}
.signal-impact {
  margin: 0;
  color: var(--text-secondary);
}
.signal-actions {
  display: flex;
  justify-content: flex-end;
  gap: 6px;
}
</style>
