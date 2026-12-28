import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import NodeRuntimeDiagnosticsModal from './NodeRuntimeDiagnosticsModal.vue'
import { formatExactDateTime } from '../utils/format'

const mocks = vi.hoisted(() => ({
  runNodeDiagnostics: vi.fn(),
  runNodeTraceRoute: vi.fn(),
  fetchNodeTCPHalfCloseOptions: vi.fn(),
  runNodeTCPHalfCloseProbe: vi.fn(),
}))

vi.mock('../api/nodeDiagnostics', () => ({
  runNodeDiagnostics: mocks.runNodeDiagnostics,
  runNodeTraceRoute: mocks.runNodeTraceRoute,
  fetchNodeTCPHalfCloseOptions: mocks.fetchNodeTCPHalfCloseOptions,
  runNodeTCPHalfCloseProbe: mocks.runNodeTCPHalfCloseProbe,
}))

function mountDiagnosticsModal(props: { nodeId?: number; sshReady?: boolean; controlReady?: boolean } = {}) {
  return mount(NodeRuntimeDiagnosticsModal, {
    props: {
      open: true,
      nodeId: props.nodeId ?? 18,
      nodeName: 'GZ-IX-04',
      sshReady: props.sshReady ?? false,
      controlReady: props.controlReady ?? true,
    },
    global: {
      stubs: {
        ModalDialog: {
          props: ['open'],
          template: '<section v-if="open"><slot /><slot name="footer" :request-close="() => {}" /></section>',
        },
      },
    },
  })
}

async function openHalfCloseTab(wrapper: ReturnType<typeof mountDiagnosticsModal>) {
  const tabs = wrapper.findComponent({ name: 'UiTabs' })
  tabs.vm.$emit('update:modelValue', 'half_close')
  await flushPromises()
}

