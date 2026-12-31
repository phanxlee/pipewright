import { mount, flushPromises, DOMWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import StackApi from './StackApi.vue'
import { forceDeleteStackApiService, getServerStackApiNodes, getServerStackApiServices, stackApiServiceAction, stackApiStackAction, type ServerStackServices } from '../api/containers'
import { updateStackNodeLabels } from '../api/stackServices'
import { listServers, type Server } from '../api/servers'
import { HttpError } from '../api/http'
import { useToast } from '../composables/useToast'
import { access } from '../api/access'
import { useSessionStore } from '../stores/session'
import { usePermissionStore } from '../stores/permissions'
import zhStacks from '../i18n/locales/zh-CN/stacks'
import zhStackApi from '../i18n/locales/zh-CN/stackApi'

const { resolve } = vi.hoisted(() => ({ resolve: vi.fn() }))
vi.mock('vue-router', () => ({ useRouter: () => ({ resolve }) }))
vi.mock('../api/servers', () => ({ listServers: vi.fn() }))
vi.mock('../api/containers', () => ({ forceDeleteStackApiService: vi.fn(), getServerStackApiNodes: vi.fn(), getServerStackApiServices: vi.fn(), stackApiServiceAction: vi.fn(), stackApiStackAction: vi.fn() }))
vi.mock('../api/stackServices', () => ({ updateStackNodeLabels: vi.fn() }))
vi.mock('../api/access', () => ({ access: { decisions: vi.fn() } }))

const node = (id: string, type: Server['type'] = 'stack'): Server => ({
  id,
  name: 'Node ' + id,
  type,
  host: '192.0.2.10',
  showInStackApi: true,
  port: 22,
  user: 'deploy',
  credentialId: 'c',
  credentialName: 'SSH',
  createdAt: '',
  updatedAt: '',
})

const result = (serverId: string, services: ServerStackServices['services']): ServerStackServices => ({
  serverId,
  reachable: true,
  runtime: 'docker',
  error: '',
  services,
  collectedAt: '',
})

const wrappers: ReturnType<typeof mount>[] = []
let teamSeq = 0

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  useSessionStore().setUser({ username: 'member', userId: 'u', multiTenant: true })
  // 每个用例使用独立团队标识,避免模块级页面缓存串用例。
  usePermissionStore().setTeam('team-' + ++teamSeq)
  resolve.mockImplementation((route: { name: string; params: { id: string } }) => ({ href: `/servers/${route.params.id}/terminal` }))
  vi.mocked(access.decisions).mockImplementation(async (team, queries) => ({
    teamId: team,
    userId: 'u',
    catalogVersion: 1,
    modeEpoch: 1,
    revision: 1,
    allowed: queries.map(() => true),
  }))
  vi.mocked(listServers).mockResolvedValue([node('s1'), node('s2'), node('c1', 'container'), node('v1', 'vm')])
  vi.mocked(getServerStackApiNodes).mockImplementation(async (id) => ({
    serverId: id,
    serverIp: '192.0.2.10',
    nodes: [],
    collectedAt: '',
  }))
  vi.mocked(getServerStackApiServices).mockImplementation(async (id) =>
    id === 's1'
      ? result('s1', [
          {
            id: 'rdbi7gl61jp3',
            name: 'comm-app_app',
            mode: 'replicated',
            replicas: '1/1 (max 1 per node)',
            image: 'sit.foo.com/plat/comm/app:d20261218-01',
            ports: '',
          },
        ])
      : result('s2', []),
  )
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function view() {
  const w = mount(StackApi, {
    global: {
      plugins: [
        createI18n({
          legacy: false,
          locale: 'zh',
          messages: { zh: { stacks: zhStacks, stackApi: zhStackApi, common: { refresh: '刷新' } } },
          missingWarn: false,
          fallbackWarn: false,
        }),
      ],
    },
  })
  wrappers.push(w)
  return w
}

it('loads docker service ls only for stack-type servers on page load and does not poll', async () => {
  vi.useFakeTimers()
  const w = view()
  await flushPromises()

  expect(listServers).toHaveBeenCalledTimes(1)
  expect(getServerStackApiServices).toHaveBeenCalledTimes(2)
  expect(vi.mocked(getServerStackApiServices).mock.calls.map((c) => c[0])).toEqual(['s1', 's2'])
  expect(w.findAll('.stack-card')).toHaveLength(2)
  expect(w.text()).toContain('Node s1')
  expect(w.text()).not.toContain('Node c1')
  expect(w.text()).not.toContain('Node v1')

  const headers = w.get('.stack-table thead').findAll('th').map((th) => th.text())
  expect(headers[0]).toBe('')
  expect(headers.slice(1)).toEqual(['ID', 'NAME', 'MODE', 'REPLICAS', 'IMAGE', 'PORTS'])
  const row = w.get('.stack-table tbody tr')
  expect(row.text()).toContain('rdbi7gl61jp3')
  expect(row.text()).toContain('comm-app_app')
  expect(row.text()).toContain('1/1 (max 1 per node)')
  expect(row.text()).toContain('sit.foo.com/plat/comm/app:d20261218-01')
  expect(w.text()).toContain('该节点暂无 Docker Stack 服务')

  await vi.advanceTimersByTimeAsync(60_000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(2)
})

it('shows per-node errors and an empty state without stack nodes', async () => {
  vi.mocked(getServerStackApiServices).mockImplementation(async (id) => {
    if (id === 's1') return { ...result('s1', []), reachable: false, runtime: '', error: '节点不可达' }
    throw new HttpError(403, { code: 'forbidden', message: '无权限读取该节点' }, '无权限读取该节点')
  })
  const w = view()
  await flushPromises()
  expect(w.findAll('.stack-card')[0]!.text()).toContain('节点不可达')
  expect(w.findAll('.stack-card')[1]!.text()).toContain('无权限读取该节点')

  vi.mocked(listServers).mockResolvedValue([node('c1', 'container'), node('v1', 'vm')])
  const empty = view()
  await flushPromises()
  expect(empty.findAll('.stack-card')).toHaveLength(0)
  expect(empty.text()).toContain('尚无 Docker Stack 部署节点')
})

it('opens the server terminal for the exact stack node with terminal and credential permissions', async () => {
  const open = vi.spyOn(window, 'open').mockReturnValue(null)
  const w = view()
  await flushPromises()
  await flushPromises()
  const buttons = w.findAll('.stack-card')[0]!.findAll('button').filter((b) => b.text() === '终端')
  expect(buttons).toHaveLength(1)
  await buttons[0]!.trigger('click')
  expect(resolve).toHaveBeenCalledWith({ name: 'server-terminal', params: { id: 's1' }, query: { from: 'stack-api' } })
  expect(open).toHaveBeenCalledWith('/servers/s1/terminal', '_blank', 'noopener')

  vi.mocked(access.decisions).mockImplementation(async (team, queries) => ({
    teamId: team,
    userId: 'u',
    catalogVersion: 1,
    modeEpoch: 1,
    revision: 2,
    allowed: queries.map((q) => q.action !== 'server.terminal'),
  }))
  usePermissionStore().invalidate()
  await flushPromises()
  await flushPromises()
  expect(w.findAll('.stack-card')[0]!.findAll('button').some((b) => b.text() === '终端')).toBe(false)
})

it('renders fast stack nodes immediately without waiting for slow nodes', async () => {
  let finishSlow!: (value: ServerStackServices) => void
  vi.mocked(getServerStackApiServices).mockImplementation((id) => {
    if (id === 's1') return new Promise((resolve) => { finishSlow = resolve })
    return Promise.resolve(result('s2', []))
  })
  const w = view()
  await flushPromises()
  const cards = w.findAll('.stack-card')
  expect(cards).toHaveLength(2)
  expect(cards[0]!.text()).toContain('正在获取 Docker Stack 服务')
  expect(cards[1]!.text()).toContain('该节点暂无 Docker Stack 服务')

  finishSlow(result('s1', [{ id: 'svc-1', name: 'app_app', mode: 'replicated', replicas: '1/1', image: 'img:1', ports: '80:80' }]))
  await flushPromises()
  expect(w.findAll('.stack-card')[0]!.text()).toContain('app_app')
})

it('shows the cached stack result on re-entry and refreshes it in the background', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValueOnce(
    result('s1', [{ id: 'old-1', name: 'old_stack', mode: 'replicated', replicas: '1/1', image: 'old:1', ports: '' }]),
  )
  const first = view()
  await flushPromises()
  expect(first.text()).toContain('old_stack')
  first.unmount()
  wrappers.splice(wrappers.indexOf(first), 1)

  let finishRefresh!: (value: ServerStackServices) => void
  vi.mocked(getServerStackApiServices).mockImplementationOnce(
    () => new Promise((resolve) => { finishRefresh = resolve }),
  )
  const second = view()
  // 重进页面同步即可看到上次结果;随后后台刷新。
  expect(second.text()).toContain('old_stack')
  await flushPromises()
  expect(listServers).toHaveBeenCalledTimes(2)
  expect(second.text()).toContain('old_stack')

  finishRefresh(
    result('s1', [{ id: 'new-1', name: 'new_stack', mode: 'replicated', replicas: '2/2', image: 'new:1', ports: '' }]),
  )
  await flushPromises()
  expect(second.text()).toContain('new_stack')
  expect(second.text()).not.toContain('old_stack')
})

it('expands prefetched docker service ps task nodes from the row button without extra requests', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'rdbi7gl61jp3',
        name: 'comm-app_app',
        mode: 'replicated',
        replicas: '1/1 (max 1 per node)',
        image: 'sit.foo.com/plat/comm/app:d20261218-01',
        ports: '',
        tasks: [
          {
            id: 't5sn3ufeakn6',
            name: 'env4-comm-app_app-comm-app.1',
            image: 'foo.com/buiz/comm/app-comm-app:d20260911-01',
            node: '0-newcore-env4-022.foo.com',
            desiredState: 'Running',
            currentState: 'Running 8 hours ago',
            error: '',
            ports: '',
          },
          {
            id: 'tth7ix7mjaly',
            name: '\\_ env4-comm-app_app-comm-app.1',
            image: 'foo.com/buiz/comm/app-comm-app:d20260911-01',
            node: '0-newcore-env05-002.foo.com',
            desiredState: 'Shutdown',
            currentState: 'Shutdown 8 hours ago',
            error: 'failed fixture',
            ports: '8080:80',
          },
        ],
      },
    ]),
  )
  const w = view()
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)
  const toggle = w.get('.stack-expand')
  expect(toggle.text()).toBe('>')
  expect(toggle.attributes('aria-expanded')).toBe('false')
  expect(w.find('.stack-table--sub').exists()).toBe(false)

  await toggle.trigger('click')
  const sub = w.get('.stack-table--sub')
  expect(sub.findAll('thead th').map((th) => th.text())).toEqual([
    'ID',
    'NAME',
    'IMAGE',
    'NODE',
    'DESIRED STATE',
    'CURRENT STATE',
    'ERROR',
    'PORTS',
    'ACTION',
  ])
  const rows = sub.get('tbody').findAll('tr')
  expect(rows).toHaveLength(2)
  expect(rows[0]!.text()).toContain('t5sn3ufeakn6')
  expect(rows[0]!.text()).toContain('env4-comm-app_app-comm-app.1')
  expect(rows[0]!.text()).toContain('0-newcore-env4-022.foo.com')
  expect(rows[0]!.text()).toContain('Running 8 hours ago')
  expect(rows[1]!.text()).toContain('0-newcore-env05-002.foo.com')
  expect(rows[1]!.text()).toContain('Shutdown 8 hours ago')
  expect(rows[1]!.text()).toContain('failed fixture')
  expect(toggle.attributes('aria-expanded')).toBe('true')
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)

  await toggle.trigger('click')
  expect(w.find('.stack-table--sub').exists()).toBe(false)
  expect(toggle.attributes('aria-expanded')).toBe('false')
})

