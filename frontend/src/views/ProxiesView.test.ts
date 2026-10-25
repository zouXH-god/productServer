import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import ProxiesView from './ProxiesView.vue'
import { api } from '../api'

vi.mock('../api', () => ({ api: vi.fn() }))
const mockAPI = vi.mocked(api)
const node = { id: 1, name: '边缘节点', url: 'http://localhost:8081', username: 'ci', password_set: true, enabled: true }
function render() {
  return mount(ProxiesView, { global: { stubs: { Modal: { props: ['modelValue', 'title'], template: '<section v-if="modelValue"><h2>{{ title }}</h2><slot /></section>' } } } })
}

describe('proxy administration', () => {
  beforeEach(() => { vi.clearAllMocks(); mockAPI.mockResolvedValue([node]) })

  it('shows enabled nodes and preserves the password when editing', async () => {
    const view = render(); await flushPromises()
    expect(view.text()).toContain('边缘节点'); expect(view.text()).toContain('密码已设置')
    await view.findAll('button').find(button => button.text() === '编辑')!.trigger('click')
    expect(view.find('input[type="password"]').attributes('placeholder')).toBe('留空保留原密码')
    await view.find('form').trigger('submit'); await flushPromises()
    expect(mockAPI).toHaveBeenCalledWith('/api/admin/proxies/1', expect.objectContaining({ method: 'PUT', body: JSON.stringify({ name: node.name, url: node.url, username: 'ci', password: '', clear_auth: false, enabled: true }) }))
    view.unmount()
  })

  it('explicitly clears credentials and disables authentication fields', async () => {
    const view = render(); await flushPromises()
    await view.findAll('button').find(button => button.text() === '编辑')!.trigger('click')
    await view.find('input[type="checkbox"]').setValue(true)
    expect(view.find('input[type="password"]').attributes('disabled')).toBeDefined()
    await view.find('form').trigger('submit'); await flushPromises()
    const call = mockAPI.mock.calls.find(([, options]) => options?.method === 'PUT')!
    expect(JSON.parse(call[1]!.body as string).clear_auth).toBe(true)
    view.unmount()
  })

  it('toggles a node without sending or clearing a stored password', async () => {
    const view = render(); await flushPromises()
    await view.findAll('button').find(button => button.text() === '禁用')!.trigger('click'); await flushPromises()
    const call = mockAPI.mock.calls.find(([, options]) => options?.method === 'PUT')!
    const body = JSON.parse(call[1]!.body as string)
    expect(body.enabled).toBe(false); expect(body.password).toBeUndefined(); expect(body.clear_auth).toBeUndefined()
    view.unmount()
  })

  it('displays permission failures', async () => {
    mockAPI.mockRejectedValueOnce(new Error('system administrator required'))
    const view = render(); await flushPromises()
    expect(view.find('[role="alert"]').text()).toBe('system administrator required')
    view.unmount()
  })
})
