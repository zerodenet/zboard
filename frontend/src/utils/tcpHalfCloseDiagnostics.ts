import type {
  NodeTCPHalfCloseProbeResponse,
  TCPHalfClosePresentation,
  TCPHalfCloseProbeResult,
  TCPHalfCloseSecondStepOutcome,
} from '../api/nodeDiagnostics'

export const TCP_HALF_CLOSE_UNSUPPORTED_TITLE = '无法判定 · 当前内核不支持半关闭检测'

export function tcpHalfCloseStageLabel(stage?: string): string {
  switch ((stage || '').trim().toLowerCase()) {
    case 'capability':
      return '内核能力与资源检查'
    case 'configuration':
      return '受控目标配置检查'
    case 'target_resolution':
      return '出站目标解析'
    case 'control_connect':
      return '普通对照建连阶段'
    case 'control_write':
      return '普通对照发送阶段'
    case 'control_read':
      return '普通对照回包阶段'
    case 'half_close_connect':
      return '半关闭建连阶段'
    case 'half_close_write':
      return '半关闭发送阶段'
    case 'half_close_before_fin':
      return '写端关闭前守卫窗口'
    case 'half_close_shutdown':
      return '半关闭写端关闭阶段'
    case 'half_close_read':
      return '半关闭等待回包阶段'
    case 'cancelled':
      return '检测取消'
    default:
      return stage?.trim() || '诊断执行'
  }
}

export function tcpHalfCloseStepStatusLabel(status?: string): string {
  switch ((status || '').trim().toLowerCase()) {
    case 'passed':
      return '通过'
    case 'failed':
      return '失败'
    case 'skipped':
      return '已跳过'
    default:
      return status || '未知'
  }
}

export function tcpHalfCloseStepStatusTone(status?: string): 'success' | 'danger' | 'neutral' {
  switch ((status || '').trim().toLowerCase()) {
    case 'passed':
      return 'success'
    case 'failed':
      return 'danger'
    default:
      return 'neutral'
  }
}

export function tcpHalfCloseVerdictTone(verdict?: string): 'success' | 'danger' | 'warning' {
  switch ((verdict || '').trim().toLowerCase()) {
    case 'passed':
      return 'success'
    case 'failed':
      return 'danger'
    default:
      return 'warning'
  }
}

export function tcpHalfCloseVerdictIcon(verdict?: string): 'check' | 'alert' | 'minus' {
  switch ((verdict || '').trim().toLowerCase()) {
    case 'passed':
      return 'check'
    case 'failed':
      return 'alert'
    default:
      return 'minus'
  }
}

export function tcpHalfClosePhenomenonLabels(
  step?: TCPHalfCloseSecondStepOutcome | null,
  result?: Pick<TCPHalfCloseProbeResult, 'failure_stage' | 'error_code'> | null,
): string[] {
  if (!step) return []
  const status = (step.status || '').trim().toLowerCase()
  if (status === 'skipped' || status === 'passed') return []

  const stage = (step.stage || result?.failure_stage || '').trim().toLowerCase()
  const code = (step.error_code || result?.error_code || '').trim().toLowerCase()
  const labels: string[] = []
  const pushUnique = (label: string) => {
    if (label && !labels.includes(label)) labels.push(label)
  }

  // Prioritize explicit (stage, code) classification from Core so compound flags
  // (e.g. truncated_response + eof_before_response=true) or non-read stages
  // (half_close_before_fin / half_close_connect / half_close_write / half_close_shutdown)
  // are never mislabelled as post-FIN premature EOF or read timeout.
  if (stage === 'half_close_before_fin') {
    if (code === 'early_response' || (!code && step.early_response_detected)) {
      pushUnique('写端关闭前提前回包')
    } else if (code === 'premature_eof' || (!code && step.eof_before_response)) {
      pushUnique('写端关闭前提前断流 (EOF)')
    } else if (code === 'probe_timeout' || (!code && step.timed_out)) {
      pushUnique('写端关闭前等待超时')
    }
    return labels
  }

  if (stage === 'half_close_connect') {
    if (code === 'probe_timeout' || (!code && step.timed_out)) {
      pushUnique('半关闭建连超时')
    }
    return labels
  }

  if (stage === 'half_close_write') {
    if (code === 'probe_timeout' || (!code && step.timed_out)) {
      pushUnique('半关闭发送超时')
    }
    return labels
  }

  if (stage === 'half_close_shutdown') {
    if (code === 'probe_timeout' || (!code && step.timed_out)) {
      pushUnique('半关闭写端关闭超时')
    }
    return labels
  }

  if (stage === 'half_close_read') {
    if (code === 'truncated_response') {
      pushUnique('半关闭后响应截断 (EOF)')
    } else if (code === 'premature_eof') {
      pushUnique('半关闭后提前断流 (EOF)')
    } else if (code === 'probe_timeout') {
      pushUnique('半关闭后等待回包超时')
    } else if (!code) {
      if (step.eof_before_response) {
        pushUnique((step.bytes_received || 0) > 0 ? '半关闭后响应截断 (EOF)' : '半关闭后提前断流 (EOF)')
      }
      if (step.timed_out) {
        pushUnique('半关闭后等待回包超时')
      }
    }
    return labels
  }

  // Fallback when stage is omitted: still prioritize explicit error_code over raw booleans.
  if (code === 'early_response') {
    pushUnique('写端关闭前提前回包')
    return labels
  }
  if (code === 'truncated_response') {
    pushUnique('半关闭后响应截断 (EOF)')
    return labels
  }
  if (code === 'premature_eof') {
    pushUnique('半关闭后提前断流 (EOF)')
    return labels
  }
  if (code === 'probe_timeout') {
    pushUnique('半关闭阶段超时')
    return labels
  }

  if (step.early_response_detected) pushUnique('写端关闭前提前回包')
  if (step.eof_before_response) {
    pushUnique((step.bytes_received || 0) > 0 ? '半关闭后响应截断 (EOF)' : '半关闭后提前断流 (EOF)')
  }
  if (step.timed_out) pushUnique('半关闭阶段超时')
  return labels
}

