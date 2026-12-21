import { mount, flushPromises, DOMWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import SettingsServers from './SettingsServers.vue'
import { useSessionStore } from '../../stores/session'
import { usePermissionStore } from '../../stores/permissions'
import { access } from '../../api/access'
import * as api from '../../api/servers'
import { listCredentials } from '../../api/credentials'
import zhSettings from '../../i18n/locales/zh-CN/settingsServers'

vi.mock('vue-router', () => ({ useRouter: () => ({ resolve: () => ({ href: '/terminal' }) }) }))
vi.mock('../../api/access', () => ({ access: { decisions: vi.fn() } }))
vi.mock('../../api/servers', () => ({
  listServers: vi.fn(),
  createServer: vi.fn(),
  updateServer: vi.fn(),
  deleteServer: vi.fn(),
  testServer: vi.fn(),
  probeServer: vi.fn(),
  testServerStackApi: vi.fn(),
}))
vi.mock('../../api/credentials', () => ({ listCredentials: vi.fn() }))

const server = {
  id: 's',
  name: 'Host One',
  type: 'vm' as const,
  host: '192.0.2.1',
  port: 22,
  user: 'builder',
  credentialId: 'c',
  credentialName: 'SSH',
  createdAt: '',
  updatedAt: '',
}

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
  vi.mocked(api.listServers).mockResolvedValue([server])
  vi.mocked(listCredentials).mockResolvedValue([
    { id: 'c', name: 'SSH', type: 'ssh_password', scope: '', username: 'builder', lastUsedAt: null, maskedValue: '***', createdAt: '' },
  ])
  vi.mocked(api.createServer).mockImplementation(async (input) => ({ ...server, ...input, id: 'new' }))
  vi.mocked(api.updateServer).mockImplementation(async (_id, input) => ({ ...server, ...input }))
  vi.mocked(api.deleteServer).mockResolvedValue(undefined)
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  vi.restoreAllMocks()
})

function view() {
  const w = mount(SettingsServers, {
    global: {
      plugins: [
        createI18n({
          legacy: false,
          locale: 'zh',
          messages: { zh: { settingsServers: zhSettings } },
          missingWarn: false,
          fallbackWarn: false,
        }),
      ],
      stubs: { Teleport: false, ServerExecutionAssignment: true },
    },
  })
  wrappers.push(w)
  return w
}

function button(w: ReturnType<typeof mount>, label: string) {
  return w.findAll('button').find((b) => b.text() === label)
}

const dialog = () => new DOMWrapper(document.body).get('[aria-labelledby="server-modal-title"]')

it('shows a typed icon badge on every server row', async () => {
  vi.mocked(api.listServers).mockResolvedValue([
    { ...server, id: 'vm1', name: 'VM Host', type: 'vm' },
    { ...server, id: 'c1', name: 'Docker Host', type: 'container' },
    { ...server, id: 's1', name: 'Stack Host', type: 'stack' },
  ])
  const w = view()
  await flushPromises()
  expect(w.findAll('.server-row')).toHaveLength(3)
  const badges = w.findAll('.type-badge')
  expect(badges.map((b) => b.text())).toEqual(['应用VM', 'Docker容器', 'Docker Stack部署节点'])
  expect(badges[0]!.classes()).toContain('type-badge--vm')
  expect(badges[1]!.classes()).toContain('type-badge--container')
  expect(badges[2]!.classes()).toContain('type-badge--stack')
  for (const badge of badges) {
    expect(badge.find('.type-badge__icon').exists()).toBe(true)
  }
})

