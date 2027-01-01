import { flushPromises, mount, DOMWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import StackServices from './StackServices.vue'
import zhStackServices from '../i18n/locales/zh-CN/stackServices'
import { listServers, type Server } from '../api/servers'
import * as api from '../api/stackServices'
import * as deployApi from '../api/deploymentRepos'
import { getServerStackApiNodes, getServerStackApiServices } from '../api/containers'
import { useSessionStore } from '../stores/session'
import { usePermissionStore } from '../stores/permissions'

vi.mock('../api/servers', () => ({ listServers: vi.fn() }))
vi.mock('../api/containers', () => ({ getServerStackApiNodes: vi.fn(), getServerStackApiServices: vi.fn() }))
vi.mock('../api/stackServices', () => ({
  listStackServices: vi.fn(),
  listStackServiceTagApplications: vi.fn(),
  createStackService: vi.fn(),
  copyStackServices: vi.fn(),
  updateStackService: vi.fn(),
  deleteStackService: vi.fn(),
  stackServiceAction: vi.fn(),
  updateStackNodeLabels: vi.fn(),
  getStackServiceDeployPreview: vi.fn(),
  getStackServiceScaleInfo: vi.fn(),
  scaleStackService: vi.fn(),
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
  purpose: '订单服务',
  template: 'services:/n  app:/n    user: <username>\n    replicas: {{ svc_replicas }}\n',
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
  tagMode: 'manual',
  tagValue: 'p20261228-01',
  tagAppId: '',
  tagAppLabel: '',
})

const wrappers: ReturnType<typeof mount>[] = []

const scaleInfoFixture = (): api.StackServiceScaleInfo => ({
  serverId: 's2',
  stackName: 'comm-app',
  serviceId: 'svc-1abcdefghijklmnop',
  currentReplicas: 2,
  running: 2,
  desired: 2,
  maxPerNode: 1,
  service: {
    id: 'svc-1abcdefghijklmnop',
    name: 'comm-app_app',
    stackName: 'comm-app',
    mode: 'replicated',
    replicas: '2/2 (max 1 per node)',
    image: 'registry.example.com/app/app:1.0@sha256:abcdef0123456789',
    ports: '*:8080->80/tcp',
    tasks: [
      { id: 't1', name: 'comm-app_app.1', image: 'registry.example.com/app/app:1.0', node: 'node-dev1', nodeId: 'n1', desiredState: 'Running', currentState: 'Running 2 minutes ago', error: '', ports: '' },
      { id: 't2', name: 'comm-app_app.2', image: 'registry.example.com/app/app:1.0', node: 'node-dev2', nodeId: 'n2', desiredState: 'Running', currentState: 'Pending 1 second ago', error: '', ports: '' },
      { id: 't-old', name: '\\_ comm-app_app.3', image: 'registry.example.com/app/app:1.0', node: 'node-dev3', nodeId: 'n3', desiredState: 'Shutdown', currentState: 'Running 5 days ago', error: '', ports: '' },
    ],
  },
  nodes: [
    { nodeId: 'n1', role: 'worker', hostname: 'node-dev1.foo.com', nodeIp: '10.0.0.1', labels: { stack: 'comm-app' }, status: 'Ready', availability: 'Active' },
    { nodeId: 'n2', role: 'worker', hostname: 'node-dev2.foo.com', nodeIp: '10.0.0.2', labels: { stack: 'comm-app' }, status: 'Ready', availability: 'Active' },
    { nodeId: 'n3', role: 'worker', hostname: 'node-dev3.foo.com', nodeIp: '10.0.0.3', labels: {}, status: 'Ready', availability: 'Active' },
    { nodeId: 'n4', role: 'worker', hostname: 'node-dev4.foo.com', nodeIp: '10.0.0.4', labels: {}, status: 'Ready', availability: 'Active' },
    { nodeId: 'n5', role: 'worker', hostname: 'node-dev5.foo.com', nodeIp: '10.0.0.5', labels: { stack: 'comm-app' }, status: 'Ready', availability: 'Active' },
    { nodeId: 'mgr', role: 'manager', hostname: 'node-mgr.foo.com', nodeIp: '10.0.0.9', labels: {}, status: 'Ready', availability: 'Active' },
  ],
})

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
  vi.mocked(api.listStackServiceTagApplications).mockResolvedValue([
    { id: 'app-1', label: 'commuser-gvnr' },
  ])
  vi.mocked(deployApi.listDeploymentRepositories).mockResolvedValue([
    { id: 'repo-1', name: 'deploy-repo', repoUrl: 'https://example.com/repo.git', defaultBranch: 'main', credentialId: 'cred', credentialName: 'Git', appUser: 'commuser', createdAt: '', updatedAt: '' },
  ])
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockReset()
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValue({ ref: 'main', commit: 'abc123456', files: [] })
  vi.mocked(deployApi.readDeploymentRepositoryFile).mockResolvedValue({ ref: 'main', path: 'compose.yaml', size: 1, binary: false, truncated: false, content: 'services:/n  app:/n    replicas: {{ svc_replicas }}\n', commit: 'abc123456' })
  vi.mocked(api.createStackService).mockResolvedValue(record('svc-new', 'new-app'))
  vi.mocked(api.copyStackServices).mockResolvedValue({ items: [], created: 0, skipped: [] })
  vi.mocked(api.updateStackService).mockResolvedValue(record('svc-1', 'comm-app'))
  vi.mocked(api.deleteStackService).mockResolvedValue(undefined)
  vi.mocked(api.stackServiceAction).mockResolvedValue({ ok: true, output: 'done', error: '' })
  vi.mocked(api.getStackServiceDeployPreview).mockResolvedValue({
    stackName: 'comm-app',
    services: ['comm-app_be', 'comm-app_fe'],
    serviceDetails: [
      {
        id: 'svc-be',
        name: 'comm-app_be',
        stackName: 'comm-app',
        mode: 'replicated',
        replicas: '1/1',
        image: 'registry.example.com/app/be:1.0@sha256:abcdef0123456789',
        ports: '8080->80/tcp',
        tasks: [
          {
            id: 'taskbe000001',
            name: 'comm-app_be.1',
            image: 'registry.example.com/app/be:1.0@sha256:abcdef0123456789',
            node: 'node-dev1',
            desiredState: 'Running',
            currentState: 'Running 1 minute ago',
            error: '',
            ports: '8080->80/tcp',
          },
        ],
      },
      {
        id: 'svc-fe',
        name: 'comm-app_fe',
        stackName: 'comm-app',
        mode: 'replicated',
        replicas: '1/1',
        image: 'registry.example.com/app/fe:1.0',
        ports: '80->80/tcp',
        tasks: [],
      },
    ],
  })
  vi.mocked(api.updateStackNodeLabels).mockResolvedValue({ ok: true, updated: 2, error: '' })
  vi.mocked(api.getStackServiceScaleInfo).mockResolvedValue(scaleInfoFixture())
  vi.mocked(getServerStackApiServices).mockResolvedValue({ serverId: 's2', reachable: true, runtime: 'docker', error: '', services: [], collectedAt: '' })
  vi.mocked(api.scaleStackService).mockResolvedValue({
    serverId: 's2',
    stackName: 'comm-app',
    serviceId: 'svc-1abcdefghijklmnop',
    ok: true,
    targetReplicas: 3,
    currentReplicas: 2,
    addedNodeIds: ['n3'],
    removedNodeIds: ['n1'],
    error: '',
  })
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  vi.useRealTimers()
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

function bodyDialog(label: string) {
  return new DOMWrapper(document.body).get(`[aria-labelledby="${label}"]`)
}

it('lists Stack services without showing template and runs row actions', async () => {
  const w = view()
  await flushPromises()
  const table = w.get('.ss-table')
  expect(table.findAll('thead th').map((th) => th.text())).toEqual(['Stack 名称', 'Stack 用途', '目标服务器', '标签', '执行动作'])
  const row = table.get('tbody tr.ss-service-row')
  expect(row.text()).toContain('comm-app')
  expect(row.text()).toContain('订单服务')
  expect(row.text()).toContain('node-2 (192.0.2.2)')
  expect(row.text()).toContain('p20261228-01')
  expect(row.findAll('.ss-table-tag').map((tag) => tag.text())).toEqual(['p20261228-01'])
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
  expect(api.getStackServiceDeployPreview).toHaveBeenCalledWith('svc-1', expect.any(Object))
  expect(api.stackServiceAction).not.toHaveBeenCalledWith('svc-1', 'deploy', expect.any(Object))
  const deployConfirm = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-deploy-confirm-title"]')
  expect(deployConfirm.text()).toContain('发现 stack - comm-app 当前运行的服务，确认是否更新部署?')
  expect(deployConfirm.text()).toContain('comm-app_be')
  expect(deployConfirm.text()).toContain('comm-app_be.1')
  expect(deployConfirm.text()).toContain('taskbe000001')
  expect(deployConfirm.text()).toContain('node-dev1')
  expect(deployConfirm.text()).toContain('Running 1 minute ago')
  expect(deployConfirm.text()).toContain('暂无实例信息')
  expect(deployConfirm.get('.deploy-confirm-service__image-name').text()).toBe('registry.example.com/app/be:1.0')
  expect(deployConfirm.get('.deploy-confirm-service__image-digest').text()).toBe('@sha256:abcdef0123456789')
  const taskImageCell = deployConfirm.get('.deploy-confirm-table tbody tr td:nth-child(3)')
  expect(taskImageCell.text()).toBe('registry.example.com/app/be:1.0')
  expect(taskImageCell.attributes('title')).toBe('registry.example.com/app/be:1.0@sha256:abcdef0123456789')
  await deployConfirm.findAll('button').find((b) => b.text() === '确认执行')!.trigger('click')
  await flushPromises()
  expect(api.stackServiceAction).toHaveBeenCalledWith('svc-1', 'deploy', expect.any(Object))
})

it('groups Stack services by target server and copies selected services to another cluster', async () => {
  vi.mocked(api.listStackServices).mockResolvedValue([
    record('svc-1', 'comm-app'),
    { ...record('svc-2', 'second-app'), purpose: '第二服务' },
    { ...record('svc-3', 'other-app'), serverId: 's10', purpose: '其他' },
  ])
  vi.mocked(api.copyStackServices).mockResolvedValue({
    items: [
      { ...record('svc-copy-1', 'comm-app'), id: 'svc-copy-1', serverId: 's10' },
      { ...record('svc-copy-2', 'second-app'), id: 'svc-copy-2', serverId: 's10' },
    ],
    created: 2,
    skipped: [],
  })
  const w = view()
  await flushPromises()
  let groupRows = w.findAll('.ss-group-row')
  expect(groupRows).toHaveLength(2)
  expect(groupRows[0]!.get('.ss-group-server').text()).toBe('node-2 (192.0.2.2)')
  expect(groupRows[1]!.get('.ss-group-server').text()).toBe('node-10 (192.0.2.10)')
  expect(w.findAll('.ss-service-row')).toHaveLength(3)
  expect(groupRows[0]!.get('.ss-group-toggle').attributes('aria-expanded')).toBe('true')

  await groupRows[0]!.get('.ss-group-toggle').trigger('click')
  await flushPromises()
  expect(w.findAll('.ss-service-row')).toHaveLength(1)
  expect(w.findAll('.ss-group-row')[0]!.get('.ss-group-toggle').attributes('aria-expanded')).toBe('false')
  await w.findAll('.ss-group-row')[0]!.get('.ss-group-toggle').trigger('click')
  await flushPromises()
  expect(w.findAll('.ss-service-row')).toHaveLength(3)

  await w.findAll('.ss-group-row')[0]!.get('.ss-copy-cluster-btn').trigger('click')
  await flushPromises()
  const dialog = bodyDialog('stack-service-copy-cluster-title')
  expect(dialog.classes()).toContain('modal--wide')
  let checks = dialog.findAll('.copy-cluster-table input[type="checkbox"]')
  expect(checks).toHaveLength(3)
  expect(checks.every((c) => (c.element as HTMLInputElement).checked)).toBe(true)
  await checks[0]!.setValue(false)
  checks = dialog.findAll('.copy-cluster-table input[type="checkbox"]')
  expect(checks.every((c) => !(c.element as HTMLInputElement).checked)).toBe(true)
  await checks[0]!.setValue(true)
  checks = dialog.findAll('.copy-cluster-table input[type="checkbox"]')
  expect(checks.every((c) => (c.element as HTMLInputElement).checked)).toBe(true)

  await dialog.get('.copy-cluster-target-select .app-select__trigger').trigger('click')
  await flushPromises()
  const options = new DOMWrapper(document.body).findAll('.app-select__option')
  expect(options.map((el) => el.text())).toEqual(['node-10 (192.0.2.10)'])
  await options[0]!.trigger('click')
  await flushPromises()
  await dialog.findAll('button').find((b) => b.text() === '确定')!.trigger('click')
  await flushPromises()
  expect(api.copyStackServices).toHaveBeenCalledExactlyOnceWith(
    { sourceServerId: 's2', targetServerId: 's10', ids: ['svc-1', 'svc-2'] },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  expect(w.findAll('.ss-service-row')).toHaveLength(5)
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-copy-cluster-title"]').exists()).toBe(false)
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
  expect(textInputs).toHaveLength(4)
  const topFields = modal.findAll('.ss-top-field')
  expect(topFields).toHaveLength(2)
  expect(topFields[0]!.text()).toContain('Stack 名称')
  expect(topFields[1]!.text()).toContain('Stack 用途')
  await textInputs[0]!.setValue('new-app')
  await textInputs[1]!.setValue('订单处理')
  await textInputs[3]!.setValue('p20261228-01')
  await textarea.setValue('services:/n  app:/n    user: <username>\n    replicas: {{ svc_replicas }}\n')
  expect(modal.findAll('input[type="radio"]')).toHaveLength(6)
  expect(modal.findAll('.deploy-option').map((el) => el.text())).toEqual(expect.arrayContaining(['deploy.sh', 'start.sh/stop.sh', '输入模板', '读取模板', '手动输入', '从项目-应用配置的流水线获取']))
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
      purpose: '订单处理',
      template: 'services:/n  app:/n    user: <username>\n    replicas: {{ svc_replicas }}\n',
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

it('validates manual TAG and saves pipeline application TAG selection', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  let modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  expect(modal.text()).toContain('替换env.sh中 TAG= 后的标签变量')
  expect(modal.findAll('.deploy-option').map((el) => el.text())).toEqual(expect.arrayContaining(['手动输入', '从项目-应用配置的流水线获取']))
  const tagInput = modal.get('.tag-input')
  expect(tagInput.attributes('maxlength')).toBe('12')
  expect(tagInput.attributes('placeholder')).toBe('<char>YYYYMMDD-NN')
  await modal.findAll('input[type="text"]')[0]!.setValue('tag-app')
  await modal.get('textarea').setValue('services:\n  app:\n    replicas: {{ svc_replicas }}\n')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).not.toHaveBeenCalled()
  expect(modal.text()).toContain('请输入标签')
  await tagInput.setValue('bad-tag')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).not.toHaveBeenCalled()
  expect(modal.text()).toContain('标签格式非法，应为 <char>YYYYMMDD-NN（一位字母+年月日+两位数字）')
  await tagInput.setValue('a20261228-01')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({ name: 'tag-app', tagMode: 'manual', tagValue: 'a20261228-01', tagAppId: '', tagAppLabel: '' }),
    expect.any(Object),
  )

  vi.mocked(api.createStackService).mockClear()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('input[type="text"]')[0]!.setValue('pipeline-app')
  await modal.get('textarea').setValue('services:\n  app:\n    replicas: {{ svc_replicas }}\n')
  const pipelineRadio = modal.findAll('label.deploy-option').find((el) => el.text() === '从项目-应用配置的流水线获取')!.get('input')
  await pipelineRadio.setValue(true)
  await flushPromises()
  expect(api.listStackServiceTagApplications).toHaveBeenCalledWith('s2', expect.any(Object))
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).not.toHaveBeenCalled()
  expect(modal.text()).toContain('请选择从项目-应用配置的流水线获取的应用')
  await modal.get('.ss-tag-values .app-select__trigger').trigger('click')
  await flushPromises()
  const option = new DOMWrapper(document.body).findAll('.app-select__option').find((el) => el.text() === 'commuser-gvnr')
  expect(option).toBeTruthy()
  await option!.trigger('click')
  await flushPromises()
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({ name: 'pipeline-app', tagMode: 'pipeline', tagValue: '', tagAppId: 'app-1', tagAppLabel: 'commuser-gvnr' }),
    expect.any(Object),
  )
})

