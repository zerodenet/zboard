import type { AdminNodeDetail, AdminNodeListItem, NodeKernelState } from '../api/client'
import type {
  NodeDiagnosticReason,
  NodeDiagnosticStatus,
  NodeFaultSegment,
  NodeRuntimeHealthSummary,
  NodeServiceKind,
} from '../api/nodeDiagnostics'

export function runtimeHealthStatusLabel(status?: NodeDiagnosticStatus | string): string {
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
    case 'tls':
      return 'TLS'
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
    case 'control_link':
      return '控制通道'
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
    case 'incomplete_listener_evidence':
      return '健康帧缺少完整的端口、传输或就绪证据'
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

export function degradedReasonLabel(code?: string): string {
  switch (code) {
    case 'config_rollback_failed':
      return '配置回滚失败 (config_rollback_failed)'
    case 'config_rollback_unconfirmed':
      return '配置回滚未确认 (config_rollback_unconfirmed)'
    case 'inbound_listener_isolated':
      return '入站监听已隔离 (inbound_listener_isolated)'
    case 'inbound_listener_missing':
      return '入站监听缺失 (inbound_listener_missing)'
    case 'inbound_listener_recovering':
      return '入站监听恢复中 (inbound_listener_recovering)'
    case 'inbound_listener_circuit_open':
      return '入站监听恢复已熔断 (inbound_listener_circuit_open)'
    case 'inbound_listener_degraded':
      return '入站监听降级 (inbound_listener_degraded)'
    case 'inbound_capacity_waiting':
      return '接入容量繁忙 (inbound_capacity_waiting)'
    case 'metadata_budget_exhausted':
      return '内核元数据容量已耗尽 (metadata_budget_exhausted)'
    case 'forwarding_not_ready':
      return '转发面未就绪 (forwarding_not_ready)'
    case 'isolated_components':
      return '存在隔离组件 (isolated_components)'
    case 'pending_cleanup':
      return '存在待清理资源 (pending_cleanup)'
    case 'control_link_degraded':
      return '控制通道降级 (control_link_degraded)'
    case 'kernel_degraded':
      return '内核运行降级 (kernel_degraded)'
    case 'unknown_degraded_reason':
      return '未知内核降级原因（详情已脱敏，请在宿主机核对）'
    default:
      return '未知内核降级原因（详情已脱敏）'
  }
}

export function controlLinkErrorLabel(code?: string): string {
  switch (code) {
    case 'connection_refused':
      return '连接被拒绝'
    case 'handshake_failed':
      return '握手失败'
    case 'auth_failed':
      return '鉴权失败'
    case 'timeout':
      return '连接超时'
    case 'tls_error':
      return 'TLS 错误'
    case 'dns_error':
      return 'DNS 解析失败'
    case 'disconnected':
      return '连接已断开'
    case 'protocol_error':
      return '协议异常'
    case 'control_link_error_redacted':
      return '控制链路曾报告异常（原始详情已脱敏）'
    default:
      return code ? '控制链路曾报告异常（原始详情已脱敏）' : ''
  }
}

export function hasConfirmedHealthyRuntime(runtime?: NodeRuntimeHealthSummary | null): boolean {
  if (!runtime || runtime.stale || runtime.forwarding_ready === false || runtime.status !== 'healthy' || runtime.legacy_isolation_without_details) {
    return false
  }
  if ((runtime.isolated_inbounds || 0) > 0 || (runtime.missing_inbounds || 0) > 0 || (runtime.degraded_reasons?.length || 0) > 0) {
    return false
  }
  if (runtime.evidence_source !== 'control_health' && runtime.evidence_source !== 'ssh_listeners') {
    return false
  }
  return runtime.total_count > 0 && runtime.healthy_count === runtime.total_count
}

export function computeEffectiveKernelState(
  node: Pick<
    AdminNodeDetail | AdminNodeListItem,
    'id' | 'version' | 'control_link_online' | 'control_link_version' | 'control_link_health_updated_at' | 'control_link_connected_at' | 'runtime_health'
  > | null | undefined,
  base: NodeKernelState | null | undefined,
): NodeKernelState | null {
  if (!node?.control_link_online) return base || null
  const runtime = node.runtime_health
  if (base && (
    base.status === 'degraded' ||
    base.status === 'reconciling' ||
    base.status === 'publishing' ||
    base.status === 'rollback_failed' ||
    base.status === 'apply_failed' ||
    (base.status === 'unknown' && base.phase === 'outcome_unknown') ||
    (base.status === 'failed' && Boolean(base.last_error || base.phase === 'rolled_back' || (base.desired_version && base.desired_version !== base.installed_version)))
  )) {
    return base
  }
  const version = base?.installed_version || node.control_link_version || node.version || ''
  const detectedAt = runtime?.checked_at || base?.last_detected_at || node.control_link_health_updated_at || node.control_link_connected_at
  const baseDefaults: NodeKernelState = {
    node_id: node.id,
    status: 'unknown',
    phase: 'idle',
    recommended_action: 'detect',
    platform_os: '',
    architecture: '',
    libc: '',
    desired_version: '',
    installed_version: version,
    desired_sha256: '',
    installed_sha256: '',
    desired_config_sha256: '',
    applied_config_sha256: '',
    service_status: 'active',
    control_status: 'healthy',
    last_error: '',
    ...(base || {}),
  }

  if (runtime && (runtime.status === 'degraded' || runtime.status === 'error' || runtime.forwarding_ready === false || Boolean(runtime.last_anomaly_summary))) {
    return {
      ...baseDefaults,
      status: 'degraded',
      phase: 'idle',
      recommended_action: 'detect',
      service_status: 'active',
      control_status: 'healthy',
      installed_version: version,
      last_error: runtime.last_anomaly_summary || runtime.summary || base?.last_error || '',
      last_detected_at: detectedAt,
      last_healthy_at: base?.last_healthy_at,
    }
  }

  if (hasConfirmedHealthyRuntime(runtime)) {
    return {
      ...baseDefaults,
      status: 'healthy',
      phase: 'idle',
      recommended_action: 'check_release',
      service_status: 'active',
      control_status: 'healthy',
      installed_version: version,
      last_error: '',
      last_detected_at: detectedAt,
      last_healthy_at: runtime?.checked_at || base?.last_healthy_at,
    }
  }

  // Never fabricate healthy or last_healthy_at purely from control_link_online when
  // runtime evidence is missing, timed out, stale, empty, or from a legacy kernel.
  return {
    ...baseDefaults,
    status: 'unknown',
    phase: 'idle',
    recommended_action: 'detect',
    service_status: 'active',
    control_status: 'healthy',
    installed_version: version,
    last_detected_at: detectedAt,
    last_healthy_at: base?.last_healthy_at,
  }
}