it('defaults new servers to vm and submits the selected type', async () => {
  const w = view()
  await flushPromises()
  await button(w, '登记服务器')!.trigger('click')
  await flushPromises()
  const form = dialog()
  const radios = form.findAll('input[type="radio"]')
  expect(radios).toHaveLength(3)
  expect((radios[0]!.element as HTMLInputElement).checked).toBe(true)
  expect(form.findAll('.type-option').map((o) => o.text())).toEqual(['应用VM', 'Docker容器', 'Docker Stack部署节点'])

  const fields = form.findAll('input:not([type="radio"])')
  await fields[0]!.setValue('New host')
  await fields[1]!.setValue('192.0.2.9')
  await fields[3]!.setValue('deploy')
  await radios[1]!.setValue(true)
  expect((radios[1]!.element as HTMLInputElement).checked).toBe(true)
  await form.get('form').trigger('submit')
  await flushPromises()
  expect(api.createServer).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({ name: 'New host', host: '192.0.2.9', user: 'deploy', type: 'container' }),
    expect.any(Object),
  )
})

it('prefills and updates the server type when editing', async () => {
  vi.mocked(api.listServers).mockResolvedValue([{ ...server, type: 'stack' }])
  const w = view()
  await flushPromises()
  await button(w, '编辑')!.trigger('click')
  await flushPromises()
  const form = dialog()
  const radios = form.findAll('input[type="radio"]')
  expect((radios[2]!.element as HTMLInputElement).checked).toBe(true)
  expect(form.findAll('.type-option')[2]!.classes()).toContain('type-option--active')
  await radios[1]!.setValue(true)
  await form.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateServer).toHaveBeenCalledExactlyOnceWith(
    's',
    expect.objectContaining({ type: 'container' }),
    expect.any(Object),
  )
})

describe('stack server Docker Engine API test', () => {
  it('shows the test button only on stack-type server rows', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      { ...server, id: 'vm1', name: 'VM Host', type: 'vm' },
      { ...server, id: 'c1', name: 'Docker Host', type: 'container' },
      { ...server, id: 's1', name: 'Stack Host', type: 'stack' },
    ])
    const w = view()
    await flushPromises()
    const rows = w.findAll('.server-row')
    expect(rows[0]!.findAll('button').map((b) => b.text())).not.toContain('测试Docker Engine API')
    expect(rows[1]!.findAll('button').map((b) => b.text())).not.toContain('测试Docker Engine API')
    expect(rows[2]!.findAll('button').map((b) => b.text())).toContain('测试Docker Engine API')
  })

  it('calls the Engine API version test for the exact stack server and displays result', async () => {
    vi.mocked(api.listServers).mockResolvedValue([{ ...server, id: 's1', name: 'Stack Host', type: 'stack' }])
    vi.mocked(api.testServerStackApi).mockResolvedValue({
      ok: true,
      latencyMs: 12,
      version: '27.1.1',
      apiVersion: '1.46',
      output: 'Docker Engine 27.1.1 (API 1.46)',
      error: null,
    })
    const w = view()
    await flushPromises()
    await w.findAll('button').find((b) => b.text() === '测试Docker Engine API')!.trigger('click')
    await flushPromises()
    expect(api.testServerStackApi).toHaveBeenCalledExactlyOnceWith(
      's1',
      expect.objectContaining({ headers: { 'X-Pipewright-Team': 'a' }, signal: expect.any(AbortSignal) }),
    )
    expect(w.text()).toContain('Docker Engine API 可用 · 12ms')
    expect(w.text()).toContain('Docker Engine 27.1.1 (API 1.46)')
  })

  it('shows failure output when Engine API test fails', async () => {
    vi.mocked(api.listServers).mockResolvedValue([{ ...server, id: 's1', name: 'Stack Host', type: 'stack' }])
    vi.mocked(api.testServerStackApi).mockResolvedValue({
      ok: false,
      latencyMs: 4,
      output: '',
      error: 'Docker Engine API /version 返回状态 401',
    })
    const w = view()
    await flushPromises()
    await w.findAll('button').find((b) => b.text() === '测试Docker Engine API')!.trigger('click')
    await flushPromises()
    expect(w.text()).toContain('Docker Engine API /version 返回状态 401')
  })
})
