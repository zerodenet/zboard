import { flushPromises, shallowMount } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { expect, it, vi } from 'vitest'
import StatusOverviewItem from '../components/StatusOverviewItem.vue'
import Nodes from '../views/Nodes.vue'

vi.mock('../stores/app', () => ({ useAppStore: () => ({ user: { id: 99 } }) }))
const api = vi.hoisted(() => ({ fetchNode: vi.fn(), fetchNodesPage: vi.fn() }))
vi.mock('../api/client', () => api)
const hidden = { template: '<div />' }

it.each([
  { online: false, seen: undefined, status: '未连接' },
  { online: false, seen: '2026-01-01T00:00:00Z', status: '离线' },
  { online: true, seen: '2026-01-01T00:00:00Z', status: '在线' },
])('shows $status for the connector in the list and detail, separately from Zero health', async ({ online, seen, status }) => {
  const node = {
    id: 1, name: 'edge', is_enabled: true, lifecycle_status: 'active',
    connector_online: online, connector_last_seen_at: seen,
  }
  api.fetchNodesPage.mockResolvedValue({ items: [node], total: 1 })
  api.fetchNode.mockResolvedValue(node)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: Nodes }] })
  await router.push('/?node=1')
  const view = shallowMount(RouterView, { global: {
    plugins: [router], renderStubDefaultSlot: true,
    stubs: {
      DetailDrawer: { props: ['open'], template: '<aside v-if="open"><slot /></aside>' },
      Nodes: false, NodeConnectionStrip: false, InfoPopover: false, StatusOverviewItem: false,
      ModalDialog: hidden, NodeRetirementDialog: hidden, NodeRuntimeDiagnosticsModal: hidden,
      UiButton: true, UiCheckbox: true, UiInput: true, UiTextarea: true, UiSelect: true,
      FormField: true, TimeBadge: true, PageRefreshButton: true,
    },
  } })
  try {
    await flushPromises()
    const headings = view.findAll('th').map(heading => heading.text())
    expect(headings).toContain('连接')
    expect(headings).not.toContain('Zero')
    expect(view.get('tbody button[aria-label^="节点上报"]').attributes('aria-label')).toBe('节点上报：' + status)
    const items = view.findAllComponents(StatusOverviewItem)
    expect(items.find(item => item.props('label') === '节点连接')?.get('.status-overview-badge').text()).toBe(status)
    expect(items.some(item => item.props('label') === 'Zero 内核')).toBe(true)
  } finally {
    view.unmount()
  }
})