describe('NodeRuntimeDiagnosticsModal TCP half-close diagnostics (#89)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.runNodeDiagnostics.mockResolvedValue({
      node_id: 18,
      source: 'control_link',
      status: 'healthy',
      checks: { ssh: 'skipped', zero: 'healthy' },
      protocols: [],
    })
  })

  it('loads concrete outbound members, submits selected target_tag, and renders passed verdict with path and timestamp', async () => {
    mocks.fetchNodeTCPHalfCloseOptions.mockResolvedValue({
      node_id: 18,
      capability: {
        status: 'supported',
        supported: true,
        source: 'control_link',
        feature: 'diagnostic_tcp_half_close_v1',
        summary: '当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。',
      },
      outbounds: [
        { tag: 'pool-1/hk-01', label: '代理池「粤港池」· hk-01（SHADOWSOCKS）', source: 'proxy_pool', binding: 'VLESS 协议服务 #1' },
        { tag: 'pool-1/jp-02', label: '代理池「粤港池」· jp-02（VLESS）', source: 'proxy_pool', binding: 'VLESS 协议服务 #1' },
      ],
    })
    mocks.runNodeTCPHalfCloseProbe.mockResolvedValue({
      node_id: 18,
      source: 'control_link',
      capability_supported: true,
      checked_at: '2026-12-28T22:10:00Z',
      presentation: {
        verdict: 'passed',
        verdict_label: '通过',
        tone: 'success',
        title: '通过 · 指定出站支持 TCP 半关闭后回包',
        stage_label: '半关闭回包校验完成',
        summary: '普通对照请求已通过，且在写端关闭（发送 FIN）并由受控测试端确认 EOF 后收到完整专属回执；仅反映本次经该具体出站成员至受控测试端的检测结果。',
      },
      result: {
        protocol: 'zero-tcp-half-close/v1',
        target_tag: 'pool-1/jp-02',
        actual_outbound_tag: 'pool-1/jp-02',
        probe_target: '10.10.0.5:18080',
        verdict: 'passed',
        terminal_status: 'succeeded',
        affects_policy_selection: false,
        affects_outbound_health: false,
        bypasses_outbound_health_quarantine: true,
        duration_ms: 46,
        control: { status: 'passed', latency_ms: 14, bytes_sent: 59, bytes_received: 63 },
        half_close: {
          status: 'passed',
          latency_ms: 21,
          bytes_sent: 102,
          bytes_received: 124,
          early_response_detected: false,
          eof_before_response: false,
          timed_out: false,
        },
      },
    })

    const wrapper = mountDiagnosticsModal()
    await flushPromises()
    await openHalfCloseTab(wrapper)

    expect(mocks.fetchNodeTCPHalfCloseOptions).toHaveBeenCalledWith(18)

    const select = wrapper.findComponent({ name: 'UiSelect' })
    expect(select.exists()).toBe(true)
    select.vm.$emit('update:modelValue', 'pool-1/jp-02')
    await flushPromises()
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()

    expect(mocks.runNodeTCPHalfCloseProbe).toHaveBeenCalledWith(18, { target_tag: 'pool-1/jp-02' })
    expect(wrapper.get('[data-testid="tcp-half-close-verdict-badge"]').text()).toContain('通过')
    expect(wrapper.get('[data-testid="tcp-half-close-path"]').text()).toContain('pool-1/jp-02')
    expect(wrapper.get('[data-testid="tcp-half-close-checked-at"]').text()).toContain(formatExactDateTime('2026-12-28T22:10:00Z'))
    expect(wrapper.get('[data-testid="tcp-half-close-checked-at"]').text()).toContain('46 ms')
    expect(wrapper.get('[data-testid="tcp-half-close-result"]').text()).toContain('10.10.0.5:18080')
    expect(wrapper.get('[data-testid="tcp-half-close-result"]').text()).toContain('不影响策略组选择、健康计数与现有连接')
  })

  it('displays exact stage and phenomenon for half-close premature EOF and timeout failures', async () => {
    mocks.fetchNodeTCPHalfCloseOptions.mockResolvedValue({
      node_id: 18,
      capability: {
        status: 'supported',
        supported: true,
        source: 'control_link',
        feature: 'diagnostic_tcp_half_close_v1',
        summary: '当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。',
      },
      outbounds: [{ tag: 'pool-1/ix-up-a', label: '上游 A', source: 'proxy_pool' }],
    })
    mocks.runNodeTCPHalfCloseProbe
      .mockResolvedValueOnce({
        node_id: 18,
        source: 'control_link',
        capability_supported: true,
        checked_at: '2026-12-28T22:11:00Z',
        result: {
          target_tag: 'pool-1/ix-up-a',
          actual_outbound_tag: 'pool-1/ix-up-a',
          probe_target: '10.10.0.5:18080',
          verdict: 'failed',
          failure_stage: 'half_close_read',
          error_code: 'premature_eof',
          affects_policy_selection: false,
          affects_outbound_health: false,
          bypasses_outbound_health_quarantine: true,
          control: { status: 'passed', latency_ms: 12, bytes_sent: 59, bytes_received: 63 },
          half_close: {
            status: 'failed',
            bytes_sent: 102,
            bytes_received: 0,
            early_response_detected: false,
            eof_before_response: true,
            timed_out: false,
            stage: 'half_close_read',
            error_code: 'premature_eof',
            reason: 'peer closed connection after client FIN without EOF_ACK',
          },
        },
      })
      .mockResolvedValueOnce({
        node_id: 18,
        source: 'control_link',
        capability_supported: true,
        checked_at: '2026-12-28T22:12:00Z',
        result: {
          target_tag: 'pool-1/ix-up-a',
          actual_outbound_tag: 'pool-1/ix-up-a',
          probe_target: '10.10.0.5:18080',
          verdict: 'failed',
          failure_stage: 'half_close_read',
          error_code: 'probe_timeout',
          affects_policy_selection: false,
          affects_outbound_health: false,
          bypasses_outbound_health_quarantine: true,
          control: { status: 'passed', latency_ms: 11, bytes_sent: 59, bytes_received: 63 },
          half_close: {
            status: 'failed',
            bytes_sent: 102,
            bytes_received: 0,
            early_response_detected: false,
            eof_before_response: false,
            timed_out: true,
            stage: 'half_close_read',
            error_code: 'probe_timeout',
          },
        },
      })

    const wrapper = mountDiagnosticsModal()
    await flushPromises()
    await openHalfCloseTab(wrapper)

    // 1. Premature EOF after FIN
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="tcp-half-close-verdict-badge"]').text()).toContain('未通过')
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).toContain('半关闭后提前断流')
    expect(wrapper.get('[data-testid="tcp-half-close-stage"]').text()).toContain('半关闭等待回包阶段')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).toContain('半关闭后提前断流 (EOF)')
    expect(wrapper.get('[data-testid="tcp-half-close-summary"]').text()).toContain('不对整个协议或供应商下结论')

    // 2. Timeout after FIN
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).toContain('半关闭后等待回包超时')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).toContain('等待回包超时')
  })

  it('displays inconclusive with clear reasons when ordinary control fails or controlled target is missing', async () => {
    mocks.fetchNodeTCPHalfCloseOptions.mockResolvedValue({
      node_id: 18,
      capability: {
        status: 'supported',
        supported: true,
        source: 'control_link',
        feature: 'diagnostic_tcp_half_close_v1',
        summary: '当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。',
      },
      outbounds: [{ tag: 'pool-1/ix-up-b', label: '上游 B', source: 'proxy_pool' }],
    })
    mocks.runNodeTCPHalfCloseProbe
      .mockResolvedValueOnce({
        node_id: 18,
        source: 'control_link',
        capability_supported: true,
        checked_at: '2026-12-28T22:13:00Z',
        result: {
          target_tag: 'pool-1/ix-up-b',
          actual_outbound_tag: 'pool-1/ix-up-b',
          probe_target: '10.10.0.5:18080',
          verdict: 'inconclusive',
          failure_stage: 'control_read',
          error_code: 'probe_timeout',
          affects_policy_selection: false,
          affects_outbound_health: false,
          bypasses_outbound_health_quarantine: true,
          control: { status: 'failed', bytes_sent: 59, bytes_received: 0, stage: 'control_read', error_code: 'probe_timeout' },
          half_close: {
            status: 'skipped',
            bytes_sent: 0,
            bytes_received: 0,
            early_response_detected: false,
            eof_before_response: false,
            timed_out: false,
          },
        },
      })
      .mockResolvedValueOnce({
        node_id: 18,
        source: 'control_link',
        capability_supported: true,
        checked_at: '2026-12-28T22:14:00Z',
        result: {
          target_tag: 'pool-1/ix-up-b',
          verdict: 'inconclusive',
          failure_stage: 'configuration',
          error_code: 'target_not_configured',
          affects_policy_selection: false,
          affects_outbound_health: false,
          bypasses_outbound_health_quarantine: true,
          control: { status: 'skipped', bytes_sent: 0, bytes_received: 0 },
          half_close: {
            status: 'skipped',
            bytes_sent: 0,
            bytes_received: 0,
            early_response_detected: false,
            eof_before_response: false,
            timed_out: false,
          },
        },
      })

    const wrapper = mountDiagnosticsModal()
    await flushPromises()
    await openHalfCloseTab(wrapper)

    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="tcp-half-close-verdict-badge"]').text()).toContain('无法判定')
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).toContain('普通对照请求等待回包超时')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).toContain('已跳过')

    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="tcp-half-close-verdict-badge"]').text()).toContain('无法判定')
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).toContain('节点未配置受控测试目标')
    expect(wrapper.get('[data-testid="tcp-half-close-result"]').text()).toContain('未配置')
    // When actual_outbound_tag is unresolved, path must NEVER masquerade requested target_tag as actual path.
    expect(wrapper.get('[data-testid="tcp-half-close-path"]').text()).toBe('未解析（请求目标：pool-1/ix-up-b）')
  })

  it('shows exact legacy kernel unsupported warning and blocks probe submission without falling back to speed tests', async () => {
    mocks.fetchNodeTCPHalfCloseOptions.mockResolvedValue({
      node_id: 18,
      capability: {
        status: 'unsupported',
        supported: false,
        source: 'control_link',
        feature: 'diagnostic_tcp_half_close_v1',
        summary: '无法判定 · 当前内核不支持半关闭检测',
      },
      outbounds: [{ tag: 'pool-1/hk-01', label: 'HK 01', source: 'proxy_pool' }],
    })

    const wrapper = mountDiagnosticsModal()
    await flushPromises()
    mocks.runNodeDiagnostics.mockClear()

    await openHalfCloseTab(wrapper)

    const alert = wrapper.get('[data-testid="half-close-unsupported-alert"]')
    expect(alert.text()).toContain('无法判定 · 当前内核不支持半关闭检测')
    expect(alert.text()).toContain('不会降级使用普通测速代替')

    const submitBtn = wrapper.get('[data-testid="submit-tcp-half-close"]')
    expect(submitBtn.attributes('disabled')).toBeDefined()

    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(mocks.runNodeTCPHalfCloseProbe).not.toHaveBeenCalled()
    expect(mocks.runNodeDiagnostics).not.toHaveBeenCalled()
  })

  it('validates manual outbound tag input when node has no discovered outbounds', async () => {
    mocks.fetchNodeTCPHalfCloseOptions.mockResolvedValue({
      node_id: 18,
      capability: {
        status: 'supported',
        supported: true,
        source: 'ssh_control_socket',
        feature: 'diagnostic_tcp_half_close_v1',
        summary: '当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。',
      },
      outbounds: [],
    })
    mocks.runNodeTCPHalfCloseProbe.mockResolvedValue({
      node_id: 18,
      source: 'ssh_control_socket',
      capability_supported: true,
      checked_at: '2026-12-28T22:15:00Z',
      result: {
        target_tag: 'manual-outbound-1',
        actual_outbound_tag: 'manual-outbound-1',
        probe_target: '10.10.0.5:18080',
        verdict: 'passed',
        affects_policy_selection: false,
        affects_outbound_health: false,
        bypasses_outbound_health_quarantine: true,
      },
    })

    const wrapper = mountDiagnosticsModal({ sshReady: true, controlReady: false })
    await flushPromises()
    await openHalfCloseTab(wrapper)

    // Empty input rejected client-side.
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(mocks.runNodeTCPHalfCloseProbe).not.toHaveBeenCalled()
    expect(wrapper.get('#half-close-target-tag').attributes('aria-invalid')).toBe('true')

    // Valid manual tag passes cleanly.
    await wrapper.find('#half-close-target-tag').setValue('manual-outbound-1')
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(mocks.runNodeTCPHalfCloseProbe).toHaveBeenCalledWith(18, { target_tag: 'manual-outbound-1' })
    expect(wrapper.get('[data-testid="tcp-half-close-path"]').text()).toContain('manual-outbound-1')
  })

  it('prioritizes stage + code over raw flags for truncated_response, pre-FIN EOF, and connect/write/shutdown timeouts', async () => {
    mocks.fetchNodeTCPHalfCloseOptions.mockResolvedValue({
      node_id: 18,
      capability: {
        status: 'supported',
        supported: true,
        source: 'control_link',
        feature: 'diagnostic_tcp_half_close_v1',
        summary: '当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。',
      },
      outbounds: [{ tag: 'pool-1/HK IEPL 01', label: '代理池「粤港池」· HK IEPL 01（VLESS）', source: 'proxy_pool' }],
    })
    mocks.runNodeTCPHalfCloseProbe
      // 1. Core half_close.rs:1060-1076 emits truncated_response + eof_before_response=true simultaneously.
      .mockResolvedValueOnce({
        node_id: 18,
        source: 'control_link',
        capability_supported: true,
        checked_at: '2026-12-28T22:16:00Z',
        result: {
          target_tag: 'pool-1/HK IEPL 01',
          actual_outbound_tag: 'pool-1/HK IEPL 01',
          probe_target: '10.10.0.5:18080',
          verdict: 'failed',
          failure_stage: 'half_close_read',
          error_code: 'truncated_response',
          affects_policy_selection: false,
          affects_outbound_health: false,
          bypasses_outbound_health_quarantine: true,
          control: { status: 'passed', latency_ms: 10, bytes_sent: 59, bytes_received: 63 },
          half_close: {
            status: 'failed',
            bytes_sent: 102,
            bytes_received: 24,
            early_response_detected: false,
            eof_before_response: true,
            timed_out: false,
            stage: 'half_close_read',
            error_code: 'truncated_response',
          },
        },
      })
      // 2. Pre-FIN EOF must NOT be labelled as post-FIN ("半关闭后").
      .mockResolvedValueOnce({
        node_id: 18,
        source: 'control_link',
        capability_supported: true,
        checked_at: '2026-12-28T22:16:05Z',
        result: {
          target_tag: 'pool-1/HK IEPL 01',
          actual_outbound_tag: 'pool-1/HK IEPL 01',
          probe_target: '10.10.0.5:18080',
          verdict: 'failed',
          failure_stage: 'half_close_before_fin',
          error_code: 'premature_eof',
          affects_policy_selection: false,
          affects_outbound_health: false,
          bypasses_outbound_health_quarantine: true,
          control: { status: 'passed', latency_ms: 10, bytes_sent: 59, bytes_received: 63 },
          half_close: {
            status: 'failed',
            bytes_sent: 59,
            bytes_received: 0,
            early_response_detected: false,
            eof_before_response: true,
            timed_out: false,
            stage: 'half_close_before_fin',
            error_code: 'premature_eof',
          },
        },
      })
      // 3. half_close_connect timeout (inconclusive) must NOT be labelled as 等待回包超时.
      .mockResolvedValueOnce({
        node_id: 18,
        source: 'control_link',
        capability_supported: true,
        checked_at: '2026-12-28T22:16:10Z',
        result: {
          target_tag: 'pool-1/HK IEPL 01',
          actual_outbound_tag: 'pool-1/HK IEPL 01',
          probe_target: '10.10.0.5:18080',
          verdict: 'inconclusive',
          failure_stage: 'half_close_connect',
          error_code: 'probe_timeout',
          affects_policy_selection: false,
          affects_outbound_health: false,
          bypasses_outbound_health_quarantine: true,
          control: { status: 'passed', latency_ms: 10, bytes_sent: 59, bytes_received: 63 },
          half_close: {
            status: 'failed',
            bytes_sent: 0,
            bytes_received: 0,
            early_response_detected: false,
            eof_before_response: false,
            timed_out: true,
            stage: 'half_close_connect',
            error_code: 'probe_timeout',
          },
        },
      })
      // 4. half_close_shutdown timeout (failed) must NOT be labelled as 等待回包超时.
      .mockResolvedValueOnce({
        node_id: 18,
        source: 'control_link',
        capability_supported: true,
        checked_at: '2026-12-28T22:16:15Z',
        result: {
          target_tag: 'pool-1/HK IEPL 01',
          actual_outbound_tag: 'pool-1/HK IEPL 01',
          probe_target: '10.10.0.5:18080',
          verdict: 'failed',
          failure_stage: 'half_close_shutdown',
          error_code: 'probe_timeout',
          affects_policy_selection: false,
          affects_outbound_health: false,
          bypasses_outbound_health_quarantine: true,
          control: { status: 'passed', latency_ms: 10, bytes_sent: 59, bytes_received: 63 },
          half_close: {
            status: 'failed',
            bytes_sent: 102,
            bytes_received: 0,
            early_response_detected: false,
            eof_before_response: false,
            timed_out: true,
            stage: 'half_close_shutdown',
            error_code: 'probe_timeout',
          },
        },
      })

    const wrapper = mountDiagnosticsModal()
    await flushPromises()
    await openHalfCloseTab(wrapper)

    // Legal outbound member tag containing spaces must submit cleanly without client validation rejection.
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(mocks.runNodeTCPHalfCloseProbe).toHaveBeenLastCalledWith(18, { target_tag: 'pool-1/HK IEPL 01' })
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).toBe('未通过 · 半关闭后响应被截断')
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).not.toContain('未收到回包')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).toContain('半关闭后响应截断 (EOF)')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).not.toContain('半关闭后提前断流')

    // 2. Pre-FIN EOF
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).toBe('未通过 · 写端关闭前连接提前断开')
    expect(wrapper.get('[data-testid="tcp-half-close-stage"]').text()).toBe('写端关闭前守卫窗口')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).toContain('写端关闭前提前断流 (EOF)')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).not.toContain('半关闭后提前断流')

    // 3. Connect timeout
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="tcp-half-close-verdict-badge"]').text()).toContain('无法判定')
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).toBe('无法判定 · 半关闭二次建连超时')
    expect(wrapper.get('[data-testid="tcp-half-close-stage"]').text()).toBe('半关闭建连阶段')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).toContain('半关闭建连超时')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).not.toContain('等待回包超时')

    // 4. Shutdown timeout
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="tcp-half-close-verdict-badge"]').text()).toContain('未通过')
    expect(wrapper.get('[data-testid="tcp-half-close-title"]').text()).toBe('未通过 · 半关闭写端关闭超时')
    expect(wrapper.get('[data-testid="tcp-half-close-stage"]').text()).toBe('半关闭写端关闭阶段')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).toContain('半关闭写端关闭超时')
    expect(wrapper.get('[data-testid="tcp-half-close-steps"]').text()).not.toContain('等待回包超时')
  })

  it('allows manual tags with spaces while still rejecting control characters', async () => {
    mocks.fetchNodeTCPHalfCloseOptions.mockResolvedValue({
      node_id: 18,
      capability: {
        status: 'supported',
        supported: true,
        source: 'control_link',
        feature: 'diagnostic_tcp_half_close_v1',
        summary: '当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。',
      },
      outbounds: [],
    })
    mocks.runNodeTCPHalfCloseProbe.mockResolvedValue({
      node_id: 18,
      source: 'control_link',
      capability_supported: true,
      checked_at: '2026-12-28T22:17:00Z',
      result: {
        target_tag: 'pool-2/新加坡 专线 02',
        actual_outbound_tag: 'pool-2/新加坡 专线 02',
        probe_target: '10.10.0.5:18080',
        verdict: 'passed',
        affects_policy_selection: false,
        affects_outbound_health: false,
        bypasses_outbound_health_quarantine: true,
      },
    })

    const wrapper = mountDiagnosticsModal()
    await flushPromises()
    await openHalfCloseTab(wrapper)

    // Control character rejected client-side.
    await wrapper.find('#half-close-target-tag').setValue('pool-2/bad\ttag')
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(mocks.runNodeTCPHalfCloseProbe).not.toHaveBeenCalled()
    expect(wrapper.get('#half-close-target-tag').attributes('aria-invalid')).toBe('true')

    // Legal tag with spaces submits cleanly.
    await wrapper.find('#half-close-target-tag').setValue('pool-2/新加坡 专线 02')
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()
    expect(mocks.runNodeTCPHalfCloseProbe).toHaveBeenCalledWith(18, { target_tag: 'pool-2/新加坡 专线 02' })
  })

  it('submits concrete pool member containing spaces selected from dropdown verbatim and displays unresolved path honestly', async () => {
    mocks.fetchNodeTCPHalfCloseOptions.mockResolvedValue({
      node_id: 18,
      capability: {
        status: 'supported',
        supported: true,
        source: 'control_link',
        feature: 'diagnostic_tcp_half_close_v1',
        summary: '当前节点内核支持 TCP 半关闭检测（diagnostic_tcp_half_close_v1）。',
      },
      outbounds: [
        { tag: 'pool-7/hk-01', label: '代理池「主池」· hk-01', source: 'proxy_pool' },
        { tag: 'pool-7/香港 01', label: '代理池「主池」· 香港 01（VLESS）', source: 'proxy_pool' },
      ],
    })
    mocks.runNodeTCPHalfCloseProbe.mockResolvedValue({
      node_id: 18,
      source: 'control_link',
      capability_supported: true,
      checked_at: '2026-12-28T22:18:00Z',
      result: {
        target_tag: 'pool-7/香港 01',
        verdict: 'inconclusive',
        failure_stage: 'target_resolution',
        error_code: 'target_not_found',
        affects_policy_selection: false,
        affects_outbound_health: false,
        bypasses_outbound_health_quarantine: true,
      },
    })

    const wrapper = mountDiagnosticsModal()
    await flushPromises()
    await openHalfCloseTab(wrapper)

    const select = wrapper.findComponent({ name: 'UiSelect' })
    select.vm.$emit('update:modelValue', 'pool-7/香港 01')
    await flushPromises()
    await wrapper.find('#tcp-half-close-form').trigger('submit')
    await flushPromises()

    expect(mocks.runNodeTCPHalfCloseProbe).toHaveBeenCalledWith(18, { target_tag: 'pool-7/香港 01' })
    expect(wrapper.get('[data-testid="tcp-half-close-path"]').text()).toBe('未解析（请求目标：pool-7/香港 01）')
  })
})
