<template>
  <details class="release-proxy-details" :open="open" @toggle="onToggle">
    <summary data-testid="release-proxy-summary">
      <span>面板发布源下载设置（独立代理与直连测试）</span>
      <StatusBadge :tone="savedMode === 'direct' ? 'neutral' : 'info'">
        {{ savedMode === 'direct' ? '当前：面板直连' : savedMode === 'http' ? '当前：HTTP CONNECT 代理' : '当前：SOCKS5 代理' }}
      </StatusBadge>
    </summary>

    <div class="proxy-body">
      <p class="muted">
        仅控制面板服务端拉取 Zero 版本列表、发布清单（含 302 重定向）、校验文件与二进制安装包的出口，与节点自身的管理连接出口互相独立。
      </p>

      <PageAlert v-if="error" tone="danger" title="发布源设置或测试异常">{{ error }}</PageAlert>
      <TransientFeedback :success="message" success-title="发布源下载设置已保存" />

      <div class="form-grid">
        <FormField v-slot="{ controlAttrs }" label="面板拉取方式" name="release-proxy-mode" full>
          <UiSelect
            v-model="form.mode"
            v-bind="controlAttrs"
            data-testid="release-proxy-mode"
            :options="[
              { label: '直连 GitHub 发布源（默认）', value: 'direct' },
              { label: 'HTTP / HTTPS CONNECT 代理', value: 'http' },
              { label: 'SOCKS5 代理', value: 'socks5' },
            ]"
          />
        </FormField>

        <template v-if="form.mode !== 'direct'">
          <FormField v-slot="{ controlAttrs }" label="代理协议" name="release-proxy-scheme">
            <UiSelect
              v-model="form.scheme"
              v-bind="controlAttrs"
              :options="form.mode === 'http'
                ? [{ label: 'HTTP CONNECT (http)', value: 'http' }, { label: 'HTTPS CONNECT (https)', value: 'https' }]
                : [{ label: 'SOCKS5 远端解析 (socks5h)', value: 'socks5h' }, { label: 'SOCKS5 (socks5)', value: 'socks5' }]"
            />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="代理地址（host:port）" name="release-proxy-address" required>
            <UiInput v-model.trim="form.address" v-bind="controlAttrs" data-testid="release-proxy-address" placeholder="127.0.0.1:7890" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="用户名（可选）" name="release-proxy-user">
            <UiInput v-model.trim="form.username" v-bind="controlAttrs" autocomplete="off" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="密码（可选，加密保存）" name="release-proxy-pass" :hint="hasSavedPassword ? '已保存认证密码；代理协议、地址和账号均不变时留空才沿用旧密码，更换代理后需重新填写。' : ''">
            <UiInput v-model="form.password" v-bind="controlAttrs" type="password" autocomplete="new-password" :placeholder="hasSavedPassword ? '同一代理可留空' : ''" />
          </FormField>
        </template>

        <FormField v-slot="{ controlAttrs }" label="单次响应超时（秒）" name="release-proxy-timeout" hint="默认 30 秒，范围 5–300 秒。">
          <UiInput v-model.number="form.timeout_seconds" v-bind="controlAttrs" type="number" min="5" max="300" />
        </FormField>
      </div>

      <div v-if="testResult" class="proxy-test-result" data-testid="release-proxy-test-result">
        <StatusBadge :tone="testResult.ok ? 'success' : 'danger'">
          {{ testResult.ok ? `测试通过 · ${testResult.latency_ms} ms` : '测试失败' }}
        </StatusBadge>
        <span v-if="testResult.ok">
          已通过{{ testResult.mode === 'direct' ? '面板直连' : `${testResult.mode.toUpperCase()} 代理` }}获取 {{ testResult.release_tag || '最新发布' }}
          {{ testResult.manifest_tested ? '并验证清单 302 下载正常' : '' }}。
        </span>
        <span v-else class="error-inline">{{ testResult.error }}</span>
      </div>

      <div class="proxy-actions">
        <UiButton variant="secondary" size="sm" type="button" :loading="testing === 'direct'" :disabled="saving || Boolean(testing)" data-testid="test-release-direct" @click="runTest('direct')">
          测试面板直连
        </UiButton>
        <UiButton
          v-if="form.mode !== 'direct'"
          variant="secondary"
          size="sm"
          type="button"
          :loading="testing === 'proxy'"
          :disabled="saving || Boolean(testing)"
          data-testid="test-release-proxy"
          @click="runTest('proxy')"
        >
          测试当前代理
        </UiButton>
        <UiButton size="sm" type="button" :loading="saving" :disabled="Boolean(testing)" data-testid="save-release-proxy" @click="save">
          保存下载设置
        </UiButton>
      </div>
    </div>
  </details>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref, watch } from 'vue'
