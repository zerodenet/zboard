/**
 * Lightweight zero-dependency ZBoard Plugin UI Bridge helper.
 * Compatible with ZBoard ui_bridge v1 hosts (with or without theme sync).
 */
;(function (globalScope) {
  function applyTheme(theme) {
    if (!theme || typeof theme !== 'object') return
    var root = document.documentElement
    if (theme.mode === 'dark') {
      root.classList.add('dark')
      root.style.colorScheme = 'dark'
    } else if (theme.mode === 'light') {
      root.classList.remove('dark')
      root.style.colorScheme = 'light'
    }
    var tokens = theme.tokens
    if (tokens && typeof tokens === 'object') {
      Object.keys(tokens).forEach(function (name) {
        if (name.indexOf('--') === 0 && typeof tokens[name] === 'string') {
          root.style.setProperty(name, tokens[name])
        }
      })
    }
  }

  function createBridge(options) {
    var opts = options || {}
    var timeoutMs = typeof opts.timeoutMs === 'number' ? opts.timeoutMs : 15000
    var autoTheme = opts.autoTheme !== false
    var autoResize = opts.autoResize !== false
    var token = new URLSearchParams(location.hash.slice(1)).get('bridge_token') || ''
    var pending = new Map()
    var themeListeners = new Set()
    var seq = 0
    var resizeObserver = null

    function post(message) {
      if (!token || !globalScope.parent) return
      globalScope.parent.postMessage(
        Object.assign({ source: 'zboard-plugin-ui', bridge_token: token }, message),
        '*',
      )
    }

    function onMessage(event) {
      var msg = event.data
      if (event.source !== globalScope.parent || !msg || msg.source !== 'zboard-plugin-host' || msg.bridge_token !== token) {
        return
      }
      if (msg.type === 'theme.changed' && msg.theme) {
        if (autoTheme) applyTheme(msg.theme)
        themeListeners.forEach(function (fn) {
          try { fn(msg.theme) } catch (_) {}
        })
        return
      }
      if (typeof msg.request_id !== 'string' || !pending.has(msg.request_id)) return
      var entry = pending.get(msg.request_id)
      pending.delete(msg.request_id)
      clearTimeout(entry.timer)
      if (msg.ok) {
        if (entry.type === 'context.load' && msg.result && msg.result.theme && autoTheme) {
          applyTheme(msg.result.theme)
        }
        entry.resolve(msg.result)
      } else {
        var err = new Error(msg.error || 'Plugin host request failed')
        err.code = msg.code || 'unknown'
        err.pluginCode = msg.plugin_code
        err.retryable = msg.retryable
        entry.reject(err)
      }
    }

    function call(type, payload) {
      if (!token) return Promise.reject(new Error('Missing bridge_token'))
      var requestId = 'req_' + ++seq + '_' + Date.now().toString(36)
      return new Promise(function (resolve, reject) {
        var timer = setTimeout(function () {
          pending.delete(requestId)
          reject(new Error('Host request timed out'))
        }, timeoutMs)
        pending.set(requestId, { type: type, resolve: resolve, reject: reject, timer: timer })
        post(Object.assign({}, payload || {}, { type: type, request_id: requestId }))
      })
    }

    function reportHeight(height) {
      var h = typeof height === 'number' ? height : document.documentElement.scrollHeight
      if (Number.isFinite(h)) post({ type: 'ui.resize', height: Math.ceil(h) })
    }

    function ready() {
      post({ type: 'plugin.ready' })
      if (autoResize) reportHeight()
    }

    function onThemeChange(listener) {
      if (typeof listener === 'function') themeListeners.add(listener)
      return function () { themeListeners.delete(listener) }
    }

    function destroy() {
      globalScope.removeEventListener('message', onMessage)
      if (resizeObserver) resizeObserver.disconnect()
      pending.forEach(function (entry) {
        clearTimeout(entry.timer)
        entry.reject(new Error('Bridge destroyed'))
      })
      pending.clear()
      themeListeners.clear()
    }

    globalScope.addEventListener('message', onMessage)
    globalScope.addEventListener('pagehide', destroy, { once: true })

    if (autoResize && typeof ResizeObserver !== 'undefined' && document.body) {
      resizeObserver = new ResizeObserver(function () { reportHeight() })
      resizeObserver.observe(document.body)
    }

    return {
      call: call,
      loadContext: function () { return call('context.load') },
      ready: ready,
      reportHeight: reportHeight,
      onThemeChange: onThemeChange,
      applyTheme: applyTheme,
      destroy: destroy,
    }
  }

  globalScope.ZBoardPluginBridge = { create: createBridge, applyTheme: applyTheme }
})(window)
