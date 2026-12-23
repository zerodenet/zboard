import type {
  NodeDiagnosticReason,
  NodeDiagnosticStatus,
  NodeFaultSegment,
  NodeServiceKind,
} from '../api/nodeDiagnostics'

export function runtimeHealthStatusLabel(status?: NodeDiagnosticStatus): string {
  switch (status) {
    case 'healthy':
      return '正常'
    case 'degraded':
      return '部分异常'
    case 'error':
      return '异常'
    case 'pending':
      return '待发布'
    case 'stale':
      return '数据过期'
    case 'unknown':
      return '未知'
    case 'skipped':
      return '免 SSH 跳过'
    default:
      return '待核对'
  }
}

export function runtimeHealthStatusTone(status?: NodeDiagnosticStatus): 'success' | 'warning' | 'danger' | 'neutral' {
  switch (status) {
    case 'healthy':
      return 'success'
    case 'degraded':
    case 'pending':
    case 'stale':
      return 'warning'
    case 'error':
      return 'danger'
    default:
      return 'neutral'
  }
}

export function serviceKindLabel(kind?: NodeServiceKind): string {
  switch (kind) {
    case 'forward':
      return '转发入口'
    case 'port_forward':
      return '端口转发'
    case 'listener':
    default:
      return '协议落地'
  }
}

export function transportLabel(transport?: string): string {
  switch (transport?.toLowerCase()) {
    case 'tcp+udp':
      return 'TCP + UDP'
    case 'udp':
      return 'UDP'
    case 'tcp':
      return 'TCP'
    default:
      return transport || '—'
  }
}

export function faultSegmentLabel(segment?: NodeFaultSegment): string {
  switch (segment) {
    case 'local_listener':
      return '本机监听'
    case 'admission_capacity':
      return '接入容量'
    case 'external_reachability':
      return '外部连通性'
    case 'control_plane':
      return '控制通道'
    case 'publication':
      return '配置发布'
    case 'unknown':
      return '待确认'
    default:
      return '—'
  }
}

export function evidenceSourceLabel(source?: string): string {
  switch (source) {
    case 'control_health':
      return '控制通道健康帧（逐入口）'
    case 'legacy_control_health':
      return '旧版控制通道健康帧（无逐入口明细）'
    case 'ssh_listeners':
      return 'SSH 本机监听表复核'
    case 'external_probe':
      return '外部 TCP 探测'
    case 'control_config':
      return '控制通道配置快照'
    case 'none':
      return '无有效检测证据'
    default:
      return source || '未知来源'
  }
}

export function diagnosticReasonLabel(reason?: NodeDiagnosticReason): string {
  switch (reason) {
    case 'listener_unavailable':
      return '本机监听缺失'
    case 'listener_isolated':
      return '本机监听已被隔离'
    case 'listener_recovering':
      return '本机监听自动恢复中'
    case 'listener_circuit_open':
      return '本机监听恢复已熔断'
    case 'capacity_waiting':
      return '接入容量繁忙（等待连接槽位）'
    case 'external_probe_failed':
      return '本机已监听，但外部 TCP 探测失败'
    case 'legacy_isolated_unknown':
      return '有入口被隔离，具体端口待确认'
    case 'unverified_legacy_kernel':
      return '旧内核未上报逐入口状态，监听待确认'
    case 'health_timeout':
      return '控制通道健康采样超时，无有效证据'
    case 'control_health_failed':
      return '控制通道健康查询失败'
    case 'no_runtime_evidence':
      return '仅收到在线心跳，缺少运行监听证据'
    case 'stale_evidence':
      return '运行检测数据已过期'
    case 'no_diagnostic_endpoints':
      return '当前节点无已发布的本机监听服务'
    case 'ssh_unavailable':
      return 'SSH 通道不可用'
    case 'zero_unavailable':
      return 'Zero 服务不可用'
    case 'publish_pending':
      return '存在待发布变更，尚未计为监听缺失'
    case 'config_invalid':
      return '服务监听配置异常'
    case 'not_checked':
      return '未完成检查'
    default:
      return '运行状态异常'
  }
}

export function recoveryPhaseLabel(phase?: string): string {
  switch (phase) {
    case 'scheduled':
      return '已安排退避重试'
    case 'closing_old':
      return '正在关闭旧监听'
    case 'rebuilding':
      return '正在重建监听'
    case 'recovered':
      return '已自动恢复'
    case 'circuit_open':
      return '已熔断（需人工处理）'
    default:
      return phase || ''
  }
}
