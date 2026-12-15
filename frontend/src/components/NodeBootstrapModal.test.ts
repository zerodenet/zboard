import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import NodeBootstrapModal from './NodeBootstrapModal.vue'

const mocks = vi.hoisted(() => ({
  fetchToken: vi.fn(),
  issueToken: vi.fn(),
  revokeToken: vi.fn(),
  fetchScript: vi.fn(),
  fetchNode: vi.fn(),
}))

vi.mock('../api/client', async importOriginal => ({
  ...(await importOriginal<typeof import('../api/client')>()),
  fetchNodeBootstrapToken: mocks.fetchToken,
  issueNodeBootstrapToken: mocks.issueToken,
  revokeNodeBootstrapToken: mocks.revokeToken,
  fetchNodeInstallScript: mocks.fetchScript,
  fetchNode: mocks.fetchNode,
}))

const ModalStub = defineComponent({
  props: ['open', 'title'],
  template: '<div v-if="open"><h2>{{ title }}</h2><slot /><slot name="footer" /></div>',
})
const SelectStub = defineComponent({
  props: ['modelValue', 'options'],
  emits: ['update:modelValue'],
  template: '<select :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>',
})
const CheckboxStub = defineComponent({
  props: ['modelValue'],
  emits: ['update:modelValue'],
  template: '<input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />',
})

describe('NodeBootstrapModal', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.fetchToken.mockResolvedValue({ node_id: 7, active: false })
    mocks.issueToken.mockResolvedValue({
      node_id: 7,
      active: true,
      token: 'zbt_test123456',
      token_prefix: 'zbt_test1234',
      expires_at: '2026-12-15T13:00:00Z',
      max_uses: 1,
      used_count: 0,
      enable_bbr: true,
      control_link: true,
      install_command: `curl -fsSL -H 'Authorization: Bearer zbt_test123456' "https://panel.example.test/api/zero/bootstrap/script?node_id=7" | sudo sh`,
      download_command: `curl -fsSL -H 'Authorization: Bearer zbt_test123456' "https://panel.example.test/api/zero/bootstrap/script?node_id=7" -o zero-install.sh && chmod 0700 zero-install.sh && sudo sh ./zero-install.sh`,
    })
    mocks.revokeToken.mockResolvedValue({ node_id: 7, active: false })
  })

  it('auto-issues a temporary bootstrap install command and allows revoking it', async () => {
    const wrapper = mount(NodeBootstrapModal, {
      props: {
        open: true,
        autoIssue: true,
        defaultEnableBbr: true,
        node: {
          id: 7,
          name: 'Tokyo Edge',
          region: 'JP',
          address: '198.51.100.7',
          status: 1,
          lifecycle_status: 'active',
          is_enabled: true,
          connector_online: false,
          control_link_online: false,
          ssh_configured: false,
          enabled_protocol_count: 0,
          created_at: '',
          updated_at: '',
        },
      },
      global: {
        stubs: {
          ModalDialog: ModalStub,
          UiSelect: SelectStub,
          UiCheckbox: CheckboxStub,
          TimeBadge: true,
          UiIcon: true,
        },
      },
    })

    await flushPromises()
    expect(mocks.issueToken).toHaveBeenCalledWith(7, expect.objectContaining({
      enable_bbr: true,
      control_link: true,
      announce_health_on_connect: true,
    }))
    expect(wrapper.find('[data-testid="bootstrap-command-output"]').text()).toContain('curl -fsSL')
    expect(wrapper.text()).toContain('zbt_test1234')

    const revokeBtn = wrapper.findAll('button').find(b => b.text().includes('吊销当前令牌'))
    expect(revokeBtn).toBeTruthy()
    await revokeBtn!.trigger('click')
    await flushPromises()
    expect(mocks.revokeToken).toHaveBeenCalledWith(7)
  })
})
