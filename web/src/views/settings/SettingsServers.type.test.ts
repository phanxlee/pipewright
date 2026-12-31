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
  drainStackApiManagers: vi.fn(),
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
  expect(badges.map((b) => b.text())).toEqual(['Docker容器', 'Docker Stack部署节点', '应用VM'])
  expect(badges[0]!.classes()).toContain('type-badge--container')
  expect(badges[1]!.classes()).toContain('type-badge--stack')
  expect(badges[2]!.classes()).toContain('type-badge--vm')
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

it('renders server type above name in the add modal', async () => {
  const w = view()
  await flushPromises()
  await button(w, '登记服务器')!.trigger('click')
  await flushPromises()
  const form = dialog()
  const labels = form.findAll('.field-label').map((el) => el.text())
  expect(labels.indexOf('服务器类型')).toBeGreaterThanOrEqual(0)
  expect(labels.indexOf('服务器类型')).toBeLessThan(labels.indexOf('名称'))
  expect(form.findAll('.type-option').map((o) => o.text())).toEqual(['应用VM', 'Docker容器', 'Docker Stack部署节点'])
})

it('shows primary operation node radios for multiple stack hosts and submits the selected primary and full list', async () => {
  const w = view()
  await flushPromises()
  await button(w, '登记服务器')!.trigger('click')
  await flushPromises()
  const form = dialog()
  const fields = form.findAll('input:not([type="radio"])')
  await fields[0]!.setValue('Multi Stack')
  await fields[1]!.setValue('1.1.1.1;1.1.1.2;1.1.1.3')
  await fields[3]!.setValue('deploy')
  await form.findAll('input[type="radio"]')[2]!.setValue(true)
  await flushPromises()
  expect(form.findAll('.primary-host-option').map((el) => el.text())).toEqual(['1.1.1.1', '1.1.1.2', '1.1.1.3'])
  expect(form.findAll('.primary-host-option input')).toHaveLength(3)

  await form.get('form').trigger('submit')
  await flushPromises()
  expect(api.createServer).not.toHaveBeenCalled()
  expect(form.text()).toContain('请选择主操作节点')

  await form.findAll('.primary-host-option input')[1]!.setValue(true)
  await form.get('form').trigger('submit')
  await flushPromises()
  expect(api.createServer).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({
      name: 'Multi Stack',
      type: 'stack',
      host: '1.1.1.2',
      hosts: ['1.1.1.1', '1.1.1.2', '1.1.1.3'],
    }),
    expect.any(Object),
  )
})

