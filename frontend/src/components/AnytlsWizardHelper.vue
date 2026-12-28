<template>
  <section class="anytls-wizard-helper" aria-label="AnyTLS 配置辅助与预检">
    <header class="anytls-helper-head">
      <div>
        <strong>AnyTLS 证书与 SNI 向导</strong>
        <p>{{ recommendation.summary }}</p>
      </div>
      <div class="anytls-helper-actions">
        <UiButton
          v-if="recommendation.canOneClickFill && recommendation.preferred"
          variant="secondary"
          size="sm"
          type="button"
          data-testid="anytls-one-click-fill"
          @click="applyCandidate(recommendation.preferred)"
        >
          一键填充推荐配置
        </UiButton>
        <UiButton
          variant="ghost"
          size="sm"
          type="button"
          data-testid="anytls-run-precheck"
          @click="runPrecheck"
        >
          检查配置
        </UiButton>
      </div>
    </header>

    <PageAlert v-if="actionNotice" tone="info" :title="actionNotice" />

    <div v-if="recommendation.usableCertificates.length" class="anytls-cert-list" aria-label="当前节点可用托管证书">
      <article
        v-for="candidate in recommendation.usableCertificates"
        :key="candidate.certificate.id"
        class="anytls-cert-card"
        :class="{ active: managedCertificateId === candidate.certificate.id }"
      >
        <div class="anytls-cert-meta">
          <div class="anytls-cert-title">
            <strong>{{ candidate.certificate.name }}</strong>
            <StatusBadge v-if="managedCertificateId === candidate.certificate.id" tone="success">当前已选</StatusBadge>
            <StatusBadge v-else-if="candidate.matchesAddress" tone="info">匹配对外地址</StatusBadge>
            <StatusBadge v-if="candidate.expiringSoon" tone="warning">即将到期</StatusBadge>
          </div>
          <small>{{ candidate.expiryLabel }}</small>
          <p v-if="candidate.wildcardDomains.length" class="anytls-wildcard-tip">
            包含通配符域名（{{ candidate.wildcardDomains.join('、') }}）：选用证书后请在下方「证书域名（SNI）」填写具体子域名，勿直接填通配符。
          </p>
        </div>

        <div class="anytls-cert-actions">
          <template v-if="candidate.exactDomains.length">
            <UiButton
              v-for="domain in candidate.exactDomains"
              :key="domain"
              variant="secondary"
              size="sm"
              type="button"
              :data-testid="`anytls-pick-domain-${domain}`"
              @click="applyCandidate(candidate, domain)"
            >
              填入 {{ domain }}
            </UiButton>
          </template>
          <UiButton
            v-if="candidate.wildcardDomains.length && !candidate.exactDomains.length"
            variant="secondary"
            size="sm"
            type="button"
            :data-testid="`anytls-pick-cert-${candidate.certificate.id}`"
            @click="applyCandidate(candidate)"
          >
            选用通配符证书
          </UiButton>
        </div>
      </article>
    </div>

    <p v-else-if="recommendation.unavailableCertificates.length" class="anytls-unavailable-note">
      该节点另有 {{ recommendation.unavailableCertificates.length }} 张不可用证书（已过期或尚未签发）：
      {{ recommendation.unavailableCertificates.map(item => `${item.certificate.name}（${item.expiryLabel}）`).join('；') }}。
    </p>

    <section v-if="showPrecheck" class="anytls-precheck" aria-label="AnyTLS 配置预检结果" data-testid="anytls-precheck-panel">
      <div class="anytls-precheck-head">
        <strong>配置预检结果</strong>
        <StatusBadge :tone="overallTone">{{ overallLabel }}</StatusBadge>
      </div>
      <ul class="anytls-precheck-list">
        <li v-for="item in precheckReport.items" :key="item.id" :data-check-id="item.id" :data-check-status="item.status">
          <div class="anytls-check-row">
            <StatusBadge :tone="statusTone(item.status)">{{ statusLabel(item.status) }}</StatusBadge>
            <div class="anytls-check-body">
              <strong>{{ item.title }}</strong>
              <p>{{ item.detail }}</p>
              <small v-if="item.actionField && item.status !== 'pass'">调整位置：{{ item.actionField }}</small>
            </div>
          </div>
        </li>
      </ul>
    </section>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { ManagedCertificate } from '../api/client'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import UiButton from './UiButton.vue'
import {
  analyzeAnytlsCertificates,
  applyAnytlsCertificateRecommendation,
  evaluateAnytlsPrecheck,
  type AnyTLSCertificateCandidate,
  type AnyTLSCheckStatus,
} from '../utils/anytlsWizard'

const props = defineProps<{
  address: string
  publicPort: number | string
  managedCertificateId: number
  managedCertificates: ManagedCertificate[]
  certPath: string
  keyPath: string
  serverName: string
  paddingSchemeText: string
  idleCheckIntervalSecs: string
  idleTimeoutSecs: string
  minIdleSession: string
}>()

