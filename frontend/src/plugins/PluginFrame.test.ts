import { flushPromises, mount } from "@vue/test-utils";
import { beforeEach, describe, expect, it, vi } from "vitest";
import PluginFrame from "./PluginFrame.vue";
const mocks = vi.hoisted(() => ({
  create: vi.fn(),
  createSlot: vi.fn(),
  bridge: vi.fn(),
  revoke: vi.fn(),
}));
const security = vi.hoisted(() => ({ proof: '', confirm: vi.fn() }));
vi.mock('../api/accountSecurity', () => ({ accountConfirmation: () => security.proof, clearAccountConfirmation: () => { security.proof = '' }, confirmAccountPassword: security.confirm }));
vi.mock("../stores/app", () => ({ useAppStore: () => ({ token: "" }) }));
vi.mock("../api/plugins", () => ({
  createPluginSession: mocks.create,
  createPluginSlotSession: mocks.createSlot,
  pluginBridge: mocks.bridge,
  revokePluginSession: mocks.revoke,
}));
const session = {
  token: "asset-token",
  bridge_token: "secret",
  url: "/api/v1/plugin-assets/asset-token/ui/index.html",
  purpose: "business",
  generation: 2,
};
const render = () =>
  mount(PluginFrame, {
    props: { pluginId: "example.welcome", pageId: "home", surface: "public" },
  });
