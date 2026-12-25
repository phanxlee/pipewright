<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useSessionStore } from '../stores/session'
import { usePermissionStore } from '../stores/permissions'
import { HttpError, type HttpOptions } from '../api/http'
import { listServers, type Server } from '../api/servers'
import {
  createStackService,
  deleteStackService,
  listStackServices,
  stackServiceAction,
  updateStackNodeLabels,
  updateStackService,
  type StackServiceActionKind,
  type StackServiceDeployScript,
  type StackServiceInput,
  type StackServiceRecord,
} from '../api/stackServices'
import { useToast } from '../composables/useToast'
import AppSelect from '../components/ui/AppSelect.vue'
import { getServerStackApiNodes } from '../api/containers'
import type { DockerStackNode } from '../api/containers'
import SkeletonBlock from '../components/ui/SkeletonBlock.vue'

const { t } = useI18n()
const session = useSessionStore()
const permissions = usePermissionStore()
const toast = useToast()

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

// 与 Stack-API 节点 TAB 一致的 hostname 排序规则。
function hostnameSortParts(hostname: string): { prefix: string; tail: string; full: string } {
  const short = (hostname || '').trim().split('.')[0]!.toLowerCase()
  const idx = short.lastIndexOf('-')
  if (idx >= 0) {
    return { prefix: short.slice(0, idx), tail: short.slice(idx + 1), full: short }
  }
  return { prefix: short, tail: '', full: short }
}

function naturalCompare(a: string, b: string): number {
  const tokenize = (value: string): string[] => value.match(/\d+|\D+/g) ?? []
  const at = tokenize(a)
  const bt = tokenize(b)
  const len = Math.max(at.length, bt.length)
  for (let i = 0; i < len; i++) {
    const av = at[i]
    const bv = bt[i]
    if (av === undefined) return -1
    if (bv === undefined) return 1
    const aNum = /^\d+$/.test(av)
    const bNum = /^\d+$/.test(bv)
    if (aNum && bNum) {
      const an = Number(av)
      const bn = Number(bv)
      if (an !== bn) return an < bn ? -1 : 1
      if (av.length !== bv.length) return av.length < bv.length ? -1 : 1
    } else if (av !== bv) {
      return av < bv ? -1 : 1
    }
  }
  return 0
}

function compareStackHostnames(a: string, b: string): number {
  const ap = hostnameSortParts(a)
  const bp = hostnameSortParts(b)
  if (ap.prefix !== bp.prefix) return ap.prefix < bp.prefix ? -1 : 1
  const byTail = naturalCompare(ap.tail, bp.tail)
  if (byTail !== 0) return byTail
  if (ap.full !== bp.full) return ap.full < bp.full ? -1 : 1
  return 0
}

const services = ref<StackServiceRecord[]>([])
const servers = ref<Server[]>([])
const loadState = ref<'loading' | 'idle' | 'error'>('loading')
const loadError = ref('')

