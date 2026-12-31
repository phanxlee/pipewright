<script lang="ts">
import type { Server } from '../api/servers'
import type { DockerStackNode, DockerStackService, DockerStackTask, ServerStackServices, ServerStackApiNodes, StackServiceAction, StackServiceActionInput, StackApiStackAction } from '../api/containers'

interface StacksSnapshot {
  identity: string
  nodes: Server[]
  results: Record<string, ServerStackServices>
  errors: Record<string, string>
  visibleNodeIds?: Record<string, boolean>
}

// 保留最近一次 Stack 页结果(仅内存):重新进入页面先展示旧数据,同时后台刷新。
// 登录身份或团队变化时会被立即清空,不跨身份复用。
let stackApiSnapshot: StacksSnapshot | null = null

function getStackApiSnapshot(): StacksSnapshot | null {
  return stackApiSnapshot
}
</script>

<script setup lang="ts">
/*
  StackApi.vue — Stack-API 节点服务总览。基于 Stack 页面复刻,仅展示属性为 stack 的服务器;
  所有数据与动作均通过 Docker Engine API 获取/执行(不经 SSH 在远端执行 docker 命令)。
  每台节点独立回显;重新进入页面时先展示上次结果再后台刷新。
*/
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { usePermissionStore } from '../stores/permissions'
import { useSessionStore } from '../stores/session'
import { listServers } from '../api/servers'
import { forceDeleteStackApiService, getServerStackApiNodes, getServerStackApiServices, stackApiServiceAction, stackApiStackAction } from '../api/containers'
import { updateStackNodeLabels } from '../api/stackServices'
import type { PermissionQuery } from '../api/access'
import { HttpError } from '../api/http'
import { useToast } from '../composables/useToast'
import { useStackNodeRefreshPolling } from '../composables/useStackNodeRefreshPolling'
import PermissionGate from '../components/PermissionGate.vue'
import AppButton from '../components/ui/AppButton.vue'
import EmptyState from '../components/ui/EmptyState.vue'
import ErrorState from '../components/ui/ErrorState.vue'
import SkeletonBlock from '../components/ui/SkeletonBlock.vue'
import { NIcon } from 'naive-ui'
import Stack2 from "@vicons/tabler/es/Stack2"
import { compareHostnames, shortHostname } from '../utils/hostnameSort'

const { t } = useI18n()
const router = useRouter()
const permissions = usePermissionStore()
const session = useSessionStore()
const toast = useToast()
const stackNodeRefresh = useStackNodeRefreshPolling()

let generation = 0
let requestSequence = 0
let controller = new AbortController()

function requestOptions() {
  return {
    signal: controller.signal,
    headers: session.user?.multiTenant === true ? { 'X-Pipewright-Team': permissions.activeTeam } : undefined,
    throwOnUnauthorized: true,
  }
}

function cacheIdentity(): string {
  const user = session.user
  return JSON.stringify([user?.userId ?? user?.username ?? '', user?.multiTenant ?? null, permissions.activeTeam])
}

function canCache(): boolean {
  const user = session.user
  return !!user && !session.isNetworkError && !user.mustChangePassword
}

type LoadState = 'idle' | 'loading' | 'error'
const initialIdentity = cacheIdentity()
const savedSnapshot = getStackApiSnapshot()
const restorable: StacksSnapshot | null =
  canCache() && savedSnapshot?.identity === initialIdentity ? savedSnapshot : null
if (savedSnapshot && (!canCache() || savedSnapshot.identity !== initialIdentity)) stackApiSnapshot = null
const hasSession = !!session.user && !session.isNetworkError
const loadState = ref<LoadState>(restorable && restorable.nodes.length > 0 ? 'idle' : hasSession ? 'loading' : 'idle')
const loadError = ref('')
const refreshing = ref(false)
const nodes = ref<Server[]>(restorable?.nodes ?? [])
const results = ref<Record<string, ServerStackServices>>(restorable?.results ?? {})
const errors = ref<Record<string, string>>(restorable?.errors ?? {})
const visibleNodeIds = ref<Record<string, boolean>>(restorable?.visibleNodeIds ?? {})
const nodeResults = ref<Record<string, ServerStackApiNodes>>({})
const nodeErrors = ref<Record<string, string>>({})
// 每个登记服务器各自维护 TAB:服务 / 节点 / 服务部署。
type StackApiTab = 'services' | 'nodes' | 'deployments'
const STACK_API_TABS: ReadonlyArray<{ key: StackApiTab; labelKey: string }> = [
  { key: 'services', labelKey: 'stackApi.tabServices' },
  { key: 'nodes', labelKey: 'stackApi.tabNodes' },
  { key: 'deployments', labelKey: 'stackApi.tabDeployments' },
]
const activeTabs = ref<Record<string, StackApiTab>>({})
function activeTab(nodeId: string): StackApiTab {
  return activeTabs.value[nodeId] ?? 'services'
}
function setActiveTab(nodeId: string, tab: StackApiTab): void {
  activeTabs.value = { ...activeTabs.value, [nodeId]: tab }
}
// 展开的子表格(service 节点清单)完全来自已预取的 tasks,点击不触发额外请求。
const expandedStacks = ref<Set<string>>(new Set())

// 服务 TAB 的父行按 <stack name> 分组: NAME = <stack name>_<service name>
function stackServiceGroupName(svc: DockerStackService): string {
  const name = (svc.name || '').trim()
  const sep = name.indexOf('_')
  if (sep > 0) return name.slice(0, sep)
  return (svc.stackName || name).trim()
}

function stackGroupKey(nodeId: string, stackName: string): string {
  return `${nodeId}::${stackName}`
}

function stackGroupTasksId(nodeId: string, stackName: string): string {
  return `stack-tasks-${stackGroupKey(nodeId, stackName).replace(/[^A-Za-z0-9_-]/g, '-')}`
}

function isStackExpanded(key: string): boolean {
  return expandedStacks.value.has(key)
}

