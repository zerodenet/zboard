import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { changeSharedPortForward, createSharedPortForwards, fetchProtocolEndpoints, fetchSharedPortForwards, updateSharedPortForward, type SharedPortForward } from '../api/client'
import SharedPortForwards from './SharedPortForwards.vue'

vi.mock('../api/client', () => ({
  changeSharedPortForward: vi.fn(),
  createSharedPortForwards: vi.fn(),
  fetchProtocolEndpoints: vi.fn(),
  fetchSharedPortForwards: vi.fn(),
  updateSharedPortForward: vi.fn(),
}))

it('keeps the enable switch separate from node publication feedback', async () => {
  const rule: SharedPortForward = {
    id: 3, node_id: 24, node_name: '上海-mk', listen_address: '0.0.0.0', port: 24210,
    target_address: 'landing.example.test', target_port: 21388, enabled: false, pending: true,
    last_error: '', observed: false, bytes_up: null, bytes_down: null,
  }
  vi.mocked(fetchSharedPortForwards)
    .mockResolvedValueOnce([rule])
    .mockResolvedValueOnce([{ ...rule, enabled: true, last_error: '节点连接超时' }])
  let finish!: () => void
  vi.mocked(changeSharedPortForward).mockImplementationOnce(() => new Promise<void>(resolve => { finish = resolve }))
  const wrapper = mount(SharedPortForwards, { global: { stubs: { RowActions: { template: '<div><slot /></div>' } } } })
  try {
    await flushPromises()
    const toggle = wrapper.get('[role="switch"]')
    expect(toggle.attributes('aria-checked')).toBe('false')
    expect(wrapper.get('#port-forward-state-3').text()).toBe('节点待发布')
    expect(wrapper.findAll('button').map(button => button.text())).not.toContain('启用')
    await toggle.trigger('click')
    expect(changeSharedPortForward).toHaveBeenCalledWith(3, true)
    expect(toggle.attributes('disabled')).toBeDefined()
    expect(wrapper.get('#port-forward-state-3').text()).toBe('正在保存')
    finish()
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('true')
    expect(toggle.attributes('disabled')).toBeUndefined()
    expect(wrapper.get('#port-forward-state-3').text()).toContain('发布失败')
    expect(wrapper.get('#port-forward-state-3').text()).toContain('节点连接超时')
  } finally {
    wrapper.unmount()
  }
})

function renderBatch() {
  vi.mocked(fetchSharedPortForwards).mockResolvedValue([])
  vi.mocked(createSharedPortForwards).mockResolvedValue([])
  return mount(SharedPortForwards, {
    global: {
      stubs: {
        ModalDialog: { props: ['open'], template: '<section v-if="open"><slot /></section>' },
        NodeLookup: {
          props: ['modelValue'],
          emits: ['update:modelValue', 'select'],
          template: `<input :value="modelValue" @input="$emit('update:modelValue', Number($event.target.value)); $emit('select', {id: Number($event.target.value), address: 'node.example.test'})" />`,
        },
        UiSelect: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: `<select :value="modelValue" @change="$emit('update:modelValue', options[$event.target.selectedIndex].value)">
            <option v-for="option in options" :key="option.value" :value="option.value">{{ option.label }}</option>
          </select>`,
        },
      },
    },
  })
}

it('uses the selected protocol address and public port for pasted listening ports', async () => {
  const endpoint = { id: 21, node_id: 9, is_active: true, name: 'Trojan', address: 'landing.example.test', port: 443, public_port: 30443 }
  vi.mocked(fetchProtocolEndpoints).mockResolvedValue([
    endpoint,
    { ...endpoint, id: 22, is_active: false, name: 'Disabled' },
    { ...endpoint, id: 23, service_kind: 'forward', name: 'Forward' },
    { ...endpoint, id: 24, node_id: 10, name: 'Other node' },
  ])
  const wrapper = renderBatch()
  try {
    await wrapper.findAll('button').find(button => button.text() === '批量创建')!.trigger('click')
    await wrapper.get('#port-forward-node').setValue('7')
    await wrapper.get('#port-forward-source').setValue('node')
    await wrapper.get('#port-forward-target-node').setValue('9')
    await flushPromises()
    expect(fetchProtocolEndpoints).toHaveBeenCalledWith(9, { signal: expect.any(AbortSignal) })
    const selector = wrapper.get('#port-forward-target-candidate')
    expect(selector.findAll('option').map(option => option.text())).toEqual([
      '选择地址或协议',
      '节点地址 · node.example.test',
      'Trojan · landing.example.test:30443',
    ])
    expect(wrapper.get<HTMLInputElement>('#port-forward-target').element.value).toBe('')
    await selector.setValue('21')
    expect(wrapper.get<HTMLInputElement>('#port-forward-target').element.value).toBe('landing.example.test')
    expect(wrapper.get<HTMLInputElement>('#port-forward-target-port').element.value).toBe('30443')
    await wrapper.findAll('button').find(button => button.text() === '粘贴映射')!.trigger('click')
    await wrapper.get('#port-forward-mappings').setValue('30001-30002')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createSharedPortForwards).toHaveBeenCalledWith({
      node_id: 7,
      listen_address: '0.0.0.0',
      mappings: [30001, 30002].map(port => ({ port, target_address: 'landing.example.test', target_port: 30443 })),
    })
  } finally {
    wrapper.unmount()
  }
})

