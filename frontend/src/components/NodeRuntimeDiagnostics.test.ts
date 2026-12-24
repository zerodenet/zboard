import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AdminNodeListItem } from '../api/client'
import * as nodeDiagnosticsApi from '../api/nodeDiagnostics'
import NodeRuntimeDiagnosticsModal from './NodeRuntimeDiagnosticsModal.vue'
import NodeVersionCell from './NodeVersionCell.vue'
import { formatExactDateTime } from '../utils/format'
import { computeEffectiveKernelState } from '../utils/nodeRuntimeHealth'

let wrappers: VueWrapper[] = []

function track(wrapper: VueWrapper) {
  wrappers.push(wrapper)
  return wrapper
}

afterEach(() => {
  for (const wrapper of wrappers) wrapper.unmount()
  wrappers = []
  document.body.innerHTML = ''
  vi.restoreAllMocks()
})

function makeNode(overrides: Partial<AdminNodeListItem> = {}): AdminNodeListItem {
  return {
    id: 42,
    name: 'ix-edge-01',
    region: 'SZ-IX',
    address: '203.0.113.42',
    status: 1,
    lifecycle_status: 'active',
    is_enabled: true,
    kernel_impl: 'zero',
    connector_online: true,
    connector_last_seen_at: '2026-12-23T15:00:00Z',
    control_link_online: true,
    control_link_connected_at: '2026-12-23T14:50:00Z',
    control_link_health_updated_at: '2026-12-23T15:00:00Z',
    control_link_version: '0.0.3-dev.202612231338',
    ssh_configured: false,
    enabled_protocol_count: 3,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-23T15:00:00Z',
    kernel_state: {
      node_id: 42,
      status: 'degraded',
      phase: 'idle',
      recommended_action: 'detect',
      platform_os: 'linux',
      architecture: 'x86_64',
      libc: 'musl',
      desired_version: '',
      installed_version: '0.0.3-dev.202612231338',
      desired_sha256: '',
      installed_sha256: '',
      desired_config_sha256: '',
      applied_config_sha256: '',
      service_status: 'active',
      control_status: 'healthy',
      last_error: '控制在线 · 转发入口 A 未监听 · 转发入口 B 等 2 项正常',
      last_detected_at: '2026-12-23T15:00:00Z',
      updated_at: '2026-12-23T15:00:00Z',
    },
    ...overrides,
  }
}

