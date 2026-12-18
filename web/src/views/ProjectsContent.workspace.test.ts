import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, disposePinia, setActivePinia, type Pinia } from 'pinia'
import { reactive } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { listWorkspaceApplications, type WorkspaceApplication } from '../api/workspace'
import { listCredentials } from '../api/credentials'
import { useSessionStore } from '../stores/session'
import ProjectsContent from './ProjectsContent.vue'

const nav = vi.hoisted(() => ({ push: vi.fn(), replace: vi.fn() }))
const route = reactive<{ query: Record<string, string> }>({ query: {} })
vi.mock('vue-router', () => ({ useRouter: () => nav, useRoute: () => route }))
vi.mock('../api/workspace', () => ({ listWorkspaceApplications: vi.fn(), createWorkspaceApplication: vi.fn() }))
vi.mock('../api/projects', () => ({ listProjects: vi.fn(), createProject: vi.fn(), updateProject: vi.fn(), deleteProject: vi.fn(), testClone: vi.fn() }))
vi.mock('../api/credentials', () => ({ listCredentials: vi.fn(), createCredential: vi.fn() }))
vi.mock('../api/runs', () => ({ triggerManual: vi.fn() }))
vi.mock('../api/refs', () => ({ listRefs: vi.fn(), listCommits: vi.fn() }))
vi.mock('../api/parameters', () => ({ getParameters: vi.fn(), validateParamValues: () => null }))

const base: WorkspaceApplication = {
  id: 'app-1', name: 'Billing', repoUrl: 'https://git.example/billing', defaultBranch: 'main',
  credentialId: '', credentialName: '', pacEnabled: false, prStatusEnabled: false,
  lastRunStatus: null, targetServers: [], createdAt: 'now', updatedAt: 'now', assignmentRevision: 1,
}
const productAssigned: WorkspaceApplication = {
  ...base, id: 'app-1', name: 'Billing', productId: 'prod-1', businessProjectId: 'business-1',
}
const businessAssigned: WorkspaceApplication = {
  ...base, id: 'app-2', name: 'Ops tool', businessProjectId: 'business-2',
}
const unassigned: WorkspaceApplication = { ...base, id: 'app-3', name: 'Draft' }

let pinia: Pinia
let wrapper: VueWrapper | undefined

function cardFor(view: VueWrapper, name: string) {
  return view.findAll('.project-card').find(card => card.text().includes(name))!
}

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  route.query = {}
  pinia = createPinia()
  setActivePinia(pinia)
  useSessionStore().setUser({ username: 'admin', multiTenant: false })
  vi.mocked(listCredentials).mockResolvedValue([])
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  disposePinia(pinia)
})

describe('workspace application list', () => {
  it('reports application and project counts separately and names business-project owners', async () => {
    vi.mocked(listWorkspaceApplications).mockResolvedValue({
      items: [productAssigned, businessAssigned, unassigned], page: 1, pageSize: 24, total: 7,
    })
    wrapper = mount(ProjectsContent, {
      props: {
        workspace: {
          kind: 'all', label: 'All applications',
          productNames: { 'prod-1': 'Portal' },
          businessProjectNames: { 'business-1': 'Operations', 'business-2': 'Ops projects' },
        },
      },
      global: {
        stubs: {
          Teleport: true, RouterLink: { props: ['to'], template: '<a><slot /></a>' },
          RunParamsEditor: true, TypedRunParams: true, CredentialSelect: true,
        },
      },
    })
    await flushPromises()
    expect(wrapper.get('.result-count').text()).toContain('7 个应用')
    expect(wrapper.get('.result-count').text()).not.toContain('个项目')
    const productCard = cardFor(wrapper, 'Billing')
    expect(productCard.text()).not.toContain('目标服务器')
    expect(productCard.text()).not.toContain('生产部署')
    expect(productCard.text()).toContain('所属产品')
    expect(productCard.get('.card-meta-row .workspace-card-link').text()).toBe('Portal')
    expect(productCard.get('.card-meta-row .workspace-card-link').element.tagName).toBe('BUTTON')
    const businessCard = cardFor(wrapper, 'Ops tool')
    expect(businessCard.get('.card-meta-row .workspace-card-link').text()).toBe('Ops projects')
    expect(businessCard.get('.card-meta-row .workspace-card-link').element.tagName).toBe('SPAN')
    expect(cardFor(wrapper, 'Draft').text()).toContain('未归类')
  })
})
