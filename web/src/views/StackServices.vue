<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useSessionStore } from '../stores/session'
import { usePermissionStore } from '../stores/permissions'
import { HttpError, type HttpOptions } from '../api/http'
import { listServers, type Server } from '../api/servers'
import {
  createStackService,
  copyStackServices,
  deleteStackService,
  getStackServiceDeployPreview,
  getStackServiceScaleInfo,
  listStackServiceTagApplications,
  listStackServices,
  scaleStackService,
  stackServiceAction,
  updateStackNodeLabels,
  updateStackService,
  type StackServiceActionKind,
  type StackServiceDeployScript,
  type StackServiceInput,
  type StackServiceRecord,
  type StackServiceScaleInfo,
  type StackServiceScaleNode,
  type StackServiceTagApplication,
  type StackServiceTagBinding,
  type StackServiceTagMode,
  type StackServiceTemplateMode,
} from '../api/stackServices'
import {
  listDeploymentRepositories,
  listDeploymentRepositoryFiles,
  readDeploymentRepositoryFile,
  type DeploymentRepository,
  type DeploymentRepositoryFile,
} from '../api/deploymentRepos'
import { useToast } from '../composables/useToast'
import { useStackNodeRefreshPolling } from '../composables/useStackNodeRefreshPolling'
import AppSelect from '../components/ui/AppSelect.vue'
import { getServerStackApiNodes, getServerStackApiServices } from '../api/containers'
import type { DockerStackNode, DockerStackService } from '../api/containers'
import SkeletonBlock from '../components/ui/SkeletonBlock.vue'
import { compareHostnames, nodeHostnameParts, shortHostname } from '../utils/hostnameSort'

const { t } = useI18n()
const session = useSessionStore()
const permissions = usePermissionStore()
const toast = useToast()
const stackNodeRefresh = useStackNodeRefreshPolling()

let generation = 0
let requestSequence = 0
let controller = new AbortController()

function requestOptions(): HttpOptions {
  const team = permissions.activeTeam
  return {
    signal: controller.signal,
    headers: session.user?.multiTenant ? { 'X-Pipewright-Team': team } : undefined,
    throwOnUnauthorized: true,
  }
}

const services = ref<StackServiceRecord[]>([])
const servers = ref<Server[]>([])
const deployRepos = ref<DeploymentRepository[]>([])
const loadState = ref<'loading' | 'idle' | 'error'>('loading')
const loadError = ref('')

const stackServers = computed(() =>
  servers.value
    .filter((s) => s.type === 'stack')
    .slice()
    .sort((a, b) => {
      const byHost = compareHostnames(a.name || a.host, b.name || b.host)
      if (byHost !== 0) return byHost
      return a.host < b.host ? -1 : a.host > b.host ? 1 : 0
    }),
)

const serverOptions = computed(() =>
  stackServers.value.map((s) => ({
    value: s.id,
    label: s.name ? `${s.name} (${s.host})` : s.host,
  })),
)

const serverLabelMap = computed(() => {
  const map = new Map<string, string>()
  for (const s of servers.value) {
    map.set(s.id, s.name ? `${s.name} (${s.host})` : s.host)
  }
  return map
})

function serverLabel(serverId: string): string {
  return serverLabelMap.value.get(serverId) ?? serverId
}

interface StackServiceServerGroup {
  serverId: string
  services: StackServiceRecord[]
}

const collapsedServiceGroups = ref<Set<string>>(new Set())
const serviceServerGroups = computed<StackServiceServerGroup[]>(() => {
  const byServer = new Map<string, StackServiceRecord[]>()
  for (const item of services.value) {
    const bucket = byServer.get(item.serverId)
    if (bucket) bucket.push(item)
    else byServer.set(item.serverId, [item])
  }
  const groups: StackServiceServerGroup[] = []
  const seen = new Set<string>()
  for (const server of stackServers.value) {
    const list = byServer.get(server.id)
    if (!list || list.length === 0) continue
    groups.push({ serverId: server.id, services: list.slice() })
    seen.add(server.id)
  }
  const remaining = Array.from(byServer.keys())
    .filter((id) => !seen.has(id))
    .sort((a, b) => serverLabel(a).localeCompare(serverLabel(b)))
  for (const serverId of remaining) {
    const list = byServer.get(serverId)
    if (list && list.length > 0) groups.push({ serverId, services: list.slice() })
  }
  return groups
})

function isServiceGroupCollapsed(serverId: string): boolean {
  return collapsedServiceGroups.value.has(serverId)
}

function toggleServiceGroup(serverId: string): void {
  const next = new Set(collapsedServiceGroups.value)
  if (next.has(serverId)) next.delete(serverId)
  else next.add(serverId)
  collapsedServiceGroups.value = next
}


function errorDetail(err: unknown, fallback: string): string {
  if (err instanceof HttpError) {
    if (err.status === 0) return t('stackServices.errLoad')
    return err.apiError?.message ?? fallback
  }
  return fallback
}

async function load(): Promise<void> {
  if (!session.user || session.isNetworkError) return
  const current = ++requestSequence
  const identity = generation
  const opts = requestOptions()
  loadState.value = 'loading'
  loadError.value = ''
  try {
    const [items, srvs, repos] = await Promise.all([
      listStackServices(opts),
      listServers(opts),
      listDeploymentRepositories(opts).catch(() => [] as DeploymentRepository[]),
    ])
    if (current !== requestSequence || identity !== generation) return
    services.value = items
    servers.value = srvs
    deployRepos.value = repos
    loadState.value = 'idle'
  } catch (err) {
    if (current !== requestSequence || identity !== generation) return
    loadState.value = 'error'
    loadError.value = errorDetail(err, t('stackServices.errLoad'))
  }
}

watch(
  [() => session.user, () => session.isNetworkError, () => permissions.activeTeam],
  () => {
    controller.abort()
    controller = new AbortController()
    generation++
    requestSequence++
    stackNodeRefresh.clearAll()
    services.value = []
    servers.value = []
    deployRepos.value = []
    modalOpen.value = false
    deleteOpen.value = false
    deployConfirmOpen.value = false
    deployConfirmTarget.value = null
    deployConfirmServices.value = []
    deployConfirmBusy.value = false
    scaleOpen.value = false
    scaleBusy.value = false
    scaleLoading.value = false
    scaleTarget.value = null
    scaleInfo.value = null
    scaleNodes.value = []
    scaleConfirm.value = null
    scaleMessage.value = ''
    scaleError.value = ''
    copyClusterOpen.value = false
    copyClusterSourceServerId.value = ''
    copyClusterTargetServerId.value = ''
    copyClusterSelectedIds.value = []
    copyClusterBusy.value = false
    copyClusterError.value = ''
    collapsedServiceGroups.value = new Set()
    tagApplications.value = []
    tagApplicationsServerId = ''
    tagApplicationsError.value = ''
    tagApplicationsLoading.value = false
    tagApplicationsRequestSequence++
    if (session.user && !session.isNetworkError) void load()
    else loadState.value = 'idle'
  },
  { flush: 'sync' },
)

onMounted(() => {
  void load()
})

onBeforeUnmount(() => {
  controller.abort()
  stackNodeRefresh.clearAll()
  generation++
  requestSequence++
})

// ─── copy services to another cluster ───────────────────────────────────────

const copyClusterOpen = ref(false)
const copyClusterSourceServerId = ref('')
const copyClusterTargetServerId = ref('')
const copyClusterSelectedIds = ref<string[]>([])
const copyClusterBusy = ref(false)
const copyClusterError = ref('')
const copyClusterSourceServices = computed(() =>
  services.value.filter((item) => item.serverId === copyClusterSourceServerId.value),
)
const copyClusterTargetOptions = computed(() =>
  serverOptions.value.filter((option) => option.value !== copyClusterSourceServerId.value),
)
const copyClusterAllSelected = computed(() => {
  const list = copyClusterSourceServices.value
  return list.length > 0 && list.every((item) => copyClusterSelectedIds.value.includes(item.id))
})
const copyClusterSomeSelected = computed(() => {
  const list = copyClusterSourceServices.value
  const selectedCount = list.filter((item) => copyClusterSelectedIds.value.includes(item.id)).length
  return selectedCount > 0 && selectedCount < list.length
})

function openCopyClusterDialog(group: StackServiceServerGroup): void {
  copyClusterSourceServerId.value = group.serverId
  copyClusterTargetServerId.value = ''
  copyClusterSelectedIds.value = group.services.map((item) => item.id)
  copyClusterError.value = ''
  copyClusterBusy.value = false
  copyClusterOpen.value = true
}

function closeCopyClusterDialog(): void {
  if (copyClusterBusy.value) return
  copyClusterOpen.value = false
  copyClusterSourceServerId.value = ''
  copyClusterTargetServerId.value = ''
  copyClusterSelectedIds.value = []
  copyClusterError.value = ''
}

function toggleCopyClusterAll(event: Event): void {
  const checked = (event.target as HTMLInputElement).checked
  copyClusterSelectedIds.value = checked
    ? copyClusterSourceServices.value.map((item) => item.id)
    : []
}

function toggleCopyClusterService(id: string, event: Event): void {
  const checked = (event.target as HTMLInputElement).checked
  const set = new Set(copyClusterSelectedIds.value)
  if (checked) set.add(id)
  else set.delete(id)
  copyClusterSelectedIds.value = Array.from(set)
}

async function confirmCopyCluster(): Promise<void> {
  if (copyClusterBusy.value) return
  const sourceServerId = copyClusterSourceServerId.value
  const targetServerId = copyClusterTargetServerId.value
  const ids = copyClusterSelectedIds.value.slice()
  if (!sourceServerId || !targetServerId || ids.length === 0) return
  const identity = generation
  copyClusterBusy.value = true
  copyClusterError.value = ''
  try {
    const result = await copyStackServices(
      { sourceServerId, targetServerId, ids },
      requestOptions(),
    )
    if (identity !== generation) return
    if (result.items?.length) {
      services.value = [...services.value, ...result.items].sort((a, b) => a.name.localeCompare(b.name))
    }
    const skipped = result.skipped ?? []
    const detail = skipped.length
      ? t('stackServices.copyToClusterSkipped', { names: skipped.join(', ') })
      : serverLabel(targetServerId)
    toast.success(t('stackServices.copyToClusterDone'), { detail })
    copyClusterBusy.value = false
    closeCopyClusterDialog()
  } catch (err) {
    if (identity !== generation) return
    copyClusterError.value = errorDetail(err, t('stackServices.errCopyToCluster'))
  } finally {
    if (identity === generation) copyClusterBusy.value = false
  }
}

// ─── create / edit modal ────────────────────────────────────────────────────

const deployScriptOptions: Array<{ value: StackServiceDeployScript; label: string }> = [
  { value: 'deploy.sh', label: 'deploy.sh' },
  { value: 'start.sh/stop.sh', label: 'start.sh/stop.sh' },
]

const modalOpen = ref(false)
const modalMode = ref<'add' | 'edit' | 'copy'>('add')
const editingId = ref('')
const formBanner = ref('')
const saving = ref(false)
const form = ref({
  name: '',
  purpose: '',
  template: '',
  serverId: '',
  deployScript: 'deploy.sh' as StackServiceDeployScript,
  replicas: '1',
  deployRepoId: '',
  templateMode: 'input' as StackServiceTemplateMode,
  templatePath: '',
  templateCommit: '',
  scriptPaths: [] as string[],
  envScriptPaths: [] as string[],
  tagMode: 'manual' as StackServiceTagMode,
  tagValue: '',
  tagAppId: '',
  tagAppLabel: '',
  multiTag: false,
  tagBindings: [] as StackServiceTagBinding[],
})
const formErrors = ref({
  name: '',
  template: '',
  serverId: '',
  scriptPaths: '',
  envScriptPaths: '',
  replicas: '',
  tagValue: '',
  tagAppId: '',
  tagBindings: '',
})
const templateTagVariables = computed(() => {
  const vars: string[] = []
  const seen = new Set<string>()
  const re = /\$\{TAG(\d+)\}/g
  let match: RegExpExecArray | null
  while ((match = re.exec(form.value.template))) {
    const name = `TAG${match[1]}`
    if (!seen.has(name)) {
      seen.add(name)
      vars.push(name)
    }
  }
  return vars
})

function syncMultiTagBindings(): void {
  const current = form.value.tagBindings
  const byName = new Map(current.map((item) => [item.name, item]))
  const next = templateTagVariables.value.map((name) => {
    const existing = byName.get(name)
    return existing ? { ...existing, name } : { name, value: '', appId: '', appLabel: '' }
  })
  const same =
    next.length === current.length &&
    next.every((item, index) => {
      const old = current[index]
      return old && old.name === item.name && old.value === item.value && old.appId === item.appId && old.appLabel === item.appLabel
    })
  if (!same) form.value.tagBindings = next
}

function tagBindingVar(name: string): string {
  return '$' + '{' + name + '}'
}