it('supports multi-service independent TAG variables for manual and pipeline modes', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  let modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('input[type="text"]')[0]!.setValue('multi-tag')
  await modal.get('textarea').setValue('services:\n  be:\n    image: reg/buzi/gvnr/be:${TAG1}\n    replicas: {{ svc_replicas }}\n  fe:\n    image: reg/buzi/gvnr/fe:${TAG2}\n')
  await modal.get('.tag-multi-check input').setValue(true)
  await flushPromises()
  let rows = modal.findAll('.ss-tag-value-row')
  expect(rows).toHaveLength(2)
  expect(rows[0]!.text()).toContain('手动输入 ${TAG1}')
  expect(rows[1]!.text()).toContain('手动输入 ${TAG2}')
  // read-template mode still derives variables from the read template content.
  await modal.findAll('label.deploy-option').find((el) => el.text() === '读取模板')!.get('input').setValue(true)
  await flushPromises()
  rows = modal.findAll('.ss-tag-value-row')
  expect(rows[0]!.text()).toContain('手动输入 ${TAG1}')
  const tagInputs = modal.findAll('.ss-tag-value-row .tag-input')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).not.toHaveBeenCalled()
  expect(modal.text()).toContain('请输入标签 ${TAG1}')
  await tagInputs[0]!.setValue('a20261228-01')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).not.toHaveBeenCalled()
  expect(modal.text()).toContain('请输入标签 ${TAG2}')
  await tagInputs[1]!.setValue('b20261228-02')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({
      name: 'multi-tag',
      multiTag: true,
      tagMode: 'manual',
      tagBindings: [
        { name: 'TAG1', value: 'a20261228-01', appId: '', appLabel: '' },
        { name: 'TAG2', value: 'b20261228-02', appId: '', appLabel: '' },
      ],
    }),
    expect.any(Object),
  )

  vi.mocked(api.createStackService).mockClear()
  vi.mocked(api.listStackServiceTagApplications).mockResolvedValue([
    { id: 'app-1', label: 'commuser-gvnr' },
    { id: 'app-2', label: 'commuser-other' },
  ])
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('input[type="text"]')[0]!.setValue('multi-pipeline')
  await modal.get('textarea').setValue('services:\n  be:\n    image: reg/buzi/gvnr/be:${TAG1}\n  fe:\n    image: reg/buzi/gvnr/fe:${TAG2}\n    replicas: {{ svc_replicas }}\n')
  await modal.get('.tag-multi-check input').setValue(true)
  await modal.findAll('label.deploy-option').find((el) => el.text() === '从项目-应用配置的流水线获取')!.get('input').setValue(true)
  await flushPromises()
  expect(api.listStackServiceTagApplications).toHaveBeenCalledWith('s2', expect.any(Object))
  rows = modal.findAll('.ss-tag-value-row')
  expect(rows).toHaveLength(2)
  expect(rows[0]!.text()).toContain('选择 ${TAG1} 对应的应用')
  expect(rows[1]!.text()).toContain('选择 ${TAG2} 对应的应用')
  expect(rows[0]!.findAll('.app-select__trigger')).toHaveLength(1)
  expect(rows[1]!.findAll('.app-select__trigger')).toHaveLength(1)

  const pickApp = async (index: number, label: string) => {
    const current = modal.findAll('.ss-tag-value-row')[index]!
    await current.get('.app-select__trigger').trigger('click')
    await flushPromises()
    const option = new DOMWrapper(document.body).findAll('.app-select__option').find((el) => el.text() === label)
    expect(option).toBeTruthy()
    await option!.trigger('click')
    await flushPromises()
  }
  await pickApp(0, 'commuser-gvnr')
  await pickApp(1, 'commuser-other')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({
      name: 'multi-pipeline',
      multiTag: true,
      tagMode: 'pipeline',
      tagBindings: [
        { name: 'TAG1', value: '', appId: 'app-1', appLabel: 'commuser-gvnr' },
        { name: 'TAG2', value: '', appId: 'app-2', appLabel: 'commuser-other' },
      ],
    }),
    expect.any(Object),
  )
})

