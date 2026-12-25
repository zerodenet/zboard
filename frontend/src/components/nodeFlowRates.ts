import type { BusinessRates, FlowRecord } from '../api/nodeDiagnostics'
import { formatBytes } from '../utils/format'

export function rateText(rate?: BusinessRates) {
  const format = (value?: number) => value == null ? '未知' : formatBytes(value) + '/s'
  return '↑ ' + format(rate?.upload_bps) + ' · ↓ ' + format(rate?.download_bps)
}

export function sampleRate(flows: FlowRecord[]) {
  let upload = 0
  let download = 0
  for (const flow of flows) {
    const rate = flow.throughput
    if (rate?.upload_bps == null || rate.download_bps == null || !rate.sampled_at_unix_ms || !flow.started_at_unix_ms) return '速率未知'
    // A read within the first second may return the initial zero.
    if (rate.sampled_at_unix_ms - flow.started_at_unix_ms < 1000) return '采样中'
    upload += rate.upload_bps
    download += rate.download_bps
  }
  return rateText({ upload_bps: upload, download_bps: download })
}
