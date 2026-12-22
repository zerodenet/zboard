<template>
  <section class="plugin-frame" :class="{ 'plugin-frame--slot': !!slot, 'plugin-frame--managed': managed, 'plugin-frame--slot-pending': !!slot && !slotReady && !error }" :style="slot && !managed ? { '--plugin-slot-height': `${stableHeight}px` } : undefined">
    <div v-if="slot && !managed" class="plugin-frame-toolbar"><span class="sr-only">{{ displayTitle }}</span><span v-if="pending.size" class="plugin-frame-working" role="status" aria-label="正在读取扩展数据"><UiIcon name="refresh" /></span><UiButton v-if="slotReady && !error" variant="ghost" size="sm" icon :aria-label="`重新加载${displayTitle || '扩展内容'}`" @click="load"><UiIcon name="refresh" /></UiButton><UiButton v-if="!error && slotReady" variant="ghost" size="sm" :aria-expanded="expanded" @click="expanded = !expanded">{{ expanded ? '收起' : '展开' }}</UiButton></div>
    <div class="plugin-viewport" :class="{ 'plugin-viewport--expanded': expanded }">
      <div v-if="error && !managed" class="plugin-state" role="alert"><div><strong>{{ displayTitle || '扩展内容' }}暂不可用</strong><p>{{ error }}</p></div><UiButton variant="secondary" size="sm" @click="load">重试</UiButton></div>
      <div v-else-if="!slotReady && !managed" class="plugin-frame-placeholder" role="status" aria-label="正在加载扩展内容"><span /></div>
      <div v-if="readError && !managed" class="plugin-read-error" role="status"><span>{{ displayTitle || '扩展内容' }}：{{ readError }}</span><UiButton variant="ghost" size="sm" @click="load">重新加载</UiButton></div>
      <div v-if="connectionWarning && !managed" class="plugin-state plugin-state--connection" role="status"><p>连接暂时中断，已保留当前内容。</p><UiButton variant="secondary" size="sm" @click="verify">重试连接</UiButton></div>
      <iframe v-if="session" ref="frame" :key="session.token" :src="session.url" :title="displayTitle || '插件页面'" sandbox="allow-scripts" referrerpolicy="no-referrer" :tabindex="managed ? -1 : undefined" :style="{ height: `${height}px` }" @load="onLoad" />
    </div>
    <div v-if="passwordConfirmation" class="plugin-confirm-backdrop" role="presentation" @click.self="!confirming && cancelPasswordConfirmation()">
      <section class="plugin-confirm" role="dialog" aria-modal="true" aria-labelledby="plugin-confirm-title">
        <h2 id="plugin-confirm-title">确认账户密码</h2>
        <p>验证后 5 分钟内无需重复输入。密码不会提供给插件。</p>
        <label for="plugin-confirm-password">当前密码</label>
        <input id="plugin-confirm-password" v-model="confirmationPassword" type="password" autocomplete="current-password" maxlength="72" autofocus @keyup.enter="confirmPassword">
        <p v-if="confirmationError" role="alert">{{ confirmationError }}</p><div><UiButton variant="secondary" type="button" :disabled="confirming" @click="cancelPasswordConfirmation">取消</UiButton><UiButton type="button" :disabled="!confirmationPassword || confirming" @click="confirmPassword">{{ confirming ? "验证中…" : "确认" }}</UiButton></div>
      </section>
    </div>
  </section>
</template>
<script setup lang="ts">
import { paymentSlots, paymentOptions, paymentStatus, type PaymentOption, type PaymentStatus } from "./checkout";
import { pluginActionFailure } from '../utils/pluginActionError';
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from "vue";
import { accountConfirmation, clearAccountConfirmation, confirmAccountPassword } from "../api/accountSecurity";
import UiIcon from '../components/UiIcon.vue';
import UiButton from "../components/UiButton.vue";
import { useAppStore } from "../stores/app";
import {
  createPluginSession,
  createPluginSlotSession,
  pluginBridge,
  revokePluginSession,
  type PluginSession,
  type Surface,
  type PluginSlotContribution,
} from "../api/plugins";
const props = defineProps<{
  pluginId: string;
  pageId?: string;
  slot?: PluginSlotContribution;
  targetUserId?: number;
  surface: Surface;
  configuration?: boolean;
  title?: string;
  optional?: boolean;
  managed?: boolean;
  reservedHeight?: number;
  beforeIdentityLogin?: () => boolean;
  checkout?: { currency: string; order_id?: number };
}>();
const displayTitle = computed(() => props.title || props.slot?.title || '')
const expanded = ref(false)
const stableHeight = computed(() => Math.max(64, Math.min(480, props.reservedHeight || (['account.overview.cards','account.security.identities','admin.user.identities'].includes(props.slot?.slot || '') ? 224 : 120))))
const emit = defineEmits<{ ready: []; checkoutOptions: [options: PaymentOption[]]; checkoutStatus: [status: PaymentStatus]; unavailable: [] }>();
const app = useAppStore();
const frame = ref<HTMLIFrameElement | null>(null),
  session = ref<PluginSession | null>(null),
  error = ref(""),
  connectionWarning = ref(false),
  height = ref(props.slot ? 160 : 400),
  slotReady = ref(false);