const emit = defineEmits<{
  apply: [payload: { managedCertificateId: number; serverName: string; updateServerName: boolean }]
}>()

const actionNotice = ref('')
const precheckExpanded = ref(false)

const recommendation = computed(() => analyzeAnytlsCertificates(props.managedCertificates, props.address))

const precheckReport = computed(() => evaluateAnytlsPrecheck({
  address: props.address,
  publicPort: props.publicPort,
  managedCertificateId: props.managedCertificateId,
  managedCertificates: props.managedCertificates,
  certPath: props.certPath,
  keyPath: props.keyPath,
  serverName: props.serverName,
  paddingSchemeText: props.paddingSchemeText,
  idleCheckIntervalSecs: props.idleCheckIntervalSecs,
  idleTimeoutSecs: props.idleTimeoutSecs,
  minIdleSession: props.minIdleSession,
}))

const showPrecheck = computed(() => precheckExpanded.value || precheckReport.value.hasBlockingErrors || precheckReport.value.hasUnverified)

const overallTone = computed<'success' | 'warning' | 'danger' | 'neutral'>(() => {
  if (precheckReport.value.hasBlockingErrors) return 'danger'
  if (precheckReport.value.hasWarnings || precheckReport.value.hasUnverified) return 'warning'
  return 'success'
})

const overallLabel = computed(() => {
  if (precheckReport.value.hasBlockingErrors) return '存在阻断项'
  if (precheckReport.value.hasUnverified) return '含未验证项'
  if (precheckReport.value.hasWarnings) return '存在提示项'
  return '预检通过'
})

watch(() => [props.managedCertificateId, props.serverName, props.certPath, props.keyPath], () => {
  // Keep notice visible after click, clear only if user changes values away from empty.
})

function statusTone(status: AnyTLSCheckStatus): 'success' | 'warning' | 'danger' | 'neutral' {
  if (status === 'pass') return 'success'
  if (status === 'error') return 'danger'
  if (status === 'warning') return 'warning'
  return 'neutral'
}

function statusLabel(status: AnyTLSCheckStatus): string {
  if (status === 'pass') return '通过'
  if (status === 'error') return '需修复'
  if (status === 'warning') return '注意'
  return '未验证'
}

function applyCandidate(candidate: AnyTLSCertificateCandidate, explicitDomain?: string) {
  const result = applyAnytlsCertificateRecommendation(candidate, {
    currentAddress: props.address,
    currentServerName: props.serverName,
    explicitDomain,
  })
  actionNotice.value = result.notice
  precheckExpanded.value = true
  emit('apply', {
    managedCertificateId: result.managedCertificateId,
    serverName: result.serverName,
    updateServerName: result.sniUpdated || Boolean(explicitDomain),
  })
}

function runPrecheck() {
  precheckExpanded.value = true
}
</script>

<style scoped>
.anytls-wizard-helper {
  display: grid;
  gap: 12px;
  padding: 14px 16px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface-subtle);
}
.anytls-helper-head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
}
.anytls-helper-head > div:first-child { min-width: 0; flex: 1 1 16rem; }
.anytls-helper-head strong { font-size: 13px; color: var(--text-strong); }
.anytls-helper-head p { margin: 4px 0 0; font-size: 12px; color: var(--muted-foreground); line-height: 1.5; }
.anytls-helper-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.anytls-cert-list { display: grid; gap: 8px; }
.anytls-cert-card {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--card);
}
.anytls-cert-card.active { border-color: var(--primary); }
.anytls-cert-meta { display: grid; gap: 3px; min-width: 0; flex: 1 1 14rem; }
.anytls-cert-title { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.anytls-cert-title strong { font-size: 13px; overflow-wrap: anywhere; }
.anytls-cert-meta small { font-size: 12px; color: var(--muted-foreground); }
.anytls-wildcard-tip { margin: 2px 0 0; font-size: 12px; color: var(--muted-foreground); line-height: 1.45; }
.anytls-cert-actions { display: flex; flex-wrap: wrap; gap: 6px; }
.anytls-unavailable-note { margin: 0; font-size: 12px; color: var(--muted-foreground); line-height: 1.5; }
.anytls-precheck {
  display: grid;
  gap: 8px;
  padding-top: 10px;
  border-top: 1px dashed var(--border);
}
.anytls-precheck-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.anytls-precheck-head strong { font-size: 12px; color: var(--text-strong); }
.anytls-precheck-list { display: grid; gap: 8px; margin: 0; padding: 0; list-style: none; }
.anytls-precheck-list li {
  padding: 9px 11px;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--card);
}
.anytls-check-row { display: flex; align-items: flex-start; gap: 8px; }
.anytls-check-body { display: grid; gap: 2px; min-width: 0; }
.anytls-check-body strong { font-size: 12px; color: var(--text-strong); }
.anytls-check-body p { margin: 0; font-size: 12px; color: var(--muted-foreground); line-height: 1.45; overflow-wrap: anywhere; }
.anytls-check-body small { font-size: 11px; color: var(--text-strong); }
</style>
