<template>
  <ModalDialog
    :open="open"
    :title="`一键安装命令${node ? ` · ${node.name}` : ''}`"
    description="在目标 Linux VPS 上执行单条命令即可自动安装 Zero、注入本节点 Connector 凭证、注册并建立反向控制通道（全程免 SSH）。"
    size="lg"
    @close="emit('close')"
  >
    <div class="bootstrap-modal">
      <PageAlert
        v-if="liveOnline"
        tone="success"
        :title="liveControlLink ? '节点已上线并建立反向控制通道' : '节点已上线'"
      >
        <p>
          {{ node?.name }} 已成功连接至面板{{ liveVersion ? `（Zero ${liveVersion}）` : '' }}，后续状态检测、配置下发、诊断与升级均免 SSH。
        </p>
      </PageAlert>
      <PageAlert v-else-if="tokenView?.install_command" tone="info" title="等待目标 VPS 执行安装命令…">
        <p>在 VPS 终端运行下方命令后，本窗口每 4 秒自动检测上线状态；也可直接关闭窗口稍后查看。</p>
      </PageAlert>

      <PageAlert v-if="error" tone="danger" :title="error" />

      <div class="bootstrap-options">
        <FormField label="目标版本">
          <UiSelect v-model="form.version" :options="versionOptions" :disabled="busy" />
        </FormField>
        <FormField label="令牌有效期">
          <UiSelect v-model="form.ttl_minutes" :options="ttlOptions" :disabled="busy" />
        </FormField>
        <FormField label="最大使用次数">
          <UiSelect v-model="form.max_uses" :options="maxUsesOptions" :disabled="busy" />
        </FormField>
        <div class="bootstrap-checks">
          <label class="check-field">
            <UiCheckbox v-model="form.enable_bbr" :disabled="busy" />
            <span>安装后自动启用 BBR 网络优化</span>
          </label>
          <label class="check-field">
            <UiCheckbox v-model="form.control_link" :disabled="busy" />
            <span>启用反向主动控制链路（支持首帧健康上报与免 SSH 管控）</span>
          </label>
        </div>
      </div>

      <div class="bootstrap-actions">
        <UiButton type="button" :loading="busy" @click="issue">
          <UiIcon name="play" />{{ tokenView?.active ? '重新生成安装命令' : '生成一键安装命令' }}
        </UiButton>
        <UiButton variant="secondary" type="button" :disabled="downloadingScript" @click="downloadStandaloneScript">
          <UiIcon name="download" />下载独立脚本 (.sh)
        </UiButton>
        <UiButton
          v-if="tokenView?.active"
          variant="danger"
          type="button"
          :disabled="busy"
          @click="revoke"
        >
          <UiIcon name="trash" />吊销当前令牌
        </UiButton>
      </div>

      <section v-if="tokenView?.install_command" class="bootstrap-commands" data-testid="bootstrap-command-output">
        <div class="command-card">
          <header>
            <strong>一键执行命令（推荐）</strong>
            <UiButton variant="secondary" size="sm" type="button" @click="copyText('install', tokenView.install_command)">
              <UiIcon :name="copiedKey === 'install' ? 'check' : 'copy'" />{{ copiedKey === 'install' ? '已复制' : '复制命令' }}
            </UiButton>
          </header>
          <pre class="command-code"><code>{{ tokenView.install_command }}</code></pre>
        </div>

        <div v-if="tokenView.download_command" class="command-card">
          <header>
            <strong>先下载审查再执行（可阅读与自定义修改）</strong>
            <UiButton variant="ghost" size="sm" type="button" @click="copyText('download', tokenView.download_command)">
              <UiIcon :name="copiedKey === 'download' ? 'check' : 'copy'" />{{ copiedKey === 'download' ? '已复制' : '复制' }}
            </UiButton>
          </header>
          <pre class="command-code"><code>{{ tokenView.download_command }}</code></pre>
        </div>
      </section>

      <div v-if="tokenView?.token_prefix" class="bootstrap-meta">
        <StatusBadge :tone="tokenView.active ? 'success' : 'warning'">
          {{ tokenView.active ? '令牌有效' : tokenView.exhausted ? '已用尽' : tokenView.expired ? '已过期' : '未激活' }}
        </StatusBadge>
        <span class="mono">前缀 {{ tokenView.token_prefix }}…</span>
        <span>使用次数 {{ tokenView.used_count ?? 0 }} / {{ tokenView.max_uses ?? 1 }}</span>
        <span v-if="tokenView.expires_at">有效期至 <TimeBadge :value="tokenView.expires_at" /></span>
        <span v-if="tokenView.active && !tokenView.install_command" class="muted">（原始令牌仅在签发时展示一次，如需复制请点击「重新生成安装命令」）</span>
      </div>
    </div>

    <template #footer>
      <UiButton variant="secondary" type="button" @click="emit('close')">完成</UiButton>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import ModalDialog from './ModalDialog.vue'
import FormField from './FormField.vue'
import UiSelect from './UiSelect.vue'
import UiCheckbox from './UiCheckbox.vue'
import UiButton from './UiButton.vue'
import UiIcon from './UiIcon.vue'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import TimeBadge from './TimeBadge.vue'
import {
  fetchNode,
  fetchNodeBootstrapToken,
  fetchNodeInstallScript,
  issueNodeBootstrapToken,
  revokeNodeBootstrapToken,
  type AdminNodeListItem,
  type NodeBootstrapTokenView,
  type ZeroReleaseOption,
} from '../api/client'

const props = defineProps<{
  open: boolean
  node: AdminNodeListItem | null
  releases?: ZeroReleaseOption[]
  defaultEnableBbr?: boolean
  autoIssue?: boolean
}>()

