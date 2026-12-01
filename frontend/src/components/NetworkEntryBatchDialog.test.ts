import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { createNetworkEntriesBatch, fetchProtocolEndpoints } from '../api/client'
import NetworkEntryBatchDialog from './NetworkEntryBatchDialog.vue'

vi.mock('../api/client', () => ({ createNetworkEntriesBatch: vi.fn(), fetchProtocolEndpoints: vi.fn() }))

const lookup = {
  props: ['modelValue'],
  emits: ['update:modelValue'],
  template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', Number($event.target.value))" />',
}
const input = {
  props: ['modelValue'],
  emits: ['update:modelValue'],
  template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
}

function render() {
  return mount(NetworkEntryBatchDialog, {
    props: { open: true },
    global: {
      stubs: {
        ModalDialog: { template: '<section><slot /></section>' },
        NodeLookup: lookup,
        UiInput: input,
        PortInput: true,
        UiSelect: true,
      },
    },
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(fetchProtocolEndpoints).mockResolvedValue([
    { id: 21, is_active: true, name: 'Trojan', port: 443, public_port: 30443 },
    { id: 22, is_active: true, name: 'Hysteria2', port: 5443 },
    { id: 23, is_active: false, name: 'Disabled', port: 6443 },
  ])
})

it('fills active landing protocols and creates all rules through a single request', async () => {
  const wrapper = render()
  try {
    await wrapper.get('#batch-listen-node').setValue('7')
    await wrapper.get('#batch-listen-address').setValue('10.1.0.2')
    await wrapper.get('#batch-public-address').setValue('front.example.test')
    await wrapper.get('#batch-landing-node').setValue('9')
    await flushPromises()
    expect(fetchProtocolEndpoints).toHaveBeenCalledWith(9, expect.objectContaining({ signal: expect.any(AbortSignal) }))
    await wrapper.findAll('button').find(button => button.text() === '填入落地协议及端口')!.trigger('click')
    expect(wrapper.findAll('.batch-row')).toHaveLength(2)
    vi.mocked(createNetworkEntriesBatch).mockResolvedValue([{ id: 1 }, { id: 2 }] as Awaited<ReturnType<typeof createNetworkEntriesBatch>>)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createNetworkEntriesBatch).toHaveBeenCalledTimes(1)
    expect(createNetworkEntriesBatch).toHaveBeenCalledWith({
      node_id: 7,
      address: 'front.example.test',
      listen_address: '10.1.0.2',
      ports: [
        { endpoint_id: 21, port: 30443, public_port: 30443, network: 'tcp_udp' },
        { endpoint_id: 22, port: 5443, public_port: 5443, network: 'tcp_udp' },
      ],
    })
    expect(wrapper.emitted('saved')).toEqual([[2]])
  } finally {
    wrapper.unmount()
  }
})