function toggleStack(key: string): void {
  const next = new Set(expandedStacks.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedStacks.value = next
}

function stackTasks(svc: DockerStackService): DockerStackTask[] {
  return svc.tasks ?? []
}

function shortId(id: string | undefined): string {
  return id && id.length > 12 ? id.slice(0, 12) : (id ?? '')
}

// IMAGE 列只展示 <repo>:<tag>，去掉 @sha256:<digest> 后缀。
function imageTag(image: string | undefined): string {
  const value = image || ''
  const at = value.indexOf('@')
  return at > 0 ? value.slice(0, at) : value
}

// 仅在展开后的 task 行内操作;仅该行 DESIRED STATE 为 Running 时展示 Restart/Stop。
function canActOnTask(task: DockerStackTask): boolean {
  return task.desiredState === 'Running'
}

// CURRENT STATE 以 Pending 开头(如 "Pending 10 seconds ago")的行可点击启动按钮。
function isPendingTask(task: DockerStackTask): boolean {
  return (task.currentState || '').trimStart().startsWith('Pending')
}

// 单实例 Stop 时后台保存的 task NAME -> NODE 关系;Pending 行据此恢复节点标签。
function stoppedTaskNode(nodeId: string, task: DockerStackTask): string {
  const map = results.value[nodeId]?.stoppedTaskNodes
  if (!map) return ''
  return map[task.name] || map[normalizeTaskName(task.name)] || ''
}

function pendingStartNode(nodeId: string, task: DockerStackTask): string {
  return stoppedTaskNode(nodeId, task) || task.node || ''
}

// 任务行 NODE 列:优先显示实时节点;Pending/停止后的任务无 nodeId 时回退到停止前记录的节点。
function taskDisplayNode(nodeId: string, task: DockerStackTask): string {
  return task.node || stoppedTaskNode(nodeId, task)
}

function stackTaskKey(nodeId: string, svc: DockerStackService, task: DockerStackTask): string {
  return `${nodeId}::${svc.id || svc.name}::${task.id || task.name}`
}

function operateQuery(node: Server): PermissionQuery {
  return { action: 'container.operate', resourceId: node.id }
}

const busyStackAction = ref('')
const RESTART_POLL_INTERVAL_MS = 1000
const RESTART_POLL_MAX = 30
const restartPollTokens = new Map<string, number>()
const restartPollTimers = new Map<string, ReturnType<typeof setTimeout>>()
let restartPollSeq = 0

function restartPollKey(nodeId: string, serviceName: string): string {
  return `${nodeId}::${serviceName}`
}

function clearRestartPoll(key: string): void {
  const timer = restartPollTimers.get(key)
  if (timer !== undefined) {
    clearTimeout(timer)
    restartPollTimers.delete(key)
  }
  restartPollTokens.delete(key)
}

function clearAllRestartPolls(): void {
  for (const timer of restartPollTimers.values()) clearTimeout(timer)
  restartPollTimers.clear()
  restartPollTokens.clear()
  for (const timer of taskActionRefreshTimers.values()) clearTimeout(timer)
  taskActionRefreshTimers.clear()
  taskActionRefreshTokens.clear()
  stackNodeRefresh.clearAll()
}

function clearNodeRestartPolls(nodeId: string): void {
  const prefix = `${nodeId}::`
  for (const key of [...restartPollTimers.keys()]) {
    if (key.startsWith(prefix)) clearRestartPoll(key)
  }
  for (const key of [...restartPollTokens.keys()]) {
    if (key.startsWith(prefix)) clearRestartPoll(key)
  }
  for (const key of [...taskActionRefreshTimers.keys()]) {
    if (key.startsWith(prefix)) clearTaskActionRefresh(key)
  }
  for (const key of [...taskActionRefreshTokens.keys()]) {
    if (key.startsWith(prefix)) clearTaskActionRefresh(key)
  }
  stackNodeRefresh.clear(nodeId)
}

// 服务部署 TAB 栈级“重新部署”成功后:每隔 2 秒刷新该 Stack 所在节点,共 60 次。
function startRedeployRefreshPoll(node: Server): void {
  const identity = generation
  stackNodeRefresh.start(node.id, () => {
    if (identity !== generation) return
    return fetchNodeData(node, true, false)
  })
}

function normalizeTaskName(name: string): string {
  return name.replace(/^\\_ /, '')
}

// Restart 成功后每秒刷新该节点服务列表(最多 30 次),直到被重启的 task 行
// 出现新的 TaskID 且 DESIRED STATE 变为 Running。
function startRestartPoll(node: Server, svc: DockerStackService, task: DockerStackTask): void {
  const key = restartPollKey(node.id, svc.name)
  clearRestartPoll(key)
  const token = ++restartPollSeq
  const identity = generation
  const cacheKey = cacheIdentity()
  const originalId = task.id
  const originalName = normalizeTaskName(task.name)
  let attempts = 0
  restartPollTokens.set(key, token)

  const schedule = (): void => {
    if (restartPollTokens.get(key) !== token || generation !== identity) return
    restartPollTimers.set(
      key,
      setTimeout(() => {
        restartPollTimers.delete(key)
        void tick()
      }, RESTART_POLL_INTERVAL_MS),
    )
  }

  const tick = async (): Promise<void> => {
    if (restartPollTokens.get(key) !== token || generation !== identity) return
    attempts++
    const requestSeq = requestSequence
    try {
      const fresh = await getServerStackApiServices(node.id, requestOptions(), true)
      if (restartPollTokens.get(key) !== token || generation !== identity) return
      if (requestSequence !== requestSeq) {
        schedule()
        return
      }
      results.value = { ...results.value, [node.id]: fresh }
      if (errors.value[node.id]) {
        const nextErrors = { ...errors.value }
        delete nextErrors[node.id]
        errors.value = nextErrors
      }
      persistSnapshot(cacheKey)
      const freshSvc = fresh.services.find((item) => item.name === svc.name)
      const done = (freshSvc?.tasks ?? []).some(
        (item) =>
          item.id !== originalId &&
          item.desiredState === 'Running' &&
          normalizeTaskName(item.name) === originalName,
      )
      if (done || attempts >= RESTART_POLL_MAX) {
        clearRestartPoll(key)
        return
      }
    } catch {
      if (restartPollTokens.get(key) !== token || generation !== identity) return
      if (attempts >= RESTART_POLL_MAX) {
        clearRestartPoll(key)
        return
      }
    }
    schedule()
  }

  schedule()
}

// 服务 TAB 单实例 Stop / Restart 成功后:每 2 秒通过 Docker API 刷新该 stack 服务信息,共 30 次。
// 同一 stack 服务的不同实例再次触发时,取消旧轮询并重新从 1 计次。
const TASK_ACTION_REFRESH_INTERVAL_MS = 2000
const TASK_ACTION_REFRESH_MAX = 30
const taskActionRefreshTokens = new Map<string, number>()
const taskActionRefreshTimers = new Map<string, ReturnType<typeof setTimeout>>()
let taskActionRefreshSeq = 0

function taskActionRefreshKey(nodeId: string, serviceName: string): string {
  return `${nodeId}::${serviceName}`
}

function clearTaskActionRefresh(key: string): void {
  const timer = taskActionRefreshTimers.get(key)
  if (timer !== undefined) {
    clearTimeout(timer)
    taskActionRefreshTimers.delete(key)
  }
  taskActionRefreshTokens.delete(key)
}

function startTaskActionRefreshPoll(node: Server, svc: DockerStackService): void {
  const key = taskActionRefreshKey(node.id, svc.name)
  clearTaskActionRefresh(key)
  const token = ++taskActionRefreshSeq
  const identity = generation
  const cacheKey = cacheIdentity()
  let attempts = 0
  taskActionRefreshTokens.set(key, token)

  const schedule = (): void => {
    if (taskActionRefreshTokens.get(key) !== token || generation !== identity) return
    taskActionRefreshTimers.set(
      key,
      setTimeout(() => {
        taskActionRefreshTimers.delete(key)
        void tick()
      }, TASK_ACTION_REFRESH_INTERVAL_MS),
    )
  }

  const tick = async (): Promise<void> => {
    if (taskActionRefreshTokens.get(key) !== token || generation !== identity) return
    attempts++
    const requestSeq = requestSequence
    try {
      const fresh = await getServerStackApiServices(node.id, requestOptions(), true)
      if (taskActionRefreshTokens.get(key) !== token || generation !== identity) return
      if (requestSequence !== requestSeq) {
        if (attempts >= TASK_ACTION_REFRESH_MAX) {
          clearTaskActionRefresh(key)
          return
        }
        schedule()
        return
      }
      results.value = { ...results.value, [node.id]: fresh }
      if (errors.value[node.id]) {
        const nextErrors = { ...errors.value }
        delete nextErrors[node.id]
        errors.value = nextErrors
      }
      persistSnapshot(cacheKey)
    } catch {
      if (taskActionRefreshTokens.get(key) !== token || generation !== identity) return
    }
    if (taskActionRefreshTokens.get(key) !== token || generation !== identity) return
    if (attempts >= TASK_ACTION_REFRESH_MAX) {
      clearTaskActionRefresh(key)
      return
    }
    schedule()
  }

  schedule()
}

async function runStackAction(
  node: Server,
  svc: DockerStackService,
  task: DockerStackTask,
  action: StackServiceAction,
): Promise<void> {
  const key = stackTaskKey(node.id, svc, task)
  const nodeName = actionNodeName(node.id, task)
  if (!canActOnTask(task) || busyStackAction.value || !permissions.allowed(permissions.activeTeam, operateQuery(node))) return
  if (!nodeName || !svc.stackName || (action === 'restart' && !task.id)) return
  const identity = generation
  const input =
    action === 'restart'
      ? { action, service: svc.name, stackName: svc.stackName, taskId: task.id, taskName: task.name, node: nodeName }
      : { action, service: svc.name, stackName: svc.stackName, taskName: task.name, node: nodeName }
  busyStackAction.value = key
  let succeeded = false
  try {
    const result = await stackApiServiceAction(node.id, input, requestOptions())
    if (identity !== generation) return
    if (result.ok) {
      succeeded = true
      const detail =
        action === 'restart'
          ? t('stackApi.restartTaskDoneDetail', { node: nodeName, stackName: svc.stackName })
          : svc.name
      toast.success(t(action === 'restart' ? 'stackApi.restartDone' : 'stackApi.stopDone'), { detail })
    } else {
      toast.error(t('stacks.actionFailed'), { detail: result.error || svc.name })
    }
  } catch (err) {
    if (identity !== generation) return
    const detail =
      err instanceof HttpError
        ? err.status === 0
          ? t('stacks.errConnect')
          : (err.apiError?.message ?? t('stacks.actionFailed'))
        : t('stacks.actionFailed')
    toast.error(t('stacks.actionFailed'), { detail })
  } finally {
    if (busyStackAction.value === key) busyStackAction.value = ''
  }
  if (succeeded) {
    startTaskActionRefreshPoll(node, svc)
  }
}

// Pending 实例启动:恢复该实例停止时保存的 NODE 的 stack=<stack name> 标签。
async function runPendingStart(node: Server, svc: DockerStackService, task: DockerStackTask): Promise<void> {
  const key = stackTaskKey(node.id, svc, task)
  if (busyStackAction.value || !svc.stackName || !permissions.allowed(permissions.activeTeam, operateQuery(node))) return
  const identity = generation
  const nodeName = pendingStartNode(node.id, task)
  const input: StackServiceActionInput = {
    action: 'start',
    service: svc.name,
    stackName: svc.stackName,
    taskName: task.name,
  }
  if (nodeName) input.node = nodeName
  busyStackAction.value = key
  let succeeded = false
  try {
    const result = await stackApiServiceAction(node.id, input, requestOptions())
    if (identity !== generation) return
    if (result.ok) {
      succeeded = true
      toast.success(t('stackApi.startDone'), { detail: svc.name })
    } else {
      toast.error(t('stacks.actionFailed'), { detail: result.error || svc.name })
    }
  } catch (err) {
    if (identity !== generation) return
    const detail =
      err instanceof HttpError
        ? err.status === 0
          ? t('stacks.errConnect')
          : (err.apiError?.message ?? t('stacks.actionFailed'))
        : t('stacks.actionFailed')
    toast.error(t('stacks.actionFailed'), { detail })
  } finally {
    if (busyStackAction.value === key) busyStackAction.value = ''
  }
  if (succeeded) {
    startTaskActionRefreshPoll(node, svc)
  }
}

function persistSnapshot(identity: string): void {
  if (!canCache() || cacheIdentity() !== identity) return
  stackApiSnapshot = {
    identity,
    nodes: nodes.value,
    results: results.value,
    errors: errors.value,
    visibleNodeIds: visibleNodeIds.value,
  }
}

function nodeServices(id: string): ServerStackServices['services'] {
  return results.value[id]?.services ?? []
}

interface StackServiceTaskRow {
  svc: DockerStackService
  task: DockerStackTask
}

interface StackServiceGroup {
  stackName: string
  services: DockerStackService[]
  taskRows: StackServiceTaskRow[]
  taskErrors: string[]
}

const EMPTY_SERVICE_GROUPS: StackServiceGroup[] = []

// 服务 TAB 按 stack name 分组;组内保持服务列表顺序,子行按服务顺序拼接所有任务。
const serviceGroupsByServer = computed<Record<string, StackServiceGroup[]>>(() => {
  const out: Record<string, StackServiceGroup[]> = {}
  for (const [nodeId, result] of Object.entries(results.value)) {
    const groups = new Map<string, DockerStackService[]>()
    for (const svc of result.services ?? []) {
      const stackName = stackServiceGroupName(svc)
      const bucket = groups.get(stackName)
      if (bucket) bucket.push(svc)
      else groups.set(stackName, [svc])
    }
    out[nodeId] = Array.from(groups, ([stackName, services]) => ({
      stackName,
      services,
      taskRows: services.flatMap((svc) => stackTasks(svc).map((task) => ({ svc, task }))),
      taskErrors: services.map((svc) => svc.tasksError).filter((msg): msg is string => !!msg),
    }))
  }
  return out
})

function serviceGroups(nodeId: string): StackServiceGroup[] {
  return serviceGroupsByServer.value[nodeId] ?? EMPTY_SERVICE_GROUPS
}

function nodeUnavailable(id: string): boolean {
  const r = results.value[id]
  return !!r && (!r.reachable || !!r.error)
}

function serverHost(s: Server): string {
  return `${s.user}@${s.host}:${s.port}`
}

function stackNodeHostname(s: Server): string {
  return (s.name || s.host || '').trim()
}

// 所有 Docker Stack部署节点统一按 hostname 自然排序(标签与下方表格一致)。
const sortedNodes = computed(() =>
  nodes.value.slice().sort((a, b) => {
    const byHost = compareHostnames(stackNodeHostname(a), stackNodeHostname(b))
    if (byHost !== 0) return byHost
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0
  }),
)

function isNodeVisible(nodeId: string): boolean {
  return visibleNodeIds.value[nodeId] === true
}

const visibleNodes = computed(() => sortedNodes.value.filter((node) => isNodeVisible(node.id)))

const totalServices = computed(() =>
  visibleNodes.value.reduce((n, node) => n + (results.value[node.id]?.services.length ?? 0), 0),
)

interface StackNodeView {
  sorted: DockerStackNode[]
  byNodeId: Map<string, DockerStackNode>
  byHostname: Map<string, DockerStackNode>
}

const EMPTY_NODES: DockerStackNode[] = []
const EMPTY_DEPLOYMENT_GROUPS: StackDeploymentGroup[] = []
const EMPTY_SELECTION = new Set<string>()

// 节点排序与关联索引按 nodeResults 变化计算一次,避免每次渲染/TAB 切换重复排序
// (196+ 节点时多次 nodeRows 排序会导致数秒渲染卡顿)。
const nodeViews = computed<Record<string, StackNodeView>>(() => {
  const out: Record<string, StackNodeView> = {}
  for (const [nodeId, data] of Object.entries(nodeResults.value)) {
    const sorted = [...(data.nodes ?? [])].sort((a, b) => {
      const byHost = compareHostnames(a.hostname || '', b.hostname || '')
      if (byHost !== 0) return byHost
      const ai = a.nodeId || ''
      const bi = b.nodeId || ''
      return ai < bi ? -1 : ai > bi ? 1 : 0
    })
    const byNodeId = new Map<string, DockerStackNode>()
    const byHostname = new Map<string, DockerStackNode>()
    for (const item of sorted) {
      if (item.nodeId) byNodeId.set(item.nodeId, item)
      if (item.hostname) byHostname.set(item.hostname, item)
    }
    out[nodeId] = { sorted, byNodeId, byHostname }
  }
  return out
})

// 节点 TAB 按 hostname 排序展示(使用按数据缓存的排序结果,不在渲染中重复排序)。
function nodeRows(nodeId: string): DockerStackNode[] {
  return nodeViews.value[nodeId]?.sorted ?? EMPTY_NODES
}

function nodeData(nodeId: string) {
  return nodeResults.value[nodeId]
}

function tabCount(nodeId: string, tab: StackApiTab): number {
  if (tab === 'nodes') return nodeRows(nodeId).length
  if (tab === 'deployments') return deploymentStackCount(nodeId)
  return nodeServices(nodeId).length
}

interface StackDeploymentRow {
  svc: DockerStackService
  task: DockerStackTask
}

// 历史 task 行以 `\_` 开头;服务部署 TAB 仅展示当前实例,忽略所有历史实例。
function isHistoricalTask(task: DockerStackTask): boolean {
  return task.name.trimStart().startsWith('\\_')
}

interface StackDeploymentGroup {
  stackName: string
  rows: StackDeploymentRow[]
  stopped: boolean
}

// 服务部署 TAB:按 stack name 分组(主表按 stack name 排序),组内为当前实例,
// 按关联节点的 hostname 排序;所有 `\_` 历史实例在分组前已过滤。
// 分组/过滤/排序按 results + nodeViews 变化计算一次并缓存,不在每次渲染时重算。
const deploymentGroupsByServer = computed<Record<string, StackDeploymentGroup[]>>(() => {
  const out: Record<string, StackDeploymentGroup[]> = {}
  const views = nodeViews.value
  const lookupHostname = (nodeId: string, task: DockerStackTask): string => {
    const view = views[nodeId]
    if (!view) return ''
    if (task.nodeId) {
      const byId = view.byNodeId.get(task.nodeId)
      if (byId) return byId.hostname
    }
    return view.byHostname.get(task.node)?.hostname ?? ''
  }
  for (const [nodeId, serviceResult] of Object.entries(results.value)) {
    const groups = new Map<string, StackDeploymentRow[]>()
    const stoppedFlags = new Map<string, boolean>()
    for (const svc of serviceResult.services ?? []) {
      const stackName = (svc.stackName || svc.name).trim()
      if (!stackName) continue
      if (!groups.has(stackName)) {
        groups.set(stackName, [])
        stoppedFlags.set(stackName, true)
      }
      stoppedFlags.set(stackName, stoppedFlags.get(stackName)! && svc.stopped === true)
      const rows = groups.get(stackName)!
      for (const task of stackTasks(svc)) {
        if (!isHistoricalTask(task)) rows.push({ svc, task })
      }
    }
    out[nodeId] = Array.from(groups.entries())
      .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
      .map(([stackName, rows]) => ({
        stackName,
        stopped: stoppedFlags.get(stackName) ?? false,
        rows: rows.sort((a, b) => {
          const ah = lookupHostname(nodeId, a.task)
          const bh = lookupHostname(nodeId, b.task)
          const byHost = compareHostnames(ah, bh)
          if (byHost !== 0) return byHost
          if (a.task.name !== b.task.name) return a.task.name < b.task.name ? -1 : 1
          return a.task.id < b.task.id ? -1 : a.task.id > b.task.id ? 1 : 0
        }),
      }))
  }
  return out
})

function deploymentGroups(nodeId: string): StackDeploymentGroup[] {
  return deploymentGroupsByServer.value[nodeId] ?? EMPTY_DEPLOYMENT_GROUPS
}

function deploymentStackCount(nodeId: string): number {
  return deploymentGroups(nodeId).length
}

const expandedDeploymentStacks = ref<Set<string>>(new Set())
function deploymentStackKey(nodeId: string, stackName: string): string {
  return `${nodeId}::${stackName}`
}
function isDeploymentExpanded(nodeId: string, stackName: string): boolean {
  return expandedDeploymentStacks.value.has(deploymentStackKey(nodeId, stackName))
}
function toggleDeploymentStack(nodeId: string, stackName: string): void {
  const key = deploymentStackKey(nodeId, stackName)
  const next = new Set(expandedDeploymentStacks.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedDeploymentStacks.value = next
}

function deploymentGroupKey(nodeId: string, stackName: string): string {
  return `${nodeId}::${stackName}`
}

const selectedDeployments = ref<Record<string, Set<string>>>({})
const busyStackLevelAction = ref('')
const busyDeploymentBulk = ref('')
const busyForceDelete = ref('')

function deploymentSelectionSet(nodeId: string, stackName: string): Set<string> {
  return selectedDeployments.value[deploymentGroupKey(nodeId, stackName)] ?? EMPTY_SELECTION
}

function isDeploymentSelected(nodeId: string, stackName: string, svc: DockerStackService, task: DockerStackTask): boolean {
  return deploymentSelectionSet(nodeId, stackName).has(stackTaskKey(nodeId, svc, task))
}

function isGroupAllSelected(nodeId: string, group: StackDeploymentGroup): boolean {
  const set = deploymentSelectionSet(nodeId, group.stackName)
  return group.rows.length > 0 && group.rows.every((row) => set.has(stackTaskKey(nodeId, row.svc, row.task)))
}

function isGroupSomeSelected(nodeId: string, group: StackDeploymentGroup): boolean {
  const set = deploymentSelectionSet(nodeId, group.stackName)
  return group.rows.some((row) => set.has(stackTaskKey(nodeId, row.svc, row.task))) && !isGroupAllSelected(nodeId, group)
}

function hasDeploymentSelection(nodeId: string, group: StackDeploymentGroup): boolean {
  const set = deploymentSelectionSet(nodeId, group.stackName)
  return group.rows.some((row) => set.has(stackTaskKey(nodeId, row.svc, row.task)))
}

function setGroupSelection(nodeId: string, stackName: string, keys: Iterable<string>): void {
  const next = { ...selectedDeployments.value }
  const key = deploymentGroupKey(nodeId, stackName)
  if (keys) next[key] = new Set(keys)
  else delete next[key]
  selectedDeployments.value = next
}

function clearDeploymentSelection(nodeId: string, stackName: string): void {
  const next = { ...selectedDeployments.value }
  delete next[deploymentGroupKey(nodeId, stackName)]
  selectedDeployments.value = next
}

function toggleDeploymentRow(
  nodeId: string,
  stackName: string,
  svc: DockerStackService,
  task: DockerStackTask,
  event: Event,
): void {
  const checked = (event.target as HTMLInputElement).checked
  const set = new Set(deploymentSelectionSet(nodeId, stackName))
  const key = stackTaskKey(nodeId, svc, task)
  if (checked) set.add(key)
  else set.delete(key)
  if (set.size === 0) clearDeploymentSelection(nodeId, stackName)
  else setGroupSelection(nodeId, stackName, set)
}

function toggleDeploymentGroup(nodeId: string, group: StackDeploymentGroup, event: Event): void {
  const checked = (event.target as HTMLInputElement).checked
  if (!checked) {
    clearDeploymentSelection(nodeId, group.stackName)
    return
  }
  setGroupSelection(
    nodeId,
    group.stackName,
    group.rows.map((row) => stackTaskKey(nodeId, row.svc, row.task)),
  )
}

function stackActionErrorDetail(err: unknown): string {
  return err instanceof HttpError
    ? err.status === 0
      ? t('stacks.errConnect')
      : (err.apiError?.message ?? t('stacks.actionFailed'))
    : t('stacks.actionFailed')
}

async function runStackLevelAction(node: Server, group: StackDeploymentGroup, action: StackApiStackAction): Promise<void> {
  const key = deploymentGroupKey(node.id, group.stackName)
  if (busyStackLevelAction.value || !permissions.allowed(permissions.activeTeam, operateQuery(node))) return
  const identity = generation
  busyStackLevelAction.value = key
  let succeeded = false
  try {
    const result = await stackApiStackAction(node.id, { action, stackName: group.stackName }, requestOptions())
    if (identity !== generation) return
    if (result.ok) {
      succeeded = true
      clearDeploymentSelection(node.id, group.stackName)
      const doneKey = action === 'start' ? 'stackApi.startDone' : action === 'stop' ? 'stackApi.stopDone' : 'stackApi.restartDone'
      toast.success(t(doneKey), { detail: group.stackName })
    } else {
      toast.error(t('stacks.actionFailed'), { detail: result.error || group.stackName })
    }
  } catch (err) {
    if (identity !== generation) return
    toast.error(t('stacks.actionFailed'), { detail: stackActionErrorDetail(err) })
  } finally {
    if (busyStackLevelAction.value === key) busyStackLevelAction.value = ''
  }
  if (succeeded) {
    if (action === 'restart') startRedeployRefreshPoll(node)
    void load()
  }
}

async function runForceDelete(node: Server, group: StackDeploymentGroup): Promise<void> {
  const key = deploymentGroupKey(node.id, group.stackName)
  if (busyForceDelete.value || !permissions.allowed(permissions.activeTeam, operateQuery(node))) return
  const identity = generation
  busyForceDelete.value = key
  let succeeded = false
  try {
    const result = await forceDeleteStackApiService(node.id, { stackName: group.stackName }, requestOptions())
    if (identity !== generation) return
    if (result.ok) {
      succeeded = true
      const current = results.value[node.id]
      if (current) {
        const remaining = (current.services ?? []).filter(
          (svc) => !(svc.stopped === true && (svc.stackName || svc.name).trim() === group.stackName),
        )
        results.value = { ...results.value, [node.id]: { ...current, services: remaining } }
      }
      clearDeploymentSelection(node.id, group.stackName)
      const nextExpanded = new Set(expandedDeploymentStacks.value)
      if (nextExpanded.delete(key)) expandedDeploymentStacks.value = nextExpanded
      persistSnapshot(cacheIdentity())
      toast.success(t('stackApi.forceDeleteDone'), { detail: group.stackName })
    } else {
      toast.error(t('stacks.actionFailed'), { detail: result.error || group.stackName })
    }
  } catch (err) {
    if (identity !== generation) return
    toast.error(t('stacks.actionFailed'), { detail: stackActionErrorDetail(err) })
  } finally {
    if (identity === generation && busyForceDelete.value === key) busyForceDelete.value = ''
  }
  if (!succeeded) return
}

async function runBulkDeploymentAction(
  node: Server,
  group: StackDeploymentGroup,
  action: 'restart' | 'stop',
): Promise<void> {
  const key = deploymentGroupKey(node.id, group.stackName)
  if (busyDeploymentBulk.value || !permissions.allowed(permissions.activeTeam, operateQuery(node))) return
  const set = deploymentSelectionSet(node.id, group.stackName)
  const rows = group.rows.filter((row) => set.has(stackTaskKey(node.id, row.svc, row.task)))
  if (rows.length === 0) return
  const inputs = rows
    .map((row) => {
      const nodeName = actionNodeName(node.id, row.task)
      const stackName = row.svc.stackName || group.stackName
      if (!nodeName || !stackName || (action === 'restart' && !row.task.id)) return null
      return {
        row,
        input:
          action === 'restart'
            ? { action: 'restart' as const, service: row.svc.name, stackName, taskId: row.task.id, taskName: row.task.name, node: nodeName }
            : { action: 'stop' as const, service: row.svc.name, stackName, taskName: row.task.name, node: nodeName },
      }
    })
    .filter((item): item is NonNullable<typeof item> => item !== null)
  if (inputs.length === 0) return
  const identity = generation
  busyDeploymentBulk.value = key
  let okCount = 0
  let failCount = 0
  const restartedRows: StackDeploymentRow[] = []
  try {
    const results = await Promise.allSettled(
      inputs.map((item) => stackApiServiceAction(node.id, item.input, requestOptions())),
    )
    if (identity !== generation) return
    results.forEach((result, index) => {
      if (result.status === 'fulfilled' && result.value.ok) {
        okCount++
        if (action === 'restart') restartedRows.push(inputs[index]!.row)
      } else {
        failCount++
      }
    })
    if (failCount === 0) {
      toast.success(t(action === 'restart' ? 'stackApi.restartDone' : 'stackApi.stopDone'), { detail: group.stackName })
    } else if (okCount === 0) {
      toast.error(t('stacks.actionFailed'), { detail: group.stackName })
    } else {
      toast.warn(t('stackApi.bulkPartial'), { detail: `${okCount}/${inputs.length}` })
    }
    clearDeploymentSelection(node.id, group.stackName)
    if (action === 'restart') {
      if (okCount > 0) startRedeployRefreshPoll(node)
      const seenServices = new Set<string>()
      for (const row of restartedRows) {
        if (seenServices.has(row.svc.name)) continue
        seenServices.add(row.svc.name)
        startRestartPoll(node, row.svc, row.task)
      }
    } else if (okCount > 0) {
      void load(true)
    }
  } catch (err) {
    if (identity !== generation) return
    toast.error(t('stacks.actionFailed'), { detail: stackActionErrorDetail(err) })
  } finally {
    if (busyDeploymentBulk.value === key) busyDeploymentBulk.value = ''
  }
}

function taskNodeRow(nodeId: string, task: DockerStackTask) {
  const view = nodeViews.value[nodeId]
  if (!view) return undefined
  if (task.nodeId) {
    const byID = view.byNodeId.get(task.nodeId)
    if (byID) return byID
  }
  return view.byHostname.get(task.node)
}

// ─── 节点标签设置 ───────────────────────────────────────────────────────────

type NodeLabelColor = 'blue' | 'white'

interface NodeLabelDialogNode extends DockerStackNode {
  baseColor: NodeLabelColor
  color: NodeLabelColor
}

const nodeLabelDialogOpen = ref(false)
const nodeLabelDialogServer = ref<Server | null>(null)
const nodeLabelDialogStack = ref('')
const nodeLabelDialogNodes = ref<NodeLabelDialogNode[]>([])
const nodeLabelDialogLoading = ref(false)
const nodeLabelDialogBusy = ref(false)
const nodeLabelDialogError = ref('')
const nodeLabelDialogQuery = ref('')
const nodeLabelDialogWidth = ref<number | null>(null)
let nodeLabelDialogObserver: ResizeObserver | null = null
let nodeLabelDialogAnchor: HTMLElement | null = null

function stopNodeLabelDialogWidthWatch(): void {
  if (nodeLabelDialogObserver) {
    nodeLabelDialogObserver.disconnect()
    nodeLabelDialogObserver = null
  }
  nodeLabelDialogAnchor = null
}

function syncNodeLabelDialogWidth(): void {
  if (!nodeLabelDialogAnchor) return
  const width = Math.floor(nodeLabelDialogAnchor.getBoundingClientRect().width)
  nodeLabelDialogWidth.value = width > 0 ? width : null
}

function watchNodeLabelDialogWidth(): void {
  stopNodeLabelDialogWidthWatch()
  nodeLabelDialogWidth.value = null
  const anchor =
    document.querySelector<HTMLElement>('.stack-card .stack-table') ??
    document.querySelector<HTMLElement>('.stack-card')
  if (!anchor) return
  nodeLabelDialogAnchor = anchor
  syncNodeLabelDialogWidth()
  if (typeof ResizeObserver !== 'undefined') {
    nodeLabelDialogObserver = new ResizeObserver(syncNodeLabelDialogWidth)
    nodeLabelDialogObserver.observe(anchor)
  }
}

const nodeLabelDialogStacks = computed(() => {
  const node = nodeLabelDialogServer.value
  if (!node) return []
  const names = new Set<string>()
  for (const svc of nodeServices(node.id)) {
    const name = (svc.stackName || stackServiceGroupName(svc) || svc.name || '').trim()
    if (name) names.add(name)
  }
  for (const group of deploymentGroups(node.id)) {
    if (group.stackName) names.add(group.stackName)
  }
  return Array.from(names).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
})

const canApplyNodeLabelAdd = computed(
  () =>
    !nodeLabelDialogLoading.value &&
    !nodeLabelDialogBusy.value &&
    !!nodeLabelDialogStack.value &&
    nodeLabelDialogNodes.value.some((node) => node.baseColor === 'white' && node.color === 'blue'),
)

const canApplyNodeLabelRemove = computed(
  () =>
    !nodeLabelDialogLoading.value &&
    !nodeLabelDialogBusy.value &&
    !!nodeLabelDialogStack.value &&
    nodeLabelDialogNodes.value.some((node) => node.baseColor === 'blue' && node.color === 'white'),
)

const filteredNodeLabelDialogNodes = computed(() => {
  const query = nodeLabelDialogQuery.value.trim().toLowerCase()
  if (!query) return nodeLabelDialogNodes.value
  return nodeLabelDialogNodes.value.filter(
    (item) =>
      (item.hostname || '').toLowerCase().includes(query) ||
      (item.nodeIp || '').toLowerCase().includes(query),
  )
})

function parseNodeHostnameParts(hostname: string): { prefix: string; number: string } {
  const short = shortHostname(hostname) || (hostname || '').trim()
  const idx = short.lastIndexOf('-')
  if (idx > 0 && idx < short.length - 1) {
    return { prefix: short.slice(0, idx), number: short.slice(idx + 1) }
  }
  return { prefix: '', number: short }
}

const nodeLabelDialogGroups = computed(() => {
  const groups = new Map<string, NodeLabelDialogNode[]>()
  for (const node of filteredNodeLabelDialogNodes.value) {
    const { prefix } = parseNodeHostnameParts(node.hostname)
    const bucket = groups.get(prefix)
    if (bucket) bucket.push(node)
    else groups.set(prefix, [node])
  }
  return Array.from(groups, ([prefix, nodes]) => ({ prefix, nodes }))
})

function nodeLabelDialogNodeNumber(node: DockerStackNode): string {
  return parseNodeHostnameParts(node.hostname).number || node.nodeId
}

function resetNodeLabelDialogColors(): void {
  const stackName = nodeLabelDialogStack.value
  nodeLabelDialogNodes.value = nodeLabelDialogNodes.value.map((node) => {
    const baseColor: NodeLabelColor = (node.labels?.stack ?? '') === stackName ? 'blue' : 'white'
    return { ...node, baseColor, color: baseColor }
  })
}

function toggleNodeLabelDialogNode(node: NodeLabelDialogNode): void {
  if (nodeLabelDialogLoading.value || nodeLabelDialogBusy.value) return
  node.color = node.color === 'blue' ? 'white' : 'blue'
}

function selectNodeLabelStack(stackName: string): void {
  if (nodeLabelDialogBusy.value) return
  nodeLabelDialogStack.value = stackName
  resetNodeLabelDialogColors()
}

function closeNodeLabelDialog(): void {
  if (nodeLabelDialogBusy.value) return
  stopNodeLabelDialogWidthWatch()
  nodeLabelDialogWidth.value = null
  nodeLabelDialogOpen.value = false
  nodeLabelDialogServer.value = null
  nodeLabelDialogStack.value = ''
  nodeLabelDialogNodes.value = []
  nodeLabelDialogQuery.value = ''
  nodeLabelDialogLoading.value = false
  nodeLabelDialogError.value = ''
}

async function fetchNodeLabelDialogNodes(node: Server): Promise<void> {
  const identity = generation
  nodeLabelDialogLoading.value = true
  nodeLabelDialogError.value = ''
  try {
    const result: ServerStackApiNodes = await getServerStackApiNodes(node.id, requestOptions(), true)
    if (identity !== generation) return
    if (result.error) nodeLabelDialogError.value = result.error
    const workers = (result.nodes ?? [])
      .filter((item) => item.role === 'worker')
      .slice()
      .sort((a, b) => {
        const byHost = compareHostnames(a.hostname || '', b.hostname || '')
        if (byHost !== 0) return byHost
        const ai = a.nodeId || ''
        const bi = b.nodeId || ''
        return ai < bi ? -1 : ai > bi ? 1 : 0
      })
    nodeLabelDialogNodes.value = workers.map((item) => ({
      ...item,
      baseColor: 'white',
      color: 'white',
    }))
    resetNodeLabelDialogColors()
  } catch (err) {
    if (identity !== generation) return
    nodeLabelDialogError.value =
      err instanceof HttpError
        ? err.status === 0
          ? t('stacks.errConnect')
          : (err.apiError?.message ?? t('stackApi.errNodesRetry'))
        : t('stackApi.errNodesRetry')
  } finally {
    if (identity === generation) nodeLabelDialogLoading.value = false
  }
}

function openNodeLabelDialog(node: Server): void {
  if (nodeLabelDialogBusy.value) return
  nodeLabelDialogServer.value = node
  nodeLabelDialogStack.value = nodeLabelDialogStacks.value[0] ?? ''
  nodeLabelDialogNodes.value = []
  nodeLabelDialogQuery.value = ''
  nodeLabelDialogError.value = ''
  nodeLabelDialogLoading.value = false
  nodeLabelDialogOpen.value = true
  watchNodeLabelDialogWidth()
  void fetchNodeLabelDialogNodes(node)
}

async function applyNodeLabelDialog(action: 'add' | 'remove'): Promise<void> {
  const node = nodeLabelDialogServer.value
  const stackName = nodeLabelDialogStack.value
  if (!node || !stackName || nodeLabelDialogBusy.value || nodeLabelDialogLoading.value) return
  const targets = nodeLabelDialogNodes.value.filter((item) =>
    action === 'add'
      ? item.baseColor === 'white' && item.color === 'blue'
      : item.baseColor === 'blue' && item.color === 'white',
  )
  if (targets.length === 0) return
  const identity = generation
  nodeLabelDialogBusy.value = true
  nodeLabelDialogError.value = ''
  try {
    const result = await updateStackNodeLabels(
      node.id,
      { action, stackName, nodeIds: targets.map((item) => item.nodeId) },
      requestOptions(),
    )
    if (identity !== generation) return
    if (result.ok) {
      const ids = new Set(targets.map((item) => item.nodeId))
      const updateNode = <T extends DockerStackNode>(item: T): T => {
        if (!ids.has(item.nodeId)) return item
        const labels = { ...(item.labels || {}) }
        if (action === 'add') labels.stack = stackName
        else delete labels.stack
        return { ...item, labels }
      }
      nodeLabelDialogNodes.value = nodeLabelDialogNodes.value.map(updateNode)
      resetNodeLabelDialogColors()
      const current = nodeResults.value[node.id]
      if (current) {
        nodeResults.value = {
          ...nodeResults.value,
          [node.id]: { ...current, nodes: (current.nodes ?? []).map(updateNode) },
        }
      }
      toast.success(
        t(action === 'add' ? 'stackApi.setNodeLabelDone' : 'stackApi.removeNodeLabelDone'),
        { detail: stackName },
      )
    } else {
      toast.error(t('stackApi.labelActionFailed'), { detail: result.error || stackName })
    }
  } catch (err) {
    if (identity !== generation) return
    const detail =
      err instanceof HttpError
        ? err.status === 0
          ? t('stacks.errConnect')
          : (err.apiError?.message ?? t('stackApi.labelActionFailed'))
        : t('stackApi.labelActionFailed')
    toast.error(t('stackApi.labelActionFailed'), { detail })
  } finally {
    if (identity === generation) nodeLabelDialogBusy.value = false
  }
}

// 服务部署 TAB 的 NODE 优先来自节点 TAB 缓存关联后的 hostname 字段,
// 任务停止后无实时节点时回退到停止前保存的节点。
function deploymentNode(nodeId: string, task: DockerStackTask): string {
  return taskNodeRow(nodeId, task)?.hostname || task.node || stoppedTaskNode(nodeId, task) || ''
}

function actionNodeName(nodeId: string, task: DockerStackTask): string {
  return taskNodeRow(nodeId, task)?.hostname || task.node
}

function nodeLabelText(labels: Record<string, string> | undefined): string {
  if (!labels) return ''
  return Object.entries(labels)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, value]) => `${key}=${value}`)
    .join(', ')
}