const stackServers = computed(() =>
  servers.value
    .filter((s) => s.type === 'stack')
    .slice()
    .sort((a, b) => {
      const byHost = compareStackHostnames(a.name || a.host, b.name || b.host)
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
    const [items, srvs] = await Promise.all([listStackServices(opts), listServers(opts)])
    if (current !== requestSequence || identity !== generation) return
    services.value = items
    servers.value = srvs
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
    services.value = []
    servers.value = []
    modalOpen.value = false
    deleteOpen.value = false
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
  generation++
  requestSequence++
})

// ─── create / edit modal ────────────────────────────────────────────────────

const deployScriptOptions: Array<{ value: StackServiceDeployScript; label: string }> = [
  { value: 'deploy.sh', label: 'deploy.sh' },
  { value: 'start.sh/stop.sh', label: 'start.sh/stop.sh' },
]

const modalOpen = ref(false)
const modalMode = ref<'add' | 'edit'>('add')
const editingId = ref('')
const formBanner = ref('')
const saving = ref(false)
const form = ref({
  name: '',
  template: '',
  serverId: '',
  scriptPackage: '',
  deployScript: 'deploy.sh' as StackServiceDeployScript,
  replicas: '1',
})
const formErrors = ref({ name: '', template: '', serverId: '', scriptPackage: '', replicas: '' })
const templateHint = computed(() => {
  const selected = servers.value.find((s) => s.id === form.value.serverId)
  const node = selected ? serverLabel(selected.id) : '<docker swarm node>'
  const username = selected?.appUser || '<username>'
  const rawName = form.value.name.trim()
  const stackPath = rawName ? rawName.replace(/-/g, '/') : '<stack name>'
  return `模板实例化成 ${node} 节点的 /home/${username}/stack/${stackPath}/compose.yaml`
})


function clearErrors(): void {
  formErrors.value = { name: '', template: '', serverId: '', scriptPackage: '', replicas: '' }
}

function openAddModal(): void {
  modalMode.value = 'add'
  editingId.value = ''
  form.value = {
    name: '',
    template: '',
    serverId: stackServers.value[0]?.id ?? '',
    scriptPackage: '',
    deployScript: 'deploy.sh',
    replicas: '1',
  }
  resetSwarmNodes()
  clearErrors()
  formBanner.value = ''
  modalOpen.value = true
}

function openEditModal(item: StackServiceRecord): void {
  modalMode.value = 'edit'
  editingId.value = item.id
  form.value = {
    name: item.name,
    template: item.template,
    serverId: item.serverId,
    scriptPackage: item.scriptPackage,
    deployScript: item.deployScript,
    replicas: item.replicas || '1',
  }
  resetSwarmNodes()
  clearErrors()
  formBanner.value = ''
  modalOpen.value = true
}

function closeModal(): void {
  if (saving.value) return
  modalOpen.value = false
}

function validateForm(): boolean {
  clearErrors()
  let ok = true
  const name = form.value.name.trim()
  if (!name) {
    formErrors.value.name = t('stackServices.errNameRequired')
    ok = false
  } else if (name === '.' || name === '..' || !/^[A-Za-z0-9_][A-Za-z0-9_.-]*$/.test(name)) {
    formErrors.value.name = t('stackServices.errNameInvalid')
    ok = false
  }
  if (!form.value.template.trim()) {
    formErrors.value.template = t('stackServices.errTemplateRequired')
    ok = false
  }
  if (!form.value.serverId) {
    formErrors.value.serverId = t('stackServices.errServerRequired')
    ok = false
  }
  if (!/^\d{1,4}$/.test(form.value.replicas.trim())) {
    formErrors.value.replicas = t('stackServices.errReplicasInvalid')
    ok = false
  }
  const scriptPackage = form.value.scriptPackage.trim()
  if (!scriptPackage) {
    formErrors.value.scriptPackage = t('stackServices.errScriptPackageRequired')
    ok = false
  } else if (scriptPackage === '.' || scriptPackage === '..' || /[\\/\r\n]/.test(scriptPackage) || scriptPackage.includes('\u0000')) {
    formErrors.value.scriptPackage = t('stackServices.errScriptPackageInvalid')
    ok = false
  }
  return ok
}

async function handleSubmit(): Promise<void> {
  if (saving.value || !validateForm()) return
  saving.value = true
  formBanner.value = ''
  const identity = generation
  const input: StackServiceInput = {
    name: form.value.name.trim(),
    template: form.value.template.replace(/\r\n?/g, '\n'),
    serverId: form.value.serverId,
    scriptPackage: form.value.scriptPackage.trim(),
    deployScript: form.value.deployScript,
    replicas: form.value.replicas.trim(),
  }
  try {
    if (modalMode.value === 'add') {
      const created = await createStackService(input, requestOptions())
      if (identity !== generation) return
      services.value = [...services.value, created].sort((a, b) => a.name.localeCompare(b.name))
      toast.success(t('stackServices.saved'), { detail: created.name })
    } else {
      const updated = await updateStackService(editingId.value, input, requestOptions())
      if (identity !== generation) return
      services.value = services.value.map((item) => (item.id === updated.id ? updated : item))
      toast.success(t('stackServices.saved'), { detail: updated.name })
    }
    modalOpen.value = false
  } catch (err) {
    if (identity !== generation) return
    formBanner.value = errorDetail(err, t('stackServices.errSave'))
  } finally {
    if (identity === generation) saving.value = false
  }
}

// ─── Swarm nodes: fetch / select / set deployment target labels ─────────────

const swarmNodes = ref<DockerStackNode[]>([])
const allSwarmNodes = ref<DockerStackNode[]>([])
const selectedNodeIds = ref<string[]>([])
const nodesFetched = ref(false)
const loadingSwarmNodes = ref(false)
const nodePickerOpen = ref(false)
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
      const byHost = compareStackHostnames(a.hostname || '', b.hostname || '')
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
  nodePickerOpen.value = false
  nodeQuery.value = ''
}