export function formatTCPHalfClosePath(result?: TCPHalfCloseProbeResult | null): string {
  if (!result) return '未解析'
  const requested = (result.target_tag || '').trim()
  const actual = (result.actual_outbound_tag || '').trim()
  if (actual) {
    if (requested && actual !== requested) {
      return `${requested} → ${actual}`
    }
    return actual
  }
  return requested ? `未解析（请求目标：${requested}）` : '未解析'
}

export function resolveTCPHalfCloseCheckedAt(response?: NodeTCPHalfCloseProbeResponse | null): string | null {
  if (!response) return null
  if (response.checked_at) return response.checked_at
  const completedMs = response.result?.completed_at_unix_ms
  if (typeof completedMs === 'number' && completedMs > 0) return new Date(completedMs).toISOString()
  return null
}

export function resolveTCPHalfClosePresentation(response: NodeTCPHalfCloseProbeResponse): TCPHalfClosePresentation {
  if (response.presentation?.title) {
    return response.presentation
  }
  const res = response.result
  const verdict = (res?.verdict || 'inconclusive').trim().toLowerCase()
  const hc = res?.half_close
  const ctrl = res?.control
  const stage = (res?.failure_stage || hc?.stage || ctrl?.stage || '').trim().toLowerCase()
  const code = (res?.error_code || hc?.error_code || ctrl?.error_code || '').trim().toLowerCase()

  if (!response.capability_supported || (stage === 'capability' && code === 'unsupported_kernel')) {
    return {
      verdict: 'inconclusive',
      verdict_label: '无法判定',
      tone: 'warning',
      title: TCP_HALF_CLOSE_UNSUPPORTED_TITLE,
      stage_label: '内核能力检查',
      summary: '当前节点 Zero 内核未声明 diagnostic_tcp_half_close_v1 能力，无法执行半关闭检测，面板不会使用普通测速代替。',
      next_step: '请升级该节点 Zero 内核至支持 diagnostics.probe_tcp_half_close 的版本后重试。',
    }
  }

  if (verdict === 'passed') {
    return {
      verdict: 'passed',
      verdict_label: '通过',
      tone: 'success',
      title: '通过 · 指定出站支持 TCP 半关闭后回包',
      stage_label: '半关闭回包校验完成',
      summary: '普通对照请求已通过，且在写端关闭（发送 FIN）并由受控测试端确认 EOF 后收到完整专属回执；仅反映本次经该具体出站成员至受控测试端的检测结果。',
    }
  }

  if (verdict === 'failed') {
    if (stage === 'half_close_before_fin') {
      if (code === 'early_response' || (!code && hc?.early_response_detected)) {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 写端关闭前收到提前响应',
          stage_label: '写端关闭前守卫窗口',
          summary: '普通对照请求已通过，但在客户端关闭写端前即收到对端字节；仅收到早期响应不能判定通过。该现象仅反映本次单路径表现，不对整个协议或供应商下结论。',
        }
      }
      if (code === 'premature_eof' || (!code && hc?.eof_before_response)) {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 写端关闭前连接提前断开',
          stage_label: '写端关闭前守卫窗口',
          summary: '普通对照请求已通过，但在半关闭连接尚未关闭写端前对端或转发路径已提前断开连接。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
        }
      }
      if (code === 'probe_timeout' || (!code && hc?.timed_out)) {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 写端关闭前守卫窗口超时',
          stage_label: '写端关闭前守卫窗口',
          summary: '普通对照请求已通过，但在写端关闭前守卫窗口阶段超时，未能完成半关闭验证。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
        }
      }
      return {
        verdict: 'failed',
        verdict_label: '未通过',
        tone: 'danger',
        title: '未通过 · 写端关闭前连接异常',
        stage_label: '写端关闭前守卫窗口',
        summary: '普通对照请求已通过，但在写端关闭（发送 FIN）前连接发生异常，未能完成半关闭验证。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
      }
    }

    if (stage === 'half_close_read') {
      if (code === 'truncated_response') {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 半关闭后响应被截断',
          stage_label: '半关闭等待回包阶段',
          summary: '普通对照请求已通过，但半关闭后仅收到部分响应字节连接即断开，未收到完整专属回执。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
        }
      }
      if (code === 'premature_eof') {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 半关闭后提前断流（未收到回包）',
          stage_label: '半关闭等待回包阶段',
          summary: '普通对照请求已通过，但客户端关闭写端（发送 FIN）后连接提前断开，未收到受控测试端确认 EOF 后的专属响应。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
        }
      }
      if (code === 'probe_timeout') {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 半关闭后等待回包超时',
          stage_label: '半关闭等待回包阶段',
          summary: '普通对照请求已通过，但客户端关闭写端（发送 FIN）后在限定超时内未收到受控测试端确认 EOF 后的专属回执。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
        }
      }
      if (code === 'invalid_response') {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 半关闭回执校验未通过',
          stage_label: '半关闭回包校验阶段',
          summary: '普通对照请求已通过，但半关闭后收到的回执与本次专属请求标识、字节计数或 EOF 确认字段不匹配，不能判定通过。',
        }
      }
      if (!code && hc?.eof_before_response && (hc.bytes_received || 0) > 0) {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 半关闭后响应被截断',
          stage_label: '半关闭等待回包阶段',
          summary: '普通对照请求已通过，但半关闭后仅收到部分响应字节连接即断开，未收到完整专属回执。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
        }
      }
      if (!code && hc?.eof_before_response) {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 半关闭后提前断流（未收到回包）',
          stage_label: '半关闭等待回包阶段',
          summary: '普通对照请求已通过，但客户端关闭写端（发送 FIN）后连接提前断开，未收到受控测试端确认 EOF 后的专属响应。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
        }
      }
      if (!code && hc?.timed_out) {
        return {
          verdict: 'failed',
          verdict_label: '未通过',
          tone: 'danger',
          title: '未通过 · 半关闭后等待回包超时',
          stage_label: '半关闭等待回包阶段',
          summary: '普通对照请求已通过，但客户端关闭写端（发送 FIN）后在限定超时内未收到受控测试端确认 EOF 后的专属回执。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
        }
      }
      return {
        verdict: 'failed',
        verdict_label: '未通过',
        tone: 'danger',
        title: '未通过 · 半关闭等待回包阶段读取失败',
        stage_label: '半关闭等待回包阶段',
        summary: '普通对照请求已通过，但半关闭后读取受控测试端回包时发生连接异常，未收到完整专属回执。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
      }
    }

    if (stage === 'half_close_shutdown') {
      const isTimeout = code === 'probe_timeout' || (!code && hc?.timed_out)
      return {
        verdict: 'failed',
        verdict_label: '未通过',
        tone: 'danger',
        title: isTimeout ? '未通过 · 半关闭写端关闭超时' : '未通过 · 半关闭写端关闭失败',
        stage_label: '半关闭写端关闭阶段',
        summary: '普通对照请求已通过，但在执行写端半关闭（shutdown）阶段失败或超时，未能完成半关闭回包验证。该现象仅反映本次路径表现，不对整个协议或供应商下结论。',
      }
    }

    if (stage === 'half_close_connect') {
      const isTimeout = code === 'probe_timeout' || (!code && hc?.timed_out)
      return {
        verdict: 'failed',
        verdict_label: '未通过',
        tone: 'danger',
        title: isTimeout ? '未通过 · 半关闭二次建连超时' : '未通过 · 半关闭二次建连失败',
        stage_label: '半关闭建连阶段',
        summary: '普通对照请求已通过，但二次半关闭连接在建连阶段失败或超时，未能完成半关闭验证。',
      }
    }

    if (stage === 'half_close_write') {
      const isTimeout = code === 'probe_timeout' || (!code && hc?.timed_out)
      return {
        verdict: 'failed',
        verdict_label: '未通过',
        tone: 'danger',
        title: isTimeout ? '未通过 · 半关闭发送测试数据超时' : '未通过 · 半关闭发送测试数据失败',
        stage_label: '半关闭发送阶段',
        summary: '普通对照请求已通过，但二次半关闭连接在发送合成测试数据阶段失败或超时，未能完成半关闭验证。',
      }
    }

    return {
      verdict: 'failed',
      verdict_label: '未通过',
      tone: 'danger',
      title: '未通过 · 半关闭检测阶段异常',
      stage_label: tcpHalfCloseStageLabel(stage),
      summary: '普通对照请求已通过，但半关闭检测阶段未收到预期完整回执；该结果仅反映本次单路径现象，不对整个协议或供应商下结论。',
    }
  }

  if (stage === 'configuration' && code === 'target_not_configured') {
    return {
      verdict: 'inconclusive',
      verdict_label: '无法判定',
      tone: 'warning',
      title: '无法判定 · 节点未配置受控测试目标',
      stage_label: '受控目标配置检查',
      summary: '节点运行时未配置部署方受控测试目标（runtime.tcp_half_close_probe_target），不会回退公网目标或使用普通测速代替。',
    }
  }
  if (stage === 'control_connect') {
    return {
      verdict: 'inconclusive',
      verdict_label: '无法判定',
      tone: 'warning',
      title: code === 'probe_timeout' ? '无法判定 · 普通对照请求建连超时' : '无法判定 · 普通对照请求建连失败',
      stage_label: '普通对照建连阶段',
      summary: '经所选出站成员连接受控测试端失败，未建立普通对照基线（已跳过半关闭步骤），因此无法判定半关闭兼容性。',
    }
  }
  if (stage === 'control_write') {
    return {
      verdict: 'inconclusive',
      verdict_label: '无法判定',
      tone: 'warning',
      title: code === 'probe_timeout' ? '无法判定 · 普通对照请求发送超时' : '无法判定 · 普通对照请求发送失败',
      stage_label: '普通对照发送阶段',
      summary: '普通对照请求发送阶段失败（已跳过半关闭步骤），未建立普通对照基线，无法判定半关闭兼容性。',
    }
  }
  if (stage === 'control_read' && code === 'probe_timeout') {
    return {
      verdict: 'inconclusive',
      verdict_label: '无法判定',
      tone: 'warning',
      title: '无法判定 · 普通对照请求等待回包超时',
      stage_label: '普通对照回包阶段',
      summary: '普通对照请求在限定超时内未收到受控测试端回包（已跳过半关闭步骤），无法判定半关闭兼容性。',
    }
  }
  if (stage.startsWith('control_')) {
    return {
      verdict: 'inconclusive',
      verdict_label: '无法判定',
      tone: 'warning',
      title: '无法判定 · 普通对照请求未通过',
      stage_label: tcpHalfCloseStageLabel(stage),
      summary: '普通对照请求未成功建立基线（已跳过半关闭步骤），无法判定半关闭兼容性。',
    }
  }
  if (stage === 'half_close_connect') {
    const isTimeout = code === 'probe_timeout' || (!code && hc?.timed_out)
    return {
      verdict: 'inconclusive',
      verdict_label: '无法判定',
      tone: 'warning',
      title: isTimeout ? '无法判定 · 半关闭二次建连超时' : '无法判定 · 半关闭二次建连失败',
      stage_label: '半关闭建连阶段',
      summary: '普通对照请求已通过，但二次半关闭连接在建连阶段未能建立，尚未进入写端半关闭验证，因此无法判定半关闭兼容性。',
    }
  }
  if (stage === 'half_close_write') {
    const isTimeout = code === 'probe_timeout' || (!code && hc?.timed_out)
    return {
      verdict: 'inconclusive',
      verdict_label: '无法判定',
      tone: 'warning',
      title: isTimeout ? '无法判定 · 半关闭发送请求超时' : '无法判定 · 半关闭发送请求失败',
      stage_label: '半关闭发送阶段',
      summary: '普通对照请求已通过，但二次半关闭连接在发送初始请求阶段中断或超时，尚未进入写端半关闭验证，因此无法判定半关闭兼容性。',
    }
  }
  return {
    verdict: 'inconclusive',
    verdict_label: '无法判定',
    tone: 'warning',
    title: '无法判定 · 未能完成半关闭检测',
    stage_label: tcpHalfCloseStageLabel(stage),
    summary: '本次未能完成有效对照与半关闭验证，请结合阶段与原因排查。',
  }
}