// 与原「服务器」页一致的终端入口:需 server.terminal + credential.use 权限,
// 在新标签页打开独立全屏终端(保留当前 Stack 页)。
function terminalQueries(s: Server): PermissionQuery[] {
  return [
    { action: 'server.terminal', resourceId: s.id },
    { action: 'credential.use', resourceId: s.credentialId },
  ]
}

function openTerminal(s: Server): void {
  if (!terminalQueries(s).every((q) => permissions.allowed(permissions.activeTeam, q))) return
  const route = router.resolve({ name: 'server-terminal', params: { id: s.id }, query: { from: 'stack-api' } })
  window.open(route.href, '_blank', 'noopener')
}

function requestError(err: unknown, statusKey: string, fallbackKey: string): string {
  if (err instanceof HttpError) {
    return err.status === 0
      ? t('stacks.errConnect')
      : (err.apiError?.message ?? t(statusKey, { status: err.status }))
  }
  return t(fallbackKey)
}

const refreshingServers = ref<Record<string, boolean>>({})

function isRefreshingServer(nodeId: string): boolean {
  return refreshingServers.value[nodeId] === true
}

// 仅刷新单个登记服务器(Stack)的信息:服务/task 强制从 Docker API 重新获取并更新 sqlite;
// 节点信息仅在当前 TAB=节点时同样强制刷新,其余 TAB 读取 sqlite 缓存。
// 后端合并逻辑会保留处于 Stopped 状态的 stack 缓存条目。
async function fetchNodeData(node: Server, refresh: boolean, showBusy = false): Promise<void> {
  const identity = generation
  const seq = requestSequence
  const cacheKey = cacheIdentity()
  const opts = requestOptions()
  if (showBusy) refreshingServers.value = { ...refreshingServers.value, [node.id]: true }
  try {
    const refreshNodes = refresh && activeTab(node.id) === 'nodes'
    const [serviceResult, nodeResult] = await Promise.allSettled([
      getServerStackApiServices(node.id, opts, refresh),
      getServerStackApiNodes(node.id, opts, refreshNodes),
    ])
    if (identity !== generation || seq !== requestSequence) return
    if (serviceResult.status === 'fulfilled') {
      results.value = { ...results.value, [node.id]: serviceResult.value }
      if (errors.value[node.id]) {
        const nextErrors = { ...errors.value }
        delete nextErrors[node.id]
        errors.value = nextErrors
      }
      persistSnapshot(cacheKey)
    } else {
      const nextResults = { ...results.value }
      delete nextResults[node.id]
      results.value = nextResults
      errors.value = {
        ...errors.value,
        [node.id]: requestError(serviceResult.reason, 'stacks.errServicesStatus', 'stacks.errLoadRetry'),
      }
      persistSnapshot(cacheKey)
    }
    if (nodeResult.status === 'fulfilled') {
      nodeResults.value = { ...nodeResults.value, [node.id]: nodeResult.value }
      if (nodeResult.value.error) {
        nodeErrors.value = { ...nodeErrors.value, [node.id]: nodeResult.value.error }
      } else if (nodeErrors.value[node.id]) {
        const nextNodeErrors = { ...nodeErrors.value }
        delete nextNodeErrors[node.id]
        nodeErrors.value = nextNodeErrors
      }
    } else {
      nodeErrors.value = {
        ...nodeErrors.value,
        [node.id]: requestError(nodeResult.reason, 'stackApi.errNodesStatus', 'stackApi.errNodesRetry'),
      }
    }
  } finally {
    if (identity === generation && showBusy) {
      const next = { ...refreshingServers.value }
      delete next[node.id]
      refreshingServers.value = next
    }
  }
}