it('prefills all hosts and the selected primary node when editing and allows changing the primary node', async () => {
  vi.mocked(api.listServers).mockResolvedValue([
    {
      ...server,
      id: 's-multi',
      name: 'Multi Stack',
      type: 'stack',
      host: '1.1.1.2',
      hosts: ['1.1.1.1', '1.1.1.2', '1.1.1.3'],
    },
  ])
  const w = view()
  await flushPromises()
  await button(w, '编辑')!.trigger('click')
  await flushPromises()
  const form = dialog()
  const fields = form.findAll('input:not([type="radio"])')
  expect((fields[1]!.element as HTMLInputElement).value).toBe('1.1.1.1;1.1.1.2;1.1.1.3')
  const radios = form.findAll('.primary-host-option input')
  expect(radios).toHaveLength(3)
  expect((radios[1]!.element as HTMLInputElement).checked).toBe(true)
  await radios[2]!.setValue(true)
  await form.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateServer).toHaveBeenCalledExactlyOnceWith(
    's-multi',
    expect.objectContaining({
      host: '1.1.1.3',
      hosts: ['1.1.1.1', '1.1.1.2', '1.1.1.3'],
    }),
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
    expect(rows[1]!.findAll('button').map((b) => b.text())).toContain('测试Docker Engine API')
    expect(rows[2]!.findAll('button').map((b) => b.text())).not.toContain('测试Docker Engine API')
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

describe('stack server manager status tags', () => {
  it('renders cached swarm manager tags and marks the current node', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      {
        ...server,
        id: 's1',
        name: 'Stack Host',
        type: 'stack',
        host: '10.0.0.2',
        managers: '10.0.0.13:F:U,10.0.0.11:L:R,10.0.0.2:F:R',
      },
    ])
    const w = view()
    await flushPromises()
    const items = w.findAll('.manager-item')
    expect(items).toHaveLength(3)
    expect(items[0]!.text()).toContain('10.0.0.2')
    expect(items[0]!.text()).toContain('可达')
    expect(items[0]!.find('.manager-tag--current').exists()).toBe(true)
    expect(items[1]!.text()).toContain('10.0.0.11')
    expect(items[1]!.text()).toContain('Leader')
    expect(items[1]!.text()).toContain('可达')
    expect(items[1]!.find('.manager-tag--current').exists()).toBe(false)
    expect(items[2]!.text()).toContain('10.0.0.13')
    expect(items[2]!.text()).not.toContain('Leader')
    expect(items[2]!.text()).toContain('不可达')
    expect(items[0]!.get('.manager-tag--current').text()).toBe('当前节点')
    expect(w.findAll('.manager-tag--current')).toHaveLength(1)
    const addr = w.get('.server-addr').text()
    expect(addr.indexOf('🔑')).toBeLessThan(addr.indexOf('10.0.0.11'))
  })

  it('updates manager tags after the Docker Engine API test completes', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      { ...server, id: 's1', name: 'Stack Host', type: 'stack', host: '10.0.0.20' },
    ])
    vi.mocked(api.testServerStackApi).mockResolvedValue({
      ok: true,
      latencyMs: 3,
      version: '27.1.1',
      apiVersion: '1.46',
      output: 'Docker Engine 27.1.1 (API 1.46)',
      managers: '10.0.0.20:L:R,10.0.0.21:F:R',
      error: null,
    })
    const w = view()
    await flushPromises()
    expect(w.find('.manager-list').exists()).toBe(false)
    await w.findAll('button').find((b) => b.text() === '测试Docker Engine API')!.trigger('click')
    await flushPromises()
    expect(w.findAll('.manager-item')).toHaveLength(2)
    expect(w.findAll('.manager-tag--leader')).toHaveLength(1)
    expect(w.get('.manager-tag--current').text()).toBe('当前节点')
    expect(w.get('.server-addr').text()).toContain('10.0.0.21')
  })
})

describe('stack server manager drain control', () => {
  it('renders a light purple drain tag after reachable and before current node', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      {
        ...server,
        id: 's1',
        name: 'Stack Host',
        type: 'stack',
        host: '10.0.0.11',
        managers: '10.0.0.11:L:R:D,10.0.0.12:F:R',
      },
    ])
    const w = view()
    await flushPromises()
    const items = w.findAll('.manager-item')
    expect(items).toHaveLength(2)
    expect(items[0]!.findAll('.manager-tag').map((tag) => tag.text())).toEqual([
      'Leader', '可达', '排空', '当前节点',
    ])
    expect(items[0]!.get('.manager-tag--drain').text()).toBe('排空')
    expect(items[1]!.find('.manager-tag--drain').exists()).toBe(false)
    const text = items[0]!.text()
    expect(text.indexOf('可达')).toBeLessThan(text.indexOf('排空'))
    expect(text.indexOf('排空')).toBeLessThan(text.indexOf('当前节点'))
  })

  it('drains non-drain managers and disables the button after all managers are drained', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      {
        ...server,
        id: 's1',
        name: 'Stack Host',
        type: 'stack',
        host: '10.0.0.11',
        managers: '10.0.0.11:L:R,10.0.0.12:F:R',
      },
    ])
    vi.mocked(api.drainStackApiManagers).mockResolvedValue({
      ok: true,
      updated: 2,
      managers: '10.0.0.11:L:R:D,10.0.0.12:F:R:D',
    })
    const w = view()
    await flushPromises()
    const drainButton = w.get('[data-action="drain-managers"]')
    expect(drainButton.text()).toBe('设为非服务部署节点')
    expect(drainButton.attributes('disabled')).toBeUndefined()
    expect(w.findAll('.manager-tag--drain')).toHaveLength(0)

    await drainButton.trigger('click')
    await flushPromises()
    expect(api.drainStackApiManagers).toHaveBeenCalledExactlyOnceWith(
      's1',
      expect.objectContaining({ headers: { 'X-Pipewright-Team': 'a' }, signal: expect.any(AbortSignal) }),
    )
    expect(w.findAll('.manager-tag--drain').map((tag) => tag.text())).toEqual(['排空', '排空'])
    expect(w.get('[data-action="drain-managers"]').attributes('disabled')).toBeDefined()
  })

  it('disables the drain button when all managers are already drained', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      {
        ...server,
        id: 's1',
        name: 'Stack Host',
        type: 'stack',
        host: '10.0.0.11',
        managers: '10.0.0.11:L:R:D,10.0.0.12:F:R:D',
      },
    ])
    const w = view()
    await flushPromises()
    const drainButton = w.get('[data-action="drain-managers"]')
    expect(drainButton.text()).toBe('设为非服务部署节点')
    expect(drainButton.attributes('disabled')).toBeDefined()
    expect(w.findAll('.manager-tag--drain')).toHaveLength(2)
  })

  it('updates manager drain tags after Docker Engine API test', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      { ...server, id: 's1', name: 'Stack Host', type: 'stack', host: '10.0.0.20' },
    ])
    vi.mocked(api.testServerStackApi).mockResolvedValue({
      ok: true,
      latencyMs: 4,
      version: '27.1.1',
      apiVersion: '1.46',
      output: 'Docker Engine 27.1.1 (API 1.46)',
      managers: '10.0.0.20:L:R:D,10.0.0.21:F:R',
      error: null,
    })
    const w = view()
    await flushPromises()
    await w.findAll('button').find((b) => b.text() === '测试Docker Engine API')!.trigger('click')
    await flushPromises()
    expect(w.findAll('.manager-tag--drain')).toHaveLength(1)
    expect(w.findAll('.manager-tag--drain')[0]!.text()).toBe('排空')
    expect(w.get('[data-action="drain-managers"]').attributes('disabled')).toBeUndefined()
  })
})