let controller = new AbortController(),
  generation = 0,
  loaded = false,
  verifying = false,
  timer: ReturnType<typeof setInterval> | undefined,
  slotResizeTimer: ReturnType<typeof setTimeout> | undefined,
  themeObserver: MutationObserver | undefined;

const HOST_THEME_VARS = [
  "--background",
  "--card",
  "--foreground",
  "--muted-foreground",
  "--border",
  "--input",
  "--primary",
  "--primary-foreground",
  "--destructive",
  "--success",
  "--radius-control",
] as const;

function hostThemePayload() {
  const root = document.documentElement;
  const mode = root.classList.contains("dark") ? "dark" : "light";
  const tokens: Record<string, string> = {};
  if (typeof window !== "undefined" && typeof window.getComputedStyle === "function") {
    const style = window.getComputedStyle(root);
    for (const key of HOST_THEME_VARS) {
      const value = style.getPropertyValue(key).trim();
      if (value) tokens[key] = value;
    }
  }
  return { mode, tokens };
}

function pushHostTheme() {
  const s = session.value;
  if (!s || !loaded || !frame.value?.contentWindow) return;
  frame.value.contentWindow.postMessage(
    {
      source: "zboard-plugin-host",
      bridge_token: s.bridge_token,
      type: "theme.changed",
      theme: hostThemePayload(),
    },
    "*",
  );
}
const pending = reactive(new Set<string>());
const failedReads = reactive(new Set<string>());
const readError = computed(() => failedReads.size ? "数据暂时无法读取，请重新加载。" : "");
const passwordConfirmation = ref(false), confirmationPassword = ref(""), confirmationError = ref(""), confirming = ref(false);
let passwordResolver: ((value: string) => void) | undefined,
  passwordRejecter: ((reason?: unknown) => void) | undefined;