it('renders multi-service tags with service name prefix and one tag per line', async () => {
  const base = record('svc-multi', 'multi-tag')
  vi.mocked(api.listStackServices).mockResolvedValueOnce([
    {
      ...base,
      template: 'services:\n  be:\n    image: reg/buzi/gvnr/be:${TAG0}\n    replicas: {{ svc_replicas }}\n  fe:\n    image: reg/buzi/gvnr/fe:${TAG1}\n',
      multiTag: true,
      tagMode: 'manual',
      tagValue: '',
      tagBindings: [
        { name: 'TAG0', value: 'p20261228-01' },
        { name: 'TAG1', value: 'p20261230-01' },
      ],
    },
  ])
  const w = view()
  await flushPromises()
  const tags = w.findAll('.ss-table tbody tr.ss-service-row .ss-table-tag').map((el) => el.text())
  expect(tags).toEqual(['be:p20261228-01', 'fe:p20261230-01'])
})

it('edits and deletes an existing Stack service', async () => {
  const w = view()
  await flushPromises()
  const row = w.get('.ss-table tbody tr.ss-service-row')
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

  await w.get('.ss-table tbody tr.ss-service-row').findAll('button').find((b) => b.text() === '删除')!.trigger('click')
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
  expect(modal.get('.target-row .fetch-nodes-btn').text()).toBe('设定服务部署的实例节点标签')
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
  await modal.get('textarea').setValue('old template content')
  await readBtn.trigger('click')
  await flushPromises()
  const picker = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-picker-title"]')
  expect(picker.findAll('.picker-file').map((el) => el.text())).toEqual(['templates/app.yaml', 'templates/other.yml'])
  await picker.findAll('.picker-file')[0]!.trigger('click')
  await flushPromises()
  expect(deployApi.readDeploymentRepositoryFile).toHaveBeenCalledWith('repo-1', 'templates/app.yaml', expect.any(Object))
  expect((modal.get('textarea').element as HTMLTextAreaElement).value).toBe('services:/n  app:/n    image: nginx:1.25\n')
  expect(modal.get('.template-hint').text()).toContain('/home/commuser/stack/comm/app/compose.yaml')
  expect(modal.get('.template-hint').text()).toContain('deadbeef12345678')
})

