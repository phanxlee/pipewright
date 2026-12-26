import { flushPromises, mount, DOMWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import StackServices from './StackServices.vue'
import zhStackServices from '../i18n/locales/zh-CN/stackServices'
import { listServers, type Server } from '../api/servers'
import * as api from '../api/stackServices'
import * as deployApi from '../api/deploymentRepos'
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
vi.mock('../api/deploymentRepos', () => ({
  listDeploymentRepositories: vi.fn(),
  listDeploymentRepositoryFiles: vi.fn(),
  readDeploymentRepositoryFile: vi.fn(),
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
  scriptPackage: 'deploy.sh',
  deployScript: 'deploy.sh',
  replicas: '1',
  deployRepoId: 'repo-1',
  templateMode: 'input',
  templatePath: '',
  templateCommit: '',
  scriptPaths: ['deploy.sh'],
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
  vi.mocked(deployApi.listDeploymentRepositories).mockResolvedValue([
    { id: 'repo-1', name: 'deploy-repo', repoUrl: 'https://example.com/repo.git', defaultBranch: 'main', credentialId: 'cred', credentialName: 'Git', appUser: 'commuser', createdAt: '', updatedAt: '' },
  ])
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockReset()
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValue({ ref: 'main', commit: 'abc123456', files: [] })
  vi.mocked(deployApi.readDeploymentRepositoryFile).mockResolvedValue({ ref: 'main', path: 'compose.yaml', size: 1, binary: false, truncated: false, content: 'services: {}', commit: 'abc123456' })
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
  expect(row.text()).toContain('deploy.sh')
  expect(row.text()).toContain('deploy.sh')
  expect(row.text()).not.toContain('<username>')
  const buttonTexts = row.findAll('button').map((b) => b.text())
  expect(buttonTexts).toEqual(expect.arrayContaining(['下发文件到服务控制节点', '校验文件', '部署服务']))

  await row.findAll('button').find((b) => b.text() === '下发文件到服务控制节点')!.trigger('click')
  await flushPromises()
  expect(api.stackServiceAction).toHaveBeenCalledWith('svc-1', 'push', expect.objectContaining({ signal: expect.any(AbortSignal) }))
  await row.findAll('button').find((b) => b.text() === '校验文件')!.trigger('click')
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
  expect(modal.findAll('input[type="radio"]')).toHaveLength(4)
  expect(modal.findAll('.deploy-option').map((el) => el.text())).toEqual(expect.arrayContaining(['deploy.sh', 'start.sh/stop.sh', '输入模板', '读取模板']))
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValueOnce({
    ref: 'main',
    commit: 'abc123456',
    files: [{ path: 'ops/deploy.sh', name: 'deploy.sh', size: 10 }],
  })
  await modal.findAll('button').find((b) => b.text() === '指定启停脚本')!.trigger('click')
  await flushPromises()
  const picker = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-picker-title"]')
  await picker.get('.picker-file input').setValue(true)
  await picker.findAll('button').find((b) => b.text() === '确定')!.trigger('click')
  await flushPromises()
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({
      name: 'new-app',
      template: 'services:/n  app:/n    user: <username>\n',
      serverId: 's2',
      deployRepoId: 'repo-1',
      deployScript: 'deploy.sh',
      replicas: '1',
      templateMode: 'input',
      scriptPaths: ['ops/deploy.sh'],
    }),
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
    expect.objectContaining({ name: 'comm-app', serverId: 's2', scriptPaths: ['deploy.sh'], deployScript: 'deploy.sh', deployRepoId: 'repo-1' }),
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
  const dialog = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-node-dialog-title"]')
  expect(dialog.find('.node-select').exists()).toBe(true)
  expect(dialog.text()).toContain('选择服务部署的实例节点')

  // 已带 stack=<stack name> 标签的节点显示为静态按钮,按 hostname 排序。
  const targetTitle = modal.findAll('.field-label').find((el) => el.text() === '已设置为服务部署的实例节点')
  expect(targetTitle).toBeTruthy()
  expect(modal.findAll('.target-node-chip')).toHaveLength(1)
  expect(modal.get('.target-node-chip').text()).toContain('node-dev2')
  expect(modal.get('.target-node-chip').text()).toContain('10.0.0.2')
  expect(modal.text()).not.toContain('node-manager')

  expect(dialog.findAll('.field-label').some((el) => el.text() === '设置服务部署的实例节点')).toBe(true)
  let options = dialog.findAll('.node-option')
  expect(options).toHaveLength(2)
  expect(options[0]!.text()).toContain('node-dev2')
  expect(options[1]!.text()).toContain('node-dev10')

  // 带输入过滤的多选框支持按 hostname 和 IP 筛选。
  const search = dialog.get('.node-search-input')
  await search.setValue('dev10')
  expect(dialog.findAll('.node-option')).toHaveLength(1)
  expect(dialog.get('.node-option').text()).toContain('node-dev10')
  await search.setValue('10.0.0.2')
  expect(dialog.findAll('.node-option')).toHaveLength(1)
  expect(dialog.get('.node-option').text()).toContain('node-dev2')
  await search.setValue('no-such-node')
  expect(dialog.findAll('.node-option')).toHaveLength(0)
  expect(dialog.text()).toContain('没有匹配的节点')
  await search.setValue('')
  options = dialog.findAll('.node-option')
  expect(options).toHaveLength(2)
  const setBtn = dialog.findAll('button').find((b) => b.text() === '设为服务部署的实例节点')!
  const cancelBtn = dialog.findAll('button').find((b) => b.text() === '取消作为服务部署的实例节点')!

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
  expect(modal.text()).toContain('暂无已设置为服务部署的实例节点')

  // 所有节点都已无 stack 标签:再次取消不调用 API。
  vi.mocked(api.updateStackNodeLabels).mockClear()
  await cancelBtn.trigger('click')
  await flushPromises()
  expect(api.updateStackNodeLabels).not.toHaveBeenCalled()
})

it('reads a yaml template from deployment repo and shows commit on template hint line', async () => {
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValueOnce({
    ref: 'main',
    commit: 'deadbeef12345678',
    files: [
      { path: 'templates/app.yaml', name: 'app.yaml', size: 20 },
      { path: 'templates/other.yml', name: 'other.yml', size: 10 },
      { path: 'README.md', name: 'README.md', size: 5 },
    ],
  })
  vi.mocked(deployApi.readDeploymentRepositoryFile).mockResolvedValueOnce({
    ref: 'main',
    path: 'templates/app.yaml',
    size: 20,
    binary: false,
    truncated: false,
    content: 'services:/n  app:/n    image: nginx:1.25\n',
    commit: 'deadbeef12345678',
  })
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('input[type="text"]')[0]!.setValue('comm-app')
  const readMode = modal.findAll('.deploy-option').find((el) => el.text() === '读取模板')!
  await readMode.get('input').setValue(true)
  const readBtn = modal.findAll('button').find((b) => b.text() === '读取')!
  expect(readBtn.attributes('disabled')).toBeUndefined()
  await readBtn.trigger('click')
  await flushPromises()
  const picker = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-picker-title"]')
  expect(picker.findAll('.picker-file').map((el) => el.text())).toEqual(['templates/app.yaml', 'templates/other.yml'])
  await picker.findAll('.picker-file')[0]!.trigger('click')
  await flushPromises()
  expect(deployApi.readDeploymentRepositoryFile).toHaveBeenCalledWith('repo-1', 'templates/app.yaml', expect.any(Object))
  expect((modal.get('textarea').element as HTMLTextAreaElement).value).toContain('nginx:1.25')
  expect(modal.get('.template-hint').text()).toContain('/home/commuser/stack/comm/app/compose.yaml')
  expect(modal.get('.template-hint').text()).toContain('deadbeef12345678')
})

it('selects one start.sh and one stop.sh from deployment repo script picker', async () => {
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValueOnce({
    ref: 'main',
    commit: 'c1',
    files: [
      { path: 'a/start.sh', name: 'start.sh', size: 1 },
      { path: 'b/start.sh', name: 'start.sh', size: 1 },
      { path: 'a/stop.sh', name: 'stop.sh', size: 1 },
      { path: 'deploy.sh', name: 'deploy.sh', size: 1 },
    ],
  })
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  const startStop = modal.findAll('.deploy-option').find((el) => el.text() === 'start.sh/stop.sh')!
  await startStop.get('input').setValue(true)
  await modal.findAll('button').find((b) => b.text() === '指定启停脚本')!.trigger('click')
  await flushPromises()
  const picker = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-picker-title"]')
  expect(picker.findAll('.picker-file').map((el) => el.text())).toEqual(['a/start.sh', 'a/stop.sh', 'b/start.sh'])
  const inputs = picker.findAll('.picker-file input')
  await inputs[0]!.setValue(true)
  await inputs[1]!.setValue(true)
  await inputs[2]!.setValue(true)
  await picker.findAll('button').find((b) => b.text() === '确定')!.trigger('click')
  await flushPromises()
  expect(modal.findAll('.selected-script-tag').map((el) => el.text())).toEqual(['a/stop.sh', 'b/start.sh'])
})

it('copies a Stack service into the add modal without instance node selection', async () => {
  const w = view()
  await flushPromises()
  const row = w.get('.ss-table tbody tr')
  await row.findAll('button').find((b) => b.text() === '复制服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  expect(modal.get('.modal-title').text()).toBe('复制Stack服务')
  const nameInput = modal.findAll('input[type="text"]')[0]!
  expect((nameInput.element as HTMLInputElement).value).toBe('comm-app副本')
  expect((modal.get('textarea').element as HTMLTextAreaElement).value).toContain('<username>')
  expect(modal.findAll('.selected-script-tag')).toHaveLength(0)
  expect(modal.find('.target-node-chip').exists()).toBe(false)
  expect(modal.text()).toContain('已设置为服务部署的实例节点')
  expect(modal.text()).toContain('暂无已设置为服务部署的实例节点')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({
      name: 'comm-app副本',
      serverId: 's2',
      deployRepoId: 'repo-1',
      deployScript: 'deploy.sh',
      scriptPaths: [],
      envScriptPaths: [],
      replicas: '1',
    }),
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
})

it('allows optional scripts and selects environment scripts with full relative path', async () => {
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValueOnce({
    ref: 'main',
    commit: 'c2',
    files: [
      { path: 'env/prod/app.env', name: 'app.env', size: 12 },
      { path: 'scripts/deploy.sh', name: 'deploy.sh', size: 20 },
    ],
  })
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  expect(modal.findAll('input[type="text"]')).toHaveLength(2)
  await modal.findAll('input[type="text"]')[0]!.setValue('optional-scripts')
  await modal.get('textarea').setValue('services: {}')
  // Without any script package, submit is allowed.
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({ name: 'optional-scripts', scriptPaths: [], envScriptPaths: [] }),
    expect.any(Object),
  )
  vi.mocked(api.createStackService).mockClear()
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValueOnce({
    ref: 'main',
    commit: 'c2',
    files: [
      { path: 'env/prod/app.env', name: 'app.env', size: 12 },
      { path: 'scripts/deploy.sh', name: 'deploy.sh', size: 20 },
    ],
  })
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal2 = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal2.findAll('input[type="text"]')[0]!.setValue('env-only')
  await modal2.get('textarea').setValue('services: {}')
  const envRow = modal2.findAll('.ss-script-row')
  expect(envRow.find((el) => el.text().includes('脚本包'))).toBeTruthy()
  expect(modal2.findAll('button').some((b) => b.text() === '指定启停脚本')).toBe(true)
  await modal2.findAll('button').find((b) => b.text() === '指定环境脚本')!.trigger('click')
  await flushPromises()
  const picker = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-picker-title"]')
  const labels = picker.findAll('.picker-file')
  expect(labels.map((el) => el.text())).toEqual(['env/prod/app.env', 'scripts/deploy.sh'])
  await labels[0]!.get('input').setValue(true)
  await picker.findAll('button').find((b) => b.text() === '确定')!.trigger('click')
  await flushPromises()
  expect(modal2.findAll('.selected-env-script-tag').map((el) => el.text())).toEqual(['env/prod/app.env'])
})

it('saves and pushes in one action from the form', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('input[type="text"]')[0]!.setValue('save-push')
  await modal.get('textarea').setValue('services: {}')
  vi.mocked(api.stackServiceAction).mockResolvedValueOnce({ ok: true, output: 'pushed', error: '' })
  await modal.findAll('button').find((b) => b.text() === '保存并下发')!.trigger('click')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({ name: 'save-push', template: 'services: {}' }),
    expect.any(Object),
  )
  expect(api.stackServiceAction).toHaveBeenCalledWith('svc-new', 'push', expect.any(Object))
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-modal-title"]').exists()).toBe(false)
})