async function refreshServer(node: Server): Promise<void> {
  if (!isNodeVisible(node.id) || isRefreshingServer(node.id)) return
  await fetchNodeData(node, true, true)
}

// 点击节点 hostname 标签:白色->绿色时获取该节点信息并显示表格;绿色->白色时隐藏表格。
// 所有缓存保留在 sqlite,不发起任何删除/清空缓存的调用。
async function toggleStackNodeVisible(node: Server): Promise<void> {
  if (isNodeVisible(node.id)) {
    clearNodeRestartPolls(node.id)
    visibleNodeIds.value = { ...visibleNodeIds.value, [node.id]: false }
    persistSnapshot(cacheIdentity())
    return
  }
  visibleNodeIds.value = { ...visibleNodeIds.value, [node.id]: true }
  persistSnapshot(cacheIdentity())
  await fetchNodeData(node, false, false)
}

async function load(refresh = false): Promise<void> {
  if (!session.user || session.isNetworkError) return
  const current = ++requestSequence
  const identity = generation
  const cacheKey = cacheIdentity()
  const opts = requestOptions()
  if (nodes.value.length === 0) loadState.value = 'loading'
  else refreshing.value = true
  loadError.value = ''
  try {
    const servers = await listServers(opts)
    if (current !== requestSequence || identity !== generation) return
    const stackNodes = servers.filter((s) => s.type === 'stack')
    const keep = new Set(stackNodes.map((s) => s.id))
    const retained: Record<string, ServerStackServices> = {}
    for (const [id, value] of Object.entries(results.value)) {
      if (keep.has(id)) retained[id] = value
    }
    const nextVisible = { ...visibleNodeIds.value }
    for (const node of stackNodes) {
      if (!(node.id in nextVisible)) nextVisible[node.id] = node.showInStackApi === true
    }
    for (const id of Object.keys(nextVisible)) {
      if (!keep.has(id)) delete nextVisible[id]
    }
    visibleNodeIds.value = nextVisible
    const visibleTargets = stackNodes.filter((node) => nextVisible[node.id] === true)
    nodes.value = stackNodes
    results.value = retained
    errors.value = {}
    nodeErrors.value = {}
    loadState.value = 'idle'
    refreshing.value = visibleTargets.length > 0
    persistSnapshot(cacheKey)
    // 仅对绿色标签(默认显示/已开启)的节点获取信息;白色节点不触发 API/缓存请求。
    await Promise.all(
      visibleTargets.map(async (node) => {
        const servicesTask = (async () => {
          try {
            const value = await getServerStackApiServices(node.id, opts, refresh)
            if (current !== requestSequence || identity !== generation) return
            results.value = { ...results.value, [node.id]: value }
            if (errors.value[node.id]) {
              const nextErrors = { ...errors.value }
              delete nextErrors[node.id]
              errors.value = nextErrors
            }
            persistSnapshot(cacheKey)
          } catch (err) {
            if (current !== requestSequence || identity !== generation) return
            const nextResults = { ...results.value }
            delete nextResults[node.id]
            results.value = nextResults
            errors.value = {
              ...errors.value,
              [node.id]: requestError(err, 'stacks.errServicesStatus', 'stacks.errLoadRetry'),
            }
            persistSnapshot(cacheKey)
          }
        })()
        // 节点 TAB 仅在刷新按钮点击且该服务器当前 TAB=节点时才重新走 Engine API;
        // 其余情况后端直接返回 sqlite 缓存,不产生远端 API 请求。
        const refreshNodes = refresh && activeTab(node.id) === 'nodes'
        const nodesTask = (async () => {
          try {
            const value = await getServerStackApiNodes(node.id, opts, refreshNodes)
            if (current !== requestSequence || identity !== generation) return
            nodeResults.value = { ...nodeResults.value, [node.id]: value }
            if (value.error) {
              nodeErrors.value = { ...nodeErrors.value, [node.id]: value.error }
            } else if (nodeErrors.value[node.id]) {
              const next = { ...nodeErrors.value }
              delete next[node.id]
              nodeErrors.value = next
            }
          } catch (err) {
            if (current !== requestSequence || identity !== generation) return
            nodeErrors.value = {
              ...nodeErrors.value,
              [node.id]: requestError(err, 'stackApi.errNodesStatus', 'stackApi.errNodesRetry'),
            }
          }
        })()
        await Promise.all([servicesTask, nodesTask])
      }),
    )
  } catch (err) {
    if (current !== requestSequence || identity !== generation) return
    nodes.value = []
    results.value = {}
    errors.value = {}
    nodeResults.value = {}
    nodeErrors.value = {}
    visibleNodeIds.value = {}
    stackApiSnapshot = null
    loadError.value = requestError(err, 'stacks.errLoadStatus', 'stacks.errLoadRetry')
    loadState.value = 'error'
  } finally {
    if (current === requestSequence && identity === generation) refreshing.value = false
  }
}