it('reads and overwrites the template textarea when reading a template in the edit dialog', async () => {
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValueOnce({
    ref: 'main',
    commit: 'feedface12345678',
    files: [
      { path: 'templates/compose.yaml', name: 'compose.yaml', size: 20 },
      { path: 'env.sh', name: 'env.sh', size: 5 },
    ],
  })
  vi.mocked(deployApi.readDeploymentRepositoryFile).mockResolvedValueOnce({
    ref: 'main',
    path: 'templates/compose.yaml',
    size: 20,
    binary: false,
    truncated: false,
    content: 'services:\n  app:\n    image: nginx:1.27\n',
    commit: 'feedface12345678',
  })
  const w = view()
  await flushPromises()
  await w.findAll('.ss-table tbody tr.ss-service-row button').find((b) => b.text() === '编辑')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  expect((modal.get('textarea').element as HTMLTextAreaElement).value).not.toContain('nginx:1.27')
  await modal.findAll('label.deploy-option').find((el) => el.text() === '读取模板')!.get('input').setValue(true)
  await modal.findAll('button').find((b) => b.text() === '读取')!.trigger('click')
  await flushPromises()
  const picker = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-picker-title"]')
  expect(picker.findAll('.picker-file').map((el) => el.text())).toEqual(['templates/compose.yaml'])
  await picker.findAll('.picker-file')[0]!.trigger('click')
  await flushPromises()
  expect(deployApi.readDeploymentRepositoryFile).toHaveBeenCalledWith('repo-1', 'templates/compose.yaml', expect.any(Object))
  expect((modal.get('textarea').element as HTMLTextAreaElement).value).toBe('services:\n  app:\n    image: nginx:1.27\n')
})