function send(
  wrapper: ReturnType<typeof render>,
  type: string,
  changes: Record<string, unknown> = {},
  source?: Window,
) {
  const event = new MessageEvent("message", {
    data: {
      source: "zboard-plugin-ui",
      bridge_token: "secret",
      request_id: "request1",
      type,
      ...changes,
    },
  });
  Object.defineProperty(event, "source", {
    value: source || wrapper.get("iframe").element.contentWindow,
  });
  window.dispatchEvent(event);
}
describe("plugin iframe boundary", () => {
  const loginSlot = { id: 'login', surface: 'public' as const, slot: 'auth.login.methods', title: 'Provider login', entrypoint: 'ui/login.html' }
  async function loginFrame(beforeIdentityLogin: () => boolean) {
    mocks.createSlot.mockResolvedValue({ ...session, url: 'about:blank', purpose: 'slot', slot: 'auth.login.methods' })
    const wrapper = mount(PluginFrame, { attachTo: document.body, props: { pluginId: 'example.login', surface: 'public', slot: loginSlot, beforeIdentityLogin } })
    await flushPromises()
    return wrapper
  }
  it('prepares recovery for the exact provider only after validating its authorization URL', async () => {
    const events: string[] = []
    const prepare = vi.fn(() => { events.push('prepare'); return true })
    const navigate = vi.spyOn(window.location, 'assign').mockImplementation(() => { events.push('navigate') })
    const wrapper = await loginFrame(prepare)
    mocks.bridge.mockResolvedValueOnce({ authorization_url: 'https://login.example.test/authorize?state=opaque' })
    send(wrapper, 'identity.login.start', { provider_id: 'configured-provider', authorization_url: 'https://forged.test', actor_id: 999 })
    await flushPromises()
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), 'identity.login.start', { provider_id: 'configured-provider' }, expect.any(AbortSignal))
    expect(events).toEqual(['prepare', 'navigate'])
    expect(navigate).toHaveBeenCalledWith('https://login.example.test/authorize?state=opaque')
    wrapper.unmount()
  })
  it('keeps the editor when recovery refuses navigation and reports that refusal to the selected plugin', async () => {
    const prepare = vi.fn(() => false)
    const navigate = vi.spyOn(window.location, 'assign').mockImplementation(() => {})
    const wrapper = await loginFrame(prepare)
    const posted = vi.spyOn(wrapper.get('iframe').element.contentWindow!, 'postMessage')
    mocks.bridge.mockResolvedValueOnce({ authorization_url: 'https://login.example.test/authorize' })
    send(wrapper, 'identity.login.start', { provider_id: 'configured-provider' }); await flushPromises()
    expect(prepare).toHaveBeenCalledOnce()
    expect(navigate).not.toHaveBeenCalled()
    expect(posted).toHaveBeenCalledWith(expect.objectContaining({ ok: false }), '*')
    wrapper.unmount()
  })
  it.each(['javascript:alert(1)', 'http://remote.example.test/login', 'https://user:password@example.test/login'])('does not discard recovery for unsafe provider URL %s', async authorization_url => {
    const prepare = vi.fn(() => true)
    const navigate = vi.spyOn(window.location, 'assign').mockImplementation(() => {})
    const wrapper = await loginFrame(prepare)
    mocks.bridge.mockResolvedValueOnce({ authorization_url })
    send(wrapper, 'identity.login.start', { provider_id: 'configured-provider' }); await flushPromises()
    expect(prepare).not.toHaveBeenCalled(); expect(navigate).not.toHaveBeenCalled()
    wrapper.unmount()
  })
  it('ignores authorization from a replaced plugin generation without touching the editor', async () => {
    const prepare = vi.fn(() => true)
    const navigate = vi.spyOn(window.location, 'assign').mockImplementation(() => {})
    const wrapper = await loginFrame(prepare)
    let release!: (value: any) => void
    mocks.bridge.mockImplementationOnce(() => new Promise(resolve => { release = resolve }))
    send(wrapper, 'identity.login.start', { provider_id: 'configured-provider' }); await flushPromises()
    await wrapper.setProps({ pluginId: 'example.replacement' }); await flushPromises()
    release({ authorization_url: 'https://login.example.test/authorize' }); await flushPromises()
    expect(prepare).not.toHaveBeenCalled(); expect(navigate).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('preserves public plugin error details without changing the bridge sender identity', async () => {
    const wrapper = mount(PluginFrame, { attachTo: document.body, props: { pluginId: 'example.welcome', pageId: 'home', surface: 'account' } }); await flushPromises()
    const posted = vi.spyOn(wrapper.get('iframe').element.contentWindow!, 'postMessage')
    mocks.bridge.mockRejectedValueOnce({ response: { status: 422, data: { code: 422, message: 'Resource busy', error: { version: 1, source: 'plugin', code: 'plugin_action_rejected', plugin_code: 'session_expired', retryable: false } } } })
    send(wrapper, 'page.call', { action: 'resource.use', payload: {} }); await flushPromises()
    expect(posted).toHaveBeenCalledWith(expect.objectContaining({ source: 'zboard-plugin-host', ok: false, code: 'plugin_action_rejected', source_kind: 'plugin', plugin_code: 'session_expired', error: 'Resource busy', retryable: false }), '*')
    expect(mocks.bridge).toHaveBeenCalledOnce()
    expect(wrapper.find('iframe').exists()).toBe(true)
    wrapper.unmount()
  })
  it('rejects a managed action result after the frame session is replaced', async () => {
    let resolve!: (value: any) => void
    const wrapper = mount(PluginFrame, { props: { pluginId: 'example.welcome', surface: 'account', slot: { id: 'checkout', slot: 'account.checkout.payment', surface: 'account', title: 'Checkout', entrypoint: 'ui/index.html' }, checkout: { currency: 'CNY' } } }); await flushPromises()
    mocks.bridge.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const attempt = (wrapper.vm as any).checkoutAction(1, 'resource.use', {}).catch((cause: Error) => cause)
    await wrapper.setProps({ pluginId: 'example.replaced' }); await flushPromises()
    resolve({ checkout_url: 'https://example.test' })
    expect((await attempt).message).toContain('会话已失效')
    wrapper.unmount()
  })
  beforeEach(() => {
    security.proof = '';
    security.confirm.mockImplementation(async () => { security.proof = 'host-proof'; return security.proof });
    mocks.create.mockResolvedValue({ ...session });
    mocks.createSlot.mockResolvedValue({ ...session, purpose: "slot", slot: "account.security.identities" });
    mocks.bridge.mockResolvedValue({ surface: "public" });
    mocks.revoke.mockResolvedValue({});
  });
  it("isolates the frame and rejects other windows, bad tokens and core commands", async () => {
    const wrapper = render();
    await flushPromises();
    expect(wrapper.get("iframe").attributes("sandbox")).toBe("allow-scripts");
    send(wrapper, "context.load", {}, window);
    send(wrapper, "context.load", { bridge_token: "wrong" });
    send(wrapper, "users.credentials.rotate");
    send(wrapper, "storage.get", { key: "private" });
    send(wrapper, "config.save", { config: {} });
    await flushPromises();
    expect(mocks.bridge).not.toHaveBeenCalled();
    send(wrapper, "context.load");
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledTimes(1);
    wrapper.unmount();
    expect(mocks.revoke).toHaveBeenCalledWith(
      expect.objectContaining({ token: session.token }),
    );
  });
  it("revokes a session returned after its component was removed", async () => {
    let resolve!: (value: typeof session) => void;
    mocks.create.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const wrapper = render();
    wrapper.unmount();
    resolve(session);
    await flushPromises();
    expect(mocks.revoke).toHaveBeenCalledWith(session);
  });
  it("closes the frame after navigation and after host revocation", async () => {
    const wrapper = render();
    await flushPromises();
    await wrapper.get("iframe").trigger("load");
    await wrapper.get("iframe").trigger("load");
    await flushPromises();
    expect(wrapper.find("iframe").exists()).toBe(false);
    expect(mocks.revoke).toHaveBeenCalled();
    wrapper.unmount();
  });
  it("forwards only the administrator session storage key, revision and value", async () => {
    security.proof = '';
    security.confirm.mockImplementation(async () => { security.proof = 'host-proof'; return security.proof });
    mocks.create.mockResolvedValue({ ...session, purpose: 'business' });
    const wrapper = mount(PluginFrame, { props: { pluginId: 'example.storage', pageId: 'home', surface: 'admin' } });
    await flushPromises();
    send(wrapper, 'storage.put', { key: 'cursor', revision: 2, value: { offset: 10 }, plugin_id: 'other.plugin' });
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), 'storage.put', { key: 'cursor', revision: 2, value: { offset: 10 } }, expect.any(AbortSignal));
    send(wrapper, 'storage.head', { key: 'cursor', plugin_id: 'other.plugin' });
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), 'storage.head', { key: 'cursor', revision: undefined, value: undefined }, expect.any(AbortSignal));
    wrapper.unmount();
  });
  it("forwards write-only configuration revision without plugin-selected authority", async () => {
    mocks.create.mockResolvedValue({ ...session, purpose: "configuration" });
    const wrapper = mount(PluginFrame, { props: { pluginId: "example.writer", pageId: "settings", surface: "admin", configuration: true } });
    await flushPromises();
    send(wrapper, "config.revision", { plugin_id: "other.plugin" });
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), "config.revision", {}, expect.any(AbortSignal));
    wrapper.unmount();
  });
  it("forwards account capability input without caller-selected authority", async () => {
    const wrapper = mount(PluginFrame, { props: { pluginId: 'example.reports', pageId: 'home', surface: 'account' } });
    await flushPromises();
    send(wrapper, 'capabilities.invoke', { operation: 'metering.usage.query', input: { bucket: 'day' }, user_id: 99, administrative: true, plugin_id: 'other.plugin' });
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), 'capabilities.invoke', { operation: 'metering.usage.query', input: { bucket: 'day' } }, expect.any(AbortSignal));
    wrapper.unmount();
  });
  it("forwards page actions without plugin or actor substitution fields", async () => {
    const wrapper = mount(PluginFrame, { props: { pluginId: "example.page", pageId: "devices", surface: "account" } });
    await flushPromises();
    send(wrapper, "page.call", { action: "devices.list", payload: { cursor: "next" }, actor_id: "999", plugin_id: "other.plugin" });
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledWith(
      expect.anything(),
      "page.call",
      { action: "devices.list", payload: { cursor: "next" } },
      expect.any(AbortSignal),
    );
    wrapper.unmount();
  });
  it("forwards page actions without plugin or actor substitution fields", async () => {
    const wrapper = mount(PluginFrame, { props: { pluginId: "example.page", pageId: "devices", surface: "account" } });
    await flushPromises();
    send(wrapper, "page.call", { action: "devices.list", payload: { cursor: "next" }, actor_id: "999", plugin_id: "other.plugin" });
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledWith(
      expect.anything(),
      "page.call",
      { action: "devices.list", payload: { cursor: "next" } },
      expect.any(AbortSignal),
    );
    wrapper.unmount();
  });
  it("creates a target-scoped slot session and forwards only identity bridge fields", async () => {
    const slot = { id: "admin-user-identities", surface: "admin" as const, slot: "admin.user.identities", title: "OAuth", entrypoint: "ui/admin-user.html" };
    const wrapper = mount(PluginFrame, { props: { pluginId: "zboard.oauth", slot, surface: "admin", targetUserId: 9 } });
    await flushPromises();
    expect(mocks.createSlot).toHaveBeenCalledWith("zboard.oauth", slot, 9, expect.any(AbortSignal));
    send(wrapper, "identity.bindings.list", { target_user_id: 88, password: "ignored", plugin_id: "other.plugin" });
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), "identity.bindings.list", {}, expect.any(AbortSignal));
    wrapper.unmount();
  });
  it("collects account confirmation in the host and never trusts a plugin-supplied password", async () => {
    const slot = { id: "account-identities", surface: "account" as const, slot: "account.security.identities", title: "OAuth", entrypoint: "ui/account.html" };
    const wrapper = mount(PluginFrame, { props: { pluginId: "zboard.oauth", slot, surface: "account" } });
    await flushPromises();
    send(wrapper, "identity.binding.unlink", { identity_id: "binding", password: "plugin-controlled" });
    await flushPromises();
    expect(mocks.bridge).not.toHaveBeenCalled();
    await wrapper.get("#plugin-confirm-password").setValue("host-confirmed");
    await wrapper.findAll(".plugin-confirm button")[1].trigger("click");
    await flushPromises();
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), "identity.binding.unlink", { identity_id: "binding" }, expect.any(AbortSignal), "host-proof");
    expect(security.confirm).toHaveBeenCalledWith("host-confirmed");
    send(wrapper, "identity.binding.unlink", { identity_id: "second" });
    await flushPromises();
    expect(wrapper.find('#plugin-confirm-password').exists()).toBe(false);
    expect(security.confirm).toHaveBeenCalledTimes(1);
    wrapper.unmount();
  });

  it("retains the frame on a network failure and clears the warning after recovery", async () => {
    const wrapper = render();
    await flushPromises();
    const frame = wrapper.get('iframe').element;
    mocks.bridge.mockRejectedValueOnce(new Error('Network Error'));
    window.dispatchEvent(new Event('focus'));
    await flushPromises();
    expect(wrapper.get('iframe').element).toBe(frame);
    expect(wrapper.text()).toContain('连接暂时中断');
    window.dispatchEvent(new Event('focus'));
    await flushPromises();
    expect(wrapper.text()).not.toContain('连接暂时中断');
    wrapper.unmount();
  });
  it("closes invalid sessions and offers a styled reload action", async () => {
    const wrapper = render();
    await flushPromises();
    mocks.bridge.mockRejectedValueOnce({ response: { status: 403 } });
    window.dispatchEvent(new Event('focus'));
    await flushPromises();
    expect(wrapper.find('iframe').exists()).toBe(false);
    expect(wrapper.get('[role="alert"]').text()).toContain('访问权限已变化');
    await wrapper.get('[role="alert"] button').trigger('click');
    await flushPromises();
    expect(wrapper.find('iframe').exists()).toBe(true);
    wrapper.unmount();
  });
  it("keeps the host viewport stable while isolated content reports its intrinsic height", async () => {
    const slot = { id: 'login', surface: 'public' as const, slot: 'auth.login.methods', title: 'OAuth', entrypoint: 'ui/login.html' };
    const wrapper = mount(PluginFrame, { props: { pluginId: 'zboard.oauth', slot, surface: 'public' } });
    await flushPromises();
    expect(wrapper.classes()).toContain('plugin-frame--slot-pending');
    send(wrapper, 'ui.resize', { height: 42 });
    await flushPromises();
    expect(wrapper.get('iframe').attributes('style')).toContain('42px');
    expect(wrapper.classes()).not.toContain('plugin-frame--slot-pending');
    expect(wrapper.emitted('ready')).toHaveLength(1);
    wrapper.unmount();
  });

  it("reveals a loaded legacy frame without waiting for a resize timer", async () => {
    const slot = { id: 'login', surface: 'public' as const, slot: 'auth.login.methods', title: 'OAuth', entrypoint: 'ui/login.html' };
    const wrapper = mount(PluginFrame, { props: { pluginId: 'zboard.oauth', slot, surface: 'public' } });
    await flushPromises();
    vi.useFakeTimers();
    try {
      await wrapper.get('iframe').trigger('load');
      vi.advanceTimersByTime(3000);
      await flushPromises();
      expect(wrapper.find('iframe').exists()).toBe(true);
      expect(wrapper.get('iframe').attributes('style')).toContain('160px');
      expect(wrapper.find('[role="alert"]').exists()).toBe(false);
      expect(wrapper.classes()).not.toContain('plugin-frame--slot-pending');
      expect(wrapper.emitted('ready')).toHaveLength(1);
    } finally {
      wrapper.unmount();
      vi.useRealTimers();
    }
  });

  it('shows a host-owned read failure without removing the isolated frame or replaying operations', async () => {
    const slot={id:'security',surface:'account' as const,slot:'account.security.identities',title:'外部账号',entrypoint:'ui/index.html'}
    const wrapper=mount(PluginFrame,{props:{pluginId:'example.login',surface:'account',slot,reservedHeight:224}})
    await flushPromises();await wrapper.get('iframe').trigger('load')
    mocks.bridge.mockRejectedValueOnce({response:{status:503,data:{message:'offline'}}})
    send(wrapper,'identity.providers.list');await flushPromises()
    expect(wrapper.get('.plugin-read-error').text()).toContain('外部账号')
    expect(wrapper.get('iframe').attributes('sandbox')).toBe('allow-scripts')
    expect(wrapper.attributes('style')).toContain('224px')
    const calls=mocks.bridge.mock.calls.length;await flushPromises();expect(mocks.bridge).toHaveBeenCalledTimes(calls)
    mocks.bridge.mockResolvedValueOnce([]);send(wrapper,'identity.providers.list',{request_id:'retry-read'});await flushPromises()
    expect(wrapper.find('.plugin-read-error').exists()).toBe(false)
    wrapper.unmount()
  })

  it('ends a hanging slot startup with a visible retry while keeping the sandbox and host height', async () => {
    vi.useFakeTimers()
    mocks.createSlot.mockImplementationOnce(() => new Promise(() => {}))
    const slot = {id:'slow',surface:'account' as const,slot:'account.overview.cards',title:'服务信息',entrypoint:'ui/index.html'}
    const wrapper = mount(PluginFrame,{props:{pluginId:'example.slow',slot,surface:'account',reservedHeight:224}})
    await flushPromises()
    expect(wrapper.attributes('style')).toContain('224px')
    await vi.advanceTimersByTimeAsync(8000)
    expect(wrapper.get('[role="alert"]').text()).toContain('加载超时')
    expect(wrapper.attributes('style')).toContain('224px')
    wrapper.unmount();vi.useRealTimers()
  })

  it("retains a retryable host region when an optional legacy frame session fails", async () => {
    const slot = { id: 'login', surface: 'public' as const, slot: 'auth.login.methods', title: 'OAuth', entrypoint: 'ui/login.html' };
    mocks.createSlot.mockRejectedValueOnce(new Error('unavailable'));
    const wrapper = mount(PluginFrame, { props: { pluginId: 'zboard.oauth', slot, surface: 'public', optional: true } });
    await flushPromises();
    expect(wrapper.find('.plugin-frame').exists()).toBe(true);
    expect(wrapper.get('[role="alert"]').text()).toContain('暂不可用');
    wrapper.unmount();
  });

});

