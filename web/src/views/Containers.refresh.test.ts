import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import Containers from './Containers.vue'
import { getAllContainers, type ServerContainers } from '../api/containers'
import { listServers, type Server } from '../api/servers'
import { access } from '../api/access'
import { useSessionStore } from '../stores/session'
import { usePermissionStore } from '../stores/permissions'
import zhContainers from '../i18n/locales/zh-CN/containers'

vi.mock('vue-router', () => ({ useRouter: () => ({ resolve: () => ({ href: '/terminal' }) }) }))
vi.mock('../api/containers', () => ({ getAllContainers: vi.fn() }))
vi.mock('../api/servers', () => ({ listServers: vi.fn(), serviceAction: vi.fn() }))
vi.mock('../api/access', () => ({ access: { decisions: vi.fn() } }))
vi.mock('../composables/useToast', () => ({ useToast: () => ({ success: vi.fn(), error: vi.fn(), warn: vi.fn() }) }))
vi.mock('../composables/useConfirm', () => ({ useConfirm: () => ({ open: vi.fn() }) }))

const server = (id: string, type: Server['type'] = 'container'): Server => ({
  id,
  name: 'Host ' + id,
  type,
  host: 'host',
  port: 22,
  user: 'u',
  credentialId: 'c',
  credentialName: 'C',
  createdAt: '',
  updatedAt: '',
})

const group = (id: string): ServerContainers => ({
  serverId: id,
  reachable: true,
  runtime: 'docker',
  error: '',
  total: 1,
  running: 1,
  collectedAt: '',
  containers: [{ id: 'cid', names: 'private-' + id, image: 'img', state: 'running', status: 'running', ports: '', createdAt: '' }],
})

const wrappers: ReturnType<typeof mount>[] = []

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  useSessionStore().setUser({ username: 'member', userId: 'u', multiTenant: true })
  usePermissionStore().setTeam('a')
  vi.mocked(access.decisions).mockImplementation(async (team, queries) => ({
    teamId: team,
    userId: 'u',
    catalogVersion: 1,
    modeEpoch: 1,
    revision: 1,
    allowed: queries.map(() => true),
  }))
  vi.mocked(listServers).mockResolvedValue([server('a'), server('b')])
  vi.mocked(getAllContainers).mockResolvedValue([group('a'), group('b')])
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  vi.useRealTimers()
  vi.restoreAllMocks()
})

function view() {
  const w = mount(Containers, {
    global: {
      plugins: [
        createI18n({
          legacy: false,
          locale: 'zh',
          messages: { zh: { containers: zhContainers, common: { refresh: '刷新' } } },
          missingWarn: false,
          fallbackWarn: false,
        }),
      ],
      stubs: {
        ServerCard: {
          props: ['group'],
          template: '<div class="server-card">{{ group.containers[0].names }}</div>',
        },
        ContainerLogsDrawer: true,
        CreateContainerModal: true,
        AiDiagnosisModal: true,
        ContainerAiPanel: true,
        ContainerInspectModal: true,
        SystemPruneModal: true,
      },
    },
  })
  wrappers.push(w)
  return w
}

it('only shows container-type servers on the Containers page', async () => {
  vi.mocked(listServers).mockResolvedValue([server('c'), server('s', 'stack'), server('v', 'vm')])
  vi.mocked(getAllContainers).mockResolvedValue([group('c'), group('s'), group('v')])
  const w = view()
  await flushPromises()
  const cards = w.findAll('.server-card')
  expect(cards).toHaveLength(1)
  expect(cards[0]!.text()).toBe('private-c')
})

it('does not auto-refresh until the checkbox is enabled and still allows manual refresh', async () => {
  vi.useFakeTimers()
  const w = view()
  await flushPromises()
  expect(listServers).toHaveBeenCalledTimes(1)
  expect(getAllContainers).toHaveBeenCalledTimes(1)

  const actions = w.findAll('.header-actions > *')
  expect(actions[0]!.classes()).toContain('auto-refresh-toggle')
  expect(actions[1]!.text()).toContain('AI 助手')
  const toggle = w.get('.auto-refresh-toggle__input')
  expect((toggle.element as HTMLInputElement).checked).toBe(false)
  expect(w.text()).not.toContain('每 12 秒自动刷新')

  await vi.advanceTimersByTimeAsync(12_000)
  await flushPromises()
  expect(getAllContainers).toHaveBeenCalledTimes(1)

  await toggle.setValue(true)
  await flushPromises()
  expect(w.text()).toContain('每 12 秒自动刷新')
  await vi.advanceTimersByTimeAsync(12_000)
  await flushPromises()
  expect(getAllContainers).toHaveBeenCalledTimes(2)

  await toggle.setValue(false)
  await vi.advanceTimersByTimeAsync(24_000)
  await flushPromises()
  expect(getAllContainers).toHaveBeenCalledTimes(2)

  const refresh = w.findAll('.header-actions button').find((b) => b.text().includes('刷新'))!
  await refresh.trigger('click')
  await flushPromises()
  expect(getAllContainers).toHaveBeenCalledTimes(3)
})