describe('server hostname sorting and Stack-API default checkbox', () => {
  it('sorts registered servers by hostname natural order', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      { ...server, id: 's10', name: 'node-dev10.foo.com', host: '10.0.0.10' },
      { ...server, id: 's2', name: 'node-dev2.foo.com', host: '10.0.0.2' },
      { ...server, id: 's1', name: 'node-dev1.foo.com', host: '10.0.0.1' },
    ])
    const w = view()
    await flushPromises()
    expect(w.findAll('.server-row .server-name').map((el) => el.text())).toEqual([
      'node-dev1.foo.com', 'node-dev2.foo.com', 'node-dev10.foo.com',
    ])
  })

  it('shows the default Stack-API checkbox only for stack servers and submits it', async () => {
    const w = view()
    await flushPromises()
    await button(w, '登记服务器')!.trigger('click')
    await flushPromises()
    const form = dialog()
    expect(form.find('.show-in-stack-api').exists()).toBe(false)
    const fields = form.findAll('input:not([type="radio"])')
    await fields[0]!.setValue('Stack Node')
    await fields[1]!.setValue('stack.example.com')
    await fields[3]!.setValue('deploy')
    await form.findAll('input[type="radio"]')[2]!.setValue(true)
    await flushPromises()
    expect(form.find('.show-in-stack-api').exists()).toBe(true)
    expect(form.get('.show-in-stack-api').text()).toContain('默认显示在Stack-API')
    await form.get('.show-in-stack-api input').setValue(true)
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(api.createServer).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ name: 'Stack Node', type: 'stack', showInStackApi: true }),
      expect.any(Object),
    )
  })

  it('prefills and updates the default Stack-API checkbox on edit', async () => {
    vi.mocked(api.listServers).mockResolvedValue([
      { ...server, id: 's1', name: 'Stack Host', type: 'stack', showInStackApi: true },
    ])
    const w = view()
    await flushPromises()
    await button(w, '编辑')!.trigger('click')
    await flushPromises()
    const form = dialog()
    const checkbox = form.get('.show-in-stack-api input')
    expect((checkbox.element as HTMLInputElement).checked).toBe(true)
    await checkbox.setValue(false)
    await form.get('form').trigger('submit')
    await flushPromises()
    expect(api.updateServer).toHaveBeenCalledExactlyOnceWith(
      's1',
      expect.objectContaining({ showInStackApi: false }),
      expect.any(Object),
    )
  })
})
