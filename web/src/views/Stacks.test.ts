import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import Stacks from './Stacks.vue'
import { getServerStackServices, type ServerStackServices } from '../api/containers'
import { listServers, type Server } from '../api/servers'
import { HttpError } from '../api/http'
import { useSessionStore } from '../stores/session'
import { usePermissionStore } from '../stores/permissions'
import zhStacks from '../i18n/locales/zh-CN/stacks'

vi.mock('../api/servers', () => ({ listServers: vi.fn() }))
vi.mock('../api/containers', () => ({ getServerStackServices: vi.fn() }))

const node = (id: string, type: Server['type'] = 'stack'): Server => ({
  id,
  name: 'Node ' + id,
  type,
  host: '192.0.2.10',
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

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  useSessionStore().setUser({ username: 'member', userId: 'u', multiTenant: true })
  usePermissionStore().setTeam('a')
  vi.mocked(listServers).mockResolvedValue([node('s1'), node('s2'), node('c1', 'container'), node('v1', 'vm')])
  vi.mocked(getServerStackServices).mockImplementation(async (id) =>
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
  const w = mount(Stacks, {
    global: {
      plugins: [
        createI18n({
          legacy: false,
          locale: 'zh',
          messages: { zh: { stacks: zhStacks, common: { refresh: '刷新' } } },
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
  expect(getServerStackServices).toHaveBeenCalledTimes(2)
  expect(vi.mocked(getServerStackServices).mock.calls.map((c) => c[0])).toEqual(['s1', 's2'])
  expect(w.findAll('.stack-card')).toHaveLength(2)
  expect(w.text()).toContain('Node s1')
  expect(w.text()).not.toContain('Node c1')
  expect(w.text()).not.toContain('Node v1')

  const headers = w.get('.stack-table thead').findAll('th').map((th) => th.text())
  expect(headers).toEqual(['ID', 'NAME', 'MODE', 'REPLICAS', 'IMAGE', 'PORTS'])
  const row = w.get('.stack-table tbody tr')
  expect(row.text()).toContain('rdbi7gl61jp3')
  expect(row.text()).toContain('comm-app_app')
  expect(row.text()).toContain('1/1 (max 1 per node)')
  expect(row.text()).toContain('sit.foo.com/plat/comm/app:d20261218-01')
  expect(w.text()).toContain('该节点暂无 Docker Stack 服务')

  await vi.advanceTimersByTimeAsync(60_000)
  await flushPromises()
  expect(getServerStackServices).toHaveBeenCalledTimes(2)
})

it('shows per-node errors and an empty state without stack nodes', async () => {
  vi.mocked(getServerStackServices).mockImplementation(async (id) => {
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