it('filters environment script picker files to env*.sh only', async () => {
  vi.mocked(deployApi.listDeploymentRepositoryFiles).mockResolvedValueOnce({
    ref: 'main',
    commit: 'c1',
    files: [
      { path: 'env.sh', name: 'env.sh', size: 5 },
      { path: 'env-prod.sh', name: 'env-prod.sh', size: 5 },
      { path: 'env.prod.sh', name: 'env.prod.sh', size: 5 },
      { path: 'templates/compose.yaml', name: 'compose.yaml', size: 20 },
      { path: 'templates/other.yml', name: 'other.yml', size: 20 },
      { path: 'scripts/deploy.sh', name: 'deploy.sh', size: 5 },
      { path: 'env.txt', name: 'env.txt', size: 5 },
    ],
  })
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('button').find((b) => b.text() === '指定环境脚本')!.trigger('click')
  await flushPromises()
  const picker = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-picker-title"]')
  expect(picker.findAll('.picker-file').map((el) => el.text())).toEqual([
    'env-prod.sh',
    'env.prod.sh',
    'env.sh',
  ])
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
  const row = w.get('.ss-table tbody tr.ss-service-row')
  await row.findAll('button').find((b) => b.text() === '复制服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  expect(modal.get('.modal-title').text()).toBe('复制Stack服务')
  const nameInput = modal.findAll('input[type="text"]')[0]!
  expect((nameInput.element as HTMLInputElement).value).toBe('comm-app副本')
  expect((modal.findAll('input[type="text"]')[1]!.element as HTMLInputElement).value).toBe('订单服务')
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
      purpose: '订单服务',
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
      { path: 'env/prod/env.sh', name: 'env.sh', size: 12 },
      { path: 'scripts/deploy.sh', name: 'deploy.sh', size: 20 },
    ],
  })
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  expect(modal.findAll('input[type="text"]')).toHaveLength(4)
  await modal.findAll('input[type="text"]')[0]!.setValue('optional-scripts')
  await modal.findAll('input[type="text"]')[3]!.setValue('p20261228-01')
  await modal.get('textarea').setValue('services:/n  app:/n    replicas: {{ svc_replicas }}\n')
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
      { path: 'env/prod/env.sh', name: 'env.sh', size: 12 },
      { path: 'scripts/deploy.sh', name: 'deploy.sh', size: 20 },
    ],
  })
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal2 = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal2.findAll('input[type="text"]')[0]!.setValue('env-only')
  await modal2.findAll('input[type="text"]')[3]!.setValue('p20261228-01')
  await modal2.get('textarea').setValue('services:/n  app:/n    replicas: {{ svc_replicas }}\n')
  const envRow = modal2.findAll('.ss-script-row')
  expect(envRow.find((el) => el.text().includes('脚本包'))).toBeTruthy()
  expect(modal2.findAll('button').some((b) => b.text() === '指定启停脚本')).toBe(true)
  await modal2.findAll('button').find((b) => b.text() === '指定环境脚本')!.trigger('click')
  await flushPromises()
  const picker = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-picker-title"]')
  const labels = picker.findAll('.picker-file')
  expect(labels.map((el) => el.text())).toEqual(['env/prod/env.sh'])
  await labels[0]!.get('input').setValue(true)
  await picker.findAll('button').find((b) => b.text() === '确定')!.trigger('click')
  await flushPromises()
  expect(modal2.findAll('.selected-env-script-tag').map((el) => el.text())).toEqual(['env/prod/env.sh'])
})

it('saves and pushes in one action from the form', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('input[type="text"]')[0]!.setValue('save-push')
  await modal.findAll('input[type="text"]')[3]!.setValue('p20261228-01')
  await modal.get('textarea').setValue('services:/n  app:/n    replicas: {{ svc_replicas }}\n')
  vi.mocked(api.stackServiceAction).mockResolvedValueOnce({ ok: true, output: 'pushed', error: '' })
  await modal.findAll('button').find((b) => b.text() === '保存并下发')!.trigger('click')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledWith(
    expect.objectContaining({ name: 'save-push', template: 'services:/n  app:/n    replicas: {{ svc_replicas }}\n' }),
    expect.any(Object),
  )
  expect(api.stackServiceAction).toHaveBeenCalledWith('svc-new', 'push', expect.any(Object))
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-modal-title"]').exists()).toBe(false)
})

