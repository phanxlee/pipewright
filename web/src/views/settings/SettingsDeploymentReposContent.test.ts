import { flushPromises, mount, DOMWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { beforeEach, expect, it, vi } from 'vitest'
import SettingsDeploymentReposContent from './SettingsDeploymentReposContent.vue'
import zhDeploymentRepos from '../../i18n/locales/zh-CN/deploymentRepos'
import * as api from '../../api/deploymentRepos'
import * as credentialsApi from '../../api/credentials'
import { testClone } from '../../api/projects'
import { useSessionStore } from '../../stores/session'
import { usePermissionStore } from '../../stores/permissions'

vi.mock('../../api/deploymentRepos', () => ({
  listDeploymentRepositories: vi.fn(),
  createDeploymentRepository: vi.fn(),
  updateDeploymentRepository: vi.fn(),
  deleteDeploymentRepository: vi.fn(),
}))
vi.mock('../../api/credentials', () => ({ listCredentials: vi.fn() }))
vi.mock('../../api/projects', () => ({ testClone: vi.fn() }))
vi.mock('../../composables/useToast', () => ({
  useToast: () => ({ success: vi.fn(), error: vi.fn(), warn: vi.fn(), info: vi.fn() }),
}))

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  useSessionStore().setUser({ username: 'admin', userId: 'u', multiTenant: false })
  usePermissionStore().setTeam('team-a')
  vi.mocked(api.listDeploymentRepositories).mockResolvedValue([])
  vi.mocked(credentialsApi.listCredentials).mockResolvedValue([
    { id: 'cred-1', name: 'Git 令牌', type: 'git_token', scope: '', username: '', maskedValue: '***', lastUsedAt: null, createdAt: '' },
  ])
  vi.mocked(testClone).mockResolvedValue({ ok: true, defaultBranch: 'main' })
  vi.mocked(api.createDeploymentRepository).mockResolvedValue({
    id: 'repo-1', name: 'ops-repo', repoUrl: 'https://example.com/ops.git', defaultBranch: 'main',
    credentialId: 'cred-1', credentialName: 'Git 令牌', appUser: 'commuser', createdAt: '', updatedAt: '',
  })
})

function view() {
  return mount(SettingsDeploymentReposContent, {
    global: {
      plugins: [
        createI18n({
          legacy: false,
          locale: 'zh',
          messages: { zh: { deploymentRepos: zhDeploymentRepos } },
          missingWarn: false,
          fallbackWarn: false,
        }),
      ],
    },
  })
}

it('creates a deployment repository with app user and vault credential', async () => {
  const w = view()
  await flushPromises()
  expect(w.text()).toContain('部署仓库')
  await w.findAll('button').find((b) => b.text() === '新建仓库')!.trigger('click')
  await flushPromises()
  const modal = new DOMWrapper(document.body).get('[aria-labelledby="deployment-repo-modal-title"]')
  expect(modal.text()).toContain('新建仓库')
  expect(modal.text()).toContain('仓库名称')
  expect(modal.text()).toContain('应用用户')
  const inputs = modal.findAll('input.field-input')
  await inputs[0]!.setValue('ops-repo')
  await inputs[1]!.setValue('https://example.com/ops.git')
  await modal.get('.credential-select__trigger').trigger('click')
  await modal.get('.credential-select__option').trigger('click')
  await inputs[2]!.setValue('commuser')
  await inputs[3]!.setValue('main')
  expect(modal.get('.test-row .skip-tls-check').text()).toContain('忽略证书错误')
  await modal.get('.test-row .skip-tls-check input').setValue(true)
  await modal.findAll('button').find((b) => b.text() === '测试连接')!.trigger('click')
  await flushPromises()
  expect(testClone).toHaveBeenCalledWith(
    expect.objectContaining({ repoUrl: 'https://example.com/ops.git', credentialId: 'cred-1', insecureSkipTls: true }),
    expect.any(Object),
  )
  await modal.get('form').trigger('submit')
  await flushPromises()
  expect(api.createDeploymentRepository).toHaveBeenCalledWith(
    expect.objectContaining({
      name: 'ops-repo', repoUrl: 'https://example.com/ops.git', credentialId: 'cred-1', appUser: 'commuser', defaultBranch: 'main', insecureSkipTls: true,
    }),
    expect.objectContaining({ throwOnUnauthorized: true }),
  )
  expect(w.text()).toContain('ops-repo')
  expect(w.text()).toContain('commuser')
})