it('groups services by stack name with a single expand control and combined task rows', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'k9dxudqxk3pb',
        name: 'gvnr_be',
        stackName: 'gvnr',
        mode: 'replicated',
        replicas: '1/1 (max 1 per node)',
        image: 'foo.com/buzi/gvnr/be:p20261228-01',
        ports: '10000->10000/tcp',
        tasks: [{
          id: '7g135foby2jq',
          name: 'gvnr_be.1',
          image: 'foo.com/buzi/gvnr/be:p20261228-01',
          node: '0-buzi-m104.foo.com',
          desiredState: 'Running',
          currentState: 'Running 58 seconds ago',
          error: '',
          ports: '10000->10000/tcp',
        }],
      },
      {
        id: 'jvav2384pha6',
        name: 'gvnr_fe',
        stackName: 'gvnr',
        mode: 'replicated',
        replicas: '1/1 (max 1 per node)',
        image: 'foo.com/buzi/gvnr/fe:p20261228-01',
        ports: '8080->8080/tcp, 12080->12080/tcp',
        tasks: [{
          id: 'w7orhg6xz90t',
          name: 'gvnr_fe.1',
          image: 'foo.com/buzi/gvnr/fe:p20261228-01',
          node: '0-buzi-m104.foo.com',
          desiredState: 'Running',
          currentState: 'Running About a minute ago',
          error: '',
          ports: '8080->8080/tcp, 12080->12080/tcp',
        }],
      },
      {
        id: 'other-1',
        name: 'other_be',
        stackName: 'other',
        mode: 'replicated',
        replicas: '1/1 (max 1 per node)',
        image: 'foo.com/buzi/other/be:p20261228-01',
        ports: '',
      },
    ]),
  )
  const w = view()
  await flushPromises()
  const table = w.findAll('.stack-table')[0]!
  const parentRows = table.findAll('tr.stack-table__row')
  expect(parentRows).toHaveLength(3)
  expect(parentRows[0]!.text()).toContain('gvnr_be')
  expect(parentRows[1]!.text()).toContain('gvnr_fe')
  expect(parentRows[2]!.text()).toContain('other_be')
  expect(parentRows[0]!.element.querySelector('.stack-expand')).not.toBeNull()
  expect(parentRows[1]!.element.querySelector('.stack-expand')).toBeNull()
  expect(parentRows[2]!.element.querySelector('.stack-expand')).not.toBeNull()
  expect(table.findAll('.stack-expand')).toHaveLength(2)
  expect(table.find('.stack-table--sub').exists()).toBe(false)

  await parentRows[0]!.get('.stack-expand').trigger('click')
  const subRows = table.get('.stack-table--sub').get('tbody').findAll('tr')
  expect(subRows).toHaveLength(2)
  expect(subRows[0]!.text()).toContain('7g135foby2jq')
  expect(subRows[0]!.text()).toContain('gvnr_be.1')
  expect(subRows[1]!.text()).toContain('w7orhg6xz90t')
  expect(subRows[1]!.text()).toContain('gvnr_fe.1')

  await parentRows[0]!.get('.stack-expand').trigger('click')
  expect(table.find('.stack-table--sub').exists()).toBe(false)
})

it('shows prefetched task errors inside the expanded stack row', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-1',
        name: 'comm-app_app',
        mode: 'replicated',
        replicas: '0/1',
        image: 'img:1',
        ports: '',
        tasks: [],
        tasksError: 'Nothing found in stack: comm-app_app',
      },
    ]),
  )
  const w = view()
  await flushPromises()
  await w.get('.stack-expand').trigger('click')
  expect(w.get('.stack-subhint--down').text()).toContain('Nothing found in stack: comm-app_app')
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)
})