it('opens dynamic scaling dialog, toggles node colors and validates rules before confirming', async () => {
  const w = view()
  await flushPromises()
  const row = w.get('.ss-table tbody tr.ss-service-row')
  const buttons = row.findAll('button').map((b) => b.text())
  expect(buttons[buttons.indexOf('删除') + 1]).toBe('动态扩缩容')
  await row.findAll('button').find((b) => b.text() === '动态扩缩容')!.trigger('click')
  await flushPromises()
  expect(api.getStackServiceScaleInfo).toHaveBeenCalledWith(
    's2',
    'comm-app',
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-scale-title"]')
  expect(modal.get('.modal-title').text()).toContain('动态扩缩容')
  expect((modal.get('#stack-service-scale-replicas').element as HTMLInputElement).value).toBe('2')
  expect(modal.get('.scale-stats').text()).toBe('运行中 2 个 / 期望部署 2 个 / 单节点最多 1 个')
  expect(modal.get('.scale-top-row').find('.scale-stats').exists()).toBe(true)
  expect(modal.get('.scale-top-row').find('.scale-replicas-row .scale-replicas-input').exists()).toBe(true)
  expect(modal.get('.scale-top-row').find('.scale-top-actions [data-action="scale-execute"]').exists()).toBe(true)
  expect(modal.get('.scale-top-row').text()).toContain('设定的副本数')
  expect(modal.get('.scale-top-row').text()).toContain('取消')
  expect(modal.get('.scale-top-row').text()).toContain('执行扩缩容')
  expect(modal.findAll('.scale-service-table thead th').map((th) => th.text())).toEqual([
    'ID', 'NAME', 'MODE', 'REPLICAS', 'IMAGE', 'PORTS',
  ])
  const serviceRow = modal.get('.scale-service-table tbody').text()
  expect(serviceRow).toContain('svc-1abcdefg')
  expect(serviceRow).toContain('comm-app_app')
  expect(serviceRow).toContain('replicated')
  expect(serviceRow).toContain('2/2 (max 1 per node)')
  expect(serviceRow).toContain('registry.example.com/app/app:1.0')
  expect(serviceRow).not.toContain('@sha256')
  expect(serviceRow).toContain('*:8080->80/tcp')

  const node = (id: string) => modal.get(`.scale-node-btn[data-node-id="${id}"]`)
  expect(modal.findAll('.scale-node-btn').map((b) => b.attributes('data-node-id'))).toEqual(['n1', 'n2', 'n3', 'n4', 'n5'])
  expect(modal.findAll('.scale-node-btn').map((b) => b.attributes('data-color'))).toEqual([
    'green', 'red', 'white', 'white', 'blue',
  ])
  expect(modal.findAll('.scale-node-group__title').map((el) => el.text())).toEqual(['node'])
  expect(node('n1').findAll('span').map((el) => el.text())).toEqual(['dev1', 'comm-app'])
  expect(node('n3').findAll('span').map((el) => el.text())).toEqual(['dev3', '—'])
  expect(node('n1').attributes('title')).toBe('10.0.0.1')
  expect(modal.text()).not.toContain('.foo.com')
  await node('n1').trigger('click')
  expect(node('n1').attributes('data-color')).toBe('gray')
  await node('n1').trigger('click')
  expect(node('n1').attributes('data-color')).toBe('green')
  await node('n3').trigger('click')
  expect(node('n3').attributes('data-color')).toBe('blue')
  await node('n3').trigger('click')
  expect(node('n3').attributes('data-color')).toBe('white')
  await node('n5').trigger('click')
  expect(node('n5').attributes('data-color')).toBe('white')
  await node('n5').trigger('click')
  expect(node('n5').attributes('data-color')).toBe('blue')

  const executeBtn = modal.get('[data-action="scale-execute"]')
  const input = modal.get('#stack-service-scale-replicas')
  await executeBtn.trigger('click')
  await flushPromises()
  expect(modal.text()).toContain('无变化，无需执行扩缩容动作')
  await input.setValue('3')
  await executeBtn.trigger('click')
  await flushPromises()
  expect(modal.text()).toContain('增加了设定副本数，但未指定增加的节点')
  await input.setValue('1')
  await executeBtn.trigger('click')
  await flushPromises()
  expect(modal.text()).toContain('减少了设定副本数，但未指定减少的节点')
  expect(api.scaleStackService).not.toHaveBeenCalled()

  await input.setValue('2')
  await node('n1').trigger('click')
  await node('n3').trigger('click')
  await executeBtn.trigger('click')
  await flushPromises()
  expect(modal.text()).toContain('扩容数量超过设定')
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-scale-confirm-title"]').exists()).toBe(false)

  await input.setValue('3')
  await executeBtn.trigger('click')
  await flushPromises()
  const confirmDialog = bodyDialog('stack-service-scale-confirm-title')
  expect(confirmDialog.get('.scale-confirm').text()).toContain('按设定进行服务部署节点的调整')
  expect(confirmDialog.get('.scale-confirm').text()).toContain('减少节点')
  expect(confirmDialog.get('.scale-confirm').text()).toContain('node-dev1')
  expect(confirmDialog.get('.scale-confirm').text()).toContain('增加节点')
  expect(confirmDialog.get('.scale-confirm').text()).toContain('node-dev3')
  expect(api.scaleStackService).not.toHaveBeenCalled()

  await confirmDialog.get('[data-action="scale-confirm"]').trigger('click')
  await flushPromises()
  expect(api.scaleStackService).toHaveBeenCalledExactlyOnceWith(
    's2',
    {
      serviceId: 'svc-1abcdefghijklmnop',
      stackName: 'comm-app',
      targetReplicas: 3,
      addNodeIds: ['n3'],
      removeNodeIds: ['n1'],
    },
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  expect(getServerStackApiServices).toHaveBeenCalledWith('s2', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledWith('s2', expect.any(Object), true)
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-scale-title"]').exists()).toBe(false)
})

it('prompts before temporarily reducing service capacity and includes initial blue node removals', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('.ss-table tbody tr.ss-service-row button').find((b) => b.text() === '动态扩缩容')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-scale-title"]')
  await modal.get('#stack-service-scale-replicas').setValue('4')
  await modal.get('.scale-node-btn[data-node-id="n1"]').trigger('click')
  await modal.get('.scale-node-btn[data-node-id="n5"]').trigger('click')
  await modal.get('[data-action="scale-execute"]').trigger('click')
  await flushPromises()
  const confirm = bodyDialog('stack-service-scale-confirm-title').get('.scale-confirm')
  expect(confirm.text()).toContain('临时缩减服务容量')
  expect(confirm.text()).toContain('node-dev1')
  expect(confirm.text()).toContain('node-dev5')
  await bodyDialog('stack-service-scale-confirm-title').get('[data-action="scale-confirm"]').trigger('click')
  await flushPromises()
  expect(api.scaleStackService).toHaveBeenCalledExactlyOnceWith(
    's2',
    {
      serviceId: 'svc-1abcdefghijklmnop',
      stackName: 'comm-app',
      targetReplicas: 4,
      addNodeIds: [],
      removeNodeIds: ['n1', 'n5'],
    },
    expect.any(Object),
  )
})

it('saves replicas before scaling and pushes compose.yaml after scaling when replicas change', async () => {
  vi.mocked(api.updateStackService).mockResolvedValueOnce({ ...record('svc-1', 'comm-app'), replicas: '3' })
  vi.mocked(api.stackServiceAction).mockResolvedValueOnce({ ok: true, output: 'pushed compose.yaml', error: '' })
  const w = view()
  await flushPromises()
  await w.findAll('.ss-table tbody tr.ss-service-row button').find((b) => b.text() === '动态扩缩容')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-scale-title"]')
  await modal.get('#stack-service-scale-replicas').setValue('3')
  await modal.get('.scale-node-btn[data-node-id="n1"]').trigger('click')
  await modal.get('.scale-node-btn[data-node-id="n3"]').trigger('click')
  await modal.get('[data-action="scale-execute"]').trigger('click')
  await flushPromises()
  expect(bodyDialog('stack-service-scale-confirm-title').get('.scale-confirm').text()).toContain('按设定进行服务部署节点的调整')
  await bodyDialog('stack-service-scale-confirm-title').get('[data-action="scale-confirm"]').trigger('click')
  await flushPromises()

  expect(api.updateStackService).toHaveBeenCalledExactlyOnceWith(
    'svc-1',
    expect.objectContaining({
      name: 'comm-app',
      purpose: '订单服务',
      template: 'services:/n  app:/n    user: <username>\n    replicas: {{ svc_replicas }}\n',
      serverId: 's2',
      scriptPackage: 'deploy.sh',
      deployScript: 'deploy.sh',
      replicas: '3',
      deployRepoId: 'repo-1',
      templateMode: 'input',
      scriptPaths: ['deploy.sh'],
      envScriptPaths: [],
      tagMode: 'manual',
      tagValue: 'p20261228-01',
      tagAppId: '',
      tagAppLabel: '',
      multiTag: false,
      tagBindings: [],
    }),
    expect.objectContaining({ signal: expect.any(AbortSignal) }),
  )
  expect(api.scaleStackService).toHaveBeenCalledExactlyOnceWith(
    's2',
    {
      serviceId: 'svc-1abcdefghijklmnop',
      stackName: 'comm-app',
      targetReplicas: 3,
      addNodeIds: ['n3'],
      removeNodeIds: ['n1'],
    },
    expect.any(Object),
  )
  expect(api.stackServiceAction).toHaveBeenCalledExactlyOnceWith('svc-1', 'push', expect.any(Object))
  const saveOrder = vi.mocked(api.updateStackService).mock.invocationCallOrder[0]!
  const scaleOrder = vi.mocked(api.scaleStackService).mock.invocationCallOrder[0]!
  const pushOrder = vi.mocked(api.stackServiceAction).mock.invocationCallOrder[0]!
  expect(saveOrder).toBeLessThan(scaleOrder)
  expect(scaleOrder).toBeLessThan(pushOrder)
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-scale-title"]').exists()).toBe(false)
})

it('does not save replicas or push compose.yaml when configured replicas are unchanged', async () => {
  vi.mocked(api.listStackServices).mockResolvedValueOnce([{ ...record('svc-1', 'comm-app'), replicas: '2' }])
  const w = view()
  await flushPromises()
  await w.findAll('.ss-table tbody tr.ss-service-row button').find((b) => b.text() === '动态扩缩容')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-scale-title"]')
  await modal.get('.scale-node-btn[data-node-id="n1"]').trigger('click')
  await modal.get('[data-action="scale-execute"]').trigger('click')
  await flushPromises()
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-scale-confirm-title"]').exists()).toBe(true)
  await bodyDialog('stack-service-scale-confirm-title').get('[data-action="scale-confirm"]').trigger('click')
  await flushPromises()
  expect(api.updateStackService).not.toHaveBeenCalled()
  expect(api.stackServiceAction).not.toHaveBeenCalled()
  expect(api.scaleStackService).toHaveBeenCalledExactlyOnceWith(
    's2',
    {
      serviceId: 'svc-1abcdefghijklmnop',
      stackName: 'comm-app',
      targetReplicas: 2,
      addNodeIds: [],
      removeNodeIds: ['n1'],
    },
    expect.any(Object),
  )
})

it('pushes compose.yaml after scaling when runtime replicas change even if configured replicas already match', async () => {
  vi.mocked(api.listStackServices).mockResolvedValueOnce([{ ...record('svc-1', 'comm-app'), replicas: '2' }])
  const info = scaleInfoFixture()
  info.currentReplicas = 1
  info.running = 1
  info.desired = 1
  info.service.replicas = '1/1 (max 1 per node)'
  vi.mocked(api.getStackServiceScaleInfo).mockResolvedValueOnce(info)
  vi.mocked(api.stackServiceAction).mockResolvedValueOnce({ ok: true, output: 'pushed compose.yaml', error: '' })
  const w = view()
  await flushPromises()
  await w.findAll('.ss-table tbody tr.ss-service-row button').find((b) => b.text() === '动态扩缩容')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-scale-title"]')
  expect((modal.get('#stack-service-scale-replicas').element as HTMLInputElement).value).toBe('1')
  await modal.get('#stack-service-scale-replicas').setValue('2')
  await modal.get('.scale-node-btn[data-node-id="n1"]').trigger('click')
  await modal.get('[data-action="scale-execute"]').trigger('click')
  await flushPromises()
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-scale-confirm-title"]').exists()).toBe(true)
  await bodyDialog('stack-service-scale-confirm-title').get('[data-action="scale-confirm"]').trigger('click')
  await flushPromises()
  expect(api.updateStackService).not.toHaveBeenCalled()
  expect(api.scaleStackService).toHaveBeenCalledExactlyOnceWith(
    's2',
    {
      serviceId: 'svc-1abcdefghijklmnop',
      stackName: 'comm-app',
      targetReplicas: 2,
      addNodeIds: [],
      removeNodeIds: ['n1'],
    },
    expect.any(Object),
  )
  expect(api.stackServiceAction).toHaveBeenCalledExactlyOnceWith('svc-1', 'push', expect.any(Object))
})

it('requires the {{ svc_replicas }} placeholder when creating a Stack service', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('button').find((b) => b.text() === '新增Stack服务')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.findAll('input[type="text"]')[0]!.setValue('no-placeholder')
  await modal.findAll('input[type="text"]')[3]!.setValue('p20261228-01')
  await modal.get('textarea').setValue('services:/n  app:/n    replicas: 1\n')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).not.toHaveBeenCalled()
  expect(modal.text()).toContain('模板中未包含 {{ svc_replicas }}，副本数配置将无法生效')

  await modal.get('textarea').setValue('services:/n  app:/n    replicas: {{ svc_replicas }}\n')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createStackService).toHaveBeenCalledOnce()
})