// 从 compose 模板中建立 `${TAG<n>}` -> compose service 名称映射(用于列表“标签”列展示)。
function composeServiceTagMap(template: string): Record<string, string> {
  const map: Record<string, string> = {}
  const lines = (template || '').replace(/\r\n?/g, '\n').split('\n')
  let inServices = false
  let serviceIndent = -1
  let currentService = ''
  for (const raw of lines) {
    const trimmed = raw.trim()
    if (!trimmed || trimmed.startsWith('#')) continue
    const indent = raw.length - raw.trimStart().length
    if (!inServices) {
      if (indent === 0 && /^services\s*:\s*(#.*)?$/.test(trimmed)) inServices = true
      continue
    }
    if (indent === 0) break
    if (serviceIndent < 0) serviceIndent = indent
    if (indent === serviceIndent && /^[A-Za-z0-9_.-]+\s*:\s*(#.*)?$/.test(trimmed)) {
      currentService = trimmed.replace(/\s*:\s*(#.*)?$/, '')
      continue
    }
    if (!currentService) continue
    const re = /\$\{TAG(\d+)\}/g
    let match: RegExpExecArray | null
    while ((match = re.exec(trimmed))) {
      const name = `TAG${match[1]}`
      if (!map[name]) map[name] = currentService
    }
  }
  return map
}

function stackServiceTagLines(item: StackServiceRecord): Array<{ key: string; text: string }> {
  if (item.multiTag) {
    const serviceMap = composeServiceTagMap(item.template)
    return (item.tagBindings ?? []).map((binding, index) => {
      const service = serviceMap[binding.name] ?? binding.name
      const value = binding.value || binding.appLabel || ''
      return { key: `${binding.name}-${index}`, text: `${service}:${value || '—'}` }
    })
  }
  const value = item.tagMode === 'manual'
    ? (item.tagValue ?? '')
    : item.tagMode === 'pipeline'
      ? (item.tagAppLabel || item.tagAppId || '')
      : ''
  return value ? [{ key: 'TAG', text: value }] : []
}

function multiTagAppOptions(binding: StackServiceTagBinding) {
  const options = tagApplications.value.map((item) => ({ value: item.id, label: item.label }))
  if (binding.appId && !options.some((item) => item.value === binding.appId)) {
    options.unshift({ value: binding.appId, label: binding.appLabel || binding.appId })
  }
  return options
}

function onMultiTagChanged(): void {
  formErrors.value.tagBindings = ''
  if (form.value.multiTag) {
    syncMultiTagBindings()
    if (form.value.tagMode === 'pipeline') void loadTagApplications()
  }
}

function updateBindingValue(name: string, event: Event): void {
  const value = (event.target as HTMLInputElement).value
  const binding = form.value.tagBindings.find((item) => item.name === name)
  if (binding) binding.value = value
  formErrors.value.tagBindings = ''
}

function updateBindingApp(name: string, appId: string): void {
  const binding = form.value.tagBindings.find((item) => item.name === name)
  if (!binding) return
  const option = tagApplications.value.find((item) => item.id === appId)
  binding.appId = appId
  binding.appLabel = option?.label ?? ''
  formErrors.value.tagBindings = ''
}

watch(templateTagVariables, () => {
  if (form.value.multiTag) syncMultiTagBindings()
})
const tagApplications = ref<StackServiceTagApplication[]>([])
const tagApplicationsLoading = ref(false)
const tagApplicationsError = ref('')
let tagApplicationsServerId = ''
let tagApplicationsRequestSequence = 0
const tagAppOptions = computed(() => {
  const options = tagApplications.value.map((item) => ({ value: item.id, label: item.label }))
  if (form.value.tagAppId && !options.some((item) => item.value === form.value.tagAppId)) {
    options.unshift({ value: form.value.tagAppId, label: form.value.tagAppLabel || form.value.tagAppId })
  }
  return options
})

function validManualTag(value: string): boolean {
  if (!/^[A-Za-z]\d{8}-\d{2}$/.test(value)) return false
  const year = Number(value.slice(1, 5))
  const month = Number(value.slice(5, 7))
  const day = Number(value.slice(7, 9))
  const date = new Date(Date.UTC(year, month - 1, day))
  return date.getUTCFullYear() === year && date.getUTCMonth() === month - 1 && date.getUTCDate() === day
}

async function loadTagApplications(force = false): Promise<void> {
  const serverId = form.value.serverId
  tagApplicationsError.value = ''
  if (!serverId) {
    tagApplications.value = []
    tagApplicationsLoading.value = false
    return
  }
  if (!force && tagApplicationsServerId === serverId && !tagApplicationsError.value) return
  const seq = ++tagApplicationsRequestSequence
  const identity = generation
  tagApplicationsServerId = serverId
  tagApplicationsLoading.value = true
  try {
    const items = await listStackServiceTagApplications(serverId, requestOptions())
    if (seq !== tagApplicationsRequestSequence || identity !== generation) return
    tagApplications.value = items ?? []
  } catch (err) {
    if (seq !== tagApplicationsRequestSequence || identity !== generation) return
    tagApplicationsServerId = ''
    tagApplicationsError.value = errorDetail(err, t('stackServices.errLoad'))
  } finally {
    if (seq === tagApplicationsRequestSequence && identity === generation) tagApplicationsLoading.value = false
  }
}

function onTagModeChanged(): void {
  formErrors.value.tagValue = ''
  formErrors.value.tagAppId = ''
  formErrors.value.tagBindings = ''
  if (form.value.tagMode === 'pipeline') void loadTagApplications()
  if (form.value.multiTag) syncMultiTagBindings()
}
const deployRepoOptions = computed(() =>
  deployRepos.value.map((repo) => ({
    value: repo.id,
    label: `${repo.name} (${repo.appUser})`,
  })),
)
const templateHint = computed(() => {
  const selected = servers.value.find((s) => s.id === form.value.serverId)
  const node = selected ? serverLabel(selected.id) : '<docker swarm node>'
  const username = selected?.appUser || '<username>'
  const rawName = form.value.name.trim()
  const stackPath = rawName ? rawName.replace(/-/g, '/') : '<stack path>'
  return `模板实例化成 ${node} 节点的 /home/${username}/stack/${stackPath}/compose.yaml`
})

function fileBaseName(path: string): string {
  const parts = (path || '').split('/')
  return parts[parts.length - 1] || path
}

function normalizeRepoRelativePath(raw: string): string {
  return (raw || '').replace(/\\/g, '/').replace(/^\.?\/+/, '')
}

function isSelectableScriptPath(path: string): boolean {
  return form.value.deployScript === 'deploy.sh'
    ? fileBaseName(path) === 'deploy.sh'
    : ['start.sh', 'stop.sh'].includes(fileBaseName(path))
}

function syncDefaultDeployRepo(force = false): void {
  const srv = servers.value.find((s) => s.id === form.value.serverId)
  const match = srv ? deployRepos.value.find((repo) => repo.appUser === srv.appUser) : undefined
  if (!match) return
  if (force || !form.value.deployRepoId || !deployRepos.value.some((repo) => repo.id === form.value.deployRepoId)) {
    form.value.deployRepoId = match.id
  }
}

function onServerChanged(): void {
  resetSwarmNodes()
  const srv = servers.value.find((s) => s.id === form.value.serverId)
  const match = srv ? deployRepos.value.find((repo) => repo.appUser === srv.appUser) : undefined
  if (match) form.value.deployRepoId = match.id
  else if (form.value.deployRepoId && !deployRepos.value.some((repo) => repo.id === form.value.deployRepoId)) form.value.deployRepoId = ''
  form.value.tagAppId = ''
  form.value.tagAppLabel = ''
  formErrors.value.tagAppId = ''
  formErrors.value.tagBindings = ''
  for (const binding of form.value.tagBindings) {
    binding.appId = ''
    binding.appLabel = ''
  }
  tagApplications.value = []
  tagApplicationsServerId = ''
  if (form.value.tagMode === 'pipeline') void loadTagApplications(true)
}

function onDeployRepoChanged(): void {
  form.value.templatePath = ''
  form.value.templateCommit = ''
  form.value.scriptPaths = []
  form.value.envScriptPaths = []
  formErrors.value.scriptPaths = ''
  formErrors.value.envScriptPaths = ''
}

function clearErrors(): void {
  formErrors.value = {
    name: '',
    template: '',
    serverId: '',
    scriptPaths: '',
    envScriptPaths: '',
    replicas: '',
    tagValue: '',
    tagAppId: '',
    tagBindings: '',
  }
}

function openAddModal(): void {
  modalMode.value = 'add'
  editingId.value = ''
  form.value = {
    name: '',
    purpose: '',
    template: '',
    serverId: stackServers.value[0]?.id ?? '',
    deployScript: 'deploy.sh',
    replicas: '1',
    deployRepoId: '',
    templateMode: 'input',
    templatePath: '',
    templateCommit: '',
    scriptPaths: [],
    envScriptPaths: [],
    tagMode: 'manual',
    tagValue: '',
    tagAppId: '',
    tagAppLabel: '',
    multiTag: false,
    tagBindings: [],
  }
  resetSwarmNodes()
  pickerOpen.value = false
  syncDefaultDeployRepo(true)
  tagApplications.value = []
  tagApplicationsServerId = ''
  tagApplicationsError.value = ''
  tagApplicationsLoading.value = false
  if (form.value.tagMode === 'pipeline') void loadTagApplications(true)
  clearErrors()
  formBanner.value = ''
  modalOpen.value = true
}

function openCopyModal(item: StackServiceRecord): void {
  modalMode.value = 'copy'
  editingId.value = ''
  form.value = {
    name: `${item.name}副本`,
    purpose: item.purpose ?? '',
    template: item.template,
    serverId: item.serverId,
    deployScript: item.deployScript,
    replicas: item.replicas || '1',
    deployRepoId: item.deployRepoId || '',
    templateMode: item.templateMode === 'read' ? 'read' : 'input',
    templatePath: item.templatePath || '',
    templateCommit: item.templateCommit || '',
    scriptPaths: [],
    envScriptPaths: [],
    tagMode: item.tagMode === 'pipeline' ? 'pipeline' : 'manual',
    tagValue: item.tagMode === 'manual' ? (item.tagValue ?? '') : '',
    tagAppId: item.tagMode === 'pipeline' ? (item.tagAppId ?? '') : '',
    tagAppLabel: item.tagMode === 'pipeline' ? (item.tagAppLabel ?? '') : '',
    multiTag: item.multiTag === true,
    tagBindings: (item.tagBindings ?? []).map((binding) => ({ ...binding })),
  }
  resetSwarmNodes()
  pickerOpen.value = false
  syncDefaultDeployRepo(false)
  if (form.value.multiTag) syncMultiTagBindings()
  tagApplications.value = []
  tagApplicationsServerId = ''
  tagApplicationsError.value = ''
  tagApplicationsLoading.value = false
  if (form.value.tagMode === 'pipeline') void loadTagApplications(true)
  clearErrors()
  formBanner.value = ''
  modalOpen.value = true
}

function openEditModal(item: StackServiceRecord): void {
  modalMode.value = 'edit'
  editingId.value = item.id
  const existingPaths = item.scriptPaths && item.scriptPaths.length
    ? [...item.scriptPaths]
    : item.scriptPackage && /^(deploy\.sh|start\.sh|stop\.sh)$/.test(fileBaseName(item.scriptPackage))
      ? [item.scriptPackage]
      : []
  form.value = {
    name: item.name,
    purpose: item.purpose ?? '',
    template: item.template,
    serverId: item.serverId,
    deployScript: item.deployScript,
    replicas: item.replicas || '1',
    deployRepoId: item.deployRepoId || '',
    templateMode: item.templateMode === 'read' ? 'read' : 'input',
    templatePath: item.templatePath || '',
    templateCommit: item.templateCommit || '',
    scriptPaths: existingPaths.filter(isSelectableScriptPath),
    envScriptPaths: (item.envScriptPaths ?? []).filter(Boolean),
    tagMode: item.tagMode === 'pipeline' ? 'pipeline' : 'manual',
    tagValue: item.tagMode === 'manual' ? (item.tagValue ?? '') : '',
    tagAppId: item.tagMode === 'pipeline' ? (item.tagAppId ?? '') : '',
    tagAppLabel: item.tagMode === 'pipeline' ? (item.tagAppLabel ?? '') : '',
    multiTag: item.multiTag === true,
    tagBindings: (item.tagBindings ?? []).map((binding) => ({ ...binding })),
  }
  resetSwarmNodes()
  pickerOpen.value = false
  syncDefaultDeployRepo(false)
  if (form.value.multiTag) syncMultiTagBindings()
  tagApplications.value = []
  tagApplicationsServerId = ''
  tagApplicationsError.value = ''
  tagApplicationsLoading.value = false
  if (form.value.tagMode === 'pipeline') void loadTagApplications(true)
  clearErrors()
  formBanner.value = ''
  modalOpen.value = true
}

function closeModal(): void {
  if (saving.value) return
  modalOpen.value = false
  pickerOpen.value = false
  nodeDialogOpen.value = false
}

function onDeployScriptChanged(): void {
  form.value.scriptPaths = []
  formErrors.value.scriptPaths = ''
}

function validateScriptSelection(paths: string[]): string {
  if (paths.length === 0) return ''
  if (form.value.deployScript === 'deploy.sh') {
    if (paths.length !== 1 || fileBaseName(paths[0]!) !== 'deploy.sh') {
      return t('stackServices.errDeployScriptSingle')
    }
    return ''
  }
  let starts = 0
  let stops = 0
  for (const p of paths) {
    const base = fileBaseName(p)
    if (base === 'start.sh') starts++
    else if (base === 'stop.sh') stops++
    else return t('stackServices.errDeployScriptPair')
  }
  if (starts !== 1 || stops !== 1) return t('stackServices.errDeployScriptPair')
  return ''
}

function validateEnvScriptSelection(paths: string[]): string {
  const names = new Map<string, string>()
  for (const p of paths) {
    const base = fileBaseName(p)
    const prior = names.get(base)
    if (prior && prior !== p) return t('stackServices.errEnvScriptDuplicateName', { name: base })
    names.set(base, p)
  }
  return ''
}

function validateForm(): boolean {
  clearErrors()
  let ok = true
  const name = form.value.name.trim()
  if (!name) {
    formErrors.value.name = t('stackServices.errNameRequired')
    ok = false
  } else if (name === '.' || name === '..' || !/^[A-Za-z0-9_][A-Za-z0-9_.-]*(?:副本)*$/.test(name)) {
    formErrors.value.name = t('stackServices.errNameInvalid')
    ok = false
  }
  if (!form.value.template.trim()) {
    formErrors.value.template = t('stackServices.errTemplateRequired')
    ok = false
  } else if (!/\{\{-?\s*svc_replicas\s*-?\}\}/.test(form.value.template)) {
    formErrors.value.template = t('stackServices.errTemplateReplicasPlaceholder')
    ok = false
  }
  if (!form.value.serverId) {
    formErrors.value.serverId = t('stackServices.errServerRequired')
    ok = false
  }
  if (form.value.multiTag) {
    syncMultiTagBindings()
    if (form.value.tagMode === 'manual') {
      for (const binding of form.value.tagBindings) {
        const value = (binding.value ?? '').trim()
        if (!value) {
          formErrors.value.tagBindings = t('stackServices.errTagVarRequired', { var: tagBindingVar(binding.name) })
          ok = false
          break
        }
        if (!validManualTag(value)) {
          formErrors.value.tagBindings = t('stackServices.errTagFormatVar', { var: tagBindingVar(binding.name) })
          ok = false
          break
        }
      }
    } else if (form.value.tagMode === 'pipeline') {
      for (const binding of form.value.tagBindings) {
        if (!binding.appId) {
          formErrors.value.tagBindings = t('stackServices.errTagAppVarRequired', { var: tagBindingVar(binding.name) })
          ok = false
          break
        }
      }
    }
  } else if (form.value.tagMode === 'manual') {
    const tag = form.value.tagValue.trim()
    if (!tag) {
      formErrors.value.tagValue = t('stackServices.errTagRequired')
      ok = false
    } else if (!validManualTag(tag)) {
      formErrors.value.tagValue = t('stackServices.errTagFormat')
      ok = false
    }
  } else if (form.value.tagMode === 'pipeline') {
    if (!form.value.tagAppId) {
      formErrors.value.tagAppId = t('stackServices.errTagAppRequired')
      ok = false
    }
  }
  if (!/^\d{1,4}$/.test(form.value.replicas.trim())) {
    formErrors.value.replicas = t('stackServices.errReplicasInvalid')
    ok = false
  }
  const scriptError = validateScriptSelection(form.value.scriptPaths)
  if (scriptError) {
    formErrors.value.scriptPaths = scriptError
    ok = false
  }
  const envScriptError = validateEnvScriptSelection(form.value.envScriptPaths)
  if (envScriptError) {
    formErrors.value.envScriptPaths = envScriptError
    ok = false
  }
  return ok
}

function buildStackServiceInput(): StackServiceInput {
  const scriptPaths = form.value.scriptPaths.map((p) => p.trim()).filter(Boolean)
  const tagMode = form.value.tagMode
  const selectedTagApp = tagApplications.value.find((item) => item.id === form.value.tagAppId)
  const multiTag = form.value.multiTag
  const tagBindings = multiTag
    ? templateTagVariables.value.map((name) => {
        const binding = form.value.tagBindings.find((item) => item.name === name) ?? { name }
        if (tagMode === 'manual') {
          return { name, value: (binding.value ?? '').trim(), appId: '', appLabel: '' }
        }
        const option = tagApplications.value.find((item) => item.id === (binding.appId ?? ''))
        return { name, value: '', appId: binding.appId ?? '', appLabel: option?.label ?? binding.appLabel ?? '' }
      })
    : []
  return {
    name: form.value.name.trim(),
    purpose: form.value.purpose.trim(),
    template: form.value.template.replace(/\r\n?/g, '\n'),
    serverId: form.value.serverId,
    scriptPackage: scriptPaths[0] ?? '',
    deployScript: form.value.deployScript,
    replicas: form.value.replicas.trim(),
    deployRepoId: form.value.deployRepoId,
    templateMode: form.value.templateMode,
    templatePath: form.value.templateMode === 'read' ? form.value.templatePath : '',
    templateCommit: form.value.templateMode === 'read' ? form.value.templateCommit : '',
    scriptPaths,
    envScriptPaths: form.value.envScriptPaths.map((p) => p.trim()).filter(Boolean),
    tagMode,
    tagValue: !multiTag && tagMode === 'manual' ? form.value.tagValue.trim() : '',
    tagAppId: !multiTag && tagMode === 'pipeline' ? form.value.tagAppId : '',
    tagAppLabel: !multiTag && tagMode === 'pipeline' ? (selectedTagApp?.label ?? form.value.tagAppLabel) : '',
    multiTag,
    tagBindings,
  }
}

async function persistStackService(input: StackServiceInput, identity: number): Promise<StackServiceRecord | null> {
  if (modalMode.value === 'edit') {
    const updated = await updateStackService(editingId.value, input, requestOptions())
    if (identity !== generation) return null
    services.value = services.value.map((item) => (item.id === updated.id ? updated : item))
    return updated
  }
  const created = await createStackService(input, requestOptions())
  if (identity !== generation) return null
  services.value = [...services.value, created].sort((a, b) => a.name.localeCompare(b.name))
  return created
}

async function handleSubmit(): Promise<void> {
  if (saving.value || !validateForm()) return
  saving.value = true
  formBanner.value = ''
  const identity = generation
  try {
    const saved = await persistStackService(buildStackServiceInput(), identity)
    if (!saved) return
    toast.success(t('stackServices.saved'), { detail: saved.name })
    modalOpen.value = false
  } catch (err) {
    if (identity !== generation) return
    formBanner.value = errorDetail(err, t('stackServices.errSave'))
  } finally {
    if (identity === generation) saving.value = false
  }
}

async function handleSaveAndPush(): Promise<void> {
  if (saving.value || !validateForm()) return
  saving.value = true
  formBanner.value = ''
  const identity = generation
  try {
    const saved = await persistStackService(buildStackServiceInput(), identity)
    if (!saved) return
    toast.success(t('stackServices.saved'), { detail: saved.name })
    modalMode.value = 'edit'
    editingId.value = saved.id
    try {
      const result = await stackServiceAction(saved.id, 'push', requestOptions())
      if (identity !== generation) return
      if (result.ok) {
        toast.success(t('stackServices.pushDone'), { detail: result.output || saved.name })
        modalOpen.value = false
      } else {
        formBanner.value = result.error || t('stackServices.actionFailed')
      }
    } catch (err) {
      if (identity !== generation) return
      formBanner.value = errorDetail(err, t('stackServices.errActionRetry'))
    }
  } catch (err) {
    if (identity !== generation) return
    formBanner.value = errorDetail(err, t('stackServices.errSave'))
  } finally {
    if (identity === generation) saving.value = false
  }
}

// ─── deployment repository file picker (template / scripts) ─────────────────

const pickerOpen = ref(false)
const pickerMode = ref<'template' | 'script' | 'env'>('template')
const pickerLoading = ref(false)
const pickerBusy = ref(false)
const pickerError = ref('')
const pickerFiles = ref<DeploymentRepositoryFile[]>([])
const pickerSelected = ref<string[]>([])
const pickerCommit = ref('')
const pickerFilteredFiles = computed(() => {
  const list = pickerFiles.value.slice().sort((a, b) => a.path.localeCompare(b.path))
  const nameOf = (file: DeploymentRepositoryFile) => file.name || fileBaseName(file.path)
  if (pickerMode.value === 'template') return list.filter((file) => /\.(yaml|yml)$/i.test(nameOf(file)))
  if (pickerMode.value === 'env') return list.filter((file) => /^env.*\.sh$/i.test(nameOf(file)))
  if (form.value.deployScript === 'deploy.sh') return list.filter((file) => nameOf(file) === 'deploy.sh')
  return list.filter((file) => nameOf(file) === 'start.sh' || nameOf(file) === 'stop.sh')
})

async function openFilePicker(mode: 'template' | 'script' | 'env'): Promise<void> {
  const repoId = form.value.deployRepoId
  if (!repoId) {
    toast.error(t('stackServices.errDeployRepoRequired'))
    return
  }
  pickerMode.value = mode
  pickerOpen.value = true
  pickerLoading.value = true
  pickerBusy.value = false
  pickerError.value = ''
  pickerFiles.value = []
  pickerCommit.value = ''
  pickerSelected.value = mode === 'template'
    ? (form.value.templatePath ? [form.value.templatePath] : [])
    : mode === 'env'
      ? [...form.value.envScriptPaths]
      : [...form.value.scriptPaths]
  const identity = generation
  try {
    const res = await listDeploymentRepositoryFiles(repoId, requestOptions())
    if (identity !== generation) return
    pickerFiles.value = (res.files ?? []).map((file) => {
      const fullPath = normalizeRepoRelativePath(file.path || file.name || '')
      return { ...file, path: fullPath, name: file.name || fileBaseName(fullPath) }
    }).filter((file) => file.path !== '')
    pickerCommit.value = res.commit || ''
    pickerSelected.value = pickerSelected.value
      .map(normalizeRepoRelativePath)
      .filter((p) => pickerFiles.value.some((f) => f.path === p))
  } catch (err) {
    if (identity !== generation) return
    pickerError.value = errorDetail(err, t('stackServices.errReadRepository'))
  } finally {
    if (identity === generation) pickerLoading.value = false
  }
}

function closeFilePicker(): void {
  if (pickerBusy.value) return
  pickerOpen.value = false
}

function togglePickerFile(path: string): void {
  if (pickerMode.value === 'template') return
  if (pickerMode.value === 'env') {
    if (pickerSelected.value.includes(path)) {
      pickerSelected.value = pickerSelected.value.filter((item) => item !== path)
      pickerError.value = ''
      return
    }
    const base = fileBaseName(path)
    if (pickerSelected.value.some((item) => fileBaseName(item) === base)) {
      pickerError.value = t('stackServices.errEnvScriptDuplicateName', { name: base })
      return
    }
    pickerError.value = ''
    pickerSelected.value = [...pickerSelected.value, path]
    return
  }
  if (form.value.deployScript === 'deploy.sh') {
    pickerSelected.value = pickerSelected.value.includes(path) ? [] : [path]
    return
  }
  if (pickerSelected.value.includes(path)) {
    pickerSelected.value = pickerSelected.value.filter((item) => item !== path)
    return
  }
  const base = fileBaseName(path)
  const rest = pickerSelected.value.filter((item) => fileBaseName(item) !== base)
  pickerSelected.value = [...rest, path]
}

async function selectTemplateFile(path: string): Promise<void> {
  if (pickerBusy.value) return
  const repoId = form.value.deployRepoId
  if (!repoId) return
  const identity = generation
  pickerBusy.value = true
  pickerError.value = ''
  try {
    const blob = await readDeploymentRepositoryFile(repoId, path, requestOptions())
    if (identity !== generation) return
    if (blob.binary) {
      pickerError.value = t('stackServices.errTemplateBinary')
      return
    }
    form.value.template = blob.content ?? ''
    form.value.templateMode = 'read'
    form.value.templatePath = path
    form.value.templateCommit = blob.commit || pickerCommit.value
    formErrors.value.template = ''
    pickerOpen.value = false
  } catch (err) {
    if (identity !== generation) return
    pickerError.value = errorDetail(err, t('stackServices.errReadTemplate'))
  } finally {
    if (identity === generation) pickerBusy.value = false
  }
}

function confirmScriptPicker(): void {
  if (pickerMode.value === 'env') {
    const envErr = validateEnvScriptSelection(pickerSelected.value)
    if (envErr) {
      pickerError.value = envErr
      return
    }
    form.value.envScriptPaths = [...pickerSelected.value]
    formErrors.value.envScriptPaths = ''
    pickerOpen.value = false
    return
  }
  const err = validateScriptSelection(pickerSelected.value)
  if (err) {
    pickerError.value = err
    return
  }
  form.value.scriptPaths = [...pickerSelected.value]
  formErrors.value.scriptPaths = ''
  pickerOpen.value = false
}

function onTemplateModeChange(): void {
  if (form.value.templateMode === 'input') {
    form.value.templatePath = ''
    form.value.templateCommit = ''
  }
}

// ─── Swarm nodes: fetch / select / set deployment target labels ─────────────

const swarmNodes = ref<DockerStackNode[]>([])
const allSwarmNodes = ref<DockerStackNode[]>([])
const selectedNodeIds = ref<string[]>([])
const nodesFetched = ref(false)
const loadingSwarmNodes = ref(false)
const nodeDialogOpen = ref(false)
const nodeFetchError = ref('')
const nodeQuery = ref('')
const labelBusy = ref(false)

const selectedSwarmNodes = computed(() =>
  swarmNodes.value.filter((item) => selectedNodeIds.value.includes(item.nodeId)),
)
const canApplyNodeLabels = computed(() => nodesFetched.value && selectedNodeIds.value.length > 0 && !labelBusy.value)
const filteredSwarmNodes = computed(() => {
  const query = nodeQuery.value.trim().toLowerCase()
  if (!query) return swarmNodes.value
  return swarmNodes.value.filter((item) =>
    (item.hostname || '').toLowerCase().includes(query) ||
    (item.nodeIp || '').toLowerCase().includes(query),
  )
})

const deploymentTargetNodes = computed(() => {
  const stackName = form.value.name.trim()
  if (!stackName) return []
  return allSwarmNodes.value
    .filter((item) => item.labels?.stack === stackName)
    .slice()
    .sort((a, b) => {
      const byHost = compareHostnames(a.hostname || '', b.hostname || '')
      if (byHost !== 0) return byHost
      const ai = a.nodeId || ''
      const bi = b.nodeId || ''
      return ai < bi ? -1 : ai > bi ? 1 : 0
    })
})

function resetSwarmNodes(): void {
  swarmNodes.value = []
  allSwarmNodes.value = []
  selectedNodeIds.value = []
  nodesFetched.value = false
  nodeDialogOpen.value = false
  nodeFetchError.value = ''
  nodeQuery.value = ''
}

function openSwarmNodeDialog(): void {
  if (!form.value.serverId) {
    toast.error(t('stackServices.fetchNodesFailed'), { detail: t('stackServices.errServerRequiredForNodes') })
    return
  }
  nodeDialogOpen.value = true
  nodeFetchError.value = ''
  void fetchSwarmNodes()
}

async function fetchSwarmNodes(): Promise<void> {
  if (!form.value.serverId) {
    toast.error(t('stackServices.fetchNodesFailed'), { detail: t('stackServices.errServerRequiredForNodes') })
    return
  }
  const identity = generation
  loadingSwarmNodes.value = true
  nodeFetchError.value = ''
  try {
    const result = await getServerStackApiNodes(form.value.serverId, requestOptions(), true)
    if (identity !== generation) return
    allSwarmNodes.value = result.nodes ?? []
    swarmNodes.value = allSwarmNodes.value
      .filter((item) => item.role === 'worker')
      .slice()
      .sort((a, b) => {
        const byHost = compareHostnames(a.hostname || '', b.hostname || '')
        if (byHost !== 0) return byHost
        const ai = a.nodeId || ''
        const bi = b.nodeId || ''
        return ai < bi ? -1 : ai > bi ? 1 : 0
      })
    selectedNodeIds.value = []
    nodesFetched.value = true
    nodeQuery.value = ''
  } catch (err) {
    if (identity !== generation) return
    nodeFetchError.value = errorDetail(err, t('stackServices.errActionRetry'))
    toast.error(t('stackServices.fetchNodesFailed'), { detail: nodeFetchError.value })
  } finally {
    if (identity === generation) loadingSwarmNodes.value = false
  }
}

function toggleNodeSelection(nodeId: string, event: Event): void {
  const checked = (event.target as HTMLInputElement).checked
  const set = new Set(selectedNodeIds.value)
  if (checked) set.add(nodeId)
  else set.delete(nodeId)
  selectedNodeIds.value = [...set]
}

async function applyNodeLabels(action: 'add' | 'remove'): Promise<void> {
  if (!form.value.serverId || selectedNodeIds.value.length === 0 || labelBusy.value) return
  const stackName = form.value.name.trim()
  if (!stackName || stackName === '.' || stackName === '..' || !/^[A-Za-z0-9_][A-Za-z0-9_.-]*(?:副本)*$/.test(stackName)) {
    toast.error(t('stackServices.labelActionFailed'), { detail: t('stackServices.errStackNameForLabel') })
    return
  }
  const nodeById = new Map(allSwarmNodes.value.map((item) => [item.nodeId, item]))
  // 已符合目标标签的节点不重复 label-add; 没有当前 stack 标签的节点不执行 label-rm。
  const targetIds = selectedNodeIds.value.filter((nodeId) => {
    const current = nodeById.get(nodeId)?.labels?.stack
    return action === 'add' ? current !== stackName : current === stackName
  })
  if (targetIds.length === 0) {
    toast.success(t(action === 'add' ? 'stackServices.setTargetDone' : 'stackServices.cancelTargetDone'), { detail: stackName })
    return
  }
  const identity = generation
  labelBusy.value = true
  try {
    const result = await updateStackNodeLabels(
      form.value.serverId,
      { action, stackName, nodeIds: targetIds },
      requestOptions(),
    )
    if (identity !== generation) return
    if (result.ok) {
      const selected = new Set(targetIds)
      const updateLabels = (item: DockerStackNode) => {
        if (!selected.has(item.nodeId)) return item
        const labels = { ...(item.labels || {}) }
        if (action === 'add') labels.stack = stackName
        else delete labels.stack
        return { ...item, labels }
      }
      swarmNodes.value = swarmNodes.value.map(updateLabels)
      allSwarmNodes.value = allSwarmNodes.value.map(updateLabels)
      toast.success(t(action === 'add' ? 'stackServices.setTargetDone' : 'stackServices.cancelTargetDone'), { detail: stackName })
    } else {
      toast.error(t('stackServices.labelActionFailed'), { detail: result.error || stackName })
    }
  } catch (err) {
    if (identity !== generation) return
    toast.error(t('stackServices.labelActionFailed'), { detail: errorDetail(err, t('stackServices.errActionRetry')) })
  } finally {
    if (identity === generation) labelBusy.value = false
  }
}

// ─── dynamic scaling ────────────────────────────────────────────────────────

type ScaleNodeColor = 'green' | 'red' | 'white' | 'blue' | 'gray'

interface ScaleNodeState extends StackServiceScaleNode {
  baseColor: ScaleNodeColor
  color: ScaleNodeColor
}

const scaleOpen = ref(false)
const scaleTarget = ref<StackServiceRecord | null>(null)
const scaleLoading = ref(false)
const scaleError = ref('')
const scaleInfo = ref<StackServiceScaleInfo | null>(null)
const scaleReplicas = ref('')
const scaleReplicasError = ref('')
const scaleNodes = ref<ScaleNodeState[]>([])
const scaleNodeGroups = computed(() => {
  const groups = new Map<string, ScaleNodeState[]>()
  for (const node of scaleNodes.value) {
    const { prefix } = nodeHostnameParts(node.hostname)
    const bucket = groups.get(prefix)
    if (bucket) bucket.push(node)
    else groups.set(prefix, [node])
  }
  return Array.from(groups, ([prefix, nodes]) => ({ prefix, nodes }))
})

function scaleNodeNumber(node: ScaleNodeState): string {
  return nodeHostnameParts(node.hostname).number || node.nodeId
}
const scaleMessage = ref('')
const scaleConfirm = ref<{
  targetReplicas: number
  serviceId: string
  addNodeIds: string[]
  removeNodeIds: string[]
  message: string
  addedNodes: string[]
  removedNodes: string[]
} | null>(null)
const scaleBusy = ref(false)
let scaleRequestSeq = 0

function replicasNumber(raw: string | undefined): number {
  const trimmed = (raw ?? '').trim()
  return /^\d+$/.test(trimmed) ? Number(trimmed) : 1
}

function stackServiceInputFromRecord(record: StackServiceRecord, replicas: string): StackServiceInput {
  const scriptPaths = (record.scriptPaths ?? []).map((p) => p.trim()).filter(Boolean)
  const templateMode: StackServiceTemplateMode = record.templateMode === 'read' ? 'read' : 'input'
  return {
    name: record.name,
    purpose: (record.purpose ?? '').trim(),
    template: record.template.replace(/\r\n?/g, '\n'),
    serverId: record.serverId,
    scriptPackage: record.scriptPackage ?? '',
    deployScript: record.deployScript,
    replicas,
    deployRepoId: record.deployRepoId ?? '',
    templateMode,
    templatePath: templateMode === 'read' ? (record.templatePath ?? '') : '',
    templateCommit: templateMode === 'read' ? (record.templateCommit ?? '') : '',
    scriptPaths,
    envScriptPaths: (record.envScriptPaths ?? []).map((p) => p.trim()).filter(Boolean),
    tagMode: record.tagMode ?? '',
    tagValue: record.tagMode === 'manual' ? (record.tagValue ?? '') : '',
    tagAppId: record.tagMode === 'pipeline' ? (record.tagAppId ?? '') : '',
    tagAppLabel: record.tagMode === 'pipeline' ? (record.tagAppLabel ?? '') : '',
    multiTag: record.multiTag === true,
    tagBindings: (record.tagBindings ?? []).map((binding) => ({ ...binding })),
  }
}

function shortId(id: string | undefined): string {
  return id && id.length > 12 ? id.slice(0, 12) : (id ?? '')
}

function imageTag(image: string | undefined): string {
  const value = image || ''
  const at = value.indexOf('@')
  return at > 0 ? value.slice(0, at) : value
}

function imageDigestSuffix(image: string | undefined): string {
  const value = image || ''
  const at = value.indexOf('@')
  return at >= 0 ? value.slice(at) : ''
}

function isHistoricalScaleTask(name: string | undefined): boolean {
  return (name ?? '').trimStart().startsWith('\\_')
}

function buildScaleNodes(info: StackServiceScaleInfo, stackName: string): ScaleNodeState[] {
  const workers = (info.nodes ?? []).filter((item) => item.role === 'worker')
  const nodeById = new Map<string, StackServiceScaleNode>()
  const nodeByHostname = new Map<string, StackServiceScaleNode>()
  for (const item of workers) {
    nodeById.set(item.nodeId, item)
    if (item.hostname) nodeByHostname.set(item.hostname, item)
  }
  const taskStateByNode = new Map<string, 'green' | 'red'>()
  for (const task of info.service?.tasks ?? []) {
    if (isHistoricalScaleTask(task.name)) continue
    let node = task.nodeId ? nodeById.get(task.nodeId) : undefined
    if (!node && task.node) node = nodeByHostname.get(task.node)
    if (!node) continue
    const running = (task.currentState ?? '').trim().startsWith('Running')
    const state = running ? 'green' : 'red'
    if (taskStateByNode.get(node.nodeId) !== 'green') taskStateByNode.set(node.nodeId, state)
  }
  return workers
    .slice()
    .sort((a, b) => {
      const byHost = compareHostnames(a.hostname || '', b.hostname || '')
      if (byHost !== 0) return byHost
      return a.nodeId < b.nodeId ? -1 : a.nodeId > b.nodeId ? 1 : 0
    })
    .map((node) => {
      const taskState = taskStateByNode.get(node.nodeId)
      let baseColor: ScaleNodeColor
      if (taskState) baseColor = taskState
      else if (node.labels?.stack === stackName) baseColor = 'blue'
      else baseColor = 'white'
      return { ...node, baseColor, color: baseColor }
    })
}

async function loadScaleInfo(item: StackServiceRecord): Promise<void> {
  const seq = ++scaleRequestSeq
  const identity = generation
  scaleLoading.value = true
  scaleError.value = ''
  try {
    const info = await getStackServiceScaleInfo(item.serverId, item.name, requestOptions())
    if (seq !== scaleRequestSeq || identity !== generation) return
    if (info.error) {
      scaleError.value = info.error
      scaleInfo.value = null
      scaleNodes.value = []
      return
    }
    scaleInfo.value = info
    scaleReplicas.value = String(info.currentReplicas)
    scaleNodes.value = buildScaleNodes(info, item.name)
  } catch (err) {
    if (seq !== scaleRequestSeq || identity !== generation) return
    scaleInfo.value = null
    scaleNodes.value = []
    scaleError.value = errorDetail(err, t('stackServices.scaleLoadFailed'))
  } finally {
    if (seq === scaleRequestSeq && identity === generation) scaleLoading.value = false
  }
}

async function refreshScaleInfo(): Promise<void> {
  if (!scaleTarget.value || scaleLoading.value || scaleBusy.value) return
  scaleMessage.value = ''
  scaleConfirm.value = null
  scaleReplicasError.value = ''
  await loadScaleInfo(scaleTarget.value)
}

function openScaleModal(item: StackServiceRecord): void {
  scaleTarget.value = item
  scaleOpen.value = true
  scaleInfo.value = null
  scaleNodes.value = []
  scaleError.value = ''
  scaleMessage.value = ''
  scaleConfirm.value = null
  scaleReplicas.value = ''
  scaleReplicasError.value = ''
  scaleLoading.value = true
  void loadScaleInfo(item)
}

function closeScaleModal(force = false): void {
  if (scaleBusy.value && !force) return
  scaleRequestSeq++
  scaleOpen.value = false
  scaleTarget.value = null
  scaleInfo.value = null
  scaleNodes.value = []
  scaleLoading.value = false
  scaleMessage.value = ''
  scaleError.value = ''
  scaleConfirm.value = null
  scaleReplicasError.value = ''
}

function toggleScaleNode(node: ScaleNodeState): void {
  if (scaleBusy.value) return
  scaleMessage.value = ''
  scaleConfirm.value = null
  if (node.color === 'green' || node.color === 'red') node.color = 'gray'
  else if (node.color === 'gray') node.color = node.baseColor
  else if (node.color === 'white') node.color = 'blue'
  else if (node.color === 'blue') node.color = 'white'
}

watch(scaleReplicas, () => {
  scaleReplicasError.value = ''
  scaleMessage.value = ''
  scaleConfirm.value = null
})

function handleScaleExecute(): void {
  if (!scaleInfo.value || !scaleTarget.value || scaleBusy.value) return
  scaleMessage.value = ''
  scaleConfirm.value = null
  if (scaleInfo.value.maxPerNode !== 1) {
    scaleMessage.value = t('stackServices.scaleUnsupportedMax')
    return
  }
  const raw = scaleReplicas.value.trim()
  if (!/^\d{1,4}$/.test(raw)) {
    scaleReplicasError.value = t('stackServices.errReplicasInvalid')
    return
  }
  scaleReplicasError.value = ''
  const targetReplicas = Number(raw)
  const currentReplicas = scaleInfo.value.currentReplicas
  const nodes = scaleNodes.value
  const added = nodes.filter((node) => node.color === 'blue' && node.baseColor === 'white')
  const removed = nodes.filter(
    (node) => node.color === 'gray' || (node.color === 'white' && node.baseColor === 'blue'),
  )
  const effective = nodes.filter(
    (node) => node.color === 'green' || node.color === 'red' || node.color === 'blue',
  ).length
  const hasChanges = added.length > 0 || removed.length > 0
  if (!hasChanges) {
    if (targetReplicas === currentReplicas) scaleMessage.value = t('stackServices.scaleNoChange')
    else if (targetReplicas > currentReplicas) scaleMessage.value = t('stackServices.scaleIncreaseWithoutNodes')
    else scaleMessage.value = t('stackServices.scaleDecreaseWithoutNodes')
    return
  }
  if (effective > targetReplicas) {
    scaleMessage.value = t('stackServices.scaleOverCapacity')
    return
  }
  const message = t(
    effective < targetReplicas ? 'stackServices.scaleTempShrink' : 'stackServices.scaleAdjustNodes',
  )
  scaleConfirm.value = {
    targetReplicas,
    serviceId: scaleInfo.value.serviceId,
    addNodeIds: added.map((node) => node.nodeId),
    removeNodeIds: removed.map((node) => node.nodeId),
    message,
    addedNodes: added.map((node) => shortHostname(node.hostname) || node.nodeId),
    removedNodes: removed.map((node) => shortHostname(node.hostname) || node.nodeId),
  }
}

async function refreshStackApiServer(serverId: string): Promise<void> {
  await Promise.allSettled([
    getServerStackApiServices(serverId, requestOptions(), true),
    getServerStackApiNodes(serverId, requestOptions(), true),
  ])
}

// “部署服务”成功后:每隔 2 秒刷新该 Stack 所在 Docker Swarm 节点,共 60 次。
function startDeployRefreshPoll(serverId: string): void {
  const identity = generation
  stackNodeRefresh.start(serverId, () => {
    if (identity !== generation) return
    return refreshStackApiServer(serverId)
  })
}

async function confirmScaleExecute(): Promise<void> {
  if (!scaleInfo.value || !scaleTarget.value || !scaleConfirm.value || scaleBusy.value) return
  const target = scaleTarget.value
  const plan = scaleConfirm.value
  const identity = generation
  const initialCurrentReplicas = scaleInfo.value.currentReplicas
  let savedConfig = false
  let phase: 'save' | 'scale' | 'push' = 'save'
  scaleBusy.value = true
  scaleMessage.value = ''
  try {
    let savedTarget = target
    if (replicasNumber(target.replicas) !== plan.targetReplicas) {
      const updated = await updateStackService(
        target.id,
        stackServiceInputFromRecord(target, String(plan.targetReplicas)),
        requestOptions(),
      )
      if (identity !== generation) return
      savedTarget = updated
      savedConfig = true
      services.value = services.value.map((item) => (item.id === updated.id ? updated : item))
      scaleTarget.value = updated
    }
    phase = 'scale'
    const result = await scaleStackService(
      savedTarget.serverId,
      {
        serviceId: plan.serviceId,
        stackName: savedTarget.name,
        targetReplicas: plan.targetReplicas,
        addNodeIds: plan.addNodeIds,
        removeNodeIds: plan.removeNodeIds,
      },
      requestOptions(),
    )
    if (identity !== generation) return
    if (!result.ok) {
      scaleConfirm.value = null
      scaleMessage.value = result.error || t('stackServices.scaleFailed')
      return
    }
    // 扩缩容完成后刷新该 Stack 所在 Docker Swarm 节点缓存,与 Stack-API 页节点刷新按钮行为一致。
    await refreshStackApiServer(savedTarget.serverId)
    if (identity !== generation) return
    if (savedConfig || plan.targetReplicas !== initialCurrentReplicas) {
      phase = 'push'
      const pushResult = await stackServiceAction(savedTarget.id, 'push', requestOptions())
      if (identity !== generation) return
      if (!pushResult.ok) {
        toast.error(t('stackServices.scaleDonePushFailed'), { detail: pushResult.error || savedTarget.name })
        closeScaleModal(true)
        return
      }
      toast.success(t('stackServices.scaleDone'), { detail: pushResult.output || savedTarget.name })
    } else {
      toast.success(t('stackServices.scaleDone'), { detail: savedTarget.name })
    }
    closeScaleModal(true)
  } catch (err) {
    if (identity !== generation) return
    if (phase === 'push') {
      toast.error(t('stackServices.scaleDonePushFailed'), {
        detail: errorDetail(err, t('stackServices.errActionRetry')),
      })
      closeScaleModal(true)
      return
    }
    scaleConfirm.value = null
    scaleMessage.value = errorDetail(
      err,
      t(phase === 'save' ? 'stackServices.errSave' : 'stackServices.scaleFailed'),
    )
  } finally {
    if (identity === generation) scaleBusy.value = false
  }
}

// ─── delete ─────────────────────────────────────────────────────────────────

const deleteOpen = ref(false)
const deleteTarget = ref<StackServiceRecord | null>(null)
const deleteBanner = ref('')
const deleting = ref(false)

function openDeleteModal(item: StackServiceRecord): void {
  deleteTarget.value = item
  deleteBanner.value = ''
  deleteOpen.value = true
}

function closeDeleteModal(): void {
  if (deleting.value) return
  deleteOpen.value = false
  deleteTarget.value = null
}

async function confirmDelete(): Promise<void> {
  if (!deleteTarget.value || deleting.value) return
  const target = deleteTarget.value
  const identity = generation
  deleting.value = true
  deleteBanner.value = ''
  try {
    await deleteStackService(target.id, requestOptions())
    if (identity !== generation) return
    services.value = services.value.filter((item) => item.id !== target.id)
    deleteOpen.value = false
    deleteTarget.value = null
  } catch (err) {
    if (identity !== generation) return
    deleteBanner.value = errorDetail(err, t('stackServices.errDelete'))
  } finally {
    if (identity === generation) deleting.value = false
  }
}

// ─── row actions ────────────────────────────────────────────────────────────

const actionBusy = ref('')
const deployConfirmOpen = ref(false)
const deployConfirmTarget = ref<StackServiceRecord | null>(null)
const deployConfirmServices = ref<Array<string | DockerStackService>>([])
const deployConfirmBusy = ref(false)
const deployConfirmDetails = computed(() =>
  deployConfirmServices.value.filter(
    (item): item is DockerStackService => typeof item === 'object' && item !== null,
  ),
)
const deployConfirmNames = computed(() =>
  deployConfirmServices.value
    .map((item) => (typeof item === 'string' ? item : item.name))
    .filter(Boolean),
)
const deployConfirmMessage = computed(() => {
  const target = deployConfirmTarget.value
  if (!target) return ''
  const stack = target.name
  if (deployConfirmNames.value.length === 0) {
    return t('stackServices.deployConfirmNoServices', { stack })
  }
  return t('stackServices.deployConfirmUpdate', { stack })
})

function closeDeployConfirm(): void {
  if (deployConfirmBusy.value) return
  deployConfirmOpen.value = false
  deployConfirmTarget.value = null
  deployConfirmServices.value = []
}

async function openDeployConfirm(item: StackServiceRecord): Promise<void> {
  if (actionBusy.value) return
  const key = `${item.id}:deploy-preview`
  const identity = generation
  actionBusy.value = key
  try {
    const preview = await getStackServiceDeployPreview(item.id, requestOptions())
    if (identity !== generation) return
    if (preview.error) {
      toast.error(t('stackServices.actionFailed'), { detail: preview.error })
      return
    }
    deployConfirmTarget.value = item
    const rawServices = preview.services ?? []
    const details = preview.serviceDetails?.length
      ? preview.serviceDetails
      : preview.runningServices?.length
        ? preview.runningServices
        : rawServices.filter(
            (svc): svc is DockerStackService => typeof svc === 'object' && svc !== null,
          )
    deployConfirmServices.value =
      details.length > 0
        ? details
        : rawServices.filter((svc): svc is string => typeof svc === 'string')
    deployConfirmOpen.value = true
  } catch (err) {
    if (identity !== generation) return
    toast.error(t('stackServices.actionFailed'), { detail: errorDetail(err, t('stackServices.errActionRetry')) })
  } finally {
    if (identity === generation && actionBusy.value === key) actionBusy.value = ''
  }
}

async function confirmDeploy(): Promise<void> {
  if (!deployConfirmTarget.value || deployConfirmBusy.value || actionBusy.value) return
  const target = deployConfirmTarget.value
  deployConfirmBusy.value = true
  try {
    await runAction(target, 'deploy')
  } finally {
    deployConfirmBusy.value = false
    deployConfirmOpen.value = false
    deployConfirmTarget.value = null
    deployConfirmServices.value = []
  }
}

async function runAction(item: StackServiceRecord, action: StackServiceActionKind): Promise<void> {
  const key = `${item.id}:${action}`
  if (actionBusy.value) return
  const identity = generation
  actionBusy.value = key
  try {
    const result = await stackServiceAction(item.id, action, requestOptions())
    if (identity !== generation) return
    if (result.ok) {
      if (action === 'deploy') startDeployRefreshPoll(item.serverId)
      const doneKey = action === 'push' ? 'stackServices.pushDone' : action === 'validate' ? 'stackServices.validateDone' : 'stackServices.deployDone'
      toast.success(t(doneKey), { detail: result.output || item.name })
    } else {
      toast.error(t('stackServices.actionFailed'), { detail: result.error || item.name })
    }
  } catch (err) {
    if (identity !== generation) return
    toast.error(t('stackServices.actionFailed'), { detail: errorDetail(err, t('stackServices.errActionRetry')) })
  } finally {
    if (identity === generation && actionBusy.value === key) actionBusy.value = ''
  }
}
</script>

<template>
  <div class="ss-root">
    <div class="section-head">
      <div class="section-head-text">
        <h2 class="section-title">{{ t('stackServices.title') }}</h2>
        <p class="section-desc">{{ t('stackServices.desc') }}</p>
      </div>
      <button type="button" class="btn-primary" @click="openAddModal">
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" aria-hidden="true">
          <path d="M12 5v14M5 12h14" />
        </svg>
        {{ t('stackServices.add') }}
      </button>
    </div>

    <div v-if="loadState === 'error'" class="banner banner--error" role="alert">
      <span>{{ loadError }}</span>
      <button type="button" class="banner-retry" @click="load">↻ {{ t('stackServices.retry') }}</button>
    </div>

    <div class="panel">
      <div class="panel-head">
        <span>{{ t('stackServices.registered') }}</span>
        <span class="panel-meta">{{ t('stackServices.count', { n: services.length }) }}</span>
      </div>

      <template v-if="loadState === 'loading'">
        <div v-for="i in 3" :key="i" class="skel-row" aria-hidden="true">
          <SkeletonBlock :height="18" width="100%" />
        </div>
      </template>
      <div v-else-if="loadState === 'idle' && services.length === 0" class="empty-row" role="status">
        {{ t('stackServices.emptyList') }}
      </div>
      <div v-else class="table-wrap">
        <table class="ss-table">
          <thead>
            <tr>
              <th>{{ t('stackServices.colName') }}</th>
              <th>{{ t('stackServices.colPurpose') }}</th>
              <th>{{ t('stackServices.colServer') }}</th>
              <th>{{ t('stackServices.colTag') }}</th>
              <th>{{ t('stackServices.colAction') }}</th>
            </tr>
          </thead>
          <tbody>
            <template v-for="group in serviceServerGroups" :key="group.serverId">
              <tr class="ss-group-row" :data-server-id="group.serverId">
                <td colspan="5">
                  <div class="ss-group-bar">
                    <button
                      type="button"
                      class="ss-group-toggle"
                      :aria-expanded="!isServiceGroupCollapsed(group.serverId)"
                      :aria-label="serverLabel(group.serverId)"
                      @click="toggleServiceGroup(group.serverId)"
                    >
                      <span
                        class="ss-group-toggle__icon"
                        :class="{ 'ss-group-toggle__icon--collapsed': isServiceGroupCollapsed(group.serverId) }"
                        aria-hidden="true"
                      >&gt;</span>
                    </button>
                    <span class="ss-group-server">{{ serverLabel(group.serverId) }}</span>
                    <span class="ss-group-count">{{ t('stackServices.count', { n: group.services.length }) }}</span>
                    <button
                      type="button"
                      class="btn-ghost ss-copy-cluster-btn"
                      @click="openCopyClusterDialog(group)"
                    >{{ t('stackServices.copyToClusterButton') }}</button>
                  </div>
                </td>
              </tr>
              <template v-if="!isServiceGroupCollapsed(group.serverId)">
                <tr v-for="item in group.services" :key="item.id" class="ss-service-row">
                  <td class="mono ss-name">{{ item.name }}</td>
                  <td class="ss-purpose">{{ item.purpose }}</td>
                  <td>{{ serverLabel(item.serverId) }}</td>
                  <td class="ss-tags">
                    <div v-if="stackServiceTagLines(item).length" class="ss-tag-list">
                      <span v-for="line in stackServiceTagLines(item)" :key="line.key" class="ss-table-tag mono">{{ line.text }}</span>
                    </div>
                    <span v-else class="ss-tag-empty">—</span>
                  </td>
                  <td class="ss-actions">
                    <div class="ss-actions-inner">
                      <button type="button" class="btn-ghost btn-action" data-action="push" :disabled="!!actionBusy || loadState !== 'idle'" @click="runAction(item, 'push')">{{ t('stackServices.actionPush') }}</button>
                      <button type="button" class="btn-ghost btn-action" data-action="validate" :disabled="!!actionBusy || loadState !== 'idle'" @click="runAction(item, 'validate')">{{ t('stackServices.actionValidate') }}</button>
                      <button type="button" class="btn-ghost btn-action btn-action--primary" data-action="deploy" :disabled="!!actionBusy || loadState !== 'idle'" @click="openDeployConfirm(item)">{{ t('stackServices.actionDeploy') }}</button>
                      <button type="button" class="btn-ghost" @click="openCopyModal(item)">{{ t('stackServices.copyButton') }}</button>
                      <button type="button" class="btn-ghost" @click="openEditModal(item)">{{ t('stackServices.editButton') }}</button>
                      <button type="button" class="btn-ghost btn-danger" @click="openDeleteModal(item)">{{ t('stackServices.deleteButton') }}</button>
                      <button type="button" class="btn-ghost" data-action="scale" :disabled="!!actionBusy || loadState !== 'idle'" @click="openScaleModal(item)">{{ t('stackServices.scaleButton') }}</button>
                    </div>
                  </td>
                </tr>
              </template>
            </template>
          </tbody>
        </table>
      </div>
    </div>

    <Teleport to="body">
      <div v-if="modalOpen" class="modal-backdrop">
        <div class="modal modal--wide" role="dialog" aria-modal="true" aria-labelledby="stack-service-modal-title">
          <h3 id="stack-service-modal-title" class="modal-title">
            {{ modalMode === 'edit' ? t('stackServices.edit') : modalMode === 'copy' ? t('stackServices.copyTitle') : t('stackServices.add') }}
          </h3>
          <div v-if="formBanner" class="banner banner--error" role="alert">{{ formBanner }}</div>
          <form class="ss-form" @submit.prevent="handleSubmit">
            <div class="ss-row ss-row--top">
              <div class="ss-top-fields">
                <label class="ss-inline-field ss-top-field ss-name-field">
                  <span class="field-label">{{ t('stackServices.fieldName') }}</span>
                  <input v-model="form.name" class="field-input" type="text" autocomplete="off" />
                </label>
                <label class="ss-inline-field ss-top-field ss-purpose-field">
                  <span class="field-label">{{ t('stackServices.fieldPurpose') }}</span>
                  <input v-model="form.purpose" class="field-input" type="text" maxlength="255" autocomplete="off" />
                </label>
              </div>
              <div class="ss-replicas-block">
                <span class="replicas-text">
                  <span class="field-label">{{ t('stackServices.fieldReplicas') }}</span>
                  <span class="field-hint replicas-hint">{{ t('stackServices.fieldReplicasHint') }} <code v-pre>{{ svc_replicas }}</code></span>
                </span>
                <input v-model="form.replicas" class="field-input input-replicas" type="text" maxlength="4" inputmode="numeric" autocomplete="off" />
              </div>
            </div>
            <div v-if="formErrors.name || formErrors.replicas" class="ss-row-errors">
              <span v-if="formErrors.name" class="field-error">{{ formErrors.name }}</span>
              <span v-if="formErrors.replicas" class="field-error replicas-error">{{ formErrors.replicas }}</span>
            </div>

            <div class="ss-row ss-row--inline">
              <span class="field-label ss-inline-label">{{ t('stackServices.fieldServer') }}</span>
              <div class="ss-row-controls target-row">
                <AppSelect
                  v-model="form.serverId"
                  :options="serverOptions"
                  :placeholder="t('stackServices.selectServer')"
                  min-width="0"
                  portal
                  @change="onServerChanged"
                />
                <button type="button" class="btn-ghost fetch-nodes-btn" :disabled="loadingSwarmNodes || !form.serverId" @click="openSwarmNodeDialog">
                  {{ loadingSwarmNodes ? t('stackServices.fetchingSwarmNodes') : t('stackServices.fetchSwarmNodes') }}
                </button>
              </div>
            </div>
            <span v-if="stackServers.length === 0" class="field-hint">{{ t('stackServices.noStackServers') }}</span>
            <span v-if="formErrors.serverId" class="field-error">{{ formErrors.serverId }}</span>

            <div class="ss-row ss-row--inline">
              <span class="field-label ss-inline-label">{{ t('stackServices.fieldDeployRepo') }}</span>
              <div class="ss-row-controls">
                <AppSelect
                  v-model="form.deployRepoId"
                  :options="deployRepoOptions"
                  :placeholder="t('stackServices.selectDeployRepo')"
                  min-width="0"
                  portal
                  @change="onDeployRepoChanged"
                />
              </div>
            </div>
            <span v-if="deployRepos.length === 0" class="field-hint">{{ t('stackServices.noDeployRepos') }}</span>

            <div class="field target-nodes-field">
              <span class="field-label">{{ t('stackServices.targetNodesTitle') }}</span>
              <div v-if="deploymentTargetNodes.length" class="target-node-list">
                <button
                  v-for="item in deploymentTargetNodes"
                  :key="item.nodeId"
                  type="button"
                  class="target-node-chip"
                  tabindex="-1"
                >
                  <span class="mono">{{ item.hostname || item.nodeId }}</span>
                  <span class="mono target-node-ip">{{ item.nodeIp }}</span>
                </button>
              </div>
              <span v-else class="field-hint">{{ t('stackServices.targetNodesEmpty') }}</span>
            </div>

            <div class="field">
              <div class="template-mode-row">
                <span class="field-label">{{ t('stackServices.fieldTemplate') }}</span>
                <div class="template-mode-radios" role="radiogroup" :aria-label="t('stackServices.fieldTemplate')">
                  <label class="deploy-option" :class="{ 'deploy-option--active': form.templateMode === 'input' }">
                    <input v-model="form.templateMode" type="radio" name="templateMode" value="input" @change="onTemplateModeChange" />
                    <span>{{ t('stackServices.templateModeInput') }}</span>
                  </label>
                  <label class="deploy-option" :class="{ 'deploy-option--active': form.templateMode === 'read' }">
                    <input v-model="form.templateMode" type="radio" name="templateMode" value="read" @change="onTemplateModeChange" />
                    <span>{{ t('stackServices.templateModeRead') }}</span>
                  </label>
                  <button
                    type="button"
                    class="btn-ghost read-template-btn"
                    :disabled="form.templateMode !== 'read' || !form.deployRepoId"
                    @click="openFilePicker('template')"
                  >{{ t('stackServices.readTemplate') }}</button>
                </div>
                <div class="ss-deploy-script-group">
                  <span class="field-label ss-inline-label">{{ t('stackServices.fieldDeployScript') }}</span>
                  <div class="deploy-options">
                    <label
                      v-for="opt in deployScriptOptions"
                      :key="opt.value"
                      class="deploy-option"
                      :class="{ 'deploy-option--active': form.deployScript === opt.value }"
                    >
                      <input v-model="form.deployScript" type="radio" name="deployScript" :value="opt.value" @change="onDeployScriptChanged" />
                      <span class="mono">{{ opt.label }}</span>
                    </label>
                  </div>
                </div>
              </div>
              <p class="field-hint template-hint">
                <span>{{ templateHint }}</span>
                <span v-if="form.templateMode === 'read' && form.templateCommit" class="template-commit mono"> {{ t('stackServices.templateCommit', { sha: form.templateCommit }) }}</span>
              </p>
              <textarea
                v-model="form.template"
                class="field-input ss-template"
                rows="20"
                :placeholder="t('stackServices.templatePlaceholder')"
                spellcheck="false"
              />
              <span v-if="formErrors.template" class="field-error">{{ formErrors.template }}</span>
            </div>

            <div class="ss-tag-row">
              <div class="ss-tag-block">
                <span class="ss-tag-text">
                  <span class="field-label">{{ t('stackServices.fieldTag') }}</span>
                  <span class="field-hint">{{ t('stackServices.fieldTagHint') }}</span>
                </span>
                <div class="ss-tag-controls">
                  <label class="deploy-option" :class="{ 'deploy-option--active': form.tagMode === 'manual' }">
                    <input v-model="form.tagMode" type="radio" name="tagMode" value="manual" @change="onTagModeChanged" />
                    <span>{{ t('stackServices.tagModeManual') }}</span>
                  </label>
                  <label class="deploy-option" :class="{ 'deploy-option--active': form.tagMode === 'pipeline' }">
                    <input v-model="form.tagMode" type="radio" name="tagMode" value="pipeline" @change="onTagModeChanged" />
                    <span>{{ t('stackServices.tagModePipeline') }}</span>
                  </label>
                  <label class="tag-multi-check">
                    <input v-model="form.multiTag" type="checkbox" @change="onMultiTagChanged" />
                    <span>{{ t('stackServices.tagMultiLabel') }}</span>
                  </label>
                </div>
              </div>
            </div>
            <div class="ss-tag-values">
              <template v-if="!form.multiTag">
                <div v-if="form.tagMode === 'manual'" class="ss-tag-value-row">
                  <span class="ss-tag-inline-label">{{ t('stackServices.tagManualInput') }}</span>
                  <input
                    v-model="form.tagValue"
                    class="field-input tag-input"
                    type="text"
                    maxlength="12"
                    :placeholder="t('stackServices.tagManualPlaceholder')"
                    autocomplete="off"
                    @input="formErrors.tagValue = ''"
                  />
                </div>
                <div v-else class="ss-tag-value-row">
                  <span class="ss-tag-inline-label">{{ t('stackServices.tagSelectAppSingle') }}</span>
                  <div class="tag-app-select-wrap">
                    <AppSelect
                      v-model="form.tagAppId"
                      :options="tagAppOptions"
                      :placeholder="tagApplicationsLoading ? t('stackServices.tagAppsLoading') : t('stackServices.tagSelectApp')"
                      min-width="0"
                      portal
                      @change="formErrors.tagAppId = ''"
                    />
                  </div>
                  <span
                    v-if="!tagApplicationsLoading && !tagApplicationsError && tagApplications.length === 0"
                    class="field-hint tag-apps-empty"
                  >{{ t('stackServices.tagAppsEmpty') }}</span>
                </div>
              </template>
              <template v-else>
                <p v-if="templateTagVariables.length === 0" class="field-hint tag-no-vars">{{ t('stackServices.tagNoVars') }}</p>
                <template v-else-if="form.tagMode === 'manual'">
                  <div v-for="binding in form.tagBindings" :key="binding.name" class="ss-tag-value-row">
                    <span class="ss-tag-inline-label">{{ t('stackServices.tagManualInputVar', { var: tagBindingVar(binding.name) }) }}</span>
                    <input
                      :value="binding.value ?? ''"
                      class="field-input tag-input"
                      type="text"
                      maxlength="12"
                      :placeholder="t('stackServices.tagManualPlaceholder')"
                      autocomplete="off"
                      @input="updateBindingValue(binding.name, $event)"
                    />
                  </div>
                </template>
                <template v-else>
                  <div v-for="binding in form.tagBindings" :key="binding.name" class="ss-tag-value-row">
                    <span class="ss-tag-inline-label">{{ t('stackServices.tagSelectAppVar', { var: tagBindingVar(binding.name) }) }}</span>
                    <div class="tag-app-select-wrap">
                      <AppSelect
                        :model-value="binding.appId ?? ''"
                        :options="multiTagAppOptions(binding)"
                        :placeholder="tagApplicationsLoading ? t('stackServices.tagAppsLoading') : t('stackServices.tagSelectApp')"
                        min-width="0"
                        portal
                        @update:model-value="updateBindingApp(binding.name, $event)"
                      />
                    </div>
                  </div>
                  <span
                    v-if="!tagApplicationsLoading && !tagApplicationsError && tagApplications.length === 0"
                    class="field-hint tag-apps-empty"
                  >{{ t('stackServices.tagAppsEmpty') }}</span>
                </template>
              </template>
            </div>
            <span v-if="formErrors.tagValue" class="field-error">{{ formErrors.tagValue }}</span>
            <span v-if="formErrors.tagAppId" class="field-error">{{ formErrors.tagAppId }}</span>
            <span v-if="formErrors.tagBindings" class="field-error">{{ formErrors.tagBindings }}</span>
            <span v-if="tagApplicationsError" class="field-error">{{ tagApplicationsError }}</span>

            <div class="ss-row ss-row--inline ss-script-row">
              <span class="field-label ss-inline-label">{{ t('stackServices.fieldScriptPackage') }}</span>
              <div class="script-package-controls">
                <button
                  type="button"
                  class="btn-ghost specify-script-btn"
                  :disabled="!form.deployRepoId"
                  @click="openFilePicker('script')"
                >{{ t('stackServices.specifyScript') }}</button>
                <button
                  type="button"
                  class="btn-ghost specify-env-script-btn"
                  :disabled="!form.deployRepoId"
                  @click="openFilePicker('env')"
                >{{ t('stackServices.specifyEnvScript') }}</button>
                <div v-if="form.scriptPaths.length" class="selected-script-list">
                  <span v-for="p in form.scriptPaths" :key="p" class="selected-script-tag mono">{{ p }}</span>
                </div>
                <div v-if="form.envScriptPaths.length" class="selected-script-list">
                  <span v-for="p in form.envScriptPaths" :key="p" class="selected-script-tag selected-env-script-tag mono">{{ p }}</span>
                </div>
              </div>
            </div>
            <span v-if="formErrors.scriptPaths" class="field-error">{{ formErrors.scriptPaths }}</span>
            <span v-if="formErrors.envScriptPaths" class="field-error">{{ formErrors.envScriptPaths }}</span>

            <div class="modal-actions">
              <button type="button" class="btn-ghost" :disabled="saving" @click="closeModal">{{ t('stackServices.cancel') }}</button>
              <button type="submit" class="btn-primary" :disabled="saving">
                {{ saving ? t('stackServices.saving') : t('stackServices.save') }}
              </button>
              <button type="button" class="btn-ghost btn-action--primary save-and-push-btn" :disabled="saving" @click="handleSaveAndPush">
                {{ saving ? t('stackServices.saving') : t('stackServices.saveAndPush') }}
              </button>
            </div>
          </form>
        </div>
      </div>

      <div v-if="copyClusterOpen" class="modal-backdrop">
        <div class="modal modal--wide" role="dialog" aria-modal="true" aria-labelledby="stack-service-copy-cluster-title">
          <h3 id="stack-service-copy-cluster-title" class="modal-title">{{ t('stackServices.copyToClusterTitle') }}</h3>
          <div v-if="copyClusterError" class="banner banner--error" role="alert">{{ copyClusterError }}</div>
          <div class="field">
            <span class="field-label">{{ t('stackServices.copyToClusterTarget') }}</span>
            <div class="copy-cluster-target-select">
              <AppSelect
                v-model="copyClusterTargetServerId"
                :options="copyClusterTargetOptions"
                :placeholder="t('stackServices.copyToClusterSelectTarget')"
                min-width="0"
                portal
              />
            </div>
            <span v-if="copyClusterTargetOptions.length === 0" class="field-hint">{{ t('stackServices.copyToClusterNoTarget') }}</span>
          </div>
          <div class="copy-cluster-table-wrap">
            <table class="ss-table copy-cluster-table">
              <thead>
                <tr>
                  <th class="copy-cluster-check-col">
                    <input
                      type="checkbox"
                      class="copy-cluster-check"
                      :checked="copyClusterAllSelected"
                      :indeterminate.prop="copyClusterSomeSelected"
                      :disabled="copyClusterSourceServices.length === 0"
                      :aria-label="t('stackServices.copyToClusterSelectAll')"
                      @change="toggleCopyClusterAll($event)"
                    />
                  </th>
                  <th>{{ t('stackServices.copyToClusterColName') }}</th>
                  <th>{{ t('stackServices.copyToClusterColPurpose') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in copyClusterSourceServices" :key="item.id">
                  <td class="copy-cluster-check-col">
                    <input
                      type="checkbox"
                      class="copy-cluster-check"
                      :checked="copyClusterSelectedIds.includes(item.id)"
                      :aria-label="t('stackServices.copyToClusterSelectService', { name: item.name })"
                      @change="toggleCopyClusterService(item.id, $event)"
                    />
                  </td>
                  <td class="mono ss-name">{{ item.name }}</td>
                  <td class="ss-purpose">{{ item.purpose || '—' }}</td>
                </tr>
                <tr v-if="copyClusterSourceServices.length === 0">
                  <td colspan="3" class="empty-row">{{ t('stackServices.copyToClusterNoServices') }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div class="modal-actions">
            <button type="button" class="btn-ghost" :disabled="copyClusterBusy" @click="closeCopyClusterDialog">{{ t('stackServices.cancel') }}</button>
            <button
              type="button"
              class="btn-primary"
              :disabled="copyClusterBusy || !copyClusterTargetServerId || copyClusterSelectedIds.length === 0"
              @click="confirmCopyCluster"
            >
              {{ copyClusterBusy ? t('stackServices.copyToClusterExecuting') : t('stackServices.copyToClusterExecute') }}
            </button>
          </div>
        </div>
      </div>

      <div v-if="pickerOpen" class="modal-backdrop modal-backdrop--nested">
        <div class="modal picker-modal" role="dialog" aria-modal="true" aria-labelledby="stack-service-picker-title">
          <h3 id="stack-service-picker-title" class="modal-title">
            {{ pickerMode === 'template' ? t('stackServices.templateFilePickerTitle') : pickerMode === 'env' ? t('stackServices.envScriptFilePickerTitle') : t('stackServices.scriptFilePickerTitle') }}
          </h3>
          <div v-if="pickerError" class="banner banner--error" role="alert">{{ pickerError }}</div>
          <div v-if="pickerLoading" class="field-hint">{{ t('stackServices.loadingRepositoryFiles') }}</div>
          <div v-else-if="pickerFilteredFiles.length === 0" class="field-hint">
            {{ pickerMode === 'template' ? t('stackServices.noTemplateFiles') : pickerMode === 'env' ? t('stackServices.noEnvScriptFiles') : t('stackServices.noScriptFiles') }}
          </div>
          <div v-else class="picker-list">
            <template v-if="pickerMode === 'template'">
              <button
                v-for="file in pickerFilteredFiles"
                :key="file.path"
                type="button"
                class="picker-file picker-file--button"
                :disabled="pickerBusy"
                @click="selectTemplateFile(file.path)"
              >
                <span class="mono">{{ file.path }}</span>
              </button>
            </template>
            <template v-else>
              <label v-for="file in pickerFilteredFiles" :key="file.path" class="picker-file">
                <input
                  :type="form.deployScript === 'deploy.sh' ? 'radio' : 'checkbox'"
                  name="stack-service-script-picker"
                  :checked="pickerSelected.includes(file.path)"
                  @change="togglePickerFile(file.path)"
                />
                <span class="mono">{{ file.path }}</span>
              </label>
            </template>
          </div>
          <div class="modal-actions">
            <button type="button" class="btn-ghost" :disabled="pickerBusy" @click="closeFilePicker">{{ t('stackServices.cancel') }}</button>
            <button v-if="pickerMode !== 'template'" type="button" class="btn-primary" :disabled="pickerBusy" @click="confirmScriptPicker">{{ t('stackServices.confirm') }}</button>
          </div>
        </div>
      </div>

      <div v-if="nodeDialogOpen" class="modal-backdrop modal-backdrop--nested">
        <div class="modal node-dialog" role="dialog" aria-modal="true" aria-labelledby="stack-service-node-dialog-title">
          <div class="node-dialog-head">
            <h3 id="stack-service-node-dialog-title" class="modal-title">{{ t('stackServices.nodeDialogTitle') }}</h3>
            <button type="button" class="btn-ghost" :aria-label="t('stackServices.close')" @click="nodeDialogOpen = false">{{ t('stackServices.close') }}</button>
          </div>
          <div v-if="nodeFetchError" class="banner banner--error" role="alert">{{ nodeFetchError }}</div>
          <div class="field">
            <div class="node-label-head">
              <span class="field-label">{{ t('stackServices.fieldNodeLabels') }}</span>
              <div class="node-label-actions">
                <button type="button" class="btn-ghost btn-action--primary" :disabled="!canApplyNodeLabels" @click="applyNodeLabels('add')">{{ t('stackServices.setDeployTarget') }}</button>
                <button type="button" class="btn-ghost" :disabled="!canApplyNodeLabels" @click="applyNodeLabels('remove')">{{ t('stackServices.cancelDeployTarget') }}</button>
              </div>
            </div>
            <div v-if="loadingSwarmNodes" class="field-hint">{{ t('stackServices.fetchingSwarmNodes') }}</div>
            <div v-else class="node-select node-select--dialog">
              <div class="node-select-menu node-select-menu--dialog" role="listbox" aria-multiselectable="true">
                <input
                  v-model="nodeQuery"
                  type="search"
                  class="node-search-input"
                  :placeholder="t('stackServices.nodeSearchPlaceholder')"
                  :aria-label="t('stackServices.nodeSearchPlaceholder')"
                  autocomplete="off"
                />
                <label v-for="item in filteredSwarmNodes" :key="item.nodeId" class="node-option">
                  <input type="checkbox" :checked="selectedNodeIds.includes(item.nodeId)" @change="toggleNodeSelection(item.nodeId, $event)" />
                  <span class="mono">{{ item.hostname || item.nodeId }}</span>
                  <span class="mono node-ip">{{ item.nodeIp }}</span>
                  <span v-if="item.labels?.stack" class="node-label-tag">stack={{ item.labels.stack }}</span>
                </label>
                <p v-if="swarmNodes.length === 0" class="field-hint">{{ t('stackServices.noWorkerNodes') }}</p>
                <p v-else-if="filteredSwarmNodes.length === 0" class="field-hint">{{ t('stackServices.noMatchingNodes') }}</p>
              </div>
            </div>
          </div>
          <div class="node-result-box">
            <span v-if="selectedSwarmNodes.length === 0" class="field-hint">{{ t('stackServices.noNodesSelected') }}</span>
            <span v-for="item in selectedSwarmNodes" :key="item.nodeId" class="selected-node-tag mono">{{ item.hostname }} ({{ item.nodeIp }})</span>
          </div>
        </div>
      </div>

      <div v-if="deployConfirmOpen && deployConfirmTarget" class="modal-backdrop">
        <div class="modal deploy-confirm-modal" role="dialog" aria-modal="true" aria-labelledby="stack-service-deploy-confirm-title">
          <h3 id="stack-service-deploy-confirm-title" class="modal-title">{{ t('stackServices.deployConfirmTitle') }}</h3>
          <p class="modal-text">{{ deployConfirmMessage }}</p>
          <div v-if="deployConfirmDetails.length" class="deploy-confirm-services">
            <div
              v-for="svc in deployConfirmDetails"
              :key="svc.id || svc.name"
              class="deploy-confirm-service"
            >
              <div class="deploy-confirm-service__head">
                <span class="field-label mono">{{ svc.name }}</span>
                <span class="field-hint">{{ svc.mode }} · {{ svc.replicas }}</span>
              </div>
              <p v-if="svc.image" class="field-hint mono deploy-confirm-service__image">
                <span class="deploy-confirm-service__image-name">{{ imageTag(svc.image) }}</span><span class="deploy-confirm-service__image-digest">{{ imageDigestSuffix(svc.image) }}</span>
              </p>
              <p v-if="svc.tasksError" class="field-error">{{ svc.tasksError }}</p>
              <div class="deploy-confirm-table-wrap">
                <table class="deploy-confirm-table">
                  <thead>
                    <tr>
                      <th>{{ t('stackServices.deployConfirmTaskId') }}</th>
                      <th>{{ t('stackServices.deployConfirmTaskName') }}</th>
                      <th>{{ t('stackServices.deployConfirmTaskImage') }}</th>
                      <th>{{ t('stackServices.deployConfirmTaskNode') }}</th>
                      <th>{{ t('stackServices.deployConfirmTaskDesiredState') }}</th>
                      <th>{{ t('stackServices.deployConfirmTaskCurrentState') }}</th>
                      <th>{{ t('stackServices.deployConfirmTaskError') }}</th>
                      <th>{{ t('stackServices.deployConfirmTaskPorts') }}</th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr v-for="task in svc.tasks ?? []" :key="task.id || task.name">
                      <td class="mono">{{ shortId(task.id) }}</td>
                      <td class="mono">{{ task.name }}</td>
                      <td class="mono" :title="task.image">{{ imageTag(task.image) }}</td>
                      <td class="mono">{{ task.node || '—' }}</td>
                      <td>{{ task.desiredState || '—' }}</td>
                      <td>{{ task.currentState || '—' }}</td>
                      <td class="mono">{{ task.error || '—' }}</td>
                      <td class="mono">{{ task.ports || '—' }}</td>
                    </tr>
                    <tr v-if="!(svc.tasks ?? []).length">
                      <td colspan="8" class="field-hint">{{ t('stackServices.deployConfirmNoTasks') }}</td>
                    </tr>
                  </tbody>
                </table>
              </div>
            </div>
          </div>
          <p v-else-if="deployConfirmNames.length" class="modal-text mono">{{ deployConfirmNames.join(', ') }}</p>
          <div class="modal-actions">
            <button type="button" class="btn-ghost" :disabled="deployConfirmBusy" @click="closeDeployConfirm">{{ t('stackServices.cancel') }}</button>
            <button type="button" class="btn-primary btn-danger" :disabled="deployConfirmBusy" @click="confirmDeploy">
              {{ deployConfirmBusy ? t('stackServices.deployConfirmExecuting') : t('stackServices.deployConfirmExecute') }}
            </button>
          </div>
        </div>
      </div>

      <div v-if="deleteOpen && deleteTarget" class="modal-backdrop">
        <div class="modal" role="dialog" aria-modal="true" aria-labelledby="stack-service-delete-title">
          <h3 id="stack-service-delete-title" class="modal-title">{{ t('stackServices.deleteTitle') }}</h3>
          <div v-if="deleteBanner" class="banner banner--error" role="alert">{{ deleteBanner }}</div>
          <p class="modal-text">{{ t('stackServices.deleteConfirm', { name: deleteTarget.name }) }}</p>
          <div class="modal-actions">
            <button type="button" class="btn-ghost" :disabled="deleting" @click="closeDeleteModal">{{ t('stackServices.cancel') }}</button>
            <button type="button" class="btn-primary btn-danger" :disabled="deleting" @click="confirmDelete">
              {{ deleting ? t('stackServices.deleting') : t('stackServices.confirmDelete') }}
            </button>
          </div>
        </div>
      </div>

      <div v-if="scaleOpen && scaleTarget" class="modal-backdrop">
        <div class="modal modal--wide scale-modal" role="dialog" aria-modal="true" aria-labelledby="stack-service-scale-title">
          <div class="scale-modal-head">
            <h3 id="stack-service-scale-title" class="modal-title">{{ t('stackServices.scaleTitle', { name: scaleTarget.name }) }}</h3>
            <div class="scale-modal-actions">
              <button
                type="button"
                class="btn-ghost scale-refresh-btn"
                data-action="scale-refresh"
                :disabled="scaleLoading || scaleBusy"
                @click="refreshScaleInfo"
              >{{ t('stackServices.refresh') }}</button>
              <button
                type="button"
                class="btn-ghost scale-close-btn"
                data-action="scale-close"
                :aria-label="t('stackServices.close')"
                :title="t('stackServices.close')"
                :disabled="scaleBusy"
                @click="closeScaleModal()"
              >×</button>
            </div>
          </div>
          <div v-if="scaleError" class="banner banner--error" role="alert">{{ scaleError }}</div>
          <div v-if="scaleLoading" class="field-hint">{{ t('stackServices.scaleLoading') }}</div>
          <template v-else-if="scaleInfo">
            <div class="scale-top-row">
              <span class="scale-stats">{{ t('stackServices.scaleStats', { running: scaleInfo.running, desired: scaleInfo.desired, max: scaleInfo.maxPerNode }) }}</span>
              <div class="scale-top-actions">
                <button type="button" class="btn-ghost" :disabled="scaleBusy" @click="closeScaleModal()">{{ t('stackServices.cancel') }}</button>
                <button
                  type="button"
                  class="btn-primary"
                  data-action="scale-execute"
                  :disabled="scaleBusy || scaleLoading || !!scaleConfirm"
                  @click="handleScaleExecute"
                >
                  {{ scaleBusy ? t('stackServices.scaleExecuting') : t('stackServices.scaleExecute') }}
                </button>
              </div>
              <div class="scale-replicas-row">
                <label class="field-label" for="stack-service-scale-replicas">{{ t('stackServices.scaleSetReplicas') }}</label>
                <input
                  id="stack-service-scale-replicas"
                  v-model="scaleReplicas"
                  class="field-input input-replicas scale-replicas-input"
                  type="text"
                  maxlength="4"
                  inputmode="numeric"
                  autocomplete="off"
                />
              </div>
            </div>
            <span v-if="scaleReplicasError" class="field-error">{{ scaleReplicasError }}</span>
            <div class="scale-table-wrap">
              <table class="ss-table scale-service-table">
                <thead>
                  <tr>
                    <th>{{ t('stackServices.scaleColId') }}</th>
                    <th>{{ t('stackServices.scaleColName') }}</th>
                    <th>{{ t('stackServices.scaleColMode') }}</th>
                    <th>{{ t('stackServices.scaleColReplicas') }}</th>
                    <th>{{ t('stackServices.scaleColImage') }}</th>
                    <th>{{ t('stackServices.scaleColPorts') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td class="mono">{{ shortId(scaleInfo.service.id) }}</td>
                    <td class="mono">{{ scaleInfo.service.name }}</td>
                    <td>{{ scaleInfo.service.mode }}</td>
                    <td class="mono">{{ scaleInfo.service.replicas }}</td>
                    <td class="mono" :title="imageTag(scaleInfo.service.image)">{{ imageTag(scaleInfo.service.image) }}</td>
                    <td class="mono">{{ scaleInfo.service.ports || t('stackServices.scaleEmptyPorts') }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div class="field">
              <span class="field-label">{{ t('stackServices.scaleNodesTitle') }}</span>
              <div v-if="scaleNodes.length === 0" class="field-hint">{{ t('stackServices.noWorkerNodes') }}</div>
              <div v-else class="scale-node-groups">
                <div
                  v-for="group in scaleNodeGroups"
                  :key="group.prefix || '__ungrouped'"
                  class="scale-node-group"
                >
                  <div v-if="group.prefix" class="scale-node-group__title mono">{{ group.prefix }}</div>
                  <div class="scale-node-grid">
                    <button
                      v-for="node in group.nodes"
                      :key="node.nodeId"
                      type="button"
                      class="scale-node-btn"
                      :class="`scale-node-btn--${node.color}`"
                      :data-node-id="node.nodeId"
                      :data-color="node.color"
                      :title="node.nodeIp"
                      :disabled="scaleBusy"
                      @click="toggleScaleNode(node)"
                    >
                      <span class="mono">{{ scaleNodeNumber(node) }}</span>
                      <span class="mono scale-node-ip">{{ node.labels?.stack || '—' }}</span>
                    </button>
                  </div>
                </div>
              </div>
            </div>
            <div v-if="scaleMessage" class="banner banner--error" role="alert">{{ scaleMessage }}</div>
          </template>
          <div v-else class="modal-actions">
            <button type="button" class="btn-ghost" @click="closeScaleModal()">{{ t('stackServices.close') }}</button>
          </div>
        </div>
      </div>

      <div v-if="scaleOpen && scaleTarget && scaleConfirm" class="modal-backdrop modal-backdrop--nested">
        <div class="modal scale-confirm-modal" role="dialog" aria-modal="true" aria-labelledby="stack-service-scale-confirm-title">
          <h3 id="stack-service-scale-confirm-title" class="modal-title">{{ t('stackServices.scaleConfirmTitle') }}</h3>
          <div class="scale-confirm" role="alert">
            <p class="scale-confirm__message">{{ scaleConfirm.message }}</p>
            <p v-if="scaleConfirm.removedNodes.length" class="scale-confirm__nodes">
              <span class="field-label">{{ t('stackServices.scaleRemovedNodes') }}:</span>
              <span class="mono">{{ scaleConfirm.removedNodes.join(', ') }}</span>
            </p>
            <p v-if="scaleConfirm.addedNodes.length" class="scale-confirm__nodes">
              <span class="field-label">{{ t('stackServices.scaleAddedNodes') }}:</span>
              <span class="mono">{{ scaleConfirm.addedNodes.join(', ') }}</span>
            </p>
          </div>
          <div class="modal-actions">
            <button type="button" class="btn-ghost" :disabled="scaleBusy" @click="scaleConfirm = null">{{ t('stackServices.cancel') }}</button>
            <button
              type="button"
              class="btn-primary"
              data-action="scale-confirm"
              :disabled="scaleBusy"
              @click="confirmScaleExecute"
            >
              {{ scaleBusy ? t('stackServices.scaleExecuting') : t('stackServices.scaleConfirmExecute') }}
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.ss-root {
  display: flex;
  flex-direction: column;
  gap: var(--settings-page-gap, 20px);
  padding: 24px;
}
.section-head {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 24px;
}
.section-title {
  margin: 0;
  font-size: var(--text-h2, 1.25rem);
  font-weight: 700;
  color: var(--color-text);
}
.section-desc {
  margin: 6px 0 0;
  font-size: var(--text-label);
  color: var(--color-dim);
}
.btn-primary {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 8px 14px;
  font-size: var(--text-label);
  font-weight: 600;
  color: #fff;
  background: var(--color-primary);
  border: 1px solid var(--color-primary);
  border-radius: var(--radius-sm);
  cursor: pointer;
  white-space: nowrap;
}
.btn-primary:hover:not(:disabled) {
  filter: brightness(1.06);
}
.btn-primary:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}
.btn-ghost {
  padding: 6px 10px;
  font-size: var(--text-label);
  font-weight: 500;
  color: var(--color-dim);
  background: transparent;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
  white-space: nowrap;
}
.btn-ghost:hover:not(:disabled) {
  color: var(--color-text);
  border-color: var(--color-dim);
}
.btn-ghost:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.btn-danger {
  color: var(--color-danger, #d4503e);
  border-color: color-mix(in oklch, var(--color-danger, #d4503e) 45%, var(--color-border));
}
.btn-primary.btn-danger {
  color: #ffffff;
  border-color: var(--color-primary);
}
.btn-action--primary {
  color: var(--color-primary);
  border-color: var(--color-primary);
}
.banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 14px;
  font-size: var(--text-label);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
}
.banner--error {
  color: var(--color-danger, #d4503e);
  background: var(--color-red-soft, transparent);
  border-color: color-mix(in oklch, var(--color-danger, #d4503e) 35%, transparent);
}
.banner-retry {
  color: inherit;
  background: transparent;
  border: none;
  cursor: pointer;
  font-weight: 600;
}
.panel {
  display: flex;
  flex-direction: column;
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg, 12px);
  overflow: hidden;
}
.panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 16px;
  font-size: var(--text-label);
  font-weight: 600;
  color: var(--color-dim);
  border-bottom: 1px solid var(--color-border);
}
.panel-meta {
  font-size: var(--text-micro);
  color: var(--color-faint);
  font-weight: 400;
}
.table-wrap {
  overflow-x: auto;
}
.ss-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--text-label);
  text-align: left;
}
.ss-table th {
  padding: 10px 14px;
  font-size: var(--text-caps, 0.72rem);
  letter-spacing: 0.04em;
  color: var(--color-faint);
  background: var(--color-inset);
  border-bottom: 1px solid var(--color-border);
  white-space: nowrap;
}
.ss-table td {
  padding: 10px 14px;
  border-bottom: 1px solid var(--color-border);
  vertical-align: middle;
  color: var(--color-dim);
}
.ss-table tbody tr:last-child td {
  border-bottom: none;
}
.ss-table tbody tr:hover td {
  background: var(--color-card-2);
}
.ss-group-row td {
  padding: 0;
  background: var(--color-card-2);
}
.ss-group-row:hover td {
  background: var(--color-card-2);
}
.ss-group-bar {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 14px;
}
.ss-group-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  color: var(--color-dim);
  background: transparent;
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.ss-group-toggle:hover {
  color: var(--color-text);
  background: var(--color-card);
}
.ss-group-toggle__icon {
  display: inline-block;
  font-size: 14px;
  line-height: 1;
  transform: rotate(90deg);
  transition: transform var(--duration-fast);
}
.ss-group-toggle__icon--collapsed {
  transform: rotate(0deg);
}
.ss-group-server {
  font-size: var(--text-label);
  font-weight: 600;
  color: var(--color-text);
}
.ss-group-count {
  font-size: var(--text-micro);
  color: var(--color-faint);
}
.ss-copy-cluster-btn {
  margin-left: auto;
}
.copy-cluster-target-select {
  max-width: 420px;
}
.copy-cluster-table-wrap {
  max-height: 360px;
  overflow: auto;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
}
.copy-cluster-check-col {
  width: 44px;
  text-align: center;
}
.copy-cluster-check {
  accent-color: var(--color-primary);
  cursor: pointer;
}
.mono {
  font-family: var(--font-mono, ui-monospace, monospace);
  color: var(--color-text);
}
.ss-name {
  font-weight: 600;
}
.ss-tags {
  vertical-align: top;
}
.ss-tag-list {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 4px;
}
.ss-table-tag {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  font-size: var(--text-micro);
  line-height: 1.5;
  color: var(--color-primary);
  background: var(--color-primary-soft);
  border: 1px solid var(--color-primary-line, var(--color-primary));
  border-radius: 999px;
  white-space: nowrap;
}
.ss-tag-empty {
  color: var(--color-faint);
}
.ss-actions {
  vertical-align: middle;
}
.ss-actions-inner {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
}
.skel-row,
.empty-row {
  padding: 14px 16px;
  color: var(--color-faint);
  font-size: var(--text-label);
}
.modal-backdrop {
  position: fixed;
  inset: 0;
  background: color-mix(in oklch, var(--color-text) 40%, transparent);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  z-index: 100;
}
.modal {
  width: 100%;
  max-width: min(896px, 94vw);
  max-height: 92vh;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 18px;
  padding: 24px;
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg, 12px);
  box-shadow: var(--shadow-lg, 0 24px 60px rgba(0, 0, 0, 0.24));
}
.modal--wide {
  max-width: min(1440px, 96vw);
}
.deploy-confirm-modal {
  max-width: min(1120px, 94vw);
}
.deploy-confirm-services {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-width: 0;
}
.deploy-confirm-service {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  padding: 12px;
  border: 1px solid var(--color-border);
  border-radius: 8px;
}
.deploy-confirm-service__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px 12px;
}
.deploy-confirm-service__image {
  margin: 0;
  overflow-wrap: anywhere;
}
.deploy-confirm-service__image-name {
  color: var(--color-text);
}
.deploy-confirm-table-wrap {
  overflow-x: auto;
}
.deploy-confirm-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--text-label);
}
.deploy-confirm-table th,
.deploy-confirm-table td {
  padding: 6px 8px;
  border-bottom: 1px solid var(--color-border);
  text-align: left;
  white-space: nowrap;
}
.deploy-confirm-table th {
  color: var(--color-dim);
  font-weight: 600;
}
.modal-title {
  margin: 0;
  font-size: var(--settings-dialog-title-size, 1.1rem);
  font-weight: 700;
  color: var(--color-text);
}
.modal-text {
  margin: 0;
  font-size: var(--text-label);
  color: var(--color-dim);
}
.ss-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.field {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.field-label {
  font-size: var(--text-label);
  font-weight: 600;
  color: var(--color-dim);
}
.field-input {
  width: 100%;
  box-sizing: border-box;
  padding: 8px 10px;
  font-size: var(--text-label);
  color: var(--color-text);
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
}
.field-input:focus {
  outline: 2px solid var(--color-primary);
  outline-offset: -1px;
}
.ss-template {
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: var(--text-label);
  line-height: 1.45;
  resize: vertical;
  min-height: calc(20 * 1.45em + 18px);
}
.field-error {
  font-size: var(--text-micro);
  color: var(--color-danger, #d4503e);
}
.field-hint {
  font-size: var(--text-micro);
  color: var(--color-faint);
}
.deploy-options {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
}
.deploy-option {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 7px 12px;
  font-size: var(--text-label);
  color: var(--color-dim);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.deploy-option--active {
  color: var(--color-primary);
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
}
.target-row {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-width: 0;
}
.target-row :deep(.app-select) {
  flex: 1 1 0;
  width: 0;
  min-width: 0;
}
.fetch-nodes-btn {
  flex: 0 0 auto;
  min-height: 34px;
}
.template-hint {
  margin: 0;
  line-height: 1.5;
  word-break: break-word;
}
.replicas-hint {
  margin: 0;
}
.replicas-hint code {
  padding: 1px 5px;
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: var(--text-micro);
  color: var(--color-text);
  background: var(--color-inset);
  border: 1px solid var(--color-border);
  border-radius: 4px;
}

.ss-row {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-width: 0;
}
.ss-row--top {
  align-items: center;
  gap: 32px;
}
.ss-top-fields {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 12px;
}
.ss-top-field {
  flex: 1 1 0;
  min-width: 0;
  flex-direction: row;
  align-items: center;
  gap: 8px;
}
.ss-top-field .field-label,
.ss-inline-label,
.ss-replicas-block .field-label {
  white-space: nowrap;
  flex: 0 0 auto;
}
.ss-top-field .field-input {
  flex: 1 1 auto;
  min-width: 0;
}
.ss-replicas-block {
  flex: 0 0 auto;
  margin-left: auto;
  display: flex;
  align-items: stretch;
  gap: 8px;
  min-width: 0;
}
.ss-replicas-block .replicas-text {
  align-items: flex-start;
  text-align: left;
  grid-column: auto;
  grid-row: auto;
}
.ss-replicas-block .replicas-hint {
  white-space: nowrap;
}
.ss-replicas-block .input-replicas {
  width: 6ch;
  max-width: 6ch;
  min-width: 6ch;
  height: auto;
  min-height: 34px;
  align-self: stretch;
  grid-column: auto;
  grid-row: auto;
}
.ss-row-errors {
  display: flex;
  gap: 12px;
  margin-top: -8px;
}
.ss-row--inline {
  gap: 10px;
}
.ss-deploy-script-group {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  flex: 0 0 auto;
}
.template-mode-row .ss-deploy-script-group {
  margin-left: auto;
}
.ss-tag-row {
  display: flex;
  align-items: center;
  width: 100%;
  min-width: 0;
}
.ss-tag-block {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-left: 0;
  flex-wrap: nowrap;
  min-width: 0;
  flex: 1 1 auto;
}
.ss-tag-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  align-items: flex-start;
  min-width: 0;
  flex: 0 0 auto;
}
.ss-tag-text .field-hint {
  white-space: nowrap;
}
.ss-tag-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  min-width: 0;
  flex: 1 1 auto;
}
.ss-tag-controls .deploy-option {
  flex: 0 0 auto;
  white-space: nowrap;
  padding: 5px 8px;
}
.tag-multi-check {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--text-label);
  color: var(--color-dim);
  white-space: nowrap;
  cursor: pointer;
  flex: 0 0 auto;
}
.tag-multi-check input {
  margin: 0;
}
.ss-tag-values {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
.ss-tag-value-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  min-width: 0;
}
.tag-no-vars {
  margin: 0;
}
.ss-tag-inline-label {
  font-size: var(--text-label);
  color: var(--color-dim);
  white-space: nowrap;
  flex: 0 0 auto;
}
.tag-input {
  width: 22ch;
  min-width: 22ch;
  max-width: 22ch;
  min-height: 32px;
  padding: 5px 8px;
  font-family: var(--font-mono, ui-monospace, monospace);
  flex: 0 0 auto;
}
.tag-app-select-wrap {
  flex: 0 0 330px;
  width: 330px;
  min-width: 330px;
  max-width: 330px;
}
.tag-app-select-wrap :deep(.app-select) {
  width: 100%;
  min-width: 0;
}
.tag-apps-empty {
  flex: 0 1 auto;
  min-width: 0;
  white-space: nowrap;
}
.ss-row-controls {
  flex: 1 1 auto;
  min-width: 0;
  width: 100%;
  display: flex;
  align-items: center;
}
.ss-row-controls :deep(.app-select) {
  flex: 1 1 0;
  width: 0;
  min-width: 0;
}
.template-mode-row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: nowrap;
  min-width: 0;
}
.template-mode-radios {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.read-template-btn {
  min-height: 30px;
}
.template-hint {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: nowrap;
}
.template-hint > span:first-child {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.template-commit {
  flex: 0 0 auto;
  color: var(--color-primary);
  white-space: nowrap;
}
.script-package-controls {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.selected-env-script-tag {
  border-style: dashed;
}
.selected-script-list {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.selected-script-tag {
  padding: 3px 8px;
  font-size: var(--text-micro);
  color: var(--color-text);
  background: var(--color-inset);
  border: 1px solid var(--color-border);
  border-radius: 999px;
}
.modal-backdrop--nested {
  z-index: 110;
}
.node-dialog-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.picker-modal {
  max-width: min(640px, 92vw);
}
.picker-list {
  display: flex;
  flex-direction: column;
  gap: 3px;
  max-height: 52vh;
  overflow-y: auto;
  padding: 6px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-card);
}
.picker-file {
  display: flex;
  align-items: center;
  gap: 9px;
  width: 100%;
  box-sizing: border-box;
  padding: 7px 9px;
  font-size: var(--text-label);
  color: var(--color-text);
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  background: transparent;
  cursor: pointer;
  text-align: left;
}
.picker-file:hover {
  background: var(--color-card-2);
}
.picker-file--button {
  font: inherit;
}
.picker-file input {
  accent-color: var(--color-primary);
}
.node-dialog {
  max-width: min(720px, 94vw);
}
.node-select-menu--dialog {
  margin-top: 0;
  max-height: 360px;
}
.field--replicas {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 6ch;
  grid-template-rows: auto auto;
  column-gap: 12px;
  row-gap: 2px;
  align-items: center;
}
.replicas-text {
  grid-column: 1;
  grid-row: 1 / span 2;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 2px;
  min-width: 0;
}
.input-replicas {
  grid-column: 2;
  grid-row: 1 / span 2;
  align-self: stretch;
  box-sizing: border-box;
  width: 6ch;
  max-width: 6ch;
  min-width: 0;
  height: 100%;
  min-height: 34px;
  text-align: center;
  font-family: var(--font-mono, ui-monospace, monospace);
}
.replicas-error {
  grid-column: 1 / -1;
}
.target-nodes-field {
  gap: 6px;
  min-height: 54px;
}
.target-node-list {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.target-node-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 5px 10px;
  font-size: var(--text-label);
  color: var(--color-dim);
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  cursor: default;
  pointer-events: none;
}
.target-node-ip {
  color: var(--color-faint);
  font-size: var(--text-micro);
}
.node-select {
  position: relative;
}
.node-select-trigger {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px;
  font-size: var(--text-label);
  color: var(--color-text);
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
  text-align: left;
}
.node-select-trigger:hover {
  border-color: var(--color-dim);
}
.node-select-menu {
  margin-top: 6px;
  max-height: 220px;
  overflow-y: auto;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-card);
  padding: 4px;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.node-search-input {
  width: 100%;
  box-sizing: border-box;
  padding: 7px 9px;
  margin-bottom: 4px;
  font-size: var(--text-label);
  color: var(--color-text);
  background: var(--color-inset);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  outline: none;
}
.node-search-input:focus {
  border-color: var(--color-primary);
  box-shadow: 0 0 0 2px var(--color-primary-soft);
}
.node-option {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border-radius: var(--radius-sm);
  font-size: var(--text-label);
  color: var(--color-text);
  cursor: pointer;
}
.node-option:hover {
  background: var(--color-card-2);
}
.node-option input[type='checkbox'] {
  accent-color: var(--color-primary);
  cursor: pointer;
}
.node-ip {
  color: var(--color-faint);
  font-size: var(--text-micro);
}
.node-label-tag {
  margin-left: auto;
  padding: 1px 6px;
  font-size: var(--text-micro);
  color: var(--color-primary);
  border: 1px solid var(--color-primary);
  border-radius: 999px;
  white-space: nowrap;
}
.node-result-box {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
  min-height: 34px;
  padding: 8px 10px;
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-inset);
}
.selected-node-tag {
  padding: 2px 7px;
  font-size: var(--text-micro);
  color: var(--color-text);
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: 999px;
}
.node-label-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px 12px;
}
.node-label-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-left: auto;
}
.modal-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 4px;
}
.scale-modal-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.scale-modal-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 0 0 auto;
  margin-left: auto;
}
.scale-refresh-btn,
.scale-close-btn {
  flex: 0 0 auto;
}
.scale-close-btn {
  min-width: 34px;
  height: 34px;
  padding: 0 8px;
  font-size: 18px;
  line-height: 1;
}
.scale-top-row {
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: 16px;
  flex-wrap: wrap;
  font-size: var(--text-label);
  color: var(--color-dim);
}
.scale-top-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-left: auto;
}
.scale-confirm-modal {
  max-width: min(1120px, 94vw);
}
.scale-stats {
  white-space: nowrap;
}
.scale-replicas-row {
  display: flex;
  align-items: center;
  gap: 10px;
}
.scale-replicas-row .field-label {
  white-space: nowrap;
}
.scale-replicas-input {
  width: 6ch;
  max-width: 6ch;
  min-width: 6ch;
  text-align: center;
  font-family: var(--font-mono, ui-monospace, monospace);
}
.scale-table-wrap {
  overflow-x: auto;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
}
.scale-service-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--text-label);
}
.scale-service-table th,
.scale-service-table td {
  padding: 8px 10px;
  text-align: left;
  border-bottom: 1px solid var(--color-border);
  white-space: nowrap;
}
.scale-service-table th {
  color: var(--color-dim);
  font-weight: 600;
  background: var(--color-card);
}
.scale-service-table tbody tr:last-child td {
  border-bottom: none;
}
.scale-node-grid {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.scale-node-groups {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.scale-node-group {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.scale-node-group__title {
  font-size: var(--text-label);
  font-weight: 600;
  color: var(--color-dim);
}
.scale-node-btn {
  display: inline-flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
  padding: 6px 12px;
  font-size: var(--text-label);
  color: var(--color-text);
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
  line-height: 1.3;
  transition: background-color 0.12s ease, border-color 0.12s ease;
}
.scale-node-btn:disabled {
  opacity: 0.65;
  cursor: not-allowed;
}
.scale-node-btn--green {
  border-color: var(--color-green-line, #2e9e5b);
  background: var(--color-green-soft, #e8f7ee);
}
.scale-node-btn--red {
  border-color: var(--color-red-line, #d4503e);
  background: var(--color-red-soft, #fdeceb);
}
.scale-node-btn--blue {
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
  color: var(--color-primary);
}
.scale-node-btn--gray {
  border-color: var(--color-border);
  background: color-mix(in oklch, var(--color-text) 10%, var(--color-card));
  color: var(--color-faint);
}
.scale-node-btn--white {
  border-color: var(--color-border);
  background: var(--color-card);
}
.scale-node-ip {
  font-size: var(--text-micro);
  color: var(--color-faint);
}
.scale-confirm {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-card);
  font-size: var(--text-label);
}
.scale-confirm__message {
  margin: 0;
  font-weight: 600;
  color: var(--color-text);
}
.scale-confirm__nodes {
  margin: 0;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  align-items: center;
}
.scale-confirm__actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 2px;
}
</style>
