import { onUnmounted, ref, watch } from 'vue'
import { fetchNodeFlows, type NodeFlowsSnapshot } from '../api/nodeDiagnostics'
import { normalizeApiErrorMessage } from '../utils/apiError'
import { rateText } from './nodeFlowRates'

export function useNodeFlowSnapshot(node: () => number, limit: number) {
  const snapshot = ref<NodeFlowsSnapshot | null>(null)
  const loading = ref(false)
  const error = ref('')
  const lastSuccess = ref('')
  const started = ref('')
  const samples = ref<string[]>([])
  let timer: ReturnType<typeof setTimeout> | undefined
  let request: AbortController | undefined
  let delay = 5000
  let windowStart: number | undefined
  const time = () => new Date().toLocaleTimeString('zh-CN', { hour12: false })

  function record(text: string) {
    samples.value = [...samples.value.slice(-11), time() + ' · ' + text]
  }

  function stop() {
    clearTimeout(timer)
    request?.abort()
    request = undefined
    loading.value = false
  }

  async function load(manual = false) {
    if (!node() || document.hidden || request) return
    clearTimeout(timer)
    const current = new AbortController()
    request = current
    loading.value = true
    let complete = false
    try {
      const next = await fetchNodeFlows(node(), { limit, no_ssh: !manual }, current.signal)
      if (request !== current) return
      if (next.node_id !== node()) throw new Error('节点不匹配，请重试')
      error.value = ''
      const live = next.source !== 'event_cache'
      complete = live && !next.partial
      if (complete) lastSuccess.value = next.captured_at || new Date().toISOString()
      if (next.stats?.since_unix_ms && windowStart && next.stats.since_unix_ms !== windowStart) record('缺口 · 统计窗口切换')
      if (next.stats?.since_unix_ms) windowStart = next.stats.since_unix_ms
      const stats = next.stats
      record(live && stats ? stats.active_sessions + ' 条 · ' + rateText(stats) +
        (next.partial || stats.upload_bps == null || stats.download_bps == null ? ' · 部分缺口' : '') : '缺口 · ' + (live ? '未取得统计' : '仅有缓存'))
      snapshot.value = next
    } catch (cause) {
      if (request !== current) return
      error.value = normalizeApiErrorMessage(cause, '读取节点连接与设备视图失败。')
      record('缺口 · 读取失败')
    } finally {
      if (request === current) {
        loading.value = false
        request = undefined
        delay = complete ? 5000 : Math.min(delay * 2, 60000)
        timer = setTimeout(() => void load(), delay)
      }
    }
  }

  function visibility() {
    if (document.hidden) {
      stop()
      record('缺口 · 页面隐藏')
    } else void load()
  }
  document.addEventListener('visibilitychange', visibility)
  onUnmounted(() => {
    document.removeEventListener('visibilitychange', visibility)
    stop()
  })
  watch(node, () => {
    stop()
    snapshot.value = null
    lastSuccess.value = error.value = ''
    started.value = time()
    samples.value = []
    windowStart = undefined
    delay = 5000
    void load()
  }, { immediate: true })
  return { snapshot, loading, error, load, lastSuccess, samples, started }
}