it('shows Restart/Stop only on Running task rows in the expanded subtable and posts that task/node', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'yeuaxcwvn6ud',
        name: 'env4-comm-app_app-comm-app',
        stackName: 'env4-comm-app',
        mode: 'replicated',
        replicas: '4/4 (max 1 per node)',
        image: 'foo.com/buzi/comm/app-comm-app:release_091120261219_1609',
        ports: '',
        tasks: [
          {
            id: 't5sn3ufeakn6',
            name: 'env4-comm-app_app-comm-app.1',
            image: 'foo.com/buzi/comm/app-comm-app:release_091120261219_1609',
            node: '0-node-env4-022.foo.com',
            desiredState: 'Running',
            currentState: 'Running 8 hours ago',
            error: '',
            ports: '',
          },
          {
            id: 'tth7ix7mjaly',
            name: '\\_ env4-comm-app_app-comm-app.1',
            image: 'foo.com/buzi/comm/app-comm-app:release_091120261218_1716',
            node: '0-node-env05-002.foo.com',
            desiredState: 'Shutdown',
            currentState: 'Shutdown 8 hours ago',
            error: '',
            ports: '',
          },
        ],
      },
    ]),
  )
  vi.mocked(stackApiServiceAction).mockResolvedValue({
    serverId: 's1',
    service: 'env4-comm-app_app-comm-app',
    action: 'restart',
    ok: true,
    output: '',
    error: '',
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  // 主 service 表格没有 ACTION 列/按钮。
  const mainHeaders = w.get('.stack-table thead').findAll('th').map((th) => th.text())
  expect(mainHeaders).not.toContain('ACTION')
  expect(w.find('.stack-table__row .stack-actions').exists()).toBe(false)

  await w.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  const taskRows = w.get('.stack-table--sub').get('tbody').findAll('tr')
  expect(taskRows).toHaveLength(2)
  expect(taskRows[0]!.get('td').text()).toBe('t5sn3ufeakn6')
  const restartBtn = taskRows[0]!.get('.stack-action--restart')
  const stopBtn = taskRows[0]!.get('.stack-action--stop')
  expect(restartBtn.text()).toBe('重新部署')
  expect(stopBtn.text()).toBe('停止')
  expect(restartBtn.attributes('aria-label')).toBe('重新部署')
  expect(stopBtn.attributes('aria-label')).toBe('停止')
  expect(restartBtn.findAll('svg path')).toHaveLength(4)
  expect(stopBtn.findAll('svg rect')).toHaveLength(1)
  expect(taskRows[1]!.find('.stack-actions').exists()).toBe(false)

  await restartBtn.trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenNthCalledWith(
    1,
    's1',
    {
      action: 'restart',
      service: 'env4-comm-app_app-comm-app',
      stackName: 'env4-comm-app',
      taskId: 't5sn3ufeakn6',
      taskName: 'env4-comm-app_app-comm-app.1',
      node: '0-node-env4-022.foo.com',
    },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )

  vi.mocked(stackApiServiceAction).mockResolvedValue({
    serverId: 's1',
    service: 'env4-comm-app_app-comm-app',
    action: 'stop',
    ok: true,
    output: '',
    error: '',
  })
  await w.get('.stack-table--sub').get('tbody').findAll('tr')[0]!.get('.stack-action--stop').trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenNthCalledWith(
    2,
    's1',
    { action: 'stop', service: 'env4-comm-app_app-comm-app', stackName: 'env4-comm-app', taskName: 'env4-comm-app_app-comm-app.1', node: '0-node-env4-022.foo.com' },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
})

it('hides service action buttons when container.operate is denied', async () => {
  vi.mocked(access.decisions).mockImplementation(async (team, queries) => ({
    teamId: team,
    userId: 'u',
    catalogVersion: 1,
    modeEpoch: 1,
    revision: 1,
    allowed: queries.map((q) => q.action !== 'container.operate'),
  }))
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-1',
        name: 'env4-comm-app_app-comm-app',
        stackName: 'env4-comm-app',
        mode: 'replicated',
        replicas: '1/1',
        image: 'img:1',
        ports: '',
        tasks: [
          {
            id: 't5sn3ufeakn6',
            name: 'env4-comm-app_app-comm-app.1',
            image: 'img:1',
            node: '0-node-env4-022.foo.com',
            desiredState: 'Running',
            currentState: 'Running 8 hours ago',
            error: '',
            ports: '',
          },
        ],
      },
    ]),
  )
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  expect(w.find('.stack-table--sub').exists()).toBe(true)
  expect(w.find('.stack-actions').exists()).toBe(false)
})

function restartTask(id: string, name: string, desiredState: 'Running' | 'Shutdown' = 'Running') {
  return {
    id,
    name,
    image: 'img:1',
    node: '0-node-env4-022.foo.com',
    desiredState,
    currentState: desiredState === 'Running' ? 'Running 1 second ago' : 'Shutdown 1 second ago',
    error: '',
    ports: '',
  }
}

function restartResult(task: ReturnType<typeof restartTask>) {
  return result('s1', [
    {
      id: 'env4-comm-app_app-comm-app',
      name: 'env4-comm-app_app-comm-app',
      stackName: 'env4-comm-app',
      mode: 'replicated',
      replicas: '1/1',
      image: 'img:1',
      ports: '',
      tasks: [task],
    },
  ])
}

it('refreshes the stack service every 2 seconds for 30 times after restarting a running task', async () => {
  vi.useFakeTimers()
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const oldName = 'env4-comm-app_app-comm-app.1'
  const oldTask = restartTask('oldtask00001', oldName)
  const newTask = restartTask('newtask00001', oldName)
  vi.mocked(getServerStackApiServices)
    .mockResolvedValueOnce(restartResult(oldTask))
    .mockResolvedValue(restartResult(newTask))
  vi.mocked(stackApiServiceAction).mockResolvedValue({
    serverId: 's1',
    service: 'env4-comm-app_app-comm-app',
    action: 'restart',
    ok: true,
    output: '',
    error: '',
  })
  const w = view()
  await flushPromises()
  await w.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  await w.get('.stack-action--restart').trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenCalledTimes(1)
  vi.mocked(getServerStackApiServices).mockClear()

  await vi.advanceTimersByTimeAsync(1999)
  await flushPromises()
  expect(getServerStackApiServices).not.toHaveBeenCalled()
  await vi.advanceTimersByTimeAsync(1)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)
  expect(getServerStackApiServices).toHaveBeenLastCalledWith('s1', expect.any(Object), true)
  expect(w.text()).toContain('newtask00001')

  for (let i = 1; i < 30; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
})

it('refreshes the stack service every 2 seconds for 30 times after stopping a running task', async () => {
  vi.useFakeTimers()
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const task = restartTask('oldtask00001', 'env4-comm-app_app-comm-app.1')
  vi.mocked(getServerStackApiServices).mockResolvedValue(restartResult(task))
  vi.mocked(stackApiServiceAction).mockResolvedValue({
    serverId: 's1',
    service: 'env4-comm-app_app-comm-app',
    action: 'stop',
    ok: true,
    output: '',
    error: '',
  })
  const w = view()
  await flushPromises()
  await w.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)
  await w.get('.stack-action--stop').trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)
  vi.mocked(getServerStackApiServices).mockClear()

  for (let i = 0; i < 30; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
  expect(getServerStackApiServices).toHaveBeenLastCalledWith('s1', expect.any(Object), true)
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
})