const emit = defineEmits<{
  close: []
  online: [nodeId: number]
}>()

const form = reactive({
  version: '',
  ttl_minutes: '30',
  max_uses: '1',
  enable_bbr: false,
  control_link: true,
})

const ttlOptions = [
  { label: '30 分钟（推荐）', value: '30' },
  { label: '2 小时', value: '120' },
  { label: '24 小时', value: '1440' },
]
const maxUsesOptions = [
  { label: '1 次（单次安装，推荐）', value: '1' },
  { label: '3 次（允许重试）', value: '3' },
  { label: '5 次', value: '5' },
]

const versionOptions = computed(() => [
  { label: '自动匹配最新兼容版本（推荐）', value: '' },
  ...(props.releases || []).map(item => ({
    label: `${item.tag}${item.prerelease ? '（预发布）' : ''}`,
    value: item.version,
  })),
])

const tokenView = ref<NodeBootstrapTokenView | null>(null)
const busy = ref(false)
const downloadingScript = ref(false)
const error = ref('')
const copiedKey = ref('')
const liveOnline = ref(false)
const liveControlLink = ref(false)
const liveVersion = ref('')
let pollTimer: number | undefined

function stopPolling() {
  if (pollTimer !== undefined) {
    window.clearInterval(pollTimer)
    pollTimer = undefined
  }
}

function startPolling(nodeId: number) {
  stopPolling()
  pollTimer = window.setInterval(async () => {
    if (!props.open || props.node?.id !== nodeId || document.hidden) return
    try {
      const detail = await fetchNode(nodeId)
      if (detail.control_link_online || detail.connector_online) {
        liveOnline.value = true
        liveControlLink.value = Boolean(detail.control_link_online)
        liveVersion.value = detail.control_link_version || detail.kernel_state?.installed_version || detail.version || ''
        emit('online', nodeId)
        stopPolling()
      }
    } catch {
      // Transient polling failure should not disrupt the modal.
    }
  }, 4000)
}

async function loadExisting(nodeId: number) {
  error.value = ''
  try {
    tokenView.value = await fetchNodeBootstrapToken(nodeId)
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '读取安装令牌状态失败。'
  }
}

async function issue() {
  if (!props.node || busy.value) return
  busy.value = true
  error.value = ''
  copiedKey.value = ''
  try {
    tokenView.value = await issueNodeBootstrapToken(props.node.id, {
      version: form.version || undefined,
      ttl_minutes: Number(form.ttl_minutes) || 30,
      max_uses: Number(form.max_uses) || 1,
      enable_bbr: form.enable_bbr,
      control_link: form.control_link,
      announce_health_on_connect: form.control_link,
    })
    if (!liveOnline.value) {
      startPolling(props.node.id)
    }
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '签发临时安装令牌失败，请确认系统站点地址（site_url）已配置。'
  } finally {
    busy.value = false
  }
}

async function revoke() {
  if (!props.node || busy.value) return
  busy.value = true
  error.value = ''
  try {
    tokenView.value = await revokeNodeBootstrapToken(props.node.id)
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '吊销安装令牌失败。'
  } finally {
    busy.value = false
  }
}

async function downloadStandaloneScript() {
  downloadingScript.value = true
  error.value = ''
  try {
    const content = await fetchNodeInstallScript()
    const url = URL.createObjectURL(new Blob([content], { type: 'text/x-shellscript' }))
    const link = document.createElement('a')
    link.href = url
    link.download = 'zboard-zero-manage.sh'
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '下载独立安装脚本失败。'
  } finally {
    downloadingScript.value = false
  }
}

async function copyText(key: string, value: string) {
  try {
    await navigator.clipboard.writeText(value)
    copiedKey.value = key
    window.setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
    }, 2000)
  } catch {
    error.value = '浏览器拒绝写入剪贴板，请手动选中命令复制。'
  }
}

watch(
  () => [props.open, props.node?.id] as const,
  async ([isOpen, nodeId]) => {
    stopPolling()
    copiedKey.value = ''
    error.value = ''
    tokenView.value = null
    if (!isOpen || !nodeId || !props.node) return
    form.enable_bbr = Boolean(props.defaultEnableBbr)
    form.control_link = true
    liveOnline.value = Boolean(props.node.control_link_online || props.node.connector_online)
    liveControlLink.value = Boolean(props.node.control_link_online)
    liveVersion.value = props.node.kernel_state?.installed_version || ''
    if (props.autoIssue) {
      await issue()
    } else {
      await loadExisting(nodeId)
      if (!liveOnline.value) startPolling(nodeId)
    }
  },
  { immediate: true },
)

onBeforeUnmount(stopPolling)
</script>

<style scoped>
.bootstrap-modal { display: grid; gap: 16px; }
.bootstrap-options { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; }
.bootstrap-checks { grid-column: 1 / -1; display: flex; flex-wrap: wrap; gap: 16px; }
.bootstrap-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.bootstrap-commands { display: grid; gap: 12px; }
.command-card { border: 1px solid var(--line); border-radius: 10px; padding: 12px 14px; background: var(--surface-neutral); display: grid; gap: 8px; }
.command-card header { display: flex; align-items: center; justify-content: space-between; gap: 12px; font-size: 13px; }
.command-code { margin: 0; padding: 10px 12px; border-radius: 8px; background: var(--surface-elevated, var(--background)); border: 1px solid var(--line); font-family: var(--font-mono, monospace); font-size: 12px; overflow-x: auto; white-space: pre-wrap; word-break: break-all; }
.bootstrap-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; font-size: 12px; color: var(--muted); }
.muted { color: var(--muted); }
.mono { font-family: var(--font-mono, monospace); }
@media (max-width: 720px) { .bootstrap-options { grid-template-columns: 1fr; } }
</style>
