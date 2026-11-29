import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import ProjectView from './ProjectView.vue'
import { api } from '../api'

vi.mock('../api', () => ({ api: vi.fn(), authDownload: vi.fn() }))
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { id: '1' } }), useRouter: () => ({ push: vi.fn() }) }))
const mockAPI = vi.mocked(api)
const share = { id: 'share-key', file: 'dist/app.js', version: '', url: '/api/shares/share-key' }
let role = 'owner'

function render() {
  return mount(ProjectView, { global: { stubs: {
    RouterLink: { template: '<a><slot /></a>' },
    Modal: { props: ['modelValue'], template: '<section v-if="modelValue" class="test-modal"><slot /></section>' },
    Drawer: true, EnvironmentVariables: true, RunDetailDrawer: true,
  } } })
}

describe('project file sharing', () => {
  beforeEach(() => {
    role = 'owner'
    vi.clearAllMocks()
    mockAPI.mockImplementation(async (path, options) => {
      if (options?.method === 'POST') return share as any
      if (options?.method === 'DELETE') return undefined as any
      if (path === '/api/projects/1') return { id: 1, name: 'Demo', type: 'artifact', role } as any
      if (path.endsWith('/releases')) return [{ id: 1, version: 'v1' }] as any
      if (path.endsWith('/token')) return {} as any
      return [] as any
    })
  })

  it('creates a link following the latest release and shows its full URL', async () => {
    const view = render(); await flushPromises()
    expect(view.find('.share-form button').attributes('disabled')).toBeDefined()
    await view.find('.share-form input').setValue('dist/app.js')
    await view.find('.share-form').trigger('submit'); await flushPromises()
    expect(mockAPI).toHaveBeenCalledWith('/api/projects/1/shares', {
      method: 'POST', body: JSON.stringify({ file: 'dist/app.js', version: '' }),
    })
    expect((view.find('.share-info input').element as HTMLInputElement).value).toBe(new URL(share.url, window.location.origin).href)
    expect(view.find('.share-row').text()).toContain('最新版本（自动更新）')
    view.unmount()
  })

  it('sends the selected default version and preserves the form after a missing-file error', async () => {
    const view = render(); await flushPromises()
    await view.find('.share-form input').setValue('missing.txt')
    await view.find('.share-form select').setValue('v1')
    mockAPI.mockRejectedValueOnce(new Error('file not found in the selected release'))
    await view.find('.share-form').trigger('submit'); await flushPromises()
    expect(mockAPI).toHaveBeenCalledWith('/api/projects/1/shares', {
      method: 'POST', body: JSON.stringify({ file: 'missing.txt', version: 'v1' }),
    })
    expect(view.find('[role="alert"]').text()).toContain('所选版本或文件不存在')
    expect((view.find('.share-form input').element as HTMLInputElement).value).toBe('missing.txt')
    expect(view.find('.share-form button').attributes('disabled')).toBeUndefined()
    view.unmount()
  })

  it('revokes a link after confirmation', async () => {
    const view = render(); await flushPromises()
    await view.find('.share-form input').setValue('dist/app.js')
    await view.find('.share-form').trigger('submit'); await flushPromises()
    await view.find('[aria-label="删除 dist/app.js 的分享链接"]').trigger('click')
    expect(mockAPI.mock.calls.some(([, options]) => options?.method === 'DELETE')).toBe(false)
    await view.find('.test-modal .btn.danger').trigger('click'); await flushPromises()
    expect(mockAPI).toHaveBeenCalledWith('/api/projects/1/shares/share-key', { method: 'DELETE' })
    expect(view.find('.share-row').exists()).toBe(false)
    view.unmount()
  })

  it('hides link management from viewers', async () => {
    role = 'viewer'
    const view = render(); await flushPromises()
    expect(view.find('.file-shares').exists()).toBe(false)
    expect(mockAPI).not.toHaveBeenCalledWith('/api/projects/1/shares')
    view.unmount()
  })
})