async function fetchSwarmNodes(): Promise<void> {
  if (!form.value.serverId) {
    toast.error(t('stackServices.fetchNodesFailed'), { detail: t('stackServices.errServerRequiredForNodes') })
    return
  }
  const identity = generation
  loadingSwarmNodes.value = true
  try {
    const result = await getServerStackApiNodes(form.value.serverId, requestOptions(), true)
    if (identity !== generation) return
    allSwarmNodes.value = result.nodes ?? []
    swarmNodes.value = allSwarmNodes.value
      .filter((item) => item.role === 'worker')
      .slice()
      .sort((a, b) => {
        const byHost = compareStackHostnames(a.hostname || '', b.hostname || '')
        if (byHost !== 0) return byHost
        const ai = a.nodeId || ''
        const bi = b.nodeId || ''
        return ai < bi ? -1 : ai > bi ? 1 : 0
      })
    selectedNodeIds.value = []
    nodesFetched.value = true
    nodeQuery.value = ''
    nodePickerOpen.value = swarmNodes.value.length > 0
  } catch (err) {
    if (identity !== generation) return
    toast.error(t('stackServices.fetchNodesFailed'), { detail: errorDetail(err, t('stackServices.errActionRetry')) })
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
  if (!stackName || stackName === '.' || stackName === '..' || !/^[A-Za-z0-9_][A-Za-z0-9_.-]*$/.test(stackName)) {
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

async function runAction(item: StackServiceRecord, action: StackServiceActionKind): Promise<void> {
  const key = `${item.id}:${action}`
  if (actionBusy.value) return
  const identity = generation
  actionBusy.value = key
  try {
    const result = await stackServiceAction(item.id, action, requestOptions())
    if (identity !== generation) return
    if (result.ok) {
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
              <th>{{ t('stackServices.colServer') }}</th>
              <th>{{ t('stackServices.colScriptPackage') }}</th>
              <th>{{ t('stackServices.colDeployScript') }}</th>
              <th>{{ t('stackServices.colAction') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in services" :key="item.id">
              <td class="mono ss-name">{{ item.name }}</td>
              <td>{{ serverLabel(item.serverId) }}</td>
              <td class="mono">{{ item.scriptPackage }}</td>
              <td class="mono">{{ item.deployScript }}</td>
              <td class="ss-actions">
                <button type="button" class="btn-ghost btn-action" data-action="push" :disabled="!!actionBusy || loadState !== 'idle'" @click="runAction(item, 'push')">{{ t('stackServices.actionPush') }}</button>
                <button type="button" class="btn-ghost btn-action" data-action="validate" :disabled="!!actionBusy || loadState !== 'idle'" @click="runAction(item, 'validate')">{{ t('stackServices.actionValidate') }}</button>
                <button type="button" class="btn-ghost btn-action btn-action--primary" data-action="deploy" :disabled="!!actionBusy || loadState !== 'idle'" @click="runAction(item, 'deploy')">{{ t('stackServices.actionDeploy') }}</button>
                <button type="button" class="btn-ghost" @click="openEditModal(item)">{{ t('stackServices.editButton') }}</button>
                <button type="button" class="btn-ghost btn-danger" @click="openDeleteModal(item)">{{ t('stackServices.deleteButton') }}</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <Teleport to="body">
      <div v-if="modalOpen" class="modal-backdrop">
        <div class="modal modal--wide" role="dialog" aria-modal="true" aria-labelledby="stack-service-modal-title">
          <h3 id="stack-service-modal-title" class="modal-title">
            {{ modalMode === 'add' ? t('stackServices.add') : t('stackServices.edit') }}
          </h3>
          <div v-if="formBanner" class="banner banner--error" role="alert">{{ formBanner }}</div>
          <form class="ss-form" @submit.prevent="handleSubmit">
            <label class="field">
              <span class="field-label">{{ t('stackServices.fieldName') }}</span>
              <input v-model="form.name" class="field-input" type="text" autocomplete="off" />
              <span v-if="formErrors.name" class="field-error">{{ formErrors.name }}</span>
            </label>

            <label class="field">
              <span class="field-label">{{ t('stackServices.fieldTemplate') }}</span>
              <p class="field-hint template-hint">{{ templateHint }}</p>
              <textarea
                v-model="form.template"
                class="field-input ss-template"
                rows="20"
                :placeholder="t('stackServices.templatePlaceholder')"
                spellcheck="false"
              />
              <span v-if="formErrors.template" class="field-error">{{ formErrors.template }}</span>
            </label>

            <div class="field">
              <span class="field-label">{{ t('stackServices.fieldServer') }}</span>
              <div class="target-row">
                <AppSelect
                  v-model="form.serverId"
                  :options="serverOptions"
                  :placeholder="t('stackServices.selectServer')"
                  min-width="0"
                  portal
                  @change="resetSwarmNodes"
                />
                <button type="button" class="btn-ghost fetch-nodes-btn" :disabled="loadingSwarmNodes || !form.serverId" @click="fetchSwarmNodes">
                  {{ loadingSwarmNodes ? t('stackServices.fetchingSwarmNodes') : t('stackServices.fetchSwarmNodes') }}
                </button>
              </div>
              <span v-if="stackServers.length === 0" class="field-hint">{{ t('stackServices.noStackServers') }}</span>
              <span v-if="formErrors.serverId" class="field-error">{{ formErrors.serverId }}</span>
            </div>

            <div v-if="nodesFetched" class="field target-nodes-field">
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
            <template v-if="nodesFetched">
              <div class="field">
                <span class="field-label">{{ t('stackServices.fieldNodeLabels') }}</span>
                <div class="node-select">
                  <button type="button" class="node-select-trigger" :aria-expanded="nodePickerOpen" @click="nodePickerOpen = !nodePickerOpen">
                    <span>{{ selectedNodeIds.length ? t('stackServices.selectedNodes', { n: selectedNodeIds.length }) : t('stackServices.selectNodes') }}</span>
                    <span aria-hidden="true">▾</span>
                  </button>
                  <div v-if="nodePickerOpen" class="node-select-menu" role="listbox" aria-multiselectable="true">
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
              <div class="node-label-actions">
                <button type="button" class="btn-ghost btn-action--primary" :disabled="!canApplyNodeLabels" @click="applyNodeLabels('add')">{{ t('stackServices.setDeployTarget') }}</button>
                <button type="button" class="btn-ghost" :disabled="!canApplyNodeLabels" @click="applyNodeLabels('remove')">{{ t('stackServices.cancelDeployTarget') }}</button>
              </div>
            </template>

            <label class="field">
              <span class="field-label">{{ t('stackServices.fieldScriptPackage') }}</span>
              <input v-model="form.scriptPackage" class="field-input" type="text" autocomplete="off" />
              <span v-if="formErrors.scriptPackage" class="field-error">{{ formErrors.scriptPackage }}</span>
            </label>

            <div class="field">
              <span class="field-label">{{ t('stackServices.fieldDeployScript') }}</span>
              <div class="deploy-options">
                <label
                  v-for="opt in deployScriptOptions"
                  :key="opt.value"
                  class="deploy-option"
                  :class="{ 'deploy-option--active': form.deployScript === opt.value }"
                >
                  <input v-model="form.deployScript" type="radio" name="deployScript" :value="opt.value" />
                  <span class="mono">{{ opt.label }}</span>
                </label>
              </div>
            </div>

            <label class="field field--replicas">
              <span class="replicas-text">
                <span class="field-label">{{ t('stackServices.fieldReplicas') }}</span>
                <span class="field-hint replicas-hint">{{ t('stackServices.fieldReplicasHint') }} <code v-pre>{{ svc_replicas }}</code></span>
              </span>
              <input v-model="form.replicas" class="field-input input-replicas" type="text" maxlength="4" inputmode="numeric" autocomplete="off" />
              <span v-if="formErrors.replicas" class="field-error replicas-error">{{ formErrors.replicas }}</span>
            </label>

            <div class="modal-actions">
              <button type="button" class="btn-ghost" :disabled="saving" @click="closeModal">{{ t('stackServices.cancel') }}</button>
              <button type="submit" class="btn-primary" :disabled="saving">
                {{ saving ? t('stackServices.saving') : t('stackServices.save') }}
              </button>
            </div>
          </form>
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
.mono {
  font-family: var(--font-mono, ui-monospace, monospace);
  color: var(--color-text);
}
.ss-name {
  font-weight: 600;
}
.ss-actions {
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
.node-label-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.modal-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 4px;
}
</style>