it('uses node data only when a candidate is chosen and keeps address and port editable', async () => {
  vi.mocked(fetchProtocolEndpoints).mockResolvedValue([
    { id: 21, node_id: 9, is_active: true, name: 'Trojan', address: '2001:db8::10', port: 443, public_port: 30443 },
  ])
  const wrapper = renderBatch()
  try {
    await wrapper.findAll('button').find(button => button.text() === '创建转发')!.trigger('click')
    const address = wrapper.get<HTMLInputElement>('#port-forward-target')
    const port = wrapper.get<HTMLInputElement>('#port-forward-target-port')
    await address.setValue('manual.example.test')
    await port.setValue('12345')
    await wrapper.get('#port-forward-source').setValue('node')
    await wrapper.get('#port-forward-target-node').setValue('9')
    await flushPromises()
    expect(address.element.value).toBe('manual.example.test')
    expect(port.element.value).toBe('12345')

    const candidates = wrapper.get('#port-forward-target-candidate')
    await candidates.setValue('node-address')
    expect(address.element.value).toBe('node.example.test')
    expect(port.element.value).toBe('12345')

    await candidates.setValue('21')
    expect(address.element.value).toBe('2001:db8::10')
    expect(port.element.value).toBe('30443')
    await port.setValue('8443')
    await wrapper.get('#port-forward-target-node').setValue('10')
    await flushPromises()
    expect(address.element.value).toBe('2001:db8::10')
    expect(port.element.value).toBe('8443')
    expect(address.attributes('readonly')).toBeUndefined()
  } finally {
    wrapper.unmount()
  }
})

it('generates and submits alternating local port pairs through the port controls', async () => {
  const wrapper = renderBatch()
  try {
    await wrapper.findAll('button').find(button => button.text() === '批量创建')!.trigger('click')
    await wrapper.get('#port-forward-node').setValue('7')
    await wrapper.get('#port-forward-source').setValue('local')
    await wrapper.findAll('button').find(button => button.text() === '添加端口段')!.trigger('click')
    expect(wrapper.findAll('.batch-mapping-group')).toHaveLength(1)
    await wrapper.get('input[id^="forward-listen-port-"]').setValue('24310')
    await wrapper.get('input[id^="forward-listen-end-"]').setValue('24318')
    await wrapper.get('input[id^="forward-target-port-"]').setValue('24311')
    await wrapper.get('select[id^="forward-step-"]').setValue('2')
    expect(wrapper.get('.batch-preview summary').text()).toContain('5 条')
    expect(wrapper.findAll('.batch-preview li')).toHaveLength(5)
    expect(wrapper.get('.batch-preview li:last-child').text()).toContain('24319')
    const fixedTarget = wrapper.get('[role="checkbox"]')
    await fixedTarget.trigger('click')
    expect(wrapper.get('.batch-preview li:last-child').text()).toContain('24311')
    await fixedTarget.trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createSharedPortForwards).toHaveBeenLastCalledWith({
      node_id: 7,
      listen_address: '0.0.0.0',
      mappings: [24310, 24312, 24314, 24316, 24318].map(port => ({ port, target_address: '127.0.0.1', target_port: port + 1 })),
    })
  } finally {
    wrapper.unmount()
  }
})

it('prefills a rule for editing and updates it through its original ID', async () => {
  vi.mocked(fetchSharedPortForwards).mockResolvedValue([{
    id: 3, node_id: 24, node_name: '上海-mk', listen_address: '0.0.0.0', port: 24210,
    target_address: 'landing.example.test', target_port: 21388, enabled: true, pending: false,
    last_error: '', observed: true, bytes_up: 11, bytes_down: 32,
  }])
  vi.mocked(updateSharedPortForward).mockResolvedValue({ id: 3 })
  const wrapper = mount(SharedPortForwards, {
    global: {
      stubs: {
        RowActions: { template: '<div><slot /></div>' },
        ModalDialog: { props: ['open'], template: '<section v-if="open"><slot /><slot name="footer" :request-close="() => {}" /></section>' },
      },
    },
  })
  try {
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === '编辑')!.trigger('click')
    expect(wrapper.get<HTMLInputElement>('#port-forward-node').element.value).toBe('上海-mk')
    expect(wrapper.get<HTMLInputElement>('#port-forward-node').element.readOnly).toBe(true)
    expect(wrapper.get<HTMLInputElement>('#port-forward-listen-port').element.value).toBe('24210')
    expect(wrapper.get<HTMLInputElement>('#port-forward-target-port').element.value).toBe('21388')
    expect(wrapper.get<HTMLInputElement>('#port-forward-target').element.value).toBe('landing.example.test')
    expect(wrapper.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    await wrapper.get('#port-forward-target').setValue('new-landing.example.test')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(updateSharedPortForward).toHaveBeenCalledWith(3, {
      listen_address: '0.0.0.0', port: 24210, target_address: 'new-landing.example.test', target_port: 21388,
    })
    expect(wrapper.find('form').exists()).toBe(false)
  } finally {
    wrapper.unmount()
  }
})
