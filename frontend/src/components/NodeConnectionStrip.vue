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
          <span class="node-signal-dot" aria-hidden="true" />
          <span class="node-signal-label">{{ connectorShortLabel }}</span>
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
          :class="node.control_link_online ? 'is-success' : node.connector_online ? 'is-warning' : 'is-muted'"
          :aria-label="`反向控制：${controlLinkStatusLabel}`"
          v-bind="triggerProps"
        >
          <span class="node-signal-dot" aria-hidden="true" />
          <span class="node-signal-label">{{ controlLinkShortLabel }}</span>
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
          <span class="node-signal-dot" aria-hidden="true" />
          <span class="node-signal-label">{{ sshShortLabel }}</span>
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
import InfoPopover from './ui/InfoPopover.vue'

const props = defineProps<{ node: AdminNodeListItem }>()
defineEmits<{ openDetail: [section: 'overview' | 'kernel' | 'credentials'] }>()

const connectorHeartbeat = computed(() => formatHeartbeatTime(props.node.connector_last_seen_at))
const connectorStatusLabel = computed(() =>
  props.node.connector_online ? '在线' : props.node.connector_last_seen_at ? '离线' : '未连接',
)
const connectorShortLabel = computed(() => '上报')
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
    return '已收到节点心跳。反向控制尚未建立，不代表节点离线。'
  }
  if (props.node.connector_online) {
    return '已收到节点心跳。实际流量请查看连接记录。'
  }
  if (props.node.connector_last_seen_at) {
    return '已超过在线窗口未收到节点上报；若反向控制仍在线可排查上报通道，否则请检查节点网络或服务状态。'
  }
  return '尚未收到该节点的上报记录，请先安装内核并激活连接凭证。'
})

const controlLinkStatusLabel = computed(() => (props.node.control_link_online ? '在线' : '未建立'))
const controlLinkShortLabel = computed(() => '控链')
const controlLinkConfirmedAt = computed(
  () => props.node.control_link_health_updated_at || props.node.control_link_connected_at || null,
)
const controlLinkConfirmedText = computed(() =>
  controlLinkConfirmedAt.value ? formatExactDateTime(controlLinkConfirmedAt.value) : '暂无确认时间',
)
const controlLinkImpact = computed(() => {
  if (props.node.control_link_online) {
    return props.node.maintenance_notify_supported
      ? '可通过此通道查看连接、下发配置和发起内核升级。'
      : '可通过此通道查看连接和下发配置。升级内核需使用 SSH 或安装命令。'
  }
  if (props.node.connector_online) {
    return '反向控制未建立，不代表节点离线。仍能收到节点上报，暂时无法通过此通道查看实时连接或下发配置。'
  }
  return '反向控制通道未建立，无法通过长连接下发配置或执行实时诊断；可等待节点重连或使用 SSH 排查。'
})

const sshStatusLabel = computed(() =>
  props.node.ssh_verified_at ? '曾验证' : props.node.ssh_configured ? '待验证' : '未配置',
)
const sshShortLabel = computed(() => 'SSH')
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
  flex-wrap: nowrap;
  gap: 10px;
}
.node-signal-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  height: 24px;
  padding: 0 4px;
  border-radius: 4px;
  font-size: 12px;
  font-weight: 400;
  line-height: 1;
  white-space: nowrap;
  border: 0;
  background: transparent;
  cursor: pointer;
}
.node-signal-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex: none;
}
.node-signal-label {
  white-space: nowrap;
}
.node-signal-icon:focus-visible {
  outline: 2px solid var(--ring);
  outline-offset: 2px;
}
.node-signal-icon.is-success {
  color: var(--text-body);
}
.node-signal-icon.is-success .node-signal-dot {
  background: var(--success);
}
.node-signal-icon.is-warning {
  color: var(--warning);
  font-weight: 500;
}
.node-signal-icon.is-warning .node-signal-dot {
  background: var(--warning);
}
.node-signal-icon.is-muted {
  color: var(--muted-foreground);
}
.node-signal-icon.is-muted .node-signal-dot {
  background: var(--subtle);
}
.node-signal-icon:hover {
  background: var(--muted-surface);
  color: var(--foreground);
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