it('requires the {{ svc_replicas }} placeholder when editing a Stack service', async () => {
  vi.mocked(api.listStackServices).mockResolvedValueOnce([
    { ...record('svc-1', 'comm-app'), template: 'services:/n  app:/n    replicas: 1\n' },
  ])
  const w = view()
  await flushPromises()
  await w.findAll('.ss-table tbody tr.ss-service-row button').find((b) => b.text() === '编辑')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-modal-title"]')
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.updateStackService).not.toHaveBeenCalled()
  expect(modal.text()).toContain('模板中未包含 {{ svc_replicas }}，副本数配置将无法生效')
})

it('refreshes dynamic scaling service and node information from the dialog header', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('.ss-table tbody tr.ss-service-row button').find((b) => b.text() === '动态扩缩容')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-scale-title"]')
  const refreshButton = modal.get('.scale-modal-head [data-action="scale-refresh"]')
  expect(refreshButton.text()).toBe('刷新')
  expect(modal.get('.scale-modal-head').text()).toContain('动态扩缩容 comm-app')

  const updated = scaleInfoFixture()
  updated.currentReplicas = 3
  updated.running = 3
  updated.desired = 3
  updated.service.replicas = '3/3 (max 1 per node)'
  vi.mocked(api.getStackServiceScaleInfo).mockResolvedValueOnce(updated)
  await refreshButton.trigger('click')
  await flushPromises()
  expect(api.getStackServiceScaleInfo).toHaveBeenCalledTimes(2)
  expect((modal.get('#stack-service-scale-replicas').element as HTMLInputElement).value).toBe('3')
  expect(modal.get('.scale-stats').text()).toBe('运行中 3 个 / 期望部署 3 个 / 单节点最多 1 个')
  expect(modal.findAll('.scale-node-btn')).toHaveLength(5)
})