watch(
  [() => permissions.activeTeam, () => session.user, () => session.isNetworkError],
  () => {
    controller.abort()
    controller = new AbortController()
    generation++
    requestSequence++
    stackApiSnapshot = null
    nodes.value = []
    results.value = {}
    errors.value = {}
    nodeResults.value = {}
    nodeErrors.value = {}
    visibleNodeIds.value = {}
    activeTabs.value = {}
    expandedStacks.value = new Set()
    expandedDeploymentStacks.value = new Set()
    selectedDeployments.value = {}
    busyStackLevelAction.value = ''
    busyDeploymentBulk.value = ''
    busyForceDelete.value = ''
    busyStackAction.value = ''
    refreshingServers.value = {}
    nodeLabelDialogOpen.value = false
    stopNodeLabelDialogWidthWatch()
    nodeLabelDialogWidth.value = null
    nodeLabelDialogServer.value = null
    nodeLabelDialogStack.value = ''
    nodeLabelDialogNodes.value = []
    nodeLabelDialogQuery.value = ''
    nodeLabelDialogLoading.value = false
    nodeLabelDialogBusy.value = false
    nodeLabelDialogError.value = ''
    clearAllRestartPolls()
    refreshing.value = false
    loadError.value = ''
    loadState.value = 'loading'
    if (session.user && !session.isNetworkError) void load()
    else loadState.value = 'idle'
  },
  { flush: 'sync' },
)

onMounted(() => {
  void load()
})

onUnmounted(() => {
  stopNodeLabelDialogWidthWatch()
  clearAllRestartPolls()
  controller.abort()
  generation++
  requestSequence++
})
</script>