import {
  fetchKernelReleaseProxy,
  testKernelReleaseProxy,
  updateKernelReleaseProxy,
  type KernelReleaseProxyTestResult,
} from '../api/client'
import { normalizeApiErrorMessage } from '../utils/apiError'
import FormField from './FormField.vue'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import TransientFeedback from './TransientFeedback.vue'
import UiButton from './UiButton.vue'
import UiInput from './UiInput.vue'
import UiSelect from './UiSelect.vue'

const props = defineProps<{ open?: boolean }>()
const emit = defineEmits<{ saved: [] }>()

const savedMode = ref('direct')
const hasSavedPassword = ref(false)
const saving = ref(false)
const testing = ref<'' | 'direct' | 'proxy'>('')
const error = ref('')
const message = ref('')
const testResult = ref<KernelReleaseProxyTestResult | null>(null)
const loaded = ref(false)

const form = reactive({
  mode: 'direct' as 'direct' | 'http' | 'socks5',
  scheme: 'http',
  address: '',
  username: '',
  password: '',
  timeout_seconds: 30,
})

watch(() => [form.mode, form.scheme, form.address, form.username], () => {
  form.password = ''
}, { flush: 'sync' })

let revision = 0
watch(form, () => {
  revision++
  testResult.value = null
  message.value = ''
}, { flush: 'sync' })

watch(() => form.mode, mode => {
  if (mode === 'http' && form.scheme !== 'http' && form.scheme !== 'https') form.scheme = 'http'
  if (mode === 'socks5' && form.scheme !== 'socks5' && form.scheme !== 'socks5h') form.scheme = 'socks5h'
})

async function load() {
  error.value = ''
  try {
    const view = await fetchKernelReleaseProxy()
    savedMode.value = view.mode || 'direct'
    form.mode = (view.mode === 'http' || view.mode === 'socks5') ? view.mode : 'direct'
    form.scheme = view.scheme || (form.mode === 'socks5' ? 'socks5h' : 'http')
    form.address = view.address || ''
    form.username = view.username || ''
    form.password = ''
    form.timeout_seconds = view.timeout_seconds || 30
    hasSavedPassword.value = Boolean(view.has_password)
    loaded.value = true
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, '读取面板发布源下载设置失败。')
  }
}

function onToggle(event: Event) {
  const details = event.target as HTMLDetailsElement
  if (details?.open && !loaded.value) void load()
}

async function runTest(kind: 'direct' | 'proxy') {
  error.value = ''
  testResult.value = null
  testing.value = kind
  const requested = revision
  try {
    const result = await testKernelReleaseProxy({
      mode: kind === 'direct' ? 'direct' : form.mode,
      ...(kind === 'proxy' ? {
        scheme: form.scheme,
        address: form.address,
        username: form.username,
        ...(form.password ? { password: form.password } : {}),
      } : {}),
      timeout_seconds: Number(form.timeout_seconds) || 30,
    })
    if (requested === revision) testResult.value = result
  } catch (cause: any) {
    if (requested !== revision) return
    error.value = normalizeApiErrorMessage(cause, '发布源连通性测试失败。')
  } finally {
    testing.value = ''
  }
}

async function save() {
  error.value = ''
  message.value = ''
  saving.value = true
  try {
    const saved = await updateKernelReleaseProxy({
      mode: form.mode,
      scheme: form.mode === 'direct' ? undefined : form.scheme,
      address: form.mode === 'direct' ? undefined : form.address,
      username: form.mode === 'direct' ? undefined : form.username,
      ...(form.password ? { password: form.password } : {}),
      timeout_seconds: Number(form.timeout_seconds) || 30,
    })
    savedMode.value = saved.mode || 'direct'
    hasSavedPassword.value = Boolean(saved.has_password)
    form.password = ''
    message.value = saved.mode === 'direct'
      ? '已切换为面板直连发布源。'
      : `已启用面板发布源专用 ${saved.mode.toUpperCase()} 代理。`
    emit('saved')
  } catch (cause: any) {
    error.value = normalizeApiErrorMessage(cause, '保存发布源下载设置失败。')
  } finally {
    saving.value = false
  }
}

onMounted(() => { void load() })
</script>

<style scoped>
.release-proxy-details { border: 1px solid var(--line); border-radius: 8px; padding: 10px 12px; background: var(--surface-soft); }
.release-proxy-details summary { cursor: pointer; display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 8px; font-size: 13px; font-weight: 500; }
.proxy-body { display: grid; gap: 10px; margin-top: 10px; }
.proxy-test-result { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-size: 12px; padding: 8px 10px; border-radius: 6px; border: 1px solid var(--line); }
.proxy-actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
.error-inline { color: var(--danger); overflow-wrap: anywhere; }
</style>