describe('checkout slot boundary', () => {
  it('only accepts payment status from the authenticated owning iframe', async () => {
    mocks.revoke.mockResolvedValue({})
    mocks.createSlot.mockResolvedValue({ ...session, purpose: 'slot', slot: 'account.checkout.payment' })
    const slot = { id: 'checkout', surface: 'account' as const, slot: 'account.checkout.payment', title: 'Payment', entrypoint: 'ui/payment.html' }
    const wrapper = mount(PluginFrame, { props: { pluginId: 'example.payment', surface: 'account', slot } })
    await flushPromises()
    send(wrapper, 'checkout.status', { state: 'error', code: 'deadline_exceeded' }, {} as Window)
    expect(wrapper.emitted('checkoutStatus')).toBeUndefined()
    send(wrapper, 'checkout.status', { state: 'error', code: 'deadline_exceeded' })
    expect(wrapper.emitted('checkoutStatus')).toEqual([[{ state: 'error', code: 'deadline_exceeded' }]])
    send(wrapper, 'checkout.status', { state: 'paid', code: '<script>' })
    expect(wrapper.emitted('checkoutStatus')).toHaveLength(1)
    wrapper.unmount()
  })
  it('supplies the host order selector and enables its own slot action without browser identity overrides', async () => {
    mocks.revoke.mockResolvedValue({})
    mocks.createSlot.mockResolvedValue({ ...session, purpose: 'slot', slot: 'account.checkout.payment' })
    const slot = { id: 'checkout', surface: 'account' as const, slot: 'account.checkout.payment', title: 'Payment', entrypoint: 'ui/payment.html' }
    const wrapper = mount(PluginFrame, { props: { pluginId: 'example.payment', surface: 'account', slot, checkout: { currency: 'CNY', order_id: 73 } } })
    await flushPromises()
    mocks.bridge.mockClear()
    send(wrapper, 'checkout.context', { order_id: 999, actor_id: 999, currency: 'USD' })
    await flushPromises()
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), 'checkout.context', { order_id: 73 }, expect.any(AbortSignal))
    mocks.bridge.mockClear()
    send(wrapper, 'page.call', { action: 'provider.options', payload: {}, plugin_id: 'other', actor_id: 'forged' })
    await flushPromises()
    expect(mocks.bridge).toHaveBeenCalledWith(expect.anything(), 'page.call', { action: 'provider.options', payload: {} }, expect.any(AbortSignal))
    mocks.bridge.mockClear()
    send(wrapper, 'checkout.call', { order_id: 999, action: 'fake.pay' })
    await flushPromises()
    expect(mocks.bridge).not.toHaveBeenCalled()
    expect(wrapper.get('iframe').attributes('sandbox')).toBe('allow-scripts')
    wrapper.unmount()
  })
  it('includes additive host theme in context.load and broadcasts theme.changed on dark mode toggle', async () => {
    mocks.revoke.mockResolvedValue({})
    mocks.create.mockResolvedValueOnce({ ...session, url: 'about:blank' })
    document.documentElement.classList.remove('dark')
    const wrapper = mount(PluginFrame, { attachTo: document.body, props: { pluginId: 'example.welcome', pageId: 'home', surface: 'public' } })
    await flushPromises()
    const posted = vi.spyOn(wrapper.get('iframe').element.contentWindow!, 'postMessage')
    mocks.bridge.mockResolvedValueOnce({ surface: 'public' })
    send(wrapper, 'context.load')
    await flushPromises()
    expect(posted).toHaveBeenCalledWith(expect.objectContaining({
      source: 'zboard-plugin-host',
      ok: true,
      result: expect.objectContaining({ surface: 'public', theme: expect.objectContaining({ mode: 'light' }) }),
    }), '*')
    posted.mockClear()
    document.documentElement.classList.add('dark')
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(posted).toHaveBeenCalledWith(expect.objectContaining({
      source: 'zboard-plugin-host',
      bridge_token: session.bridge_token,
      type: 'theme.changed',
      theme: expect.objectContaining({ mode: 'dark' }),
    }), '*')
    document.documentElement.classList.remove('dark')
    wrapper.unmount()
  })
})