describe('Issue #86: node list and diagnostics modal forward listener observability', () => {
  it('shows partial forward listener anomaly in list and exposes affected routes, fault segment, time, evidence and next step via click/keyboard', async () => {
    const node = makeNode({
      runtime_health: {
        status: 'degraded',
        summary: '控制在线 · 转发入口 A 未监听 · 转发入口 B 等 2 项正常',
        next_step: '该已发布入口未出现在 Zero 运行监听中，请核对配置发布或在内核页检查隔离状态',
        evidence_source: 'control_health',
        checked_at: '2026-12-23T15:00:00Z',
        control_online: true,
        forwarding_ready: true,
        missing_inbounds: 1,
        total_count: 3,
        healthy_count: 2,
        degraded_count: 0,
        error_count: 1,
        pending_count: 0,
        unknown_count: 0,
        routes: [
          {
            name: '转发入口 A',
            service_kind: 'forward',
            protocol: 'direct',
            transport: 'tcp+udp',
            inbound_tag: 'entry-101',
            landing_name: '香港落地',
            status: 'error',
            reason: 'listener_unavailable',
            fault_segment: 'local_listener',
            evidence_source: 'control_health',
            checked_at: '2026-12-23T15:00:00Z',
            next_step: '检查端口占用后重新发布',
          },
          {
            name: '转发入口 B',
            service_kind: 'forward',
            protocol: 'direct',
            transport: 'tcp',
            inbound_tag: 'entry-102',
            status: 'healthy',
          },
        ],
      },
    })

    const wrapper = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node, operationLogTo: '/admin/operation-logs?node_id=42' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))

    expect(wrapper.text()).toContain('控制在线 · 转发入口 A 未监听 · 转发入口 B 等 2 项正常')

    const trigger = wrapper.get('.kernel-anomaly-pill')
    await trigger.trigger('click')
    await flushPromises()

    const popoverText = document.body.querySelector('.info-popover-panel')?.textContent || ''
    expect(popoverText).toContain('转发入口 A')
    expect(popoverText).toContain('本机监听')
    expect(popoverText).toContain('控制通道健康帧（逐入口）')
    expect(popoverText).toContain('下一步')

    const diagBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>('.info-popover-panel button'))
      .find(btn => btn.textContent?.includes('快速诊断'))!
    diagBtn.click()
    await flushPromises()
    expect(wrapper.emitted('openDiagnostics')).toHaveLength(1)

    // Keyboard Escape closes popover cleanly
    await trigger.trigger('click')
    await flushPromises()
    await trigger.trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(document.body.querySelector('.info-popover-panel')).toBeNull()
  })

  it('surfaces legacy kernel isolation without details and stale evidence distinctly in node list', async () => {
    const legacyNode = makeNode({
      runtime_health: {
        status: 'degraded',
        reason: 'legacy_isolated_unknown',
        summary: '控制在线 · 有入口被隔离，具体端口待确认',
        next_step: '请升级 Zero 内核或配置 SSH 复核具体端口',
        evidence_source: 'legacy_control_health',
        checked_at: '2026-12-23T15:00:00Z',
        control_online: true,
        isolated_inbounds: 1,
        legacy_isolation_without_details: true,
        total_count: 2,
        healthy_count: 0,
        degraded_count: 0,
        error_count: 0,
        pending_count: 0,
        unknown_count: 2,
      },
    })
    const wLegacy = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: legacyNode, operationLogTo: '/admin/operation-logs' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wLegacy.text()).toContain('有入口被隔离，具体端口待确认')

    const staleNode = makeNode({
      kernel_state: { ...makeNode().kernel_state!, status: 'healthy', last_error: '' },
      runtime_health: {
        status: 'stale',
        reason: 'stale_evidence',
        summary: '控制在线 · 运行检测数据已过期',
        evidence_source: 'control_health',
        checked_at: '2026-12-23T12:00:00Z',
        stale: true,
        control_online: true,
        total_count: 2,
        healthy_count: 2,
        degraded_count: 0,
        error_count: 0,
        pending_count: 0,
        unknown_count: 0,
      },
    })
    const wStale = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: staleNode, operationLogTo: '/admin/operation-logs' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wStale.text()).toContain('运行检测数据已过期')
  })

  it('renders forward entries, capacity waiting, separate external probe failure, legacy isolation, empty set, and recovery in NodeRuntimeDiagnosticsModal', async () => {
    const spy = vi.spyOn(nodeDiagnosticsApi, 'runNodeDiagnostics')
      .mockResolvedValueOnce({
        node_id: 42,
        source: 'control_link',
        status: 'degraded',
        summary: '控制在线 · 转发入口 A 未监听 · 转发入口 B 接入容量繁忙 · 协议落地 C 正常',
        next_step: '检查入口 A 本机监听并关注入口 B 并发槽位',
        evidence_source: 'control_health',
        checked_at: '2026-12-23T15:01:00Z',
        forwarding_ready: true,
        isolated_inbounds: 1,
        missing_inbounds: 1,
        degraded_reasons: ['inbound_listener_isolated', 'inbound_listener_missing'],
        checks: { ssh: 'skipped', zero: 'degraded' },
        external_probe: {
          attempted: true,
          status: 'degraded',
          checked_at: '2026-12-23T15:01:01Z',
          reachable_count: 0,
          failed_count: 1,
          skipped_count: 2,
          summary: '部分入口本机已监听但外部 TCP 探测失败（单独展示，不会触发节点重启）',
          auto_restart_policy: 'never',
        },
        protocols: [
          {
            name: '转发入口 A',
            service_kind: 'forward',
            protocol: 'direct',
            transport: 'tcp+udp',
            inbound_tag: 'entry-1',
            landing_name: '香港落地',
            landing_protocol: 'vless',
            status: 'error',
            reason: 'listener_isolated',
            fault_segment: 'local_listener',
            evidence_source: 'control_health',
            checked_at: '2026-12-23T15:01:00Z',
            next_step: '排查入口 A 端口冲突后重新应用配置',
            recovery_phase: 'rebuilding',
          },
          {
            name: '转发入口 B',
            service_kind: 'forward',
            protocol: 'direct',
            transport: 'tcp',
            inbound_tag: 'entry-2',
            status: 'degraded',
            reason: 'capacity_waiting',
            fault_segment: 'admission_capacity',
            evidence_source: 'control_health',
            checked_at: '2026-12-23T15:01:00Z',
            capacity_waiting: true,
            next_step: '检查连接积压或调大并发配额',
          },
          {
            name: '协议落地 C',
            service_kind: 'listener',
            protocol: 'vless',
            transport: 'tcp',
            inbound_tag: 'endpoint-3',
            status: 'degraded',
            reason: 'external_probe_failed',
            fault_segment: 'external_reachability',
            evidence_source: 'control_health',
            checked_at: '2026-12-23T15:01:00Z',
            next_step: '检查云安全组或防火墙，无需重启节点',
            external_probe: {
              status: 'failed',
              reason: 'tcp_connect_failed',
              checked_at: '2026-12-23T15:01:01Z',
              latency_ms: 2001,
              summary: '本机已监听，但外部 TCP 探测失败',
            },
          },
        ],
      })
      .mockResolvedValueOnce({
        node_id: 42,
        source: 'control_link',
        status: 'healthy',
        summary: '控制在线 · 全部 3 个已发布监听正常',
        evidence_source: 'control_health',
        checked_at: '2026-12-23T15:02:00Z',
        forwarding_ready: true,
        checks: { ssh: 'skipped', zero: 'healthy' },
        protocols: [
          { name: '转发入口 A', service_kind: 'forward', protocol: 'direct', transport: 'tcp+udp', status: 'healthy' },
          { name: '转发入口 B', service_kind: 'forward', protocol: 'direct', transport: 'tcp', status: 'healthy' },
          { name: '协议落地 C', service_kind: 'listener', protocol: 'vless', transport: 'tcp', status: 'healthy' },
        ],
      })

    const wrapper = track(mount(NodeRuntimeDiagnosticsModal, {
      attachTo: document.body,
      props: {
        open: true,
        nodeId: 42,
        nodeName: 'ix-edge-01',
        sshReady: false,
        controlReady: true,
      },
    }))
    await flushPromises()

    const bodyText = document.body.textContent || ''
    expect(bodyText).toContain('转发入口 A')
    expect(bodyText).toContain('转发入口 B')
    expect(bodyText).toContain('协议落地 C')
    expect(bodyText).toContain('本机监听已被隔离')
    expect(bodyText).toContain('接入容量繁忙')
    expect(bodyText).toContain('外部连通性探测（独立展示）')
    expect(bodyText).toContain('绝不因外部探测失败重启节点')
    expect(bodyText).toContain('inbound_listener_isolated')
    expect(bodyText).toContain('入站监听缺失 (inbound_listener_missing)')
    expect(bodyText).toContain('正在重建监听')
    expect(bodyText).toContain(`外探时间 ${formatExactDateTime('2026-12-23T15:01:01Z')}`)

    // Enable external probe checkbox and re-run -> recovers to healthy
    const checkbox = document.body.querySelector<HTMLButtonElement>('[role="checkbox"]')!
    checkbox.click()
    await flushPromises()

    const rerunBtn = Array.from(document.body.querySelectorAll('button'))
      .find(b => b.textContent?.includes('重新诊断'))!
    rerunBtn.click()
    await flushPromises()

    expect(spy).toHaveBeenLastCalledWith(42, { include_external_probe: true })
    expect(document.body.textContent).toContain('控制在线 · 全部 3 个已发布监听正常')
    expect(document.body.textContent).not.toContain('本机监听已被隔离')
  })

  it('never marks empty protocol set or health timeout as healthy in diagnostics modal', async () => {
    vi.spyOn(nodeDiagnosticsApi, 'runNodeDiagnostics').mockResolvedValueOnce({
      node_id: 43,
      source: 'control_link',
      status: 'unknown',
      reason: 'no_diagnostic_endpoints',
      summary: '控制在线 · 当前无已发布的本机监听服务',
      evidence_source: 'control_health',
      checked_at: '2026-12-23T15:05:00Z',
      checks: { ssh: 'skipped', zero: 'healthy' },
      protocols: [],
    })

    track(mount(NodeRuntimeDiagnosticsModal, {
      attachTo: document.body,
      props: { open: true, nodeId: 43, nodeName: 'empty-node', sshReady: false, controlReady: true },
    }))
    await flushPromises()

    const text = document.body.textContent || ''
    expect(text).toContain('空检查集合不会判定为全部正常')
    expect(text).not.toContain('当前已分配服务运行正常')
  })

  it('tracks sequential missing -> timeout (preserving last anomaly without healthy/last_healthy_at) -> recovery across kernel fallback and NodeVersionCell', async () => {
    // 1. Heartbeat / empty set / legacy kernel online without valid listener evidence must stay unknown and never fabricate last_healthy_at.
    const heartbeatNode = makeNode({
      kernel_state: undefined,
      runtime_health: {
        status: 'unknown',
        reason: 'unverified_legacy_kernel',
        summary: '控制在线 · 旧内核未上报逐入口状态，监听待确认',
        evidence_source: 'legacy_control_health',
        checked_at: '2026-12-23T15:00:00Z',
        control_online: true,
        total_count: 1,
        healthy_count: 0,
        degraded_count: 0,
        error_count: 0,
        pending_count: 0,
        unknown_count: 1,
      },
    })
    const ksHeartbeat = computeEffectiveKernelState(heartbeatNode, null)
    expect(ksHeartbeat?.status).toBe('unknown')
    expect(ksHeartbeat?.control_status).toBe('healthy')
    expect(ksHeartbeat?.last_healthy_at).toBeUndefined()

    const wHeartbeat = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: heartbeatNode, operationLogTo: '/admin/operation-logs' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wHeartbeat.text()).toContain('旧内核未上报逐入口状态，监听待确认')

    // 2. A missing -> timeout: runtime=unknown/health_timeout preserving last_anomaly, kernel stays degraded with no last_healthy_at!
    const timeoutAfterAnomalyNode = makeNode({
      kernel_state: {
        ...makeNode().kernel_state!,
        status: 'unknown',
        last_error: '',
        last_healthy_at: undefined,
      },
      runtime_health: {
        status: 'unknown',
        reason: 'health_timeout',
        summary: '控制在线 · 健康采样超时，待核对（保留上次异常）',
        evidence_source: 'none',
        checked_at: '2026-12-23T15:05:00Z',
        last_anomaly_summary: '控制在线 · 转发入口 A 未监听',
        last_anomaly_reason: 'listener_unavailable',
        last_anomaly_at: '2026-12-23T15:00:00Z',
        control_online: true,
        total_count: 1,
        healthy_count: 0,
        degraded_count: 0,
        error_count: 0,
        pending_count: 0,
        unknown_count: 1,
      },
    })
    const ksTimeout = computeEffectiveKernelState(timeoutAfterAnomalyNode, timeoutAfterAnomalyNode.kernel_state)
    expect(ksTimeout?.status).toBe('degraded')
    expect(ksTimeout?.control_status).toBe('healthy')
    expect(ksTimeout?.last_healthy_at).toBeUndefined()
    expect(ksTimeout?.last_error).toContain('转发入口 A 未监听')

    const wTimeout = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: timeoutAfterAnomalyNode, operationLogTo: '/admin/operation-logs' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wTimeout.text()).toContain('健康采样超时')
    await wTimeout.get('.kernel-anomaly-pill').trigger('click')
    await flushPromises()
    const popText = document.body.querySelector('.info-popover-panel')?.textContent || ''
    expect(popText).toContain('状态待核对（上次异常尚未确认恢复）')
    expect(popText).toContain('控制在线 · 转发入口 A 未监听')

    // 3. Valid recovery -> kernel becomes healthy with last_healthy_at, and anomaly pill clears!
    const recoveredNode = makeNode({
      kernel_state: {
        ...makeNode().kernel_state!,
        status: 'healthy',
        last_error: '',
        last_healthy_at: '2026-12-23T15:10:00Z',
      },
      runtime_health: {
        status: 'healthy',
        summary: '控制在线 · 全部 1 个已发布监听正常',
        evidence_source: 'control_health',
        checked_at: '2026-12-23T15:10:00Z',
        control_online: true,
        total_count: 1,
        healthy_count: 1,
        degraded_count: 0,
        error_count: 0,
        pending_count: 0,
        unknown_count: 0,
      },
    })
    const ksRecovered = computeEffectiveKernelState(recoveredNode, recoveredNode.kernel_state)
    expect(ksRecovered?.status).toBe('healthy')
    expect(ksRecovered?.last_healthy_at).toBe('2026-12-23T15:10:00Z')

    const wRecovered = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: recoveredNode, operationLogTo: '/admin/operation-logs' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wRecovered.find('.kernel-anomaly-pill').exists()).toBe(false)
  })

  it('keeps forwarding failure visible even with all local listeners ready', async () => {
    const node = makeNode({
      runtime_health: {
        status: 'degraded', summary: '控制在线 · 本机已监听，转发未就绪',
        forwarding_ready: false, control_online: true, evidence_source: 'control_health',
        total_count: 1, healthy_count: 1, degraded_count: 0, error_count: 0, pending_count: 0, unknown_count: 0,
      },
    })
    expect(computeEffectiveKernelState(node, null)?.status).toBe('degraded')
    const cell = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node, operationLogTo: '/admin/operation-logs' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    const trigger = cell.get('.kernel-anomaly-pill')
    expect(trigger.text()).toContain('转发未就绪')
    await trigger.trigger('click')
    await flushPromises()
    const detail = document.body.querySelector('.info-popover-panel')?.textContent || ''
    expect(detail).toContain('本机已监听，转发未就绪')
    expect(detail).not.toContain('本机监听状态异常')
  })

  it('renders sanitized control_link, unknown_degraded_reason fallback, and preserved last_anomaly alert in modal', async () => {
    vi.spyOn(nodeDiagnosticsApi, 'runNodeDiagnostics').mockResolvedValueOnce({
      node_id: 44,
      source: 'control_link',
      status: 'unknown',
      reason: 'health_timeout',
      summary: '控制在线 · 健康采样超时，待核对（保留上次异常）',
      evidence_source: 'none',
      checked_at: '2026-12-23T15:06:00Z',
      last_anomaly_summary: '控制在线 · 转发入口 A 未监听',
      last_anomaly_at: '2026-12-23T15:00:00Z',
      degraded_reasons: ['metadata_budget_exhausted', 'unknown_degraded_reason'],
      checks: { ssh: 'skipped', zero: 'unknown' },
      control_link: {
        phase: 'connected',
        active_scheme: 'wss',
        connect_attempts: 3,
        successful_connects: 2,
        disconnects: 1,
        consecutive_failures: 0,
        last_error: 'control_link_error_redacted',
      },
      protocols: [],
    })

    track(mount(NodeRuntimeDiagnosticsModal, {
      attachTo: document.body,
      props: { open: true, nodeId: 44, nodeName: 'sanitized-node', sshReady: false, controlReady: true },
    }))
    await flushPromises()

    const text = document.body.textContent || ''
    expect(text).toContain('保留上次未清除异常')
    expect(text).toContain('转发入口 A 未监听')
    expect(text).toContain('内核元数据容量已耗尽')
    expect(text).toContain('未知内核降级原因（详情已脱敏')
    expect(text).toContain('控制链路曾报告异常（原始详情已脱敏）')
    expect(text).toContain('wss')
  })
})
