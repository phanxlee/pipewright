import { flushPromises, mount, DOMWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import StackServices from './StackServices.vue'
import zhStackServices from '../i18n/locales/zh-CN/stackServices'
import { listServers, type Server } from '../api/servers'
import * as api from '../api/stackServices'
import { useSessionStore } from '../stores/session'
import { usePermissionStore } from '../stores/permissions'

vi.mock('../api/servers', () => ({ listServers: vi.fn() }))
vi.mock('../api/stackServices', () => ({
  listStackServices: vi.fn(),
  createStackService: vi.fn(),
  updateStackService: vi.fn(),
  deleteStackService: vi.fn(),
  stackServiceAction: vi.fn(),
}))
vi.mock('../composables/useToast', () => ({
  useToast: () => ({ success: vi.fn(), error: vi.fn(), warn: vi.fn(), info: vi.fn() }),
}))

const stackServer = (id: string, name: string, host: string, type: Server['type'] = 'stack'): Server => ({
  id, name, type, host, port: 22, user: 'deploy', appUser: 'commuser', credentialId: 'c',
  credentialName: 'SSH', createdAt: '', updatedAt: '',
})

const record = (id: string, name: string): api.StackServiceRecord => ({
  id,
  name,
  template: 'services:/n  app:/n    user: <username>\n',
  serverId: 's2',
  scriptPackage: 'bundle.tar.gz',
  deployScript: 'deploy.sh',
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
})

const wrappers: ReturnType<typeof mount>[] = []

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  useSessionStore().setUser({ username: 'admin', userId: 'u', multiTenant: false })
  usePermissionStore().setTeam('team-a')
  vi.mocked(listServers).mockResolvedValue([
    stackServer('s10', 'node-10', '192.0.2.10'),
    stackServer('s2', 'node-2', '192.0.2.2'),
    stackServer('s1', 'node-1', '192.0.2.1', 'container'),
  ])
  vi.mocked(api.listStackServices).mockResolvedValue([record('svc-1', 'comm-app')])
  vi.mocked(api.createStackService).mockResolvedValue(record('svc-new', 'new-app'))
  vi.mocked(api.updateStackService).mockResolvedValue(record('svc-1', 'comm-app'))
  vi.mocked(api.deleteStackService).mockResolvedValue(undefined)
  vi.mocked(api.stackServiceAction).mockResolvedValue({ ok: true, output: 'done', error: '' })
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  vi.restoreAllMocks()
})

function view() {
  const w = mount(StackServices, {
    global: {
      plugins: [
        createI18n({
          legacy: false,
          locale: 'zh',
          messages: { zh: { stackServices: zhStackServices } },
          missingWarn: false,
          fallbackWarn: false,
        }),
      ],
    },
  })
  wrappers.push(w)
  return w
}

it('lists Stack services without showing template and runs row actions', async () => {
  const w = view()
  await flushPromises()
  const table = w.get('.ss-table')
  expect(table.findAll('thead th').map((th) => th.text())).toEqual(['Stack 名称', '目标服务器', '脚本包', '部署脚本', 'Action'])
  const row = table.get('tbody tr')
  expect(row.text()).toContain('comm-app')
  expect(row.text()).toContain('node-2 (192.0.2.2)')
  expect(row.text()).toContain('bundle.tar.gz')
  expect(row.text()).toContain('deploy.sh')
  expect(row.text()).not.toContain('<username>')
  const buttonTexts = row.findAll('button').map((b) => b.text())
  expect(buttonTexts).toEqual(expect.arrayContaining(['下发文件到服务控制节点', '校验环境', '部署服务']))

  await row.findAll('button').find((b) => b.text() === '下发文件到服务控制节点')!.trigger('click')
  await flushPromises()
  expect(api.stackServiceAction).toHaveBeenCalledWith('svc-1', 'push', expect.objectContaining({ signal: expect.any(AbortSignal) }))
  await row.findAll('button').find((b) => b.text() === '校验环境')!.trigger('click')
  await flushPromises()
  expect(api.stackServiceAction).toHaveBeenCalledWith('svc-1', 'validate', expect.any(Object))
  await row.findAll('button').find((b) => b.text() === '部署服务')!.trigger('click')
  await flushPromises()
  expect(api.stackServiceAction).toHaveBeenCalledWith('svc-1', 'deploy', expect.any(Object))
})

it('creates a Stack service with sorted stack server options and a 20-row template textarea', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  const textarea = modal.get('textarea')
  expect(textarea.attributes('rows')).toBe('20')
  const textInputs = modal.findAll('input[type="text"]')
  expect(textInputs).toHaveLength(2)
  await textInputs[0]!.setValue('new-app')
  await textarea.setValue('services:/n  app:/n    user: <username>\n')
  await textInputs[1]!.setValue('scripts.tar.gz')
  expect(modal.findAll('input[type="radio"]')).toHaveLength(2)
  expect(modal.findAll('.deploy-option').map((el) => el.text())).toEqual(['deploy.sh', 'start.sh/stop.sh'])
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    {
      name: 'new-app',
      template: 'services:/n  app:/n    user: <username>\n',
      serverId: 's2',
      scriptPackage: 'scripts.tar.gz',
      deployScript: 'deploy.sh',
    },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
})

it('edits and deletes an existing Stack service', async () => {
  const w = view()
  await flushPromises()
  const row = w.get('.ss-table tbody tr')
  await row.findAll('button').find((b) => b.text() === '编辑')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  expect((modal.get('textarea').element as HTMLTextAreaElement).value).toContain('<username>')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateStackService).toHaveBeenCalledWith(
    'svc-1',
    expect.objectContaining({ name: 'comm-app', serverId: 's2', scriptPackage: 'bundle.tar.gz', deployScript: 'deploy.sh' }),
    expect.any(Object),
  )

  await w.get('.ss-table tbody tr').findAll('button').find((b) => b.text() === '删除')!.trigger('click')
  await flushPromises()
  const del = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-delete-title"]')
  await del.findAll('button').find((b) => b.text() === '确认删除')!.trigger('click')
  await flushPromises()
  expect(api.deleteStackService).toHaveBeenCalledWith('svc-1', expect.any(Object))
  expect(w.find('.ss-table').exists()).toBe(false)
})
