import { readFileSync } from 'node:fs'
import { flushPromises, mount } from '@vue/test-utils'
import { afterAll, beforeAll, expect, it } from 'vitest'
import ConfirmDialog from './ConfirmDialog.vue'
import ModalDialog from './ModalDialog.vue'

// Load both layers in application order. A more specific fixed-body rule
// previously overrode the shared scroll policy even though the DOM was correct.
const styles = document.createElement('style')
beforeAll(() => {
  styles.textContent = ['../styles.css', '../theme/design-system.css']
    .map(file => readFileSync(new URL(file, import.meta.url), 'utf8')).join('\n')
  document.head.appendChild(styles)
})
afterAll(() => styles.remove())

function expectScrollableBody(content: HTMLElement) {
  const body = content.closest<HTMLElement>('.app-dialog-body')
  expect(body).toBeTruthy()
  const style = getComputedStyle(body!)
  // happy-dom exposes the shorthand and longhand separately.
  expect(style.overflow).not.toMatch(/hidden|clip/)
  expect(style.overflowY || style.overflow).toBe('auto')
  expect(style.minHeight).toMatch(/^0(px)?$/)
  expect(body!.parentElement!.querySelector('.app-dialog-footer')?.parentElement).toBe(body!.parentElement)
}

it.each(['dialog', 'fixed', 'sheet'] as const)('keeps %s content scrollable independently of actions', async kind => {
  const wrapper = mount(ModalDialog, {
    props: { open: true, title: '诊断', fixedBody: kind === 'fixed', presentation: kind === 'sheet' ? 'sheet' : 'dialog' },
    slots: { default: '<input id="last-field">', footer: '<button>执行</button>' },
  })
  try {
    await flushPromises()
    expectScrollableBody(document.querySelector<HTMLElement>('#last-field')!)
  } finally { wrapper.unmount() }
})

it('keeps the confirmation and any failure in the same scroll region', async () => {
  const wrapper = mount(ConfirmDialog, {
    props: { open: true, title: '确认操作', message: '操作影响'.repeat(300), error: '操作失败' },
  })
  try {
    await flushPromises()
    const content = document.querySelector<HTMLElement>('.confirm-content')!
    expectScrollableBody(content)
    expect(content.closest('.app-dialog-body')?.textContent).toContain('操作失败')
  } finally { wrapper.unmount() }
})