it('restarts the service refresh count when another task instance of the same service is stopped or restarted', async () => {
  vi.useFakeTimers()
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const task1 = restartTask('task00000001', 'env4-comm-app_app-comm-app.1')
  const task2 = restartTask('task00000002', 'env4-comm-app_app-comm-app.2')
  const twoTaskResult = result('s1', [
    {
      id: 'env4-comm-app_app-comm-app',
      name: 'env4-comm-app_app-comm-app',
      stackName: 'env4-comm-app',
      mode: 'replicated',
      replicas: '2/2',
      image: 'img:1',
      ports: '',
      tasks: [task1, task2],
    },
  ])
  vi.mocked(getServerStackApiServices).mockResolvedValue(twoTaskResult)
  vi.mocked(stackApiServiceAction).mockImplementation(async (_id, input) => ({
    serverId: 's1',
    service: input.service,
    action: input.action,
    ok: true,
    output: '',
    error: '',
  }))
  const w = view()
  await flushPromises()
  await w.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  expect(w.get('.stack-table--sub').get('tbody').findAll('tr')).toHaveLength(2)

  await w.get('.stack-table--sub').get('tbody').findAll('tr')[0]!.get('.stack-action--restart').trigger('click')
  await flushPromises()
  vi.mocked(getServerStackApiServices).mockClear()
  for (let i = 0; i < 3; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(3)

  await w.get('.stack-table--sub').get('tbody').findAll('tr')[1]!.get('.stack-action--stop').trigger('click')
  await flushPromises()
  vi.mocked(getServerStackApiServices).mockClear()
  for (let i = 0; i < 30; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
  expect(getServerStackApiServices).toHaveBeenLastCalledWith('s1', expect.any(Object), true)
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
})

it('renders Service / Node / Deployment tabs with sqlite node hostname association and tab-aware refresh', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const task = {
    id: 'task00000001',
    name: 'env4-comm-app_app-comm-app.1',
    image: 'img:1',
    node: 'raw-task-node',
    nodeId: 'node-id-1',
    desiredState: 'Running',
    currentState: 'Running 1 minute ago',
    error: '',
    ports: '8080:80',
  }
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-1',
        name: 'env4-comm-app_app-comm-app',
        stackName: 'env4-comm-app',
        mode: 'replicated',
        replicas: '1/1',
        image: 'img:1',
        ports: '8080:80',
        tasks: [
          task,
          {
            ...task,
            id: 'hist00000001',
            name: '\\_ env4-comm-app_app-comm-app.1',
            desiredState: 'Shutdown',
            currentState: 'Failed 4 hours ago',
            error: 'task: non-zero exit (2)',
          },
        ],
      },
    ]),
  )
  const nodePayload = {
    serverId: 's1',
    serverIp: '192.0.2.10',
    nodes: [
      {
        serverIp: '192.0.2.10',
        nodeId: 'node-id-1',
        nodeIp: '10.0.0.21',
        hostname: '0-node-env4-021.foo.com',
        labels: { stack: 'env4-comm-app', zone: 'az1' },
        status: 'Ready',
        availability: 'Active',
        managerStatus: 'Leader',
        engineVersion: '27.1.1',
      },
    ],
    collectedAt: '2026-12-21T00:00:00Z',
  }
  vi.mocked(getServerStackApiNodes).mockResolvedValue(nodePayload)
  const w = view()
  await flushPromises()
  await flushPromises()

  const tabs = w.findAll('.stack-tab')
  expect(tabs.map((tab) => tab.text())).toEqual(['服务 1', '节点 1', '服务部署 1'])
  expect(w.text()).toContain('1 个服务')
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s1', expect.any(Object), false)

  await tabs[1]!.trigger('click')
  const nodeHeaders = w.findAll('.stack-table thead th').map((th) => th.text())
  expect(nodeHeaders).toEqual([
    'SERVER IP',
    'NODE IP',
    'HOSTNAME',
    'LABELS',
    'STATUS',
    'AVAILABILITY',
    'MANAGER STATUS',
    'ENGINE VERSION',
  ])
  const nodeRow = w.get('.stack-table tbody tr')
  expect(nodeRow.text()).toContain('192.0.2.10')
  expect(nodeRow.text()).toContain('10.0.0.21')
  expect(nodeRow.text()).toContain('0-node-env4-021.foo.com')
  expect(nodeRow.text()).toContain('stack=env4-comm-app, zone=az1')
  expect(nodeRow.text()).toContain('Ready')
  expect(nodeRow.text()).toContain('Active')
  expect(nodeRow.text()).toContain('Leader')
  expect(nodeRow.text()).toContain('27.1.1')

  vi.mocked(getServerStackApiNodes).mockClear()
  vi.mocked(getServerStackApiServices).mockClear()
  await w.findAll('.header-actions button').find((b) => b.text().includes('刷新'))!.trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledWith('s1', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s1', expect.any(Object), true)

  await w.findAll('.stack-tab')[0]!.trigger('click')
  vi.mocked(getServerStackApiNodes).mockClear()
  vi.mocked(getServerStackApiServices).mockClear()
  await w.findAll('.header-actions button').find((b) => b.text().includes('刷新'))!.trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledWith('s1', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s1', expect.any(Object), false)

  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  await flushPromises()
  const deployHeaders = w.findAll('.stack-table thead th').map((th) => th.text())
  expect(deployHeaders).toEqual(['', 'ACTION', 'NAME', 'DEPLOYMENTS'])
  const deployStackRows = w.findAll('.stack-table tbody tr')
  expect(deployStackRows).toHaveLength(1)
  expect(deployStackRows[0]!.text()).toContain('env4-comm-app')
  expect(w.text()).not.toContain('Failed 4 hours ago')
  await deployStackRows[0]!.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  const sub = w.get('.stack-table--sub')
  expect(sub.findAll('thead th').map((th) => th.text())).toEqual([
    '', '重新部署停止', 'NAME', 'IMAGE', 'NODE', 'DESIRED STATE', 'CURRENT STATE', 'PORTS',
  ])
  const deployRows = sub.get('tbody').findAll('tr')
  expect(deployRows).toHaveLength(1)
  const deployRow = deployRows[0]!
  expect(deployRow.text()).toContain('env4-comm-app_app-comm-app.1')
  expect(w.text()).not.toContain('Failed 4 hours ago')
  expect(deployRow.text()).toContain('img:1')
  expect(deployRow.text()).toContain('0-node-env4-021.foo.com')
  expect(deployRow.text()).not.toContain('raw-task-node')
  expect(deployRow.text()).toContain('Running 1 minute ago')
  expect(deployRow.text()).toContain('8080:80')
  expect(deployRow.find('.stack-action--restart').exists()).toBe(true)
  expect(deployRow.find('.stack-action--stop').exists()).toBe(true)
})

it('groups deployments by stack name and sorts expanded instances by node hostname', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const mkTask = (id: string, name: string, nodeId: string, rawNode: string, desiredState: 'Running' | 'Shutdown' = 'Running') => ({
    id,
    name,
    image: 'img:1',
    node: rawNode,
    nodeId,
    desiredState,
    currentState: desiredState === 'Running' ? 'Running 1 minute ago' : 'Shutdown 2 hours ago',
    error: '',
    ports: '',
  })
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-z',
        name: 'zeta_app',
        stackName: 'zeta',
        mode: 'replicated',
        replicas: '2/2',
        image: 'img:z',
        ports: '',
        tasks: [
          mkTask('z2', 'zeta_app.2', 'n2', 'raw-b'),
          mkTask('zh', '\\_ zeta_app.1', 'n1', 'raw-a', 'Shutdown'),
          mkTask('z1', 'zeta_app.1', 'n1', 'raw-a'),
        ],
      },
      {
        id: 'svc-a',
        name: 'alpha_app',
        stackName: 'alpha',
        mode: 'replicated',
        replicas: '1/1',
        image: 'img:a',
        ports: '',
        tasks: [mkTask('a1', 'alpha_app.1', 'n1', 'raw-a')],
      },
    ]),
  )
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1',
    serverIp: '192.0.2.10',
    nodes: [
      {
        serverIp: '192.0.2.10', nodeId: 'n2', nodeIp: '10.0.0.22', hostname: 'node-b', labels: {},
        status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
      },
      {
        serverIp: '192.0.2.10', nodeId: 'n1', nodeIp: '10.0.0.21', hostname: 'node-a', labels: {},
        status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
      },
    ],
    collectedAt: '2026-12-21T00:00:00Z',
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[1]!.trigger('click')
  const sortedNodeRows = w.get('.stack-table').get('tbody').findAll('tr')
  expect(sortedNodeRows.map((row) => row.findAll('td')[2]!.text())).toEqual(['node-a', 'node-b'])
  expect(w.findAll('.stack-tab')[2]!.text()).toBe('服务部署 2')
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  const stackRows = w.findAll('.stack-table tbody tr')
  expect(stackRows).toHaveLength(2)
  expect(stackRows[0]!.text()).toContain('alpha')
  expect(stackRows[1]!.text()).toContain('zeta')
  expect(stackRows[1]!.text()).toContain('2')

  await stackRows[1]!.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  const instanceRows = w.get('.stack-table--sub').get('tbody').findAll('tr')
  expect(instanceRows).toHaveLength(2)
  expect(instanceRows[0]!.text()).toContain('node-a')
  expect(instanceRows[0]!.text()).toContain('zeta_app.1')
  expect(instanceRows[1]!.text()).toContain('node-b')
  expect(instanceRows[1]!.text()).toContain('zeta_app.2')
})

it('runs parent stack Start/Stop/Restart only for the clicked stack and shows Stopped cache', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const mkTask = (id: string, name: string, nodeId: string, desiredState: 'Running' | 'Stopped' = 'Running') => ({
    id, name, image: 'img:1', node: 'raw', nodeId, desiredState,
    currentState: desiredState === 'Running' ? 'Running 1 min ago' : 'Stopped', error: '', ports: '',
  })
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-z', name: 'zeta_app', stackName: 'zeta', mode: 'replicated', replicas: '1/1',
        image: 'img:z', ports: '', tasks: [mkTask('z1', 'zeta_app.1', 'n1')],
      },
      {
        id: 'svc-a', name: 'alpha_app', stackName: 'alpha', mode: 'replicated', replicas: '1/1',
        image: 'img:a', ports: '', stopped: true, tasks: [mkTask('a1', 'alpha_app.1', 'n1', 'Stopped')],
      },
    ]),
  )
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1', serverIp: '192.0.2.10', collectedAt: '',
    nodes: [{
      serverIp: '192.0.2.10', nodeId: 'n1', nodeIp: '10.0.0.21', hostname: 'node-a', labels: {},
      status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
    }],
  })
  vi.mocked(stackApiStackAction).mockImplementation(async (_id, input) => ({
    serverId: 's1', stackName: input.stackName, action: input.action, ok: true, output: '', error: '',
  }))
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  await flushPromises()
  const rows = w.findAll('.stack-table tbody tr')
  expect(rows).toHaveLength(2)
  expect(rows[0]!.text()).toContain('alpha')
  expect(rows[0]!.get('.stack-stopped-badge').text()).toBe('Stopped')
  const alphaButtonWrappers = rows[0]!.findAll('.stack-action-text')
  const alphaButtons = alphaButtonWrappers.map((b) => b.text().trim())
  expect(alphaButtons).toEqual(['启动', '停止', '重新部署'])
  expect(alphaButtonWrappers.map((b) => b.findAll('svg').length)).toEqual([1, 1, 1])
  expect(alphaButtonWrappers[0]!.classes()).toContain('stack-action-text--start')
  expect(alphaButtonWrappers[1]!.classes()).toContain('stack-action-text--stop')
  expect(alphaButtonWrappers[2]!.classes()).toContain('stack-action-text--restart')
  expect(alphaButtonWrappers[0]!.get('svg path').attributes('d')).toBe(
    'M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z',
  )
  expect(alphaButtonWrappers[1]!.findAll('svg rect')).toHaveLength(1)
  expect(alphaButtonWrappers[2]!.findAll('svg path')).toHaveLength(4)
  await rows[0]!.findAll('.stack-action-text').find((b) => b.text() === '启动')!.trigger('click')
  await flushPromises()
  expect(stackApiStackAction).toHaveBeenLastCalledWith(
    's1',
    { action: 'start', stackName: 'alpha' },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  const refreshedRows = w.findAll('.stack-table tbody tr')
  await refreshedRows[1]!.findAll('.stack-action-text').find((b) => b.text() === '重新部署')!.trigger('click')
  await flushPromises()
  expect(stackApiStackAction).toHaveBeenLastCalledWith(
    's1',
    { action: 'restart', stackName: 'zeta' },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )

  await w.findAll('.stack-table tbody tr')[0]!.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  const alphaSub = w.findAll('.stack-table--sub')[0]!
  expect(alphaSub.get('tbody').get('tr').text()).toContain('Stopped')
  expect(alphaSub.get('tbody').findAll('.stack-action')).toHaveLength(0)
})