it('shows close button to the right of refresh in dynamic scaling dialog header', async () => {
  const w = view()
  await flushPromises()
  await w.findAll('.ss-table tbody tr.ss-service-row button').find((b) => b.text() === '动态扩缩容')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="stack-service-scale-title"]')
  const headerButtons = modal.get('.scale-modal-actions').findAll('button')
  expect(headerButtons.map((b) => b.text())).toEqual(['刷新', '×'])
  expect(headerButtons[1]!.classes()).toContain('scale-close-btn')
  expect(headerButtons[1]!.attributes('aria-label')).toBe('关闭')
  await headerButtons[1]!.trigger('click')
  await flushPromises()
  expect(new DOMWrapper(document.body).find('[aria-labelledby="stack-service-scale-title"]').exists()).toBe(false)
})

it('refreshes the deployed stack node every 2 seconds up to 60 times and restarts counting for another stack on the same node', async () => {
  vi.useFakeTimers()
  vi.mocked(api.listStackServices).mockResolvedValue([
    record('svc-1', 'comm-app'),
    record('svc-2', 'other-app'),
  ])
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's2', serverIp: '192.0.2.2', collectedAt: '', nodes: [],
  })
  const w = view()
  await flushPromises()

  async function deployRow(index: number): Promise<void> {
    const row = w.findAll('.ss-table tbody tr.ss-service-row')[index]!
    await row.findAll('button').find((b) => b.text() === '部署服务')!.trigger('click')
    await flushPromises()
    const dialog = bodyDialog('stack-service-deploy-confirm-title')
    await dialog.findAll('button').find((b) => b.text() === '确认执行')!.trigger('click')
    await flushPromises()
  }

  await deployRow(0)
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  await vi.advanceTimersByTimeAsync(2000)
  await flushPromises()
  await vi.advanceTimersByTimeAsync(2000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(2)
  expect(getServerStackApiNodes).toHaveBeenCalledTimes(2)

  await deployRow(1)
  await flushPromises()
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  for (let i = 0; i < 60; i++) {
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
  }
  expect(getServerStackApiServices).toHaveBeenCalledTimes(60)
  expect(getServerStackApiServices).toHaveBeenLastCalledWith('s2', expect.any(Object), true)
  expect(getServerStackApiNodes).toHaveBeenCalledTimes(60)
  expect(getServerStackApiNodes).toHaveBeenLastCalledWith('s2', expect.any(Object), true)
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(60)
  expect(getServerStackApiNodes).toHaveBeenCalledTimes(60)
})

it('stops deploy refresh polling when leaving the Stack services page', async () => {
  vi.useFakeTimers()
  vi.mocked(getServerStackApiNodes).mockResolvedValue({
    serverId: 's2', serverIp: '192.0.2.2', collectedAt: '', nodes: [],
  })
  const w = view()
  await flushPromises()
  const row = w.get('.ss-table tbody tr.ss-service-row')
  await row.findAll('button').find((b) => b.text() === '部署服务')!.trigger('click')
  await flushPromises()
  const dialog = bodyDialog('stack-service-deploy-confirm-title')
  await dialog.findAll('button').find((b) => b.text() === '确认执行')!.trigger('click')
  await flushPromises()
  await vi.advanceTimersByTimeAsync(2000)
  await flushPromises()
  expect(getServerStackApiServices).toHaveBeenCalledTimes(1)

  w.unmount()
  vi.mocked(getServerStackApiServices).mockClear()
  vi.mocked(getServerStackApiNodes).mockClear()
  await vi.advanceTimersByTimeAsync(10000)
  await flushPromises()
  expect(getServerStackApiServices).not.toHaveBeenCalled()
  expect(getServerStackApiNodes).not.toHaveBeenCalled()
})
