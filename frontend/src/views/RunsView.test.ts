import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import RunsView from './RunsView.vue'
import { api } from '../api'

vi.mock('../api', () => ({ api: vi.fn() }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({ replace: vi.fn() }) }))
const mockAPI = vi.mocked(api)
const run = { id: 10, project_id: 1, workflow_id: 2, workflow_name: 'Deploy', project_name: 'Web', version: 'v1', status: 'failed', completed_nodes: 1, node_count: 2 }
let role = 'developer'
let records = [run]
function render() {
  return mount(RunsView, { global: { stubs: { RunDetailDrawer: {
    props: ['modelValue', 'runId', 'projectId'],
    template: '<div v-if="modelValue" class="test-detail">{{ projectId }}:{{ runId }}</div>',
  } } } })
}
describe('rerunning workflow records', () => {
  beforeEach(() => {
    role = 'developer'; records = [run]; vi.clearAllMocks()
    mockAPI.mockImplementation(async (path, options) => {
      if (options?.method === 'POST') return { id: 11, project_id: 1 } as any
      if (path === '/api/projects') return [{ id: 1, name: 'Web', role }] as any
      return records as any
    })
  })

  it('starts a new run directly and opens its details without opening the old run', async () => {
    const view = render(); await flushPromises()
    await view.find('[aria-label="重新运行任务 #10"]').trigger('click'); await flushPromises()
    expect(mockAPI).toHaveBeenCalledWith('/api/projects/1/runs/10/rerun', { method: 'POST' })
    expect(view.find('.test-detail').text()).toBe('1:11')
    expect(mockAPI.mock.calls.filter(([, options]) => options?.method === 'POST')).toHaveLength(1)
    view.unmount()
  })

  it('disables rerun controls while submission is pending', async () => {
    const view = render(); await flushPromises()
    let resolve!: (value: any) => void
    mockAPI.mockImplementationOnce(() => new Promise(done => { resolve = done }))
    const button = view.find('[aria-label="重新运行任务 #10"]')
    await button.trigger('click')
    expect(button.attributes('disabled')).toBeDefined()
    expect(button.text()).toContain('正在创建')
    await button.trigger('click')
    expect(mockAPI.mock.calls.filter(([, options]) => options?.method === 'POST')).toHaveLength(1)
    resolve({ id: 11, project_id: 1 }); await flushPromises()
    view.unmount()
  })

  it('shows failures without opening a new run and permits retry', async () => {
    const view = render(); await flushPromises()
    mockAPI.mockRejectedValueOnce(new Error('original release no longer exists'))
    await view.find('.rerun-button').trigger('click'); await flushPromises()
    expect(view.find('[role="alert"]').text()).toBe('original release no longer exists')
    expect(view.find('.test-detail').exists()).toBe(false)
    expect(view.find('.rerun-button').attributes('disabled')).toBeUndefined()
    view.unmount()
  })

  it('hides rerun actions from viewers and active records', async () => {
    role = 'viewer'
    let view = render(); await flushPromises()
    expect(view.find('.rerun-button').exists()).toBe(false)
    view.unmount()
    role = 'owner'; records = [{ ...run, status: 'running' }, { ...run, id: 12, status: 'queued' }]
    view = render(); await flushPromises()
    expect(view.find('.rerun-button').exists()).toBe(false)
    view.unmount()
  })

  it('preserves the record details action', async () => {
    const view = render(); await flushPromises()
    await view.find('[aria-label="查看运行 #10"]').trigger('click')
    expect(view.find('.test-detail').text()).toBe('1:10')
    expect(mockAPI.mock.calls.some(([, options]) => options?.method === 'POST')).toBe(false)
    view.unmount()
  })
})
