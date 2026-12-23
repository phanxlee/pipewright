import { flushPromises, mount, DOMWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import StackServices from './StackServices.vue'
import zhStackServices from '../i18n/locales/zh-CN/stackServices'
import { listServers, type Server } from '../api/servers'
import * as api from '../api/stackServices'
import { getServerStackApiNodes } from '../api/containers'
import { useSessionStore } from '../stores/session'
import { usePermissionStore } from '../stores/permissions'

vi.mock('../api/servers', () => ({ listServers: vi.fn() }))
vi.mock('../api/containers', () => ({ getServerStackApiNodes: vi.fn() }))
vi.mock('../api/stackServices', () => ({
  listStackServices: vi.fn(),
  createStackService: vi.fn(),
  updateStackService: vi.fn(),
  deleteStackService: vi.fn(),
  stackServiceAction: vi.fn(),
  updateStackNodeLabels: vi.fn(),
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
  replicas: '1',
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
  vi.mocked(api.updateStackNodeLabels).mockResolvedValue({ ok: true, updated: 2, error: '' })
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
  expect(textInputs).toHaveLength(3)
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
      replicas: '1',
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

it('shows labeled target nodes and skips redundant add/remove label API calls', async () => {
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's2',
    serverIp: '192.0.2.2',
    collectedAt: '',
    nodes: [
      {
        serverIp: '192.0.2.2', nodeId: 'n10', role: 'worker', nodeIp: '10.0.0.10', hostname: 'node-dev10.foo.com',
        labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
      },
      {
        serverIp: '192.0.2.2', nodeId: 'n2', role: 'worker', nodeIp: '10.0.0.2', hostname: 'node-dev2.bar.com',
        labels: { stack: 'comm-app' }, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
      },
      {
        serverIp: '192.0.2.2', nodeId: 'mgr', role: 'manager', nodeIp: '10.0.0.1', hostname: 'node-manager',
        labels: {}, status: 'Ready', availability: 'Active', managerStatus: 'Leader', engineVersion: '27.1.1',
      },
    ],
  })
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('input[type="text"]')[0]!.setValue('comm-app')
  await modal.get('.fetch-nodes-btn').trigger('click')
  await flushPromises()
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s2', expect.objectContaining({ signal: expect.any(AbortSignal) }), true)
  expect(modal.get('.target-row .fetch-nodes-btn').text()).toBe('获取Docker Swarm节点')
  expect(modal.find('.node-select').exists()).toBe(true)

  // 已带 stack=<stack name> 标签的节点显示为静态按钮,按 hostname 排序。
  const targetTitle = modal.findAll('.field-label').find((el) => el.text() === '已设为部署目标的服务器')
  expect(targetTitle).toBeTruthy()
  expect(modal.findAll('.target-node-chip')).toHaveLength(1)
  expect(modal.get('.target-node-chip').text()).toContain('node-dev2')
  expect(modal.get('.target-node-chip').text()).toContain('10.0.0.2')
  expect(modal.text()).not.toContain('node-manager')

  expect(modal.findAll('.field-label').some((el) => el.text() === '设置服务部署的节点')).toBe(true)
  let options = modal.findAll('.node-option')
  expect(options).toHaveLength(2)
  expect(options[0]!.text()).toContain('node-dev2')
  expect(options[1]!.text()).toContain('node-dev10')

  // 下拉框支持按 hostname 和 IP 输入筛选。
  const search = modal.get('.node-search-input')
  await search.setValue('dev10')
  expect(modal.findAll('.node-option')).toHaveLength(1)
  expect(modal.get('.node-option').text()).toContain('node-dev10')
  await search.setValue('10.0.0.2')
  expect(modal.findAll('.node-option')).toHaveLength(1)
  expect(modal.get('.node-option').text()).toContain('node-dev2')
  await search.setValue('no-such-node')
  expect(modal.findAll('.node-option')).toHaveLength(0)
  expect(modal.text()).toContain('没有匹配的节点')
  await search.setValue('')
  options = modal.findAll('.node-option')
  expect(options).toHaveLength(2)
  const setBtn = modal.findAll('button').find((b) => b.text() === '设为服务部署目标')!
  const cancelBtn = modal.findAll('button').find((b) => b.text() === '取消服务部署目标')!

  // 只选择无标签的 n10 点击取消:不调用 label-rm API。
  await options[1]!.get('input[type="checkbox"]').setValue(true)
  await cancelBtn.trigger('click')
  await flushPromises()
  expect(api.updateStackNodeLabels).not.toHaveBeenCalled()

  // 再勾选已有标签的 n2 点击设为目标:只对 n10 发送 label-add。
  await options[0]!.get('input[type="checkbox"]').setValue(true)
  await setBtn.trigger('click')
  await flushPromises()
  expect(api.updateStackNodeLabels).toHaveBeenCalledExactlyOnceWith(
    's2',
    { action: 'add', stackName: 'comm-app', nodeIds: ['n10'] },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  expect(modal.findAll('.target-node-chip')).toHaveLength(2)
  expect(modal.findAll('.target-node-chip').map((b) => b.text())).toEqual([
    expect.stringContaining('node-dev2'),
    expect.stringContaining('node-dev10'),
  ])
  // 静态按钮点击无效果。
  vi.mocked(api.updateStackNodeLabels).mockClear()
  await modal.get('.target-node-chip').trigger('click')
  await flushPromises()
  expect(api.updateStackNodeLabels).not.toHaveBeenCalled()

  // 两个节点都已是目标:再次设为目标不调用 API。
  await setBtn.trigger('click')
  await flushPromises()
  expect(api.updateStackNodeLabels).not.toHaveBeenCalled()

  // 取消目标:对当前 stack 标签的 n2、n10 发送 label-rm。
  await cancelBtn.trigger('click')
  await flushPromises()
  expect(api.updateStackNodeLabels).toHaveBeenCalledTimes(1)
  expect(api.updateStackNodeLabels).toHaveBeenLastCalledWith(
    's2',
    { action: 'remove', stackName: 'comm-app', nodeIds: expect.arrayContaining(['n2', 'n10']) },
    expect.any(Object),
  )
  expect(modal.findAll('.target-node-chip')).toHaveLength(0)
  expect(modal.text()).toContain('暂无已设为部署目标的服务器')

  // 所有节点都已无 stack 标签:再次取消不调用 API。
  vi.mocked(api.updateStackNodeLabels).mockClear()
  await cancelBtn.trigger('click')
  await flushPromises()
  expect(api.updateStackNodeLabels).not.toHaveBeenCalled()
})