it('refreshes the stack node every 2 seconds up to 60 times after stack redeploy', async () => {
  vi.useFakeTimers()
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [{
      id: 'svc-a', name: 'alpha_app', stackName: 'alpha', mode: 'replicated', replicas: '1/1',
      image: 'img:a', ports: '',
      tasks: [{
        id: 'a1', name: 'alpha_app.1', image: 'img:a', node: 'raw', nodeId: 'n1',
        desiredState: 'Running', currentState: 'Running 1 min ago', error: '', ports: '',
      }],
    }]),
  )
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1', serverIp: '192.0.2.10', collectedAt: '',
    nodes: [{
      serverIp: '192.0.2.10', nodeId: 'n1', nodeIp: '10.0.0.21', hostname: 'node-a', labels: {},
      status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
    }],
  })
  vi.mocked(stackApiStackAction).mockResolvedValue({
    serverId: 's1', stackName: 'alpha', action: 'restart', ok: true, output: '', error: '',
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  const deployRow = w.findAll('.stack-table tbody tr')[0]!
  await deployRow.findAll('.stack-action-text').find((b) => b.text() === '重新部署')!.trigger('click')
  await flushPromises()
  await flushPromises()
  expect(stackApiStackAction).toHaveBeenCalledWith(
    's1',
    { action: 'restart', stackName: 'alpha' },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  await flushPromises()
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  for (let i = 0; i < 60; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(60)
  expect(getServerStackApiServices).toHaveBeenLastCalledWith('s1', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledTimes(60)
  expect(getServerStackApiNodes).toHaveBeenLastCalledWith('s1', expect.any(Object), false)
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(60)
})

it('restarts the 2-second node refresh count when another stack on the same node is redeployed', async () => {
  vi.useFakeTimers()
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const mkTask = (id: string, name: string) => ({
    id, name, image: 'img:a', node: 'raw', nodeId: 'n1', desiredState: 'Running',
    currentState: 'Running 1 min ago', error: '', ports: '',
  })
  vi.mocked(getServerStackApiServices).mockImplementation(async () =>
    result('s1', [
      {
        id: 'svc-z', name: 'zeta_app', stackName: 'zeta', mode: 'replicated', replicas: '1/1',
        image: 'img:z', ports: '', tasks: [mkTask('z1', 'zeta_app.1')],
      },
      {
        id: 'svc-a', name: 'alpha_app', stackName: 'alpha', mode: 'replicated', replicas: '1/1',
        image: 'img:a', ports: '', tasks: [mkTask('a1', 'alpha_app.1')],
      },
    ]),
  )
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1', serverIp: '192.0.2.10', collectedAt: '',
    nodes: [{
      serverIp: '192.0.2.10', nodeId: 'n1', nodeIp: '10.0.0.21', hostname: 'node-a', labels: {},
      status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
    }],
  })
  vi.mocked(stackApiStackAction).mockImplementation(async (_id, input) => ({
    serverId: 's1', stackName: input.stackName, action: input.action, ok: true, output: '', error: '',
  }))
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  const rows = w.findAll('.stack-table tbody tr')
  expect(rows).toHaveLength(2)

  await rows[0]!.findAll('.stack-action-text').find((b) => b.text() === '重新部署')!.trigger('click')
  await flushPromises()
  await flushPromises()
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  await vi.advanceTimersByTimeAsync(2000)
  await flushPromises()
  await vi.advanceTimersByTimeAsync(2000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(2)
  expect(getServerStackApiNodes).toHaveBeenCalledTimes(2)

  await w.findAll('.stack-table tbody tr')[1]!.findAll('.stack-action-text').find((b) => b.text() === '重新部署')!.trigger('click')
  await flushPromises()
  await flushPromises()
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  for (let i = 0; i < 60; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(60)
  expect(getServerStackApiServices).toHaveBeenLastCalledWith('s1', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledTimes(60)
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(60)
})

it('keeps subtable selection and bulk actions scoped to the expanded stack', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const mkTask = (id: string, name: string, nodeId: string) => ({
    id, name, image: 'img:1', node: 'raw', nodeId, desiredState: 'Running',
    currentState: 'Running 1 min ago', error: '', ports: '',
  })
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-z', name: 'zeta_app', stackName: 'zeta', mode: 'replicated', replicas: '2/2',
        image: 'img:z', ports: '', tasks: [mkTask('z2', 'zeta_app.2', 'n2'), mkTask('z1', 'zeta_app.1', 'n1')],
      },
      {
        id: 'svc-a', name: 'alpha_app', stackName: 'alpha', mode: 'replicated', replicas: '1/1',
        image: 'img:a', ports: '', tasks: [mkTask('a1', 'alpha_app.1', 'n1')],
      },
    ]),
  )
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1', serverIp: '192.0.2.10', collectedAt: '',
    nodes: [
      { serverIp: '192.0.2.10', nodeId: 'n2', nodeIp: '10.0.0.22', hostname: 'node-b', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' },
      { serverIp: '192.0.2.10', nodeId: 'n1', nodeIp: '10.0.0.21', hostname: 'node-a', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' },
    ],
  })
  vi.mocked(stackApiServiceAction).mockResolvedValue({
    serverId: 's1', service: 'zeta_app', action: 'stop', ok: true, output: '', error: '',
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  const stackRows = w.findAll('.stack-table tbody tr')
  await stackRows[0]!.get('.stack-expand').trigger('click')
  await stackRows[1]!.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  const subs = w.findAll('.stack-table--sub')
  expect(subs).toHaveLength(2)
  const [alphaSub, zetaSub] = subs
  expect(alphaSub!.get('thead th').text()).toBe('')
  expect(zetaSub!.get('thead th').text()).toBe('')
  const headerCheck = zetaSub!.get('thead input[type=checkbox]')
  await headerCheck.setValue(true)
  const zetaRows = zetaSub!.get('tbody').findAll('tr')
  expect(zetaRows).toHaveLength(2)
  expect(zetaRows.every((row) => (row.get('input[type=checkbox]').element as HTMLInputElement).checked)).toBe(true)
  const alphaRow = alphaSub!.get('tbody tr')
  expect((alphaRow.get('input[type=checkbox]').element as HTMLInputElement).checked).toBe(false)
  expect(alphaSub!.get('thead .stack-action--stop').attributes('disabled')).toBeDefined()
  expect(zetaSub!.get('thead .stack-action--stop').attributes('disabled')).toBeUndefined()

  vi.mocked(stackApiServiceAction).mockClear()
  await zetaSub!.get('thead .stack-action--stop').trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenCalledTimes(2)
  expect(stackApiServiceAction).toHaveBeenNthCalledWith(
    1,
    's1',
    { action: 'stop', service: 'zeta_app', stackName: 'zeta', taskName: 'zeta_app.1', node: 'node-a' },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  expect(stackApiServiceAction).toHaveBeenNthCalledWith(
    2,
    's1',
    { action: 'stop', service: 'zeta_app', stackName: 'zeta', taskName: 'zeta_app.2', node: 'node-b' },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  for (const call of vi.mocked(stackApiServiceAction).mock.calls) {
    expect(call[1].service).toBe('zeta_app')
  }
})

it('sorts node hostnames numerically and strips FQDN suffix for comparison', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1', serverIp: '192.0.2.10', collectedAt: '',
    nodes: [
      { serverIp: '192.0.2.10', nodeId: 'n11', nodeIp: '10.0.0.11', hostname: '0-node-env-11.z.example.com', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' },
      { serverIp: '192.0.2.10', nodeId: 'n2', nodeIp: '10.0.0.2', hostname: '0-node-env-2.a.example.com', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' },
      { serverIp: '192.0.2.10', nodeId: 'n1', nodeIp: '10.0.0.1', hostname: '0-node-env-1.m.example.com', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' },
    ],
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[1]!.trigger('click')
  const rows = w.get('.stack-table').get('tbody').findAll('tr')
  expect(rows.map((row) => row.findAll('td')[2]!.text())).toEqual([
    '0-node-env-1.m.example.com',
    '0-node-env-2.a.example.com',
    '0-node-env-11.z.example.com',
  ])
})

it('sorts letter+digit hostname tails naturally (dev2 before dev10)', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1', serverIp: '192.0.2.10', collectedAt: '',
    nodes: [
      { serverIp: '192.0.2.10', nodeId: 'd10', nodeIp: '10.0.0.10', hostname: '0-node-dev10.foo.com', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' },
      { serverIp: '192.0.2.10', nodeId: 'd2', nodeIp: '10.0.0.2', hostname: '0-node-dev2.bar.com', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' },
      { serverIp: '192.0.2.10', nodeId: 'd1', nodeIp: '10.0.0.1', hostname: '0-node-dev1.baz.com', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' },
    ],
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[1]!.trigger('click')
  const rows = w.get('.stack-table').get('tbody').findAll('tr')
  expect(rows.map((row) => row.findAll('td')[2]!.text())).toEqual([
    '0-node-dev1.baz.com',
    '0-node-dev2.bar.com',
    '0-node-dev10.foo.com',
  ])
})

it('refreshes only the clicked server via its tab-row Refresh and keeps top Refresh global', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1'), node('s2')])
  const w = view()
  await flushPromises()
  await flushPromises()
  const cards = w.findAll('.stack-card')
  expect(cards).toHaveLength(2)

  const refreshBtn = cards[0]!.get('.stack-tab-refresh')
  expect(refreshBtn.classes()).toEqual(expect.arrayContaining(['stack-action', 'stack-tab-refresh']))
  const iconPath = refreshBtn.get('svg path')
  expect(iconPath.attributes('d')).toContain('M21 3V8M21 8H16M21 8L18 5.29168')
  expect(refreshBtn.text()).toBe('Refresh')
  // Refresh 按钮位于三个 TAB 之后。
  const tabRowChildren = cards[0]!.get('.stack-tabs').findAll('button')
  expect(tabRowChildren).toHaveLength(4)
  expect(tabRowChildren[3]!.classes()).toContain('stack-tab-refresh')

  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  await refreshBtn.trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledExactlyOnceWith('s1', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledExactlyOnceWith('s1', expect.any(Object), false)
  expect(vi.mocked(getServerStackApiServices).mock.calls.some((call) => call[0] === 's2')).toBe(false)

  // 切到节点 TAB 后,该服务器自己的 Refresh 同时强制刷新节点。
  await cards[0]!.findAll('.stack-tab')[1]!.trigger('click')
  await flushPromises()
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  await cards[0]!.get('.stack-tab-refresh').trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledExactlyOnceWith('s1', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledExactlyOnceWith('s1', expect.any(Object), true)

  // 顶部刷新为全局刷新:对全部节点执行刷新动作(s1 在节点 TAB,节点强制刷新; s2 在服务 TAB,节点读缓存)。
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  await w.findAll('.header-actions button').find((b) => b.text().includes('刷新'))!.trigger('click')
  await flushPromises()
  expect(vi.mocked(getServerStackApiServices).mock.calls.map((call) => call[0]).sort()).toEqual(['s1', 's2'])
  for (const call of vi.mocked(getServerStackApiServices).mock.calls) {
    expect(call[2]).toBe(true)
  }
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s1', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s2', expect.any(Object), false)
})

it('shows red icon-only Force Delete for stopped stack and removes it from local cache', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const stoppedTask = {
    id: 'a1', name: 'alpha_app.1', image: 'img:a', node: 'raw', nodeId: 'n1',
    desiredState: 'Stopped' as const, currentState: 'Stopped', error: '', ports: '',
  }
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-a', name: 'alpha_app', stackName: 'alpha', mode: 'replicated', replicas: '1/1',
        image: 'img:a', ports: '', stopped: true, tasks: [stoppedTask],
      },
      {
        id: 'svc-z', name: 'zeta_app', stackName: 'zeta', mode: 'replicated', replicas: '1/1',
        image: 'img:z', ports: '', tasks: [{ ...stoppedTask, id: 'z1', name: 'zeta_app.1', desiredState: 'Running', currentState: 'Running 1 min ago' }],
      },
    ]),
  )
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1', serverIp: '192.0.2.10', collectedAt: '',
    nodes: [{ serverIp: '192.0.2.10', nodeId: 'n1', nodeIp: '10.0.0.21', hostname: 'node-a', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' }],
  })
  vi.mocked(forceDeleteStackApiService).mockResolvedValue({
    serverId: 's1', stackName: 'alpha', ok: true, deleted: 1, error: '',
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  const rows = w.findAll('.stack-table tbody tr')
  expect(rows).toHaveLength(2)
  const alphaRow = rows.find((r) => r.text().includes('alpha'))!
  const forceBtn = alphaRow.get('.stack-action--force-delete')
  expect(forceBtn.text()).toBe('')
  expect(forceBtn.attributes('aria-label')).toBe('Force Delete')
  expect(forceBtn.attributes('title')).toBe('Force Delete')
  expect(forceBtn.findAll('svg')).toHaveLength(1)
  expect(forceBtn.classes()).toContain('stack-action--force-delete')
  expect(rows.find((r) => r.text().includes('zeta'))!.find('.stack-action--force-delete').exists()).toBe(false)
  await forceBtn.trigger('click')
  await flushPromises()
  expect(forceDeleteStackApiService).toHaveBeenCalledWith(
    's1',
    { stackName: 'alpha' },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  const afterRows = w.findAll('.stack-table tbody tr')
  expect(afterRows).toHaveLength(1)
  expect(afterRows[0]!.text()).toContain('zeta')
})

it('shows image repo:tag without sha256 digest in services and deployments tabs', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const imageWithDigest = 'registry.example.com/team/app:release-1@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef'
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [{
      id: 'svc-digest', name: 'alpha_app', stackName: 'alpha', mode: 'replicated', replicas: '1/1',
      image: imageWithDigest, ports: '',
      tasks: [{
        id: 't1', name: 'alpha_app.1', image: imageWithDigest, node: 'raw', nodeId: 'n1',
        desiredState: 'Running', currentState: 'Running 1 min ago', error: '', ports: '',
      }],
    }]),
  )
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1', serverIp: '192.0.2.10', collectedAt: '',
    nodes: [{ serverIp: '192.0.2.10', nodeId: 'n1', nodeIp: '10.0.0.21', hostname: 'node-a', labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1' }],
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  const expectTag = 'registry.example.com/team/app:release-1'
  const serviceRow = w.get('.stack-table tbody tr')
  expect(serviceRow.get('.stack-table__image').text()).toBe(expectTag)
  expect(serviceRow.get('.stack-table__image').attributes('title')).toBe(expectTag)
  await serviceRow.get('.stack-expand').trigger('click')
  await flushPromises()
  expect(w.get('.stack-table--sub .stack-table__image').text()).toBe(expectTag)
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  const deployRow = w.findAll('.stack-table tbody tr')[0]!
  await deployRow.get('.stack-expand').trigger('click')
  await flushPromises()
  await flushPromises()
  expect(w.get('.stack-table--sub .stack-table__image').text()).toBe(expectTag)
})

it('shows a start button for a Pending task and restores the saved stopped node relation', async () => {
  vi.useFakeTimers()
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const pendingTask = {
    id: 'p1', name: 'comm-app_app.1', image: 'img:1', node: '', nodeId: '',
    desiredState: 'Running', currentState: 'Pending 10 seconds ago', error: '', ports: '',
  }
  vi.mocked(getServerStackApiServices).mockResolvedValue({
    ...result('s1', [
      {
        id: 'svc-1', name: 'comm-app_app', stackName: 'comm-app', mode: 'replicated', replicas: '0/1',
        image: 'img:1', ports: '', tasks: [pendingTask],
      },
    ]),
    stoppedTaskNodes: { 'comm-app_app.1': 'node-a' },
  })
  vi.mocked(stackApiServiceAction).mockResolvedValue({
    serverId: 's1', service: 'comm-app_app', action: 'start', ok: true, output: '', error: '',
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.get('.stack-expand').trigger('click')
  await flushPromises()
  const sub = w.get('.stack-table--sub')
  expect(sub.text()).toContain('node-a')
  const startBtn = sub.get('.stack-action--start')
  expect(startBtn.text()).toBe('启动')
  expect(startBtn.attributes('aria-label')).toBe('启动')
  expect(startBtn.attributes('data-action')).toBe('start')
  expect(sub.find('.stack-action--stop').exists()).toBe(false)
  expect(sub.find('.stack-action--restart').exists()).toBe(false)
  await startBtn.trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenCalledWith(
    's1',
    {
      action: 'start',
      service: 'comm-app_app',
      stackName: 'comm-app',
      taskName: 'comm-app_app.1',
      node: 'node-a',
    },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  vi.mocked(getServerStackApiServices).mockClear()
  await vi.advanceTimersByTimeAsync(2000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledWith('s1', expect.any(Object), true)
})

it('shows a start button for a Pending task in the service deployments tab', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const pendingTask = {
    id: 'p1', name: 'comm-app_app.1', image: 'img:1', node: '', nodeId: '',
    desiredState: 'Running', currentState: 'Pending 10 seconds ago', error: '', ports: '',
  }
  vi.mocked(getServerStackApiServices).mockResolvedValue({
    ...result('s1', [
      {
        id: 'svc-1', name: 'comm-app_app', stackName: 'comm-app', mode: 'replicated', replicas: '0/1',
        image: 'img:1', ports: '', tasks: [pendingTask],
      },
    ]),
    stoppedTaskNodes: { 'comm-app_app.1': 'node-a' },
  })
  vi.mocked(stackApiServiceAction).mockResolvedValue({
    serverId: 's1', service: 'comm-app_app', action: 'start', ok: true, output: '', error: '',
  })
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  await flushPromises()
  await w.get('.stack-table tbody tr .stack-expand').trigger('click')
  await flushPromises()
  const sub = w.get('.stack-table--sub')
  expect(sub.text()).toContain('node-a')
  const startBtn = sub.get('.stack-action--start')
  expect(startBtn.text()).toBe('启动')
  await startBtn.trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenCalledWith(
    's1',
    {
      action: 'start',
      service: 'comm-app_app',
      stackName: 'comm-app',
      taskName: 'comm-app_app.1',
      node: 'node-a',
    },
    expect.any(Object),
  )
})

it('refreshes the stack service every 2 seconds for 30 times after deployment tab instance start, restart, and stop', async () => {
  vi.useFakeTimers()
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  const runningTask = {
    id: 'r1', name: 'comm-app_app.1', image: 'img:1', node: 'node-a', nodeId: '',
    desiredState: 'Running', currentState: 'Running 1 min ago', error: '', ports: '',
  }
  const pendingTask = {
    id: 'p1', name: 'comm-app_app.2', image: 'img:1', node: '', nodeId: '',
    desiredState: 'Running', currentState: 'Pending 10 seconds ago', error: '', ports: '',
  }
  vi.mocked(getServerStackApiServices).mockResolvedValue({
    ...result('s1', [
      {
        id: 'svc-1', name: 'comm-app_app', stackName: 'comm-app', mode: 'replicated', replicas: '1/2',
        image: 'img:1', ports: '', tasks: [runningTask, pendingTask],
      },
    ]),
    stoppedTaskNodes: { 'comm-app_app.2': 'node-b' },
  })
  vi.mocked(stackApiServiceAction).mockImplementation(async (_id, input) => ({
    serverId: 's1', service: input.service, action: input.action, ok: true, output: '', error: '',
  }))
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.findAll('.stack-tab')[2]!.trigger('click')
  await flushPromises()
  await flushPromises()
  await w.get('.stack-table tbody tr .stack-expand').trigger('click')
  await flushPromises()
  const sub = () => w.get('.stack-table--sub')
  expect(sub().find('tbody .stack-action--start').exists()).toBe(true)
  expect(sub().find('.stack-action--restart:not([disabled])').exists()).toBe(true)
  expect(sub().find('.stack-action--stop:not([disabled])').exists()).toBe(true)

  await sub().get('tbody .stack-action--start').trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenLastCalledWith(
    's1',
    expect.objectContaining({ action: 'start' }),
    expect.any(Object),
  )
  vi.mocked(getServerStackApiServices).mockClear()
  for (let i = 0; i < 2; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(2)

  await sub().get('.stack-action--restart:not([disabled])').trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenLastCalledWith(
    's1',
    expect.objectContaining({ action: 'restart' }),
    expect.any(Object),
  )
  vi.mocked(getServerStackApiServices).mockClear()
  for (let i = 0; i < 30; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
  expect(getServerStackApiServices).toHaveBeenLastCalledWith('s1', expect.any(Object), true)
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)

  await sub().get('.stack-action--stop:not([disabled])').trigger('click')
  await flushPromises()
  expect(stackApiServiceAction).toHaveBeenLastCalledWith(
    's1',
    expect.objectContaining({ action: 'stop' }),
    expect.any(Object),
  )
  vi.mocked(getServerStackApiServices).mockClear()
  for (let i = 0; i < 30; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(30)
})

it('shows single-task restart toast with node and stack name', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-1',
        name: 'comm-app_app',
        stackName: 'comm-app',
        mode: 'replicated',
        replicas: '1/1',
        image: 'img:1',
        ports: '',
        tasks: [
          {
            id: 'task-1',
            name: 'comm-app_app.1',
            image: 'img:1',
            node: 'node-a',
            desiredState: 'Running',
            currentState: 'Running 1 minute ago',
            error: '',
            ports: '',
          },
        ],
      },
    ]),
  )
  vi.mocked(stackApiServiceAction).mockResolvedValue({
    serverId: 's1', service: 'comm-app_app', action: 'restart', ok: true, output: '', error: '',
  })
  const toast = useToast()
  toast.clear()
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.get('.stack-expand').trigger('click')
  await flushPromises()
  await w.get('.stack-action--restart').trigger('click')
  await flushPromises()
  const item = toast.toasts.value.find((entry) => entry.title === '已重新部署')
  expect(item?.detail).toBe('node-a 上的 comm-app 实例')
  toast.clear()
})

it('renders hostname tags sorted by hostname rule and only loads default-visible stack nodes', async () => {
  const mk = (id: string, name: string, host: string, showInStackApi: boolean) => ({
    ...node(id),
    name,
    host,
    showInStackApi,
  })
  vi.mocked(listServers).mockResolvedValue([
    mk('s10', 'node-dev10.foo.com', '10.0.0.10', true),
    mk('s2', 'node-dev2.foo.com', '10.0.0.2', true),
    mk('s1', 'node-dev1.foo.com', '10.0.0.1', false),
  ])
  const w = view()
  await flushPromises()
  await flushPromises()
  const tags = w.findAll('.stack-node-tags .stack-node-tag')
  expect(tags.map((tag) => tag.text())).toEqual([
    'node-dev1.foo.com', 'node-dev2.foo.com', 'node-dev10.foo.com',
  ])
  expect(tags[0]!.classes()).toContain('stack-node-tag--white')
  expect(tags[0]!.classes()).not.toContain('stack-node-tag--active')
  expect(tags[1]!.classes()).toContain('stack-node-tag--active')
  expect(tags[2]!.classes()).toContain('stack-node-tag--active')
  expect(tags.every((tag) => tag.classes().includes('stack-badge'))).toBe(true)

  // 原每个节点首行上的“Stack 服务”标签不再显示在卡片内。
  expect(w.findAll('.stack-card .stack-badge')).toHaveLength(0)
  const cards = w.findAll('.stack-card')
  expect(cards.map((card) => card.get('.stack-card__name').text())).toEqual([
    'node-dev2.foo.com', 'node-dev10.foo.com',
  ])
  const calledIds = vi.mocked(getServerStackApiServices).mock.calls.map((call) => call[0]).sort()
  expect(calledIds).toEqual(['s10', 's2'])
  const nodeCalledIds = vi.mocked(getServerStackApiNodes).mock.calls.map((call) => call[0]).sort()
  expect(nodeCalledIds).toEqual(['s10', 's2'])
})

it('toggles node tables from hostname tags and fetches only when turning green', async () => {
  const mk = (id: string, name: string, showInStackApi: boolean) => ({
    ...node(id),
    name,
    host: '10.0.0.' + id.slice(1),
    showInStackApi,
  })
  vi.mocked(listServers).mockResolvedValue([
    mk('s2', 'node-dev2.foo.com', true),
    mk('s1', 'node-dev1.foo.com', false),
  ])
  const w = view()
  await flushPromises()
  await flushPromises()
  expect(w.findAll('.stack-card').map((card) => card.get('.stack-card__name').text())).toEqual(['node-dev2.foo.com'])
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)
  expect(getServerStackApiServices).toHaveBeenCalledWith('s2', expect.any(Object), false)

  // 点击白色标签:变绿、获取该节点信息并新增对应表格。
  const tag = (name: string) => w.findAll('.stack-node-tag').find((item) => item.text() === name)!
  await tag('node-dev1.foo.com').trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenLastCalledWith('s1', expect.any(Object), false)
  expect(getServerStackApiNodes).toHaveBeenLastCalledWith('s1', expect.any(Object), false)
  expect(tag('node-dev1.foo.com').classes()).toContain('stack-node-tag--active')
  expect(w.findAll('.stack-card').map((card) => card.get('.stack-card__name').text())).toEqual([
    'node-dev1.foo.com', 'node-dev2.foo.com',
  ])
  const callsAfterShow = vi.mocked(getServerStackApiServices).mock.calls.length

  // 点击绿色标签:移除表格并无额外请求(不清理缓存)。
  await tag('node-dev2.foo.com').trigger('click')
  await flushPromises()
  expect(tag('node-dev2.foo.com').classes()).toContain('stack-node-tag--white')
  expect(w.findAll('.stack-card').map((card) => card.get('.stack-card__name').text())).toEqual(['node-dev1.foo.com'])
  expect(getServerStackApiServices).toHaveBeenCalledTimes(callsAfterShow)

  // 再次点击白色标签重新获取并显示。
  await tag('node-dev2.foo.com').trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledWith('s2', expect.any(Object), false)
  expect(w.findAll('.stack-card')).toHaveLength(2)
})

it('refreshes and fetches Stack-API data only for green tagged nodes', async () => {
  vi.mocked(listServers).mockResolvedValue([
    { ...node('s1'), name: 'node-dev1', host: '10.0.0.1', showInStackApi: true },
    { ...node('s2'), name: 'node-dev2', host: '10.0.0.2', showInStackApi: false },
  ])
  const w = view()
  await flushPromises()
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)
  expect(getServerStackApiServices).toHaveBeenCalledWith('s1', expect.any(Object), false)
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()

  await w.findAll('button').find((b) => b.text() === '刷新')!.trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)
  expect(getServerStackApiServices).toHaveBeenCalledWith('s1', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledTimes(1)
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s1', expect.any(Object), false)
  expect(vi.mocked(getServerStackApiServices).mock.calls.some((call) => call[0] === 's2')).toBe(false)
})

it('sets and removes stack node labels from the Stack-API server card', async () => {
  vi.mocked(listServers).mockResolvedValue([node('s1')])
  vi.mocked(getServerStackApiServices).mockResolvedValue(
    result('s1', [
      {
        id: 'svc-a',
        name: 'alpha_app',
        stackName: 'alpha',
        mode: 'replicated',
        replicas: '1/1',
        image: 'img:a',
        ports: '',
        tasks: [],
      },
      {
        id: 'svc-b',
        name: 'beta_app',
        stackName: 'beta',
        mode: 'replicated',
        replicas: '1/1',
        image: 'img:b',
        ports: '',
        tasks: [],
      },
    ]),
  )
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's1',
    serverIp: '192.0.2.10',
    collectedAt: '',
    nodes: [
      {
        serverIp: '192.0.2.10', nodeId: 'n1', role: 'worker', nodeIp: '10.0.0.21', hostname: 'node-dev1.foo.com',
        labels: { stack: 'alpha' }, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
      },
      {
        serverIp: '192.0.2.10', nodeId: 'n2', role: 'worker', nodeIp: '10.0.0.22', hostname: 'node-dev2.bar.com',
        labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
      },
      {
        serverIp: '192.0.2.10', nodeId: 'n3', role: 'worker', nodeIp: '10.0.0.23', hostname: 'worker-edge1.foo.com',
        labels: {}, status: 'Ready', availability: 'Active', managerStatus: '', engineVersion: '27.1.1',
      },
      {
        serverIp: '192.0.2.10', nodeId: 'mgr', role: 'manager', nodeIp: '10.0.0.1', hostname: 'node-mgr.foo.com',
        labels: {}, status: 'Ready', availability: 'Active', managerStatus: 'Leader', engineVersion: '27.1.1',
      },
    ],
  })
  vi.mocked(updateStackNodeLabels).mockResolvedValue({ ok: true, updated: 1, error: '' })
  const w = view()
  await flushPromises()
  await flushPromises()
  const buttons = w.findAll('button')
  const labelBtn = buttons.find((b) => b.text() === '设定服务部署的实例节点标签')
  expect(labelBtn).toBeTruthy()
  await labelBtn!.trigger('click')
  await flushPromises()
  const dialog = new DOMWrapper(document.body).get('[aria-labelledby="stack-api-node-label-title"]')
  const stackRadios = dialog.findAll('.stack-radio-option')
  expect(stackRadios.map((el) => el.text())).toEqual(['alpha', 'beta'])
  expect(dialog.findAll('.node-label-group__title').map((el) => el.text())).toEqual(['node', 'worker'])
  let nodes = dialog.findAll('.scale-node-btn')
  expect(nodes.map((el) => el.attributes('data-node-id'))).toEqual(['n1', 'n2', 'n3'])
  expect(nodes.map((el) => el.findAll('span').map((span) => span.text()))).toEqual([
    ['dev1', 'alpha'],
    ['dev2', '—'],
    ['edge1', '—'],
  ])
  expect(nodes.map((el) => el.attributes('title'))).toEqual(['10.0.0.21', '10.0.0.22', '10.0.0.23'])
  expect(dialog.text()).not.toContain('.foo.com')
  expect(dialog.text()).not.toContain('.bar.com')
  expect(nodes[0]!.attributes('data-color')).toBe('blue')
  expect(nodes[1]!.attributes('data-color')).toBe('white')
  const search = dialog.get('.node-label-search')
  expect(search.attributes('placeholder')).toBe('搜索 hostname 或 IP')
  await search.setValue('dev2')
  expect(dialog.findAll('.scale-node-btn').map((el) => el.attributes('data-node-id'))).toEqual(['n2'])
  expect(dialog.findAll('.node-label-group__title').map((el) => el.text())).toEqual(['node'])
  await search.setValue('10.0.0.21')
  expect(dialog.findAll('.scale-node-btn').map((el) => el.attributes('data-node-id'))).toEqual(['n1'])
  await search.setValue('no-such-node')
  expect(dialog.text()).toContain('没有匹配的节点')
  await search.setValue('')
  expect(dialog.findAll('.scale-node-btn').map((el) => el.attributes('data-node-id'))).toEqual(['n1', 'n2', 'n3'])

  await stackRadios[1]!.get('input').setValue(true)
  await flushPromises()
  nodes = dialog.findAll('.scale-node-btn')
  expect(nodes[0]!.attributes('data-color')).toBe('white')
  expect(nodes[1]!.attributes('data-color')).toBe('white')
  await nodes[1]!.trigger('click')
  expect(dialog.findAll('.scale-node-btn')[1]!.attributes('data-color')).toBe('blue')
  await dialog.findAll('button').find((b) => b.text() === '设为服务部署的实例节点')!.trigger('click')
  await flushPromises()
  expect(updateStackNodeLabels).toHaveBeenCalledExactlyOnceWith(
    's1',
    { action: 'add', stackName: 'beta', nodeIds: ['n2'] },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  expect(dialog.findAll('.scale-node-btn')[1]!.findAll('span').map((span) => span.text())).toEqual(['dev2', 'beta'])
  await dialog.findAll('.scale-node-btn')[1]!.trigger('click')
  await dialog.findAll('button').find((b) => b.text() === '取消作为服务部署的实例节点')!.trigger('click')
  await flushPromises()
  expect(updateStackNodeLabels).toHaveBeenLastCalledWith(
    's1',
    { action: 'remove', stackName: 'beta', nodeIds: ['n2'] },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
})

it('skips full-page refresh for nodes hidden by tag toggle until they are shown again', async () => {
  vi.mocked(listServers).mockResolvedValue([
    { ...node('s1'), name: 'node-dev1', host: '10.0.0.1', showInStackApi: true },
  ])
  const w = view()
  await flushPromises()
  await flushPromises()
  await w.get('.stack-node-tag').trigger('click')
  await flushPromises()
  expect(w.findAll('.stack-card')).toHaveLength(0)
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()

  await w.findAll('button').find((b) => b.text() === '刷新')!.trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).not.toHaveBeenCalled()
  expect(getServerStackApiNodes).not.toHaveBeenCalled()

  // 重新点开标签后才恢复获取该节点信息。
  await w.get('.stack-node-tag').trigger('click')
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledWith('s1', expect.any(Object), false)
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s1', expect.any(Object), false)
})
