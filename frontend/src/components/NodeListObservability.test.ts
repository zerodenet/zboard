import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AdminNodeListItem } from '../api/client'
import { formatHeartbeatTime, formatRelativeTime } from '../utils/format'
import { sanitizeKernelError } from '../utils/zeroVersion'
import NodeConnectionStrip from './NodeConnectionStrip.vue'
import NodeVersionCell from './NodeVersionCell.vue'
import TimeBadge from './TimeBadge.vue'

let wrappers: VueWrapper[] = []

function track(wrapper: VueWrapper) {
  wrappers.push(wrapper)
  return wrapper
}

afterEach(() => {
  for (const wrapper of wrappers) wrapper.unmount()
  wrappers = []
  document.body.innerHTML = ''
})

function makeNode(overrides: Partial<AdminNodeListItem> = {}): AdminNodeListItem {
  return {
    id: 1,
    name: 'edge-hk-01',
    region: 'HK',
    address: '203.0.113.10',
    status: 1,
    lifecycle_status: 'active',
    is_enabled: true,
    kernel_impl: 'zero',
    connector_online: true,
    connector_last_seen_at: '2026-12-22T05:00:00Z',
    control_link_online: true,
    control_link_connected_at: '2026-12-22T04:55:00Z',
    control_link_health_updated_at: '2026-12-22T05:00:00Z',
    control_link_version: '0.0.3-dev.202612191457',
    ssh_configured: false,
    enabled_protocol_count: 2,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-22T05:00:00Z',
    kernel_state: {
      node_id: 1,
      status: 'healthy',
      phase: 'idle',
      recommended_action: 'check_release',
      platform_os: 'linux',
      architecture: 'x86_64',
      libc: 'glibc 2.36',
      desired_version: '',
      installed_version: '0.0.3-dev.202612191457',
      desired_sha256: '',
      installed_sha256: '',
      desired_config_sha256: '',
      applied_config_sha256: '',
      service_status: 'active',
      control_status: 'healthy',
      last_error: '',
      last_detected_at: '2026-12-22T05:00:00Z',
      updated_at: '2026-12-22T05:00:00Z',
    },
    ...overrides,
  }
}

