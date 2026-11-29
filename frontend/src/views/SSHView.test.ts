import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import SSHView from './SSHView.vue'
import { api } from '../api'

vi.mock('../api', () => ({ api: vi.fn() }))
const mockAPI = vi.mocked(api)
const connection = { id: 4, name: 'deploy', host: 'server.internal', port: 2222, username: 'runner', auth_type: 'password', credential_id: 0, timeout_seconds: 30 }
const key = { id: 2, name: 'deploy-key', fingerprint: 'SHA256:test', created_at: '2026-11-29T12:00:00Z' }
function render() {
  return mount(SSHView, { global: { stubs: { Modal: {
    props: ['modelValue', 'title', 'locked'],
    template: '<section v-if="modelValue" class="test-modal"><h2>{{ title }}</h2><slot /></section>',
  } } } })
}
function mutation(method: string) { return mockAPI.mock.calls.find(([, options]) => options?.method === method)! }

describe('SSH resource editing', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockAPI.mockImplementation(async (path, options) => {
      if (options?.method) return {} as any
      return (path === '/api/ssh-credentials' ? [key] : [connection]) as any
    })
  })

  it('prefills connection settings and preserves the password when left blank', async () => {
    const view = render(); await flushPromises()
    await view.find('[aria-label="编辑服务器 deploy"]').trigger('click')
    const fields = view.findAll('.test-modal input')
    expect(fields.map(field => (field.element as HTMLInputElement).value)).toEqual(['deploy', 'server.internal', '2222', 'runner', '', '30'])
    const password = view.find('input[type="password"]')
    expect(password.attributes('placeholder')).toBe('留空保留原密码')
    expect(password.attributes('required')).toBeUndefined()
    await fields[0].setValue('renamed')
    await view.find('form').trigger('submit'); await flushPromises()
    const [path, options] = mutation('PUT')
    expect(path).toBe('/api/ssh-connections/4')
    expect(JSON.parse(options!.body as string)).toEqual({ ...connection, id: undefined, name: 'renamed', password: '' })
    expect(view.find('.test-modal').exists()).toBe(false)
    view.unmount()
  })

  it('saves a replacement connection password', async () => {
    const view = render(); await flushPromises()
    await view.find('[aria-label="编辑服务器 deploy"]').trigger('click')
    await view.find('input[type="password"]').setValue('replacement')
    await view.find('form').trigger('submit'); await flushPromises()
    expect(JSON.parse(mutation('PUT')[1]!.body as string).password).toBe('replacement')
    view.unmount()
  })

  it('opens key editing without fetching or filling private material', async () => {
    const view = render(); await flushPromises()
    await view.findAll('.tabs button')[1].trigger('click')
    await view.find('[aria-label="编辑私钥 deploy-key"]').trigger('click')
    expect(view.find('.test-modal h2').text()).toBe('编辑公用私钥')
    expect((view.find('textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(view.find('textarea').attributes('required')).toBeUndefined()
    await view.find('form').trigger('submit'); await flushPromises()
    expect(mutation('PUT')[0]).toBe('/api/ssh-credentials/2')
    expect(JSON.parse(mutation('PUT')[1]!.body as string)).toEqual({ name: 'deploy-key', private_key: '', passphrase: '', clear_passphrase: false })
    expect(mockAPI.mock.calls.some(([path, options]) => path === '/api/ssh-credentials/2' && !options?.method)).toBe(false)
    view.unmount()
  })

  it('clears the passphrase only through the explicit checkbox', async () => {
    const view = render(); await flushPromises()
    await view.findAll('.tabs button')[1].trigger('click')
    await view.find('[aria-label="编辑私钥 deploy-key"]').trigger('click')
    await view.find('textarea').setValue('replacement-key')
    await view.find('input[type="password"]').setValue('discarded')
    await view.find('input[type="checkbox"]').setValue(true)
    expect(view.find('input[type="password"]').attributes('disabled')).toBeDefined()
    await view.find('form').trigger('submit'); await flushPromises()
    expect(JSON.parse(mutation('PUT')[1]!.body as string)).toEqual({ name: 'deploy-key', private_key: 'replacement-key', passphrase: '', clear_passphrase: true })
    view.unmount()
  })

  it('resets edit state and secret fields when creating after cancel', async () => {
    const view = render(); await flushPromises()
    await view.find('[aria-label="编辑服务器 deploy"]').trigger('click')
    await view.find('input[type="password"]').setValue('discarded')
    await view.find('.test-modal button[type="button"]').trigger('click')
    await view.find('.page-heading button').trigger('click')
    expect(view.find('.test-modal h2').text()).toBe('添加服务器')
    expect((view.find('.test-modal input').element as HTMLInputElement).value).toBe('')
    await view.find('select').setValue('password')
    expect((view.find('input[type="password"]').element as HTMLInputElement).value).toBe('')
    expect(view.find('input[type="password"]').attributes('required')).toBeDefined()
    view.unmount()
  })

  it('requires a password when switching an existing key connection to password authentication', async () => {
    mockAPI.mockImplementation(async (path) => (path === '/api/ssh-credentials' ? [key] : [{ ...connection, auth_type: 'key', credential_id: 2 }]) as any)
    const view = render(); await flushPromises()
    await view.find('[aria-label="编辑服务器 deploy"]').trigger('click')
    await view.find('select').setValue('password')
    expect(view.find('input[type="password"]').attributes('required')).toBeDefined()
    view.unmount()
  })

  it('keeps the form open and displays validation errors after a failed save', async () => {
    const view = render(); await flushPromises()
    await view.find('[aria-label="编辑服务器 deploy"]').trigger('click')
    mockAPI.mockRejectedValueOnce(new Error('Unable to save'))
    await view.find('form').trigger('submit'); await flushPromises()
    expect(view.find('[role="alert"]').text()).toBe('Unable to save')
    expect(view.find('fieldset').attributes('disabled')).toBeUndefined()
    view.unmount()
  })
})