<template>
  <div class="stacks-view">
    <header class="view-header">
      <div class="view-header__text">
        <h1 class="view-title">{{ t('stackApi.title') }}</h1>
        <p class="view-sub">
          {{ t('stackApi.subtitle') }}
          <span v-if="nodes.length > 0" class="view-sub__count">
            {{ t('stacks.countSummary', { servers: nodes.length, services: totalServices }) }}
          </span>
        </p>
        <div v-if="sortedNodes.length" class="stack-node-tags" role="group">
          <button
            v-for="node in sortedNodes"
            :key="node.id"
            type="button"
            class="stack-badge stack-node-tag"
            :class="{
              'stack-node-tag--active': isNodeVisible(node.id),
              'stack-node-tag--white': !isNodeVisible(node.id),
            }"
            :aria-pressed="isNodeVisible(node.id)"
            @click="toggleStackNodeVisible(node)"
          >
            <NIcon :size="15" class="stack-badge__icon" aria-hidden="true"><Stack2 /></NIcon>
            <span>{{ stackNodeHostname(node) }}</span>
          </button>
        </div>
      </div>
      <div class="header-actions">
        <AppButton variant="default" :loading="loadState === 'loading' && nodes.length === 0" @click="load(true)">
          {{ t('common.refresh') }}
        </AppButton>
      </div>
    </header>

    <div v-if="loadState === 'loading' && nodes.length === 0" class="skeletons" aria-busy="true" :aria-label="t('stacks.loadingAria')">
      <div v-for="n in 2" :key="n" class="skeleton-panel">
        <SkeletonBlock :height="20" width="40%" />
        <SkeletonBlock :height="44" width="100%" />
        <SkeletonBlock :height="44" width="100%" />
      </div>
    </div>

    <ErrorState
      v-else-if="loadState === 'error' && nodes.length === 0"
      :title="t('stacks.errTitle')"
      :description="loadError"
      @retry="load(true)"
    />

    <EmptyState
      v-else-if="nodes.length === 0"
      :title="t('stacks.emptyTitle')"
      :description="t('stacks.emptyDesc')"
    />

    <section v-else class="stack-cards" :aria-busy="refreshing || undefined">
      <article v-for="node in visibleNodes" :key="permissions.activeTeam + ':' + node.id" class="stack-card">
        <header class="stack-card__head">
          <div class="stack-card__id">
            <h2 class="stack-card__name">{{ node.name }}</h2>
            <span class="stack-card__host mono">{{ serverHost(node) }}</span>
          </div>
          <div class="stack-card__meta">
            <span v-if="results[node.id]" class="stack-card__count mono">
              {{ t('stacks.serviceCount', { n: nodeServices(node.id).length }) }}
            </span>
            <PermissionGate :query="operateQuery(node)">
              <AppButton variant="default" @click="openNodeLabelDialog(node)">
                {{ t('stackApi.nodeLabelsButton') }}
              </AppButton>
            </PermissionGate>
            <PermissionGate :query="terminalQueries(node)">
              <AppButton variant="default" @click="openTerminal(node)">
                {{ t('stacks.terminal') }}
              </AppButton>
            </PermissionGate>
          </div>
        </header>

        <div class="stack-tabs" role="tablist" :aria-label="t('stackApi.tabsAria')">
          <button
            v-for="tab in STACK_API_TABS"
            :key="tab.key"
            type="button"
            role="tab"
            class="stack-tab"
            :class="{ 'stack-tab--active': activeTab(node.id) === tab.key }"
            :aria-selected="activeTab(node.id) === tab.key"
            @click="setActiveTab(node.id, tab.key)"
          >
            {{ t(tab.labelKey) }} <span class="stack-tab__n">{{ tabCount(node.id, tab.key) }}</span>
          </button>
          <button
            type="button"
            class="stack-action stack-tab-refresh"
            :class="{ 'stack-tab-refresh--spinning': isRefreshingServer(node.id) }"
            :disabled="isRefreshingServer(node.id)"
            :aria-label="t('stackApi.refreshServerAria', { name: node.name })"
            :title="t('stackApi.refresh')"
            @click="refreshServer(node)"
          >
            <svg
              xmlns="http://www.w3.org/2000/svg"
              width="16"
              height="16"
              viewBox="0 0 24 24"
              fill="none"
              aria-hidden="true"
              focusable="false"
            >
              <path
                d="M21 3V8M21 8H16M21 8L18 5.29168C16.4077 3.86656 14.3051 3 12 3C7.02944 3 3 7.02944 3 12C3 16.9706 7.02944 21 12 21C16.2832 21 19.8675 18.008 20.777 14"
                stroke="currentColor"
                stroke-width="2"
                stroke-linecap="round"
                stroke-linejoin="round"
              />
            </svg>
            <span class="sr-only">{{ t('stackApi.refresh') }}</span>
          </button>
        </div>
        <template v-if="activeTab(node.id) === 'services'">
        <p v-if="errors[node.id]" class="stack-hint stack-hint--down" role="alert">⚠ {{ errors[node.id] }}</p>
        <p v-else-if="!results[node.id]" class="stack-hint">{{ t('stacks.loadingServices') }}</p>
        <p v-else-if="nodeUnavailable(node.id)" class="stack-hint stack-hint--down" role="alert">
          ⚠ {{ results[node.id]?.error }}
        </p>
        <p v-else-if="nodeServices(node.id).length === 0" class="stack-hint">{{ t('stacks.noServices') }}</p>
        <div v-else class="stack-table-wrap">
          <table class="stack-table">
            <thead>
              <tr>
                <th class="stack-table__ctrl" scope="col" :aria-label="t('stacks.colExpand')" />
                <th>{{ t('stacks.colId') }}</th>
                <th>{{ t('stacks.colName') }}</th>
                <th>{{ t('stacks.colMode') }}</th>
                <th>{{ t('stacks.colReplicas') }}</th>
                <th>{{ t('stacks.colImage') }}</th>
                <th>{{ t('stacks.colPorts') }}</th>
              </tr>
            </thead>
            <tbody>
              <template v-for="group in serviceGroups(node.id)" :key="group.stackName">
                <template v-for="(svc, svcIndex) in group.services" :key="svc.id || svc.name">
                  <tr class="stack-table__row">
                    <td class="stack-table__ctrl">
                      <button
                        v-if="svcIndex === 0"
                        type="button"
                        class="stack-expand"
                        :aria-expanded="isStackExpanded(stackGroupKey(node.id, group.stackName))"
                        :aria-controls="stackGroupTasksId(node.id, group.stackName)"
                        :aria-label="t(isStackExpanded(stackGroupKey(node.id, group.stackName)) ? 'stacks.collapseStack' : 'stacks.expandStack')"
                        :title="t(isStackExpanded(stackGroupKey(node.id, group.stackName)) ? 'stacks.collapseStack' : 'stacks.expandStack')"
                        @click="toggleStack(stackGroupKey(node.id, group.stackName))"
                      >
                        <span
                          class="stack-expand__icon"
                          :class="{ 'stack-expand__icon--open': isStackExpanded(stackGroupKey(node.id, group.stackName)) }"
                          aria-hidden="true"
                        >&gt;</span>
                      </button>
                    </td>
                    <td class="mono">{{ shortId(svc.id) }}</td>
                    <td class="mono stack-table__name">{{ svc.name }}</td>
                    <td>{{ svc.mode }}</td>
                    <td class="mono">{{ svc.replicas }}</td>
                    <td class="mono stack-table__image" :title="imageTag(svc.image)">{{ imageTag(svc.image) }}</td>
                    <td class="mono">{{ svc.ports || t('stacks.emptyPorts') }}</td>
                  </tr>
                </template>
                <tr v-if="isStackExpanded(stackGroupKey(node.id, group.stackName))" class="stack-subrow">
                  <td :colspan="7">
                    <div :id="stackGroupTasksId(node.id, group.stackName)" class="stack-subtable-wrap">
                      <p
                        v-for="(msg, errIndex) in group.taskErrors"
                        :key="'tasks-error-' + errIndex"
                        class="stack-subhint stack-subhint--down"
                        role="alert"
                      >⚠ {{ msg }}</p>
                      <p
                        v-if="group.taskRows.length === 0 && group.taskErrors.length === 0"
                        class="stack-subhint"
                      >{{ t('stacks.noTasks') }}</p>
                      <table
                        v-if="group.taskRows.length > 0"
                        class="stack-table stack-table--sub"
                        :aria-label="t('stacks.subTableAria', { name: group.stackName })"
                      >
                        <thead>
                          <tr>
                            <th>{{ t('stacks.colId') }}</th>
                            <th>{{ t('stacks.colName') }}</th>
                            <th>{{ t('stacks.colImage') }}</th>
                            <th>{{ t('stacks.colNode') }}</th>
                            <th>{{ t('stacks.colDesiredState') }}</th>
                            <th>{{ t('stacks.colCurrentState') }}</th>
                            <th>{{ t('stacks.colError') }}</th>
                            <th>{{ t('stacks.colPorts') }}</th>
                            <th>{{ t('stacks.colActions') }}</th>
                          </tr>
                        </thead>
                        <tbody>
                          <tr v-for="row in group.taskRows" :key="(row.svc.id || row.svc.name) + '::' + (row.task.id || row.task.name)">
                            <td class="mono">{{ shortId(row.task.id) }}</td>
                            <td class="mono stack-table__name">{{ row.task.name }}</td>
                            <td class="mono stack-table__image" :title="imageTag(row.task.image)">{{ imageTag(row.task.image) }}</td>
                            <td class="mono">{{ taskDisplayNode(node.id, row.task) }}</td>
                            <td>{{ row.task.desiredState }}</td>
                            <td>{{ row.task.currentState }}</td>
                            <td class="mono stack-table__err">{{ row.task.error || t('stacks.emptyPorts') }}</td>
                            <td class="mono">{{ row.task.ports || t('stacks.emptyPorts') }}</td>
                            <td class="stack-table__actions">
                              <PermissionGate :query="operateQuery(node)">
                                <div v-if="(canActOnTask(row.task) && row.svc.stackName && row.task.node) || (isPendingTask(row.task) && row.svc.stackName)" class="stack-actions">
                                  <button
                                    v-if="canActOnTask(row.task) && row.svc.stackName && row.task.node"
                                    type="button"
                                    class="stack-action stack-action--restart"
                                    :class="{ 'stack-action--busy': busyStackAction === stackTaskKey(node.id, row.svc, row.task) }"
                                    :disabled="busyStackAction === stackTaskKey(node.id, row.svc, row.task)"
                                    :aria-label="t('stackApi.restart')"
                                    :title="t('stackApi.restart')"
                                    @click="runStackAction(node, row.svc, row.task, 'restart')"
                                  >
                                    <svg
                                      xmlns="http://www.w3.org/2000/svg"
                                      width="16"
                                      height="16"
                                      viewBox="0 0 24 24"
                                      fill="none"
                                      stroke="currentColor"
                                      stroke-width="2"
                                      stroke-linecap="round"
                                      stroke-linejoin="round"
                                      aria-hidden="true"
                                      focusable="false"
                                    >
                                      <path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" />
                                      <path d="M21 3v5h-5" />
                                      <path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" />
                                      <path d="M8 16H3v5" />
                                    </svg>
                                    <span class="sr-only">{{ t('stackApi.restart') }}</span>
                                  </button>
                                  <button
                                    v-if="canActOnTask(row.task) && row.svc.stackName && row.task.node"
                                    type="button"
                                    class="stack-action stack-action--stop"
                                    :class="{ 'stack-action--busy': busyStackAction === stackTaskKey(node.id, row.svc, row.task) }"
                                    :disabled="busyStackAction === stackTaskKey(node.id, row.svc, row.task)"
                                    :aria-label="t('stackApi.stop')"
                                    :title="t('stackApi.stop')"
                                    @click="runStackAction(node, row.svc, row.task, 'stop')"
                                  >
                                    <svg
                                      xmlns="http://www.w3.org/2000/svg"
                                      width="16"
                                      height="16"
                                      viewBox="0 0 24 24"
                                      fill="none"
                                      stroke="currentColor"
                                      stroke-width="2"
                                      stroke-linecap="round"
                                      stroke-linejoin="round"
                                      aria-hidden="true"
                                      focusable="false"
                                    >
                                      <rect width="18" height="18" x="3" y="3" rx="2" />
                                    </svg>
                                    <span class="sr-only">{{ t('stackApi.stop') }}</span>
                                  </button>
                                  <button
                                    v-if="isPendingTask(row.task) && row.svc.stackName"
                                    type="button"
                                    class="stack-action stack-action--start"
                                    :class="{ 'stack-action--busy': busyStackAction === stackTaskKey(node.id, row.svc, row.task) }"
                                    :disabled="busyStackAction === stackTaskKey(node.id, row.svc, row.task)"
                                    :aria-label="t('stackApi.start')"
                                    :title="t('stackApi.start')"
                                    data-action="start"
                                    @click="runPendingStart(node, row.svc, row.task)"
                                  >
                                    <svg
                                      xmlns="http://www.w3.org/2000/svg"
                                      width="16"
                                      height="16"
                                      viewBox="0 0 24 24"
                                      fill="currentColor"
                                      aria-hidden="true"
                                      focusable="false"
                                    >
                                      <path d="M8 5v14l11-7z" />
                                    </svg>
                                    <span class="sr-only">{{ t('stackApi.start') }}</span>
                                  </button>
                                </div>
                              </PermissionGate>
                            </td>
                          </tr>
                        </tbody>
                      </table>
                    </div>
                  </td>
                </tr>
              </template>
            </tbody>
          </table>
        </div>
        </template>
        <template v-else-if="activeTab(node.id) === 'nodes'">
          <p v-if="nodeErrors[node.id]" class="stack-hint stack-hint--down" role="alert">⚠ {{ nodeErrors[node.id] }}</p>
          <p v-else-if="!nodeData(node.id)" class="stack-hint">{{ t('stackApi.loadingNodes') }}</p>
          <p v-else-if="nodeRows(node.id).length === 0" class="stack-hint">{{ t('stackApi.noNodes') }}</p>
          <div v-else class="stack-table-wrap">
            <table class="stack-table">
              <thead>
                <tr>
                  <th>{{ t('stackApi.colServerIp') }}</th>
                  <th>{{ t('stackApi.colNodeIp') }}</th>
                  <th>{{ t('stackApi.colHostname') }}</th>
                  <th>{{ t('stackApi.colLabels') }}</th>
                  <th>{{ t('stackApi.colStatus') }}</th>
                  <th>{{ t('stackApi.colAvailability') }}</th>
                  <th>{{ t('stackApi.colManagerStatus') }}</th>
                  <th>{{ t('stackApi.colEngineVersion') }}</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in nodeRows(node.id)" :key="item.nodeId || item.hostname">
                  <td class="mono">{{ item.serverIp || node.host }}</td>
                  <td class="mono">{{ item.nodeIp || t('stackApi.emptyValue') }}</td>
                  <td class="mono stack-table__name">{{ item.hostname || t('stackApi.emptyValue') }}</td>
                  <td class="mono stack-table__labels" :title="nodeLabelText(item.labels)">{{ nodeLabelText(item.labels) || t('stackApi.emptyValue') }}</td>
                  <td>{{ item.status || t('stackApi.emptyValue') }}</td>
                  <td>{{ item.availability || t('stackApi.emptyValue') }}</td>
                  <td>{{ item.managerStatus || t('stackApi.emptyValue') }}</td>
                  <td class="mono">{{ item.engineVersion || t('stackApi.emptyValue') }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
        <template v-else>
          <p v-if="errors[node.id]" class="stack-hint stack-hint--down" role="alert">⚠ {{ errors[node.id] }}</p>
          <p v-else-if="!results[node.id]" class="stack-hint">{{ t('stacks.loadingServices') }}</p>
          <p v-else-if="nodeUnavailable(node.id)" class="stack-hint stack-hint--down" role="alert">
            ⚠ {{ results[node.id]?.error }}
          </p>
          <p v-else-if="deploymentGroups(node.id).length === 0" class="stack-hint">{{ t('stackApi.noDeployments') }}</p>
          <div v-else class="stack-table-wrap">
            <table class="stack-table">
              <thead>
                <tr>
                  <th class="stack-table__ctrl" scope="col" :aria-label="t('stacks.colExpand')" />
                  <th>{{ t('stacks.colActions') }}</th>
                  <th>{{ t('stacks.colName') }}</th>
                  <th>{{ t('stackApi.colDeployments') }}</th>
                </tr>
              </thead>
              <tbody>
                <template v-for="group in deploymentGroups(node.id)" :key="group.stackName">
                  <tr class="stack-table__row">
                    <td class="stack-table__ctrl">
                      <button
                        type="button"
                        class="stack-expand"
                        :aria-expanded="isDeploymentExpanded(node.id, group.stackName)"
                        :aria-controls="deploymentStackKey(node.id, group.stackName)"
                        :aria-label="t(isDeploymentExpanded(node.id, group.stackName) ? 'stacks.collapseStack' : 'stacks.expandStack')"
                        :title="t(isDeploymentExpanded(node.id, group.stackName) ? 'stacks.collapseStack' : 'stacks.expandStack')"
                        @click="toggleDeploymentStack(node.id, group.stackName)"
                      >
                        <span
                          class="stack-expand__icon"
                          :class="{ 'stack-expand__icon--open': isDeploymentExpanded(node.id, group.stackName) }"
                          aria-hidden="true"
                        >&gt;</span>
                      </button>
                    </td>
                    <td class="stack-table__actions stack-table__actions--first">
                      <PermissionGate :query="operateQuery(node)">
                        <div class="stack-actions stack-actions--text">
                          <button
                            type="button"
                            class="stack-action-text stack-action-text--start"
                            :class="{ 'stack-action-text--busy': busyStackLevelAction === deploymentGroupKey(node.id, group.stackName) }"
                            :disabled="busyStackLevelAction === deploymentGroupKey(node.id, group.stackName)"
                            :aria-label="t('stackApi.start')"
                            @click="runStackLevelAction(node, group, 'start')"
                          >
                            <svg
                              xmlns="http://www.w3.org/2000/svg"
                              width="16"
                              height="16"
                              viewBox="0 0 24 24"
                              fill="none"
                              stroke="currentColor"
                              stroke-width="2"
                              stroke-linecap="round"
                              stroke-linejoin="round"
                              aria-hidden="true"
                              focusable="false"
                            >
                              <path d="M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z" />
                            </svg>
                            {{ t('stackApi.start') }}
                          </button>
                          <button
                            type="button"
                            class="stack-action-text stack-action-text--stop"
                            :class="{ 'stack-action-text--busy': busyStackLevelAction === deploymentGroupKey(node.id, group.stackName) }"
                            :disabled="busyStackLevelAction === deploymentGroupKey(node.id, group.stackName)"
                            :aria-label="t('stackApi.stop')"
                            @click="runStackLevelAction(node, group, 'stop')"
                          >
                            <svg
                              xmlns="http://www.w3.org/2000/svg"
                              width="16"
                              height="16"
                              viewBox="0 0 24 24"
                              fill="none"
                              stroke="currentColor"
                              stroke-width="2"
                              stroke-linecap="round"
                              stroke-linejoin="round"
                              aria-hidden="true"
                              focusable="false"
                            >
                              <rect width="18" height="18" x="3" y="3" rx="2" />
                            </svg>
                            {{ t('stackApi.stop') }}
                          </button>
                          <button
                            type="button"
                            class="stack-action-text stack-action-text--restart"
                            :class="{ 'stack-action-text--busy': busyStackLevelAction === deploymentGroupKey(node.id, group.stackName) }"
                            :disabled="busyStackLevelAction === deploymentGroupKey(node.id, group.stackName)"
                            :aria-label="t('stackApi.restart')"
                            @click="runStackLevelAction(node, group, 'restart')"
                          >
                            <svg
                              xmlns="http://www.w3.org/2000/svg"
                              width="16"
                              height="16"
                              viewBox="0 0 24 24"
                              fill="none"
                              stroke="currentColor"
                              stroke-width="2"
                              stroke-linecap="round"
                              stroke-linejoin="round"
                              aria-hidden="true"
                              focusable="false"
                            >
                              <path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" />
                              <path d="M21 3v5h-5" />
                              <path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" />
                              <path d="M8 16H3v5" />
                            </svg>
                            {{ t('stackApi.restart') }}
                          </button>
                          <button
                            v-if="group.stopped"
                            type="button"
                            class="stack-action stack-action--force-delete"
                            :class="{ 'stack-action--busy': busyForceDelete === deploymentGroupKey(node.id, group.stackName) }"
                            :disabled="busyForceDelete === deploymentGroupKey(node.id, group.stackName)"
                            :aria-label="t('stackApi.forceDelete')"
                            :title="t('stackApi.forceDelete')"
                            data-action="force-delete"
                            @click="runForceDelete(node, group)"
                          >
                            <svg
                              xmlns="http://www.w3.org/2000/svg"
                              width="15"
                              height="15"
                              viewBox="0 0 24 24"
                              fill="none"
                              stroke="currentColor"
                              stroke-width="2"
                              stroke-linecap="round"
                              stroke-linejoin="round"
                              aria-hidden="true"
                              focusable="false"
                            >
                              <path d="M3 6h18" />
                              <path d="M8 6V4h8v2" />
                              <path d="M19 6l-1 14H6L5 6" />
                              <path d="M10 11v6M14 11v6" />
                            </svg>
                          </button>
                        </div>
                      </PermissionGate>
                    </td>
                    <td class="mono stack-table__name">{{ group.stackName }} <span v-if="group.stopped" class="stack-stopped-badge">{{ t('stackApi.statusStopped') }}</span></td>
                    <td class="mono">{{ group.rows.length }}</td>
                  </tr>
                  <tr v-if="isDeploymentExpanded(node.id, group.stackName)" class="stack-subrow">
                    <td :colspan="4">
                      <div :id="deploymentStackKey(node.id, group.stackName)" class="stack-subtable-wrap">
                        <p v-if="group.rows.length === 0" class="stack-subhint">{{ t('stackApi.noDeployments') }}</p>
                        <table
                          v-else
                          class="stack-table stack-table--sub"
                          :aria-label="group.stackName"
                        >
                          <thead>
                            <tr>
                              <th class="stack-table__check">
                                <input
                                  type="checkbox"
                                  class="stack-check"
                                  :checked="isGroupAllSelected(node.id, group)"
                                  :indeterminate.prop="isGroupSomeSelected(node.id, group)"
                                  :disabled="group.rows.length === 0"
                                  :aria-label="t('stackApi.selectAllAria')"
                                  @change="toggleDeploymentGroup(node.id, group, $event)"
                                />
                              </th>
                              <th class="stack-table__actions stack-table__actions--head">
                                <PermissionGate :query="operateQuery(node)">
                                  <div class="stack-actions">
                                    <button
                                      type="button"
                                      class="stack-action stack-action--restart"
                                      :class="{ 'stack-action--busy': busyDeploymentBulk === deploymentGroupKey(node.id, group.stackName) }"
                                      :disabled="!hasDeploymentSelection(node.id, group) || busyDeploymentBulk === deploymentGroupKey(node.id, group.stackName)"
                                      :aria-label="t('stackApi.restart')"
                                      :title="t('stackApi.restart')"
                                      @click="runBulkDeploymentAction(node, group, 'restart')"
                                    >
                                      <svg
                                        xmlns="http://www.w3.org/2000/svg"
                                        width="16"
                                        height="16"
                                        viewBox="0 0 24 24"
                                        fill="none"
                                        stroke="currentColor"
                                        stroke-width="2"
                                        stroke-linecap="round"
                                        stroke-linejoin="round"
                                        aria-hidden="true"
                                        focusable="false"
                                      >
                                        <path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" />
                                        <path d="M21 3v5h-5" />
                                        <path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" />
                                        <path d="M8 16H3v5" />
                                      </svg>
                                      <span class="sr-only">{{ t('stackApi.restart') }}</span>
                                    </button>
                                    <button
                                      type="button"
                                      class="stack-action stack-action--stop"
                                      :class="{ 'stack-action--busy': busyDeploymentBulk === deploymentGroupKey(node.id, group.stackName) }"
                                      :disabled="!hasDeploymentSelection(node.id, group) || busyDeploymentBulk === deploymentGroupKey(node.id, group.stackName)"
                                      :aria-label="t('stackApi.stop')"
                                      :title="t('stackApi.stop')"
                                      @click="runBulkDeploymentAction(node, group, 'stop')"
                                    >
                                      <svg
                                        xmlns="http://www.w3.org/2000/svg"
                                        width="16"
                                        height="16"
                                        viewBox="0 0 24 24"
                                        fill="none"
                                        stroke="currentColor"
                                        stroke-width="2"
                                        stroke-linecap="round"
                                        stroke-linejoin="round"
                                        aria-hidden="true"
                                        focusable="false"
                                      >
                                        <rect width="18" height="18" x="3" y="3" rx="2" />
                                      </svg>
                                      <span class="sr-only">{{ t('stackApi.stop') }}</span>
                                    </button>
                                  </div>
                                </PermissionGate>
                              </th>
                              <th>{{ t('stacks.colName') }}</th>
                              <th>{{ t('stacks.colImage') }}</th>
                              <th>{{ t('stacks.colNode') }}</th>
                              <th>{{ t('stacks.colDesiredState') }}</th>
                              <th>{{ t('stacks.colCurrentState') }}</th>
                              <th>{{ t('stacks.colPorts') }}</th>
                            </tr>
                          </thead>
                          <tbody>
                            <tr v-for="row in group.rows" :key="(row.svc.id || row.svc.name) + '::' + (row.task.id || row.task.name)">
                              <td class="stack-table__check">
                                <input
                                  type="checkbox"
                                  class="stack-check"
                                  :checked="isDeploymentSelected(node.id, group.stackName, row.svc, row.task)"
                                  :aria-label="t('stackApi.selectRowAria', { name: row.task.name })"
                                  @change="toggleDeploymentRow(node.id, group.stackName, row.svc, row.task, $event)"
                                />
                              </td>
                              <td class="stack-table__actions stack-table__actions--first">
                              <PermissionGate :query="operateQuery(node)">
                                <div v-if="(canActOnTask(row.task) && row.svc.stackName && actionNodeName(node.id, row.task)) || (isPendingTask(row.task) && row.svc.stackName)" class="stack-actions">
                                  <button
                                    v-if="canActOnTask(row.task) && row.svc.stackName && actionNodeName(node.id, row.task)"
                                    type="button"
                                    class="stack-action stack-action--restart"
                                    :class="{ 'stack-action--busy': busyStackAction === stackTaskKey(node.id, row.svc, row.task) }"
                                    :disabled="busyStackAction === stackTaskKey(node.id, row.svc, row.task)"
                                    :aria-label="t('stackApi.restart')"
                                    :title="t('stackApi.restart')"
                                    @click="runStackAction(node, row.svc, row.task, 'restart')"
                                  >
                                    <svg
                                      xmlns="http://www.w3.org/2000/svg"
                                      width="16"
                                      height="16"
                                      viewBox="0 0 24 24"
                                      fill="none"
                                      stroke="currentColor"
                                      stroke-width="2"
                                      stroke-linecap="round"
                                      stroke-linejoin="round"
                                      aria-hidden="true"
                                      focusable="false"
                                    >
                                      <path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8" />
                                      <path d="M21 3v5h-5" />
                                      <path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16" />
                                      <path d="M8 16H3v5" />
                                    </svg>
                                    <span class="sr-only">{{ t('stackApi.restart') }}</span>
                                  </button>
                                  <button
                                    v-if="canActOnTask(row.task) && row.svc.stackName && actionNodeName(node.id, row.task)"
                                    type="button"
                                    class="stack-action stack-action--stop"
                                    :class="{ 'stack-action--busy': busyStackAction === stackTaskKey(node.id, row.svc, row.task) }"
                                    :disabled="busyStackAction === stackTaskKey(node.id, row.svc, row.task)"
                                    :aria-label="t('stackApi.stop')"
                                    :title="t('stackApi.stop')"
                                    @click="runStackAction(node, row.svc, row.task, 'stop')"
                                  >
                                    <svg
                                      xmlns="http://www.w3.org/2000/svg"
                                      width="16"
                                      height="16"
                                      viewBox="0 0 24 24"
                                      fill="none"
                                      stroke="currentColor"
                                      stroke-width="2"
                                      stroke-linecap="round"
                                      stroke-linejoin="round"
                                      aria-hidden="true"
                                      focusable="false"
                                    >
                                      <rect width="18" height="18" x="3" y="3" rx="2" />
                                    </svg>
                                    <span class="sr-only">{{ t('stackApi.stop') }}</span>
                                  </button>
                                  <button
                                    v-if="isPendingTask(row.task) && row.svc.stackName"
                                    type="button"
                                    class="stack-action stack-action--start"
                                    :class="{ 'stack-action--busy': busyStackAction === stackTaskKey(node.id, row.svc, row.task) }"
                                    :disabled="busyStackAction === stackTaskKey(node.id, row.svc, row.task)"
                                    :aria-label="t('stackApi.start')"
                                    :title="t('stackApi.start')"
                                    data-action="start"
                                    @click="runPendingStart(node, row.svc, row.task)"
                                  >
                                    <svg
                                      xmlns="http://www.w3.org/2000/svg"
                                      width="16"
                                      height="16"
                                      viewBox="0 0 24 24"
                                      fill="currentColor"
                                      aria-hidden="true"
                                      focusable="false"
                                    >
                                      <path d="M8 5v14l11-7z" />
                                    </svg>
                                    <span class="sr-only">{{ t('stackApi.start') }}</span>
                                  </button>
                                </div>
                              </PermissionGate>
                              </td>
                              <td class="mono stack-table__name">{{ row.task.name }}</td>
                              <td class="mono stack-table__image" :title="imageTag(row.task.image)">{{ imageTag(row.task.image) }}</td>
                              <td class="mono">{{ deploymentNode(node.id, row.task) || t('stackApi.emptyValue') }}</td>
                              <td>{{ row.task.desiredState }}</td>
                              <td>{{ row.task.currentState }}</td>
                              <td class="mono">{{ row.task.ports || t('stacks.emptyPorts') }}</td>
                            </tr>
                          </tbody>
                        </table>
                      </div>
                    </td>
                  </tr>
                </template>
              </tbody>
            </table>
          </div>
        </template>
      </article>
    </section>
  </div>

  <Teleport to="body">
    <div v-if="nodeLabelDialogOpen && nodeLabelDialogServer" class="modal-backdrop">
      <div
        class="modal node-label-modal"
        :style="nodeLabelDialogWidth ? { width: `${nodeLabelDialogWidth}px` } : undefined"
        role="dialog"
        aria-modal="true"
        aria-labelledby="stack-api-node-label-title"
      >
        <div class="node-dialog-head">
          <h3 id="stack-api-node-label-title" class="modal-title">{{ t('stackApi.nodeLabelDialogTitle') }}</h3>
          <AppButton variant="ghost" :disabled="nodeLabelDialogBusy" @click="closeNodeLabelDialog">
            {{ t('stackApi.close') }}
          </AppButton>
        </div>
        <div v-if="nodeLabelDialogError" class="banner banner--error" role="alert">{{ nodeLabelDialogError }}</div>
        <div class="field">
          <span id="stack-api-node-label-stack" class="field-label">{{ t('stackApi.fieldStackName') }}</span>
          <div v-if="nodeLabelDialogStacks.length" class="stack-radio-list" role="radiogroup" aria-labelledby="stack-api-node-label-stack">
            <label
              v-for="stack in nodeLabelDialogStacks"
              :key="stack"
              class="stack-radio-option"
              :class="{ 'stack-radio-option--active': nodeLabelDialogStack === stack }"
            >
              <input
                type="radio"
                name="stack-api-node-label-stack"
                :value="stack"
                :checked="nodeLabelDialogStack === stack"
                :disabled="nodeLabelDialogBusy"
                @change="selectNodeLabelStack(stack)"
              />
              <span class="mono">{{ stack }}</span>
            </label>
          </div>
          <p v-else class="field-hint">{{ t('stackApi.noStacks') }}</p>
        </div>
        <div class="field">
          <div class="node-label-head">
            <span class="field-label">{{ t('stackApi.fieldNodeLabels') }}</span>
            <input
              v-model="nodeLabelDialogQuery"
              type="search"
              class="node-search-input node-label-search"
              :placeholder="t('stackApi.nodeSearchPlaceholder')"
              :aria-label="t('stackApi.nodeSearchPlaceholder')"
              autocomplete="off"
            />
            <div class="node-label-actions">
              <AppButton
                variant="default"
                :disabled="!canApplyNodeLabelAdd"
                @click="applyNodeLabelDialog('add')"
              >
                {{ t('stackApi.setDeployTarget') }}
              </AppButton>
              <AppButton
                variant="default"
                :disabled="!canApplyNodeLabelRemove"
                @click="applyNodeLabelDialog('remove')"
              >
                {{ t('stackApi.cancelDeployTarget') }}
              </AppButton>
            </div>
          </div>
          <div v-if="nodeLabelDialogLoading" class="field-hint">{{ t('stackApi.fetchingNodes') }}</div>
          <div v-else-if="nodeLabelDialogNodes.length === 0" class="field-hint">{{ t('stackApi.noWorkerNodes') }}</div>
          <div v-else-if="filteredNodeLabelDialogNodes.length === 0" class="field-hint">{{ t('stackApi.noMatchingNodes') }}</div>
          <div v-else class="node-label-groups">
            <div
              v-for="group in nodeLabelDialogGroups"
              :key="group.prefix || '__ungrouped'"
              class="node-label-group"
            >
              <div v-if="group.prefix" class="node-label-group__title mono">{{ group.prefix }}</div>
              <div class="scale-node-grid">
                <button
                  v-for="item in group.nodes"
                  :key="item.nodeId"
                  type="button"
                  class="scale-node-btn"
                  :class="`scale-node-btn--${item.color}`"
                  :data-node-id="item.nodeId"
                  :data-color="item.color"
                  :title="item.nodeIp"
                  :disabled="nodeLabelDialogBusy"
                  @click="toggleNodeLabelDialogNode(item)"
                >
                  <span class="mono">{{ nodeLabelDialogNodeNumber(item) }}</span>
                  <span class="mono scale-node-ip">{{ item.labels?.stack || '—' }}</span>
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.stacks-view {
  display: flex;
  flex-direction: column;
  gap: 22px;
}

.view-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 16px;
}
.view-header__text {
  flex: 1 1 16rem;
  min-inline-size: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.view-title {
  margin: 0;
  font-size: var(--text-h1);
  font-weight: 700;
  color: var(--color-text);
}
.view-sub {
  margin: 0;
  font-size: var(--text-label);
  color: var(--color-dim);
}
.view-sub__count {
  color: var(--color-faint);
  font-variant-numeric: tabular-nums;
}
.header-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.skeletons {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.skeleton-panel {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 18px;
  border: 1px solid var(--color-border);
  border-radius: var(--rounded-lg, 12px);
  background: var(--color-card);
}

.stack-cards {
  display: flex;
  flex-direction: column;
  gap: 16px;
  transition: opacity var(--duration-fast) var(--ease-out-expo);
}
.stack-cards[aria-busy='true'] {
  opacity: 0.7;
}

.stack-card {
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--rounded-lg, 12px);
  overflow: hidden;
}
.stack-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  padding: 14px 18px;
  border-bottom: 1px solid var(--color-border);
}
.stack-card__id {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 10px;
  min-inline-size: 0;
}
.stack-card__name {
  margin: 0;
  font-size: var(--text-body);
  font-weight: 700;
  color: var(--color-text);
}
.stack-card__host {
  font-size: var(--text-micro);
  color: var(--color-faint);
}
.stack-card__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
}
.stack-badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--text-label);
  font-weight: 700;
  padding: 4px 11px 4px 9px;
  border-radius: 999px;
  border: 1px solid var(--color-green-line);
  color: var(--color-green);
  background: var(--color-green-soft);
  white-space: nowrap;
}
.stack-badge__icon {
  display: inline-flex;
}
.stack-node-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 10px;
}
.stack-node-tag {
  appearance: none;
  font-family: inherit;
  line-height: 1.2;
  cursor: pointer;
}
.stack-node-tag--white {
  color: #374151;
  background: #ffffff;
  border-color: #d1d5db;
}
.stack-node-tag--white:hover {
  border-color: var(--color-text-faint, #9ca3af);
}
.stack-node-tag--active:hover {
  filter: brightness(1.08);
}
.stack-card__count {
  font-size: var(--text-micro);
  color: var(--color-dim);
  font-variant-numeric: tabular-nums;
}

.stack-tabs {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 2px;
  padding: 0 10px;
  border-bottom: 1px solid var(--color-border);
  background: var(--color-card);
}
.stack-tab {
  padding: 9px 14px;
  font-size: var(--text-label);
  font-weight: 600;
  color: var(--color-faint);
  background: transparent;
  border: none;
  border-bottom: 2px solid transparent;
  margin-bottom: -1px;
  cursor: pointer;
  transition: color var(--duration-fast) var(--ease-out-expo);
}
.stack-tab:hover {
  color: var(--color-dim);
}
.stack-tab--active {
  color: var(--color-text);
  border-bottom-color: var(--color-primary);
}
.stack-tab__n {
  font-size: var(--text-micro);
  color: var(--color-faint);
  font-variant-numeric: tabular-nums;
}
.stack-table__labels {
  max-width: 28rem;
  white-space: normal;
  word-break: break-word;
}
.stack-table__actions--first {
  text-align: left;
}
.stack-tab-refresh {
  margin-left: auto;
  margin-right: 2px;
  flex: 0 0 auto;
}
.stack-tab-refresh:hover:not(:disabled) {
  color: var(--color-primary);
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
}
.stack-tab-refresh--spinning svg {
  animation: stack-refresh-spin 0.8s linear infinite;
}
@keyframes stack-refresh-spin {
  to {
    transform: rotate(360deg);
  }
}
.stack-actions--text {
  gap: 4px;
}
.stack-action-text {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  padding: 4px 8px;
  font-size: var(--text-label);
  font-weight: 600;
  line-height: 1;
  color: var(--color-dim);
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
  white-space: nowrap;
  transition:
    color var(--duration-fast),
    border-color var(--duration-fast),
    background var(--duration-fast);
}
.stack-action-text:hover:not(:disabled) {
  color: var(--color-text);
  border-color: var(--color-border-strong);
  background: var(--color-card-2);
}
.stack-action-text--start:hover:not(:disabled) svg {
  color: var(--color-green, var(--color-success, #16a34a));
}
.stack-action-text--stop:hover:not(:disabled) svg {
  color: var(--color-danger, #d4503e);
}
.stack-action-text--restart:hover:not(:disabled) svg {
  color: var(--color-primary);
}
.stack-action-text svg {
  display: block;
  flex: 0 0 auto;
  transition: color var(--duration-fast);
}
.stack-action-text:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.stack-action-text--busy:disabled {
  cursor: wait;
}
.stack-stopped-badge {
  margin-left: 6px;
  padding: 1px 7px;
  font-size: var(--text-micro);
  font-weight: 600;
  color: var(--color-red);
  background: var(--color-red-soft, transparent);
  border: 1px solid var(--color-border);
  border-radius: 999px;
}
.stack-table__check {
  width: 34px;
  padding-right: 4px;
  padding-left: 4px;
  text-align: center;
}
.stack-check {
  width: 15px;
  height: 15px;
  margin: 0;
  accent-color: var(--color-primary);
  cursor: pointer;
}
.stack-table__actions--head {
  vertical-align: middle;
}
.stack-hint {
  margin: 0;
  padding: 16px 18px;
  font-size: var(--text-label);
  color: var(--color-faint);
}
.stack-hint--down {
  color: var(--color-red);
}

.stack-table-wrap {
  overflow-x: auto;
}
.stack-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--text-label);
  text-align: left;
}
.stack-table th {
  padding: 10px 12px;
  font-size: var(--text-caps);
  font-weight: 600;
  letter-spacing: 0.04em;
  color: var(--color-faint);
  background: var(--color-inset);
  border-bottom: 1px solid var(--color-border);
  white-space: nowrap;
}
.stack-table td {
  padding: 10px 12px;
  color: var(--color-dim);
  border-bottom: 1px solid var(--color-border);
  vertical-align: top;
}
.stack-table__ctrl {
  width: 36px;
  padding-right: 4px;
  text-align: center;
}
.stack-expand {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  color: var(--color-dim);
  background: transparent;
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition:
    color var(--duration-fast),
    border-color var(--duration-fast),
    background var(--duration-fast);
}
.stack-expand:hover {
  color: var(--color-text);
  border-color: var(--color-border-strong);
  background: var(--color-card-2);
}
.stack-expand:focus-visible {
  outline: 2px solid var(--color-primary);
  outline-offset: 1px;
}
.stack-expand__icon {
  display: inline-block;
  font-size: 12px;
  font-weight: 700;
  line-height: 1;
  transform: rotate(90deg);
  transition: transform var(--duration-fast) var(--ease-out-expo);
}
.stack-expand__icon--open {
  transform: rotate(-90deg);
}
.stack-table__actions {
  width: 1%;
  text-align: center;
  white-space: nowrap;
}
.stack-actions {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
}
.stack-action {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  padding: 0;
  color: var(--color-dim);
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition:
    color var(--duration-fast),
    border-color var(--duration-fast),
    background var(--duration-fast);
}
.stack-action svg {
  display: block;
}
.stack-action--force-delete {
  color: var(--color-danger, #d4503e);
  border-color: color-mix(in oklch, var(--color-danger, #d4503e) 45%, var(--color-border));
  background: transparent;
}
.stack-action--force-delete:hover:not(:disabled) {
  color: var(--color-danger, #d4503e);
  border-color: var(--color-danger, #d4503e);
  background: var(--color-red-soft, transparent);
}
.stack-action--restart:hover:not(:disabled) {
  color: var(--color-primary);
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
}
.stack-action--start:hover:not(:disabled) {
  color: var(--color-green, var(--color-success, #16a34a));
  border-color: var(--color-green, var(--color-success, #16a34a));
  background: var(--color-green-soft, transparent);
}
.stack-action--stop:hover:not(:disabled) {
  color: var(--color-danger, #d4503e);
  border-color: var(--color-danger, #d4503e);
  background: var(--color-red-soft, transparent);
}
.stack-action:focus-visible {
  outline: 2px solid var(--color-primary);
  outline-offset: 1px;
}
.stack-action:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.stack-action--busy:disabled,
.stack-tab-refresh--spinning:disabled {
  cursor: wait;
}
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}
.stack-table tbody tr:last-child td {
  border-bottom: none;
}
.stack-table tbody tr:not(.stack-subrow):hover > td {
  background: var(--color-card-2);
}
.stack-subrow > td {
  padding: 0;
  background: var(--color-inset);
  border-bottom: 1px solid var(--color-border);
}
.stack-subtable-wrap {
  padding: 10px 12px 12px 40px;
  overflow-x: auto;
}
.stack-subhint {
  margin: 0;
  padding: 8px 4px;
  font-size: var(--text-label);
  color: var(--color-faint);
}
.stack-subhint--down {
  color: var(--color-danger, #d4503e);
}
.stack-table--sub {
  border: 1px solid var(--color-border);
  border-radius: var(--rounded-md);
  background: var(--color-card);
}
.stack-table--sub th {
  padding: 8px 10px;
  background: var(--color-card-2);
}
.stack-table--sub td {
  padding: 8px 10px;
}
.stack-table__name {
  color: var(--color-text);
  font-weight: 600;
  white-space: nowrap;
}
.stack-table__image {
  word-break: break-all;
}
.mono {
  font-family: var(--font-mono);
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
.node-label-modal {
  width: calc(100vw - var(--rail-width) - 2 * var(--main-pad));
  max-width: calc(var(--content-max) - 2 * var(--main-pad));
  max-height: 92vh;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 18px;
  padding: 24px;
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--rounded-lg, 12px);
  box-shadow: var(--shadow-lg, 0 24px 60px rgba(0, 0, 0, 0.24));
}
.node-dialog-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.modal-title {
  margin: 0;
  font-size: var(--text-h3, 1.1rem);
  font-weight: 700;
  color: var(--color-text);
}
.field {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-inline-size: 0;
}
.field-label {
  font-size: var(--text-label);
  font-weight: 600;
  color: var(--color-dim);
}
.field-hint {
  margin: 0;
  font-size: var(--text-label);
  color: var(--color-faint);
}
.banner--error {
  padding: 8px 12px;
  font-size: var(--text-label);
  color: var(--color-danger, #d4503e);
  border: 1px solid color-mix(in oklch, var(--color-danger, #d4503e) 32%, transparent);
  border-radius: var(--rounded-md);
}
.stack-radio-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.stack-radio-option {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 5px 10px;
  font-size: var(--text-label);
  color: var(--color-dim);
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--rounded-md);
  cursor: pointer;
  transition: border-color var(--duration-fast), background var(--duration-fast);
}
.stack-radio-option:hover {
  border-color: var(--color-border-strong);
}
.stack-radio-option--active {
  color: var(--color-text);
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
}
.stack-radio-option input {
  width: 14px;
  height: 14px;
  margin: 0;
  accent-color: var(--color-primary);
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
.node-search-input {
  width: 100%;
  padding: 7px 9px;
  font-size: var(--text-label);
  color: var(--color-text);
  background: var(--color-inset);
  border: 1px solid var(--color-border);
  border-radius: var(--rounded-sm, 6px);
  outline: none;
}
.node-search-input:focus {
  border-color: var(--color-primary);
  box-shadow: 0 0 0 2px var(--color-primary-soft);
}
.node-label-search {
  flex: 1 1 200px;
  width: auto;
  min-width: 160px;
  max-width: 320px;
}
.scale-node-grid {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.node-label-groups {
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.node-label-group {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.node-label-group__title {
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
  border-radius: var(--rounded-sm, 6px);
  cursor: pointer;
  line-height: 1.3;
  transition: background-color 0.12s ease, border-color 0.12s ease;
}
.scale-node-btn:disabled {
  opacity: 0.65;
  cursor: not-allowed;
}
.scale-node-btn--blue {
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
  color: var(--color-primary);
}
.scale-node-btn--white {
  border-color: var(--color-border);
  background: var(--color-card);
}
.scale-node-ip {
  font-size: var(--text-micro);
  color: var(--color-faint);
}
</style>