describe('Issue #81: node list version, connection status, anomaly and heartbeat UX', () => {
  it('distinguishes two nodes on the same base version with different dev builds, copies full build, filters, and closes on Escape', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    })

    const nodeA = makeNode({
      id: 1,
      name: 'hk-a',
      control_link_version: '0.0.3-dev.202612180100',
      kernel_state: {
        ...makeNode().kernel_state!,
        installed_version: '0.0.3-dev.202612180100',
        desired_version: '0.0.3-dev.202612191457',
      },
    })
    const nodeB = makeNode({
      id: 2,
      name: 'hk-b',
      control_link_online: false,
      connector_online: false,
      control_link_version: '',
      version: '',
      kernel_state: {
        ...makeNode().kernel_state!,
        installed_version: '0.0.3-dev.202612191457',
        service_status: 'unknown',
      },
    })

    const wrapperA = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: nodeA, operationLogTo: '/admin/operation-logs?node_id=1' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    const wrapperB = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: nodeB, operationLogTo: '/admin/operation-logs?node_id=2' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))

    expect(wrapperA.text()).toContain('v0.0.3')
    expect(wrapperA.text()).toContain('dev.1218.0100')
    expect(wrapperB.text()).toContain('v0.0.3')
    expect(wrapperB.text()).toContain('dev.1219.1457')

    await wrapperA.get('.kernel-version-trigger').trigger('click')
    await flushPromises()
    const popoverA = document.body.querySelector('.info-popover-panel')
    expect(popoverA?.textContent).toContain('v0.0.3-dev.202612180100')
    expect(popoverA?.textContent).toContain('v0.0.3-dev.202612191457')

    const copyBtn = Array.from(popoverA!.querySelectorAll('button')).find(b => b.textContent?.includes('复制完整构建号'))!
    copyBtn.click()
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith('v0.0.3-dev.202612180100')

    const filterBtn = Array.from(popoverA!.querySelectorAll('button')).find(b => b.textContent?.includes('按此构建筛选'))!
    filterBtn.click()
    await flushPromises()
    expect(wrapperA.emitted('filterVersion')?.[0]).toEqual(['v0.0.3-dev.202612180100'])

    // Open nodeB popover: running version has no live evidence -> explicitly labeled 未知; Escape closes it.
    await wrapperB.get('.kernel-version-trigger').trigger('click')
    await flushPromises()
    const popoverB = document.body.querySelector('.info-popover-panel')
    expect(popoverB?.textContent).toContain('未知（暂无实时运行证据）')
    await wrapperB.get('.kernel-version-trigger').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(document.body.querySelector('.info-popover-panel')).toBeNull()
  })

  it('shows short anomaly text in list, distinguishes old-version-still-running vs unavailable, and redacts signed URLs and secrets', async () => {
    const rawErr = 'download failed https://r2.example.com/zero.tar.gz?X-Amz-Signature=deadbeef&token=secret999 Authorization: Bearer eyJhbGciOiJIUzI1NiJ9 api_key=abc123456'
    expect(sanitizeKernelError(rawErr)).not.toContain('deadbeef')
    expect(sanitizeKernelError(rawErr)).not.toContain('secret999')
    expect(sanitizeKernelError(rawErr)).not.toContain('eyJhbGciOiJIUzI1NiJ9')
    expect(sanitizeKernelError(rawErr)).not.toContain('abc123456')

    const oldRunningNode = makeNode({
      control_link_online: true,
      kernel_state: {
        ...makeNode().kernel_state!,
        status: 'failed',
        phase: 'rolled_back',
        desired_version: '0.0.4',
        last_error: rawErr,
      },
    })
    const wOld = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: oldRunningNode, operationLogTo: '/admin/operation-logs?node_id=1' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wOld.text()).toContain('升级失败·旧版运行')
    await wOld.get('.kernel-anomaly-pill').trigger('click')
    await flushPromises()
    const dialogText = document.body.querySelector('.info-popover-panel')?.textContent || ''
    expect(dialogText).toContain('上次升级失败，旧版本仍运行')
    expect(dialogText).not.toContain('业务未中断')
    expect(dialogText).not.toContain('deadbeef')
    expect(dialogText).not.toContain('eyJhbGciOiJIUzI1NiJ9')

    const downNode = makeNode({
      control_link_online: false,
      connector_online: false,
      kernel_state: {
        ...makeNode().kernel_state!,
        status: 'degraded',
        service_status: 'failed',
        last_error: 'zero.service exited with status 1',
      },
    })
    const wDown = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: downNode, operationLogTo: '/admin/operation-logs?node_id=1' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wDown.text()).toContain('当前服务不可用')

    const rollbackFailedNode = makeNode({
      kernel_state: { ...makeNode().kernel_state!, status: 'rollback_failed', phase: 'rollback_failed' },
    })
    const wRollback = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: rollbackFailedNode, operationLogTo: '/admin/operation-logs?node_id=1' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wRollback.text()).toContain('回滚未确认')

    const outcomeUnknownNode = makeNode({
      kernel_state: { ...makeNode().kernel_state!, status: 'unknown', phase: 'outcome_unknown' },
    })
    const wUnknown = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node: outcomeUnknownNode, operationLogTo: '/admin/operation-logs?node_id=1' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    expect(wUnknown.text()).toContain('维护待核对')
  })

  it.each([
    ['unknown', true, '0.0.3-dev.202612191457', '与目标版本一致'],
    ['unknown', false, '', '运行版本未知'],
    ['active', false, '', '运行版本未知'],
    ['unknown', true, '0.0.3-dev.202612180100', '服务状态待核对'],
    ['inactive', false, '', '当前服务不可用'],
    ['failed', false, '', '当前服务不可用'],
  ] as const)('reports failed verification using service %s and heartbeat %s / %s', async (service, online, version, expected) => {
    const node = makeNode({
      control_link_online: false, connector_online: online, version,
      kernel_state: {
        ...makeNode().kernel_state!, status: 'failed', phase: 'verifying',
        service_status: service, desired_version: '0.0.3-dev.202612191457',
        last_error: 'verification failed {"token":"secretJSON"} password="secret Phrase" https://operator:secretURL@host.test/file?sig=signatureValue',
      },
    })
    const wrapper = track(mount(NodeVersionCell, {
      attachTo: document.body,
      props: { node, operationLogTo: '/admin/operation-logs' },
      global: { stubs: { RouterLink: { template: '<a><slot /></a>' } } },
    }))
    await wrapper.get('.kernel-anomaly-pill').trigger('click')
    await flushPromises()
    const detail = document.body.querySelector('.info-popover-panel')?.textContent
    expect(detail).toContain(expected)
    expect(detail).toContain('verification failed')
    expect(detail).not.toMatch(/旧版|未中断|secret|Phrase|operator|signatureValue/)
    if (service === 'unknown' || service === 'active') {
      expect(wrapper.text()).toContain('待核对')
      expect(detail).toContain('检测内核')
      expect(detail).not.toContain('服务不可用')
    }
  })

  it.each([
    '{"token":"hideMe","password":"some hideMe, value"}',
    "password='quoted hideMe!'",
    'https://hideMe:hideMe@example.com/download',
    'Authorization: Bearer hideMe',
  ])('removes credentials from %s', (value) => {
    expect(sanitizeKernelError(value)).not.toContain('hideMe')
  })

  it('explains reporting online without control link, SSH unconfigured/unverified/verified caveats', async () => {
    const node = makeNode({
      connector_online: true,
      control_link_online: false,
      control_link_phase: 'internal_phase_sample',
      ssh_configured: true,
      ssh_verified_at: undefined,
    })
    const wrapper = track(mount(NodeConnectionStrip, {
      attachTo: document.body,
      props: { node },
    }))

    const buttons = wrapper.findAll('button.node-signal-icon')
    expect(buttons).toHaveLength(3)

    // Reverse control link popover: explicitly notes reporting online != node offline
    await buttons[1].trigger('click')
    await flushPromises()
    expect(document.body.querySelector('.info-popover-panel')?.textContent).toContain('不代表节点离线')
    expect(document.body.querySelector('.info-popover-panel')?.textContent).not.toContain('internal_phase_sample')
    await buttons[1].trigger('keydown', { key: 'Escape' })
    await flushPromises()

    // SSH pending verification
    await buttons[2].trigger('click')
    await flushPromises()
    expect(document.body.querySelector('.info-popover-panel')?.textContent).toContain('待验证')
    await buttons[2].trigger('keydown', { key: 'Escape' })
    await flushPromises()

    // SSH verified caveat: historical verification != live connectivity test
    await wrapper.setProps({ node: makeNode({ ssh_configured: true, ssh_verified_at: '2026-12-20T01:00:00Z' }) })
    await buttons[2].trigger('click')
    await flushPromises()
    expect(document.body.querySelector('.info-popover-panel')?.textContent).toContain('不能代替当前连通性测试')
  })

  it('never displays 即将 for heartbeat timestamps, warns on obvious future skew, and preserves scheduled relative times', async () => {
    const now = Date.parse('2026-12-22T05:00:00Z')
    const minorFuture = new Date(now + 25_000).toISOString()
    const majorFuture = new Date(now + 10 * 60_000).toISOString()

    // Heartbeat minor skew -> 刚刚 (NOT 即将)
    const minor = formatHeartbeatTime(minorFuture, now)
    expect(minor.label).toBe('刚刚')
    expect(minor.skewedFuture).toBe(false)

    // Heartbeat major skew -> warns to check clock
    const major = formatHeartbeatTime(majorFuture, now)
    expect(major.label).toBe('时钟偏快')
    expect(major.skewedFuture).toBe(true)
    expect(major.note).toContain('时钟同步')

    // Regular scheduled time still returns 即将
    expect(formatRelativeTime(minorFuture, now)).toBe('即将')

    const badge = track(mount(TimeBadge, {
      attachTo: document.body,
      props: { value: majorFuture, kind: 'heartbeat' },
    }))
    await badge.get('button').trigger('click')
    await flushPromises()
    const popoverText = document.body.querySelector('.info-popover-panel')?.textContent || ''
    expect(popoverText).toContain('绝对时间')
    expect(popoverText).toContain('显示时区')
  })
})
