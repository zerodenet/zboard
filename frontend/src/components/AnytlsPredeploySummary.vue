<template>
  <section class="anytls-predeploy-summary" aria-label="AnyTLS 部署前摘要" data-testid="anytls-predeploy-summary">
    <header class="anytls-summary-head">
      <div>
        <h3>AnyTLS 部署前摘要</h3>
        <p>确认客户端实际连接参数、证书来源与凭证状态；已隐藏密码、私钥内容及真实订阅链接。</p>
      </div>
      <StatusBadge :tone="certTone">{{ summary.certificateStatusLabel }}</StatusBadge>
    </header>

    <dl class="anytls-summary-grid">
      <div>
        <dt>客户端连接地址与端口</dt>
        <dd class="mono">{{ formattedAddress }}:{{ summary.connectPort }}</dd>
        <small>{{ summary.connectModeNote }}</small>
      </div>
      <div>
        <dt>客户端 SNI</dt>
        <dd class="mono">{{ summary.effectiveSni }}</dd>
        <small>{{ summary.sniNote }}</small>
      </div>
      <div>
        <dt>证书来源</dt>
        <dd>{{ summary.certificateSource }}</dd>
      </div>
      <div>
        <dt>凭证与监听状态</dt>
        <dd>{{ summary.listenerStatus }}</dd>
        <small>{{ summary.credentialStatus }}</small>
      </div>
      <div class="anytls-summary-full">
        <dt>高级参数</dt>
        <dd>{{ summary.advancedSummary }}</dd>
      </div>
    </dl>

    <PageAlert v-if="summary.listenerDeferred" tone="info" title="当前暂不启动 AnyTLS 监听">
      {{ summary.listenerReason }}
    </PageAlert>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ManagedCertificate } from '../api/client'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import { buildAnytlsPredeploySummary } from '../utils/anytlsWizard'

const props = defineProps<{
  address: string
  publicPort: number | string
  managedCertificateId: number
  managedCertificates: ManagedCertificate[]
  certPath: string
  keyPath: string
  serverName: string
  isNew: boolean
  isActive: boolean
  activeCredentials: number
  nodeGroupCount: number
  paddingSchemeText: string
  idleCheckIntervalSecs: string
  idleTimeoutSecs: string
  minIdleSession: string
}>()

const summary = computed(() => buildAnytlsPredeploySummary({
  address: props.address,
  publicPort: props.publicPort,
  managedCertificateId: props.managedCertificateId,
  managedCertificates: props.managedCertificates,
  certPath: props.certPath,
  keyPath: props.keyPath,
  serverName: props.serverName,
  isNew: props.isNew,
  isActive: props.isActive,
  activeCredentials: props.activeCredentials,
  nodeGroupCount: props.nodeGroupCount,
  paddingSchemeText: props.paddingSchemeText,
  idleCheckIntervalSecs: props.idleCheckIntervalSecs,
  idleTimeoutSecs: props.idleTimeoutSecs,
  minIdleSession: props.minIdleSession,
}))

const formattedAddress = computed(() => {
  const bare = summary.value.connectAddress.replace(/^\[(.*)\]$/, '$1')
  return bare.includes(':') ? `[${bare}]` : bare
})

const certTone = computed<'success' | 'warning' | 'danger' | 'neutral'>(() => {
  if (summary.value.certificateStatus === 'pass') return 'success'
  if (summary.value.certificateStatus === 'error') return 'danger'
  if (summary.value.certificateStatus === 'warning') return 'warning'
  return 'neutral'
})
</script>

<style scoped>
.anytls-predeploy-summary {
  display: grid;
  gap: 12px;
  padding: 16px 18px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface-subtle);
}
.anytls-summary-head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
}
.anytls-summary-head h3 { margin: 0; font-size: 14px; font-weight: 600; color: var(--text-strong); }
.anytls-summary-head p { margin: 4px 0 0; font-size: 12px; color: var(--muted-foreground); }
.anytls-summary-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px 18px;
  margin: 0;
}
.anytls-summary-grid > div { display: grid; gap: 3px; min-width: 0; }
.anytls-summary-full { grid-column: 1 / -1; }
.anytls-summary-grid dt { font-size: 12px; color: var(--muted-foreground); }
.anytls-summary-grid dd { margin: 0; font-size: 13px; font-weight: 500; color: var(--text-strong); overflow-wrap: anywhere; }
.anytls-summary-grid small { font-size: 12px; color: var(--muted-foreground); line-height: 1.45; }
@media (max-width: 680px) {
  .anytls-summary-grid { grid-template-columns: 1fr; }
}
</style>
