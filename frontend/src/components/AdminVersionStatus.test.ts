import { mount, flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AdminSystemInfo } from '../api/system'
import AdminVersionStatus from './AdminVersionStatus.vue'

const fetchReleases = vi.hoisted(() => vi.fn())
vi.mock('../api/releaseUpdates', async importOriginal => ({
  ...(await importOriginal<typeof import('../api/releaseUpdates')>()),
  fetchZBoardReleases: fetchReleases,
}))

const info = {
  release_version: 'v0.0.2-rc.202609220931',
  release_channel: 'release-candidate',
  build_time: '2026-09-22T09:31:00Z',
} as AdminSystemInfo

function pointer(element: Element, type: 'pointerenter' | 'pointerleave', pointerType = 'mouse') {
  element.dispatchEvent(new PointerEvent(type, { pointerType }))
  return flushPromises()
}

afterEach(() => {
  fetchReleases.mockReset()
  vi.useRealTimers()
})

describe('AdminVersionStatus', () => {
  it('previews the update on mouse hover and keeps it open over its links', async () => {
    fetchReleases.mockResolvedValue([{ tag_name: 'v0.0.2-rc.202609240544', html_url: 'https://github.com/zerodenet/zboard/releases/tag/v0.0.2-rc.202609240544', prerelease: true, draft: false }])
    const wrapper = mount(AdminVersionStatus, { props: { info }, attachTo: document.body })
    await flushPromises()
    const trigger = wrapper.get('button[aria-label^="发现新版本"]')
    expect(trigger.find('.version-update-dot').exists()).toBe(true)
    expect(wrapper.find('.version-popover').exists()).toBe(false)
    await pointer(trigger.element, 'pointerenter')
    expect(wrapper.text()).toContain('发现新版本')
    expect(wrapper.text()).toContain('v0.0.2-rc.202609240544')
    expect(wrapper.get('a[href*="/releases/tag/"]').attributes('target')).toBe('_blank')
    expect(wrapper.get('a[href*="/guides/installation"]').text()).toBe('部署文档')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await pointer(trigger.element, 'pointerleave')
    await pointer(wrapper.get('.version-popover').element, 'pointerenter')
    await vi.advanceTimersByTimeAsync(250)
    expect(wrapper.find('.version-popover').exists()).toBe(true)
    await pointer(wrapper.get('.version-popover').element, 'pointerleave')
    await vi.advanceTimersByTimeAsync(250)
    expect(trigger.attributes('aria-expanded')).toBe('false')
    wrapper.unmount()
  })

  it('opens on tap and closes when the mobile drawer is dismissed', async () => {
    fetchReleases.mockResolvedValue([])
    const wrapper = mount(AdminVersionStatus, { props: { info, active: true }, attachTo: document.body })
    await flushPromises()
    const trigger = wrapper.get('button[aria-label="查看版本详情"]')
    await pointer(trigger.element, 'pointerenter', 'touch')
    expect(trigger.attributes('aria-expanded')).toBe('false')
    await trigger.trigger('click')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('.version-popover').text()).toContain('构建时间')
    await wrapper.setProps({ active: false })
    expect(trigger.attributes('aria-expanded')).toBe('false')
    wrapper.unmount()
  })

  it('pins a mouse preview on click and dismisses it with Escape', async () => {
    fetchReleases.mockResolvedValue([])
    const wrapper = mount(AdminVersionStatus, { props: { info }, attachTo: document.body })
    await flushPromises()
    const trigger = wrapper.get('button[aria-label="查看版本详情"]')
    await pointer(trigger.element, 'pointerenter')
    expect(trigger.attributes('aria-expanded')).toBe('true')
    await trigger.trigger('click')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await pointer(trigger.element, 'pointerleave')
    await vi.advanceTimersByTimeAsync(250)
    expect(trigger.attributes('aria-expanded')).toBe('true')
    await wrapper.get('.version-popover').trigger('keydown', { key: 'Escape' })
    expect(trigger.attributes('aria-expanded')).toBe('false')
    wrapper.unmount()
  })

  it('keeps the release link and offers retry when GitHub is unavailable', async () => {
    fetchReleases.mockRejectedValue(new Error('rate limited'))
    const wrapper = mount(AdminVersionStatus, { props: { info } })
    await flushPromises()
    await wrapper.get('button[aria-label="查看版本详情"]').trigger('click')
    expect(wrapper.text()).toContain('重试检查')
    expect(wrapper.text()).not.toContain('已是最新')
    expect(wrapper.get('a[href="https://github.com/zerodenet/zboard/releases"]')).toBeTruthy()
    wrapper.unmount()
  })
})