function requestPasswordConfirmation() {
  if (passwordConfirmation.value) return Promise.reject(new Error("confirmation already active"));
  const proof = accountConfirmation(); if (proof) return Promise.resolve(proof);
  confirmationError.value = "";
  passwordConfirmation.value = true;
  confirmationPassword.value = "";
  return new Promise<string>((resolve, reject) => { passwordResolver = resolve; passwordRejecter = reject; });
}
function finishPasswordConfirmation() {
  passwordConfirmation.value = false;
  confirmationPassword.value = "";
  passwordResolver = undefined;
  passwordRejecter = undefined;
}
async function confirmPassword() {
  if (!confirmationPassword.value || !passwordResolver || confirming.value) return;
  const resolve = passwordResolver;
  confirming.value = true; confirmationError.value = "";
  try {
    const proof = await confirmAccountPassword(confirmationPassword.value);
    if (passwordResolver !== resolve) return;
    finishPasswordConfirmation(); resolve(proof);
  } catch (cause: any) {
    confirmationError.value = cause?.response?.data?.message || "密码验证失败，请重试。";
    confirmationPassword.value = "";
  } finally { confirming.value = false; }
}
function cancelPasswordConfirmation() {
  const reject = passwordRejecter;
  finishPasswordConfirmation();
  reject?.(new Error("confirmation cancelled"));
}
function clear(notify = true) {
  if (notify) emit("unavailable");
  if (slotResizeTimer) clearTimeout(slotResizeTimer);
  slotResizeTimer = undefined;
  if (passwordConfirmation.value) cancelPasswordConfirmation();
  if (session.value) void revokePluginSession(session.value).catch(() => {});
  generation++;
  controller.abort();
  controller = new AbortController();
  session.value = null;
  connectionWarning.value = false;
  pending.clear();
  failedReads.clear();
  loaded = false;
  slotReady.value = false;
  height.value = props.slot ? 160 : 400;
}
async function load() {
  clear(false);
  error.value = "";
  if (props.checkout) emit("checkoutStatus", { state: "loading" });
  const current = generation;
  slotResizeTimer = setTimeout(() => {
    if (current === generation && !slotReady.value) { clear(); error.value = '加载超时，请重试。' }
  }, 8000);
  try {
    const value = props.slot
      ? await createPluginSlotSession(props.pluginId, props.slot, props.targetUserId || 0, controller.signal)
      : await createPluginSession(props.pluginId, props.pageId || "", props.surface, !!props.configuration, controller.signal);
    if (current === generation) session.value = value;
    else void revokePluginSession(value).catch(() => {});
  } catch {
    if (current === generation) {
      if (slotResizeTimer) clearTimeout(slotResizeTimer);
      slotResizeTimer = undefined;
      error.value = "扩展不可用、已停用或当前账户无权访问。";
      emit('unavailable');
    }
  }
}
function onLoad() {
  if (loaded) {
    clear();
    error.value = "扩展页面已导航，会话已关闭。";
  } else {
    loaded = true;
    revealSlot();
  }
}
function revealSlot() {
  if (slotReady.value) return;
  slotReady.value = true;
  if (slotResizeTimer) clearTimeout(slotResizeTimer);
  slotResizeTimer = undefined;
  emit('ready');
}
async function receive(event: MessageEvent) {
  const s = session.value,
    message = event.data;
  if (
    !s ||
    event.source !== frame.value?.contentWindow ||
    !message ||
    message.source !== "zboard-plugin-ui" ||
    message.bridge_token !== s.bridge_token
  )
    return;
  if (typeof message.type !== "string") return;
  if (message.type === "ui.resize") {
    if (Number.isFinite(message.height)) {
      height.value = Math.max(props.slot ? 0 : 320, Math.min(1000, Math.ceil(message.height)));
      if (props.slot) {
        revealSlot();
        if (slotResizeTimer) clearTimeout(slotResizeTimer);
        slotResizeTimer = undefined;
      }
    }
    return;
  }
  if (message.type === "plugin.ready") { revealSlot(); return; }
  if (message.type === "checkout.status" && props.slot && paymentSlots.includes(props.slot.slot)) {
    try { emit("checkoutStatus", paymentStatus(message)); }
    catch { emit("unavailable"); }
    return;
  }
  if (message.type === "checkout.options" && props.slot && paymentSlots.includes(props.slot.slot)) {
    try { emit("checkoutOptions", paymentOptions(message.options)); revealSlot(); }
    catch { emit("unavailable"); }
    return;
  }
  if (
    typeof message.request_id !== "string" ||
    !/^[a-zA-Z0-9_-]{1,80}$/.test(message.request_id) ||
    pending.size >= 8 ||
    pending.has(message.request_id)
  )
    return;
  if (
    !["checkout.context", "capabilities.list", "capabilities.invoke", "context.load", "config.revision", "config.load", "config.save", "config.test", "storage.head", "storage.get", "storage.put", "storage.delete", "page.call", "identity.providers.list", "identity.bindings.list", "identity.login.start", "identity.bind.start", "identity.binding.unlink"].includes(
      message.type,
    )
  )
    return;
  const current = generation;
  pending.add(message.request_id);
  const respond = (value: Record<string, unknown>) => {
    if (current === generation && session.value?.token === s.token)
      frame.value?.contentWindow?.postMessage(
        {
          source: "zboard-plugin-host",
          bridge_token: s.bridge_token,
          request_id: message.request_id,
          ...value,
        },
        "*",
      );
  };
  try {
    if (message.type.startsWith("capabilities.") && (props.surface !== "account" || !["business", "slot"].includes(s.purpose))) throw new Error("denied");
    if (message.type.startsWith("config.") && s.purpose !== "configuration")
      throw new Error("denied");
    if (message.type.startsWith("storage.") && props.surface !== "admin") throw new Error("denied");
    const confirmedPassword = props.surface === "account" && (message.type === "identity.bind.start" || message.type === "identity.binding.unlink")
      ? await requestPasswordConfirmation()
      : "";
    const identityPayload = message.type === "identity.login.start"
      ? { provider_id: message.provider_id }
      : message.type === "identity.bind.start"
        ? { provider_id: message.provider_id,  }
        : message.type === "identity.binding.unlink"
          ? { identity_id: message.identity_id,  }
          : {};
    const payload = message.type === "capabilities.invoke" ? { operation: message.operation, input: message.input } : message.type.startsWith("identity.")
      ? identityPayload
      : message.type === "page.call"
        ? { action: message.action, payload: message.payload }
      : message.type.startsWith("storage.") ? { key: message.key, revision: message.revision, value: message.value } :
      message.type === "config.save"
        ? { revision: message.revision, config: message.config }
        : {};
    if (JSON.stringify(payload).length > 65_536) throw new Error("too large");
    if (message.type === "checkout.context") {
      if (!props.slot || !paymentSlots.includes(props.slot.slot) || !props.checkout) throw new Error("denied");
      const context = props.checkout.order_id
        ? await pluginBridge(s, "checkout.context", { order_id: props.checkout.order_id }, controller.signal)
        : { currency: props.checkout.currency, currency_precision: 2, order_id: null };
      respond({ ok: true, result: { ...context, presentation: 'host' } }); return;
    }
    const result = confirmedPassword
      ? await pluginBridge(s, message.type, payload, controller.signal, confirmedPassword)
      : await pluginBridge(s, message.type, payload, controller.signal);
    if (current !== generation || session.value?.token !== s.token) return;
    failedReads.delete(`${message.type}:${message.operation || ''}`);
    if (message.type === "identity.login.start" || message.type === "identity.bind.start") {
      const raw = typeof result.authorization_url === "string" ? result.authorization_url : "";
      const target = new URL(raw);
      const localHTTP = target.protocol === "http:" && ["localhost", "127.0.0.1", "[::1]"].includes(target.hostname);
      if (target.username || target.password || (target.protocol !== "https:" && !localHTTP)) throw new Error("unsafe navigation");
      if (message.type === "identity.login.start" && props.beforeIdentityLogin) {
        if (props.surface !== "public" || props.slot?.slot !== "auth.login.methods") throw new Error("denied");
        // Recovery is prepared only after the host has validated the actual
        // provider URL, immediately before leaving the mounted editor.
        if (!props.beforeIdentityLogin()) throw new Error("尚未离开当前页面，请先处理页面中的恢复提示。");
      }
      window.location.assign(target.href);
    }
    const payloadResult =
      message.type === "context.load"
        ? { ...result, theme: hostThemePayload() }
        : result;
    respond({ ok: true, result: payloadResult });
  } catch (cause: any) {
    if (cause?.response?.status === 401) clearAccountConfirmation();
    const read = ['context.load','identity.providers.list','identity.bindings.list','capabilities.list'].includes(message.type) || message.type === 'capabilities.invoke' && ['metering.usage.query','subscriptions.owned.list','subscriptions.owned.get','messages.owned.list','messages.owned.get'].includes(message.operation);
    if (read && !props.managed && current === generation) failedReads.add(`${message.type}:${message.operation || ''}`);
    const failure = pluginActionFailure(cause);
    respond(failure
      ? { ok: false, error: failure.message, code: failure.code, source_kind: failure.source, plugin_code: failure.plugin_code, retryable: failure.retryable }
      : { ok: false, error: cause?.response?.data?.message || "操作已取消或未完成，请重试。", code: cause?.response?.data?.error?.code || "temporary_unavailable" });
  } finally {
    if (current === generation) pending.delete(message.request_id);
  }
}
async function verify() {
  const s = session.value;
  if (!s || document.hidden || verifying) return;
  verifying = true;
  try {
    await pluginBridge(s, "context.load", {}, controller.signal);
    if (session.value?.token === s.token) connectionWarning.value = false;
  } catch (cause: any) {
    if (session.value?.token !== s.token) return;
    if ([401, 403].includes(cause?.response?.status)) {
      clear();
      error.value = "此内容已过期或访问权限已变化，请重新加载。";
    } else {
      // A failed connectivity check must not discard an in-progress form.
      connectionWarning.value = true;
    }
  } finally {
    verifying = false;
  }
}
async function checkoutAction(orderId: number, action: string, payload: Record<string, unknown>) {
  if (!session.value || error.value || !props.slot || !paymentSlots.includes(props.slot.slot)) throw new Error("支付扩展不可用，请重试加载。");
  return currentSessionCall("checkout.call", { order_id: orderId, action, payload });
}
async function checkoutContext(orderId: number) {
  if (!session.value || error.value) throw new Error("支付扩展不可用。");
  return currentSessionCall("checkout.context", { order_id: orderId });
}
async function currentSessionCall(type: string, payload: Record<string, unknown>) {
  const s = session.value, current = generation;
  if (!s) throw new Error("扩展会话已失效，请重新加载。");
  try {
    const result = await pluginBridge(s, type, payload, controller.signal);
    if (current !== generation || session.value?.token !== s.token) throw new Error("扩展会话已失效，请重新加载。");
    return result;
  } catch (cause) {
    if (current !== generation || session.value?.token !== s.token) throw new Error("扩展会话已失效，请重新加载。");
    throw cause;
  }
}
defineExpose({ checkoutAction, checkoutContext });
watch(
  () => [props.pluginId, props.pageId, props.slot?.id, props.slot?.slot, props.surface, props.configuration, props.targetUserId],
  load,
);
watch(
  () => app.token,
  () => {
    clearAccountConfirmation(); clear();
    error.value = "登录状态已变化，请重新加载扩展。";
  },
);
onMounted(() => {
  window.addEventListener("message", receive);
  window.addEventListener("focus", verify);
  if (typeof MutationObserver !== "undefined") {
    themeObserver = new MutationObserver(() => pushHostTheme());
    themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
  }
  timer = setInterval(verify, 15_000);
  void load();
});
onBeforeUnmount(() => {
  clear(false);
  if (timer) clearInterval(timer);
  themeObserver?.disconnect();
  themeObserver = undefined;
  window.removeEventListener("message", receive);
  window.removeEventListener("focus", verify);
});
</script>
<style scoped>
.plugin-frame {
  min-width: 0;
  width: 100%;
}
.plugin-frame iframe {
  display: block;
  width: 100%;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: var(--surface);
  color-scheme: inherit;
}
.plugin-frame--slot iframe { border: 0; border-radius: 0; background: transparent; }
.plugin-frame-toolbar { display: flex; align-items: center; gap: 4px; justify-content: flex-end; height: 28px; }
.plugin-frame-working { display: grid; place-items: center; color: var(--muted-foreground); margin-right: auto; }
.plugin-read-error { position: absolute; z-index: 2; inset: 0 0 auto; display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 8px 12px; background: var(--surface); border-bottom: 1px solid var(--line); color: var(--muted-foreground); font-size: 12px; }
.plugin-frame-toolbar :deep(button) { height: 24px; font-size: 12px; }
.plugin-viewport { position: relative; min-height: 400px; }
.plugin-frame--slot:not(.plugin-frame--managed) .plugin-viewport { height: calc(var(--plugin-slot-height) - 28px); min-height: 0; overflow: auto; overscroll-behavior: contain; }
.plugin-frame--slot:not(.plugin-frame--managed) .plugin-viewport--expanded { height: min(70vh, 1000px); }
.plugin-frame-placeholder { position: absolute; inset: 0; background: var(--surface-neutral); border-radius: 6px; }
.plugin-viewport > .plugin-state { min-height: 100%; box-sizing: border-box; }
.plugin-frame--managed { height: 0; min-height: 0; overflow: hidden; }
.plugin-frame--managed iframe { visibility: hidden; pointer-events: none; }
.plugin-frame--managed .plugin-viewport { min-height: 0; }
.plugin-state--connection { position: absolute; z-index: 1; top: 0; left: 0; right: 0; }
.plugin-frame--slot-pending iframe { visibility: hidden; pointer-events: none; }
.plugin-state { display: flex; align-items: center; justify-content: space-between; gap: 16px; padding: 16px; border: 1px solid var(--line); border-radius: 12px; background: var(--surface); color: var(--muted); }
.plugin-state strong { color: var(--text); font-size: 14px; }
.plugin-state p { margin: 4px 0 0; line-height: 1.6; }
.plugin-state button { flex-shrink: 0; }
.plugin-state--connection { margin-bottom: 12px; }
@media (max-width: 520px) { .plugin-state { align-items: flex-start; flex-direction: column; } }
.plugin-confirm-backdrop { position: fixed; z-index: 10000; inset: 0; display: grid; place-items: center; padding: 20px; background: var(--navigation-scrim); }
.plugin-confirm { width: min(420px, 100%); max-height: calc(100dvh - 40px); overflow: auto; overscroll-behavior: contain; overflow-wrap: anywhere; padding: 22px; border: 1px solid var(--line); border-radius: 14px; background: var(--surface); box-shadow: 0 20px 60px var(--sidebar-shadow); }
.plugin-confirm h2 { margin: 0 0 6px; }
.plugin-confirm p { padding: 0; margin: 0 0 16px; }
.plugin-confirm label { display: block; margin-bottom: 6px; font-weight: 650; }
.plugin-confirm input { width: 100%; padding: 10px 12px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface); color: inherit; }
.plugin-confirm div { display: flex; justify-content: flex-end; gap: 8px; margin-top: 18px; }
</style>
