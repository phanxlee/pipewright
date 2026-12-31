<script setup lang="ts">
import { ref, computed, onBeforeUnmount, onMounted, watch } from 'vue'
import PermissionGate from '../../components/PermissionGate.vue'
import AppSelect from '../../components/ui/AppSelect.vue'
import { NIcon } from 'naive-ui'
import ServerIcon from "@vicons/tabler/es/Server"
import BrandDocker from "@vicons/tabler/es/BrandDocker"
import Stack2 from "@vicons/tabler/es/Stack2"
import { usePermissionStore } from '../../stores/permissions'
import { useSessionStore } from '../../stores/session'
import {
  listServers,
  createServer,
  updateServer,
  deleteServer,
  testServer,
  probeServer,
  testServerStackApi,
  drainStackApiManagers,
} from '../../api/servers'
import type {
  Server,
  ServerType,
  CreateServerInput,
  UpdateServerInput,
  ServerTestResult,
  ServerEngineApiTestResult,
} from '../../api/servers'
import { listCredentials } from '../../api/credentials'
import type { Credential } from '../../api/credentials'
import { HttpError, type HttpOptions } from '../../api/http'
import { useI18n } from 'vue-i18n'
import ServerExecutionAssignment from '../../components/ops/ServerExecutionAssignment.vue'
import { compareHostnames } from '../../utils/hostnameSort'

const session=useSessionStore(),permissions=usePermissionStore()
const createQuery={action:"server.create",resourceId:"",create:true}
const permits=(action:string,id:string)=>permissions.allowed(permissions.activeTeam,{action,resourceId:id})
const executionQueries=(s:Server,action="server.use")=>[{action,resourceId:s.id},{action:"credential.use",resourceId:s.credentialId}]
const executable=(s:Server,action="server.use")=>executionQueries(s,action).every(q=>permissions.allowed(permissions.activeTeam,q))
let generation=0,loadRequest=0
let requests = new AbortController()

function requestOptions(): HttpOptions {
  const team = permissions.activeTeam
  return {
    signal: requests.signal,
    headers: session.user?.multiTenant ? { 'X-Pipewright-Team': team } : undefined,
    throwOnUnauthorized: true,
  }
}

let probeTimer: ReturnType<typeof setInterval> | null = null
let probing = false
let probeGeneration = 0
const PROBE_INTERVAL_MS = 12000

function stopProbeTimer(): void {
  if (probeTimer !== null) {
    clearInterval(probeTimer)
    probeTimer = null
  }
}

function resetProbeState(): void {
  probeGeneration++
  probing = false
  probeState.value = {}
  probeErrors.value = {}
  stopProbeTimer()
}

onBeforeUnmount(() => {
  generation++
  probeGeneration++
  stopProbeTimer()
  requests.abort()
})
const { t } = useI18n()

// ─── state ──────────────────────────────────────────────────────────────────

type LoadState = 'idle' | 'loading' | 'error'

const loadState = ref<LoadState>('idle')
const loadError = ref('')
const servers = ref<Server[]>([])

// SSH credentials available to bind (ssh_key private key, or ssh_password login password).
const sshCredentials = ref<Credential[]>([])

// ─── add / edit modal ───────────────────────────────────────────────────────

const modalOpen = ref(false)
const modalMode = ref<'add' | 'edit'>('add')
const editingId = ref<string | null>(null)

const form = ref({
  name: '',
  type: 'vm' as ServerType,
  host: '',
  primaryHost: '',
  port: 22,
  user: '',
  appUser: '',
  showInStackApi: false,
  credentialId: '',
})

const serverTypeOptions = [
  { value: 'vm' as const, labelKey: 'settingsServers.typeVm', icon: ServerIcon },
  { value: 'container' as const, labelKey: 'settingsServers.typeContainer', icon: BrandDocker },
  { value: 'stack' as const, labelKey: 'settingsServers.typeStack', icon: Stack2 },
]

function normalizeServerType(type: string | undefined): ServerType {
  return type === 'container' || type === 'stack' ? type : 'vm'
}

function parseServerHosts(raw: string): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const part of raw.split(';')) {
    const host = part.trim()
    if (!host || seen.has(host)) continue
    seen.add(host)
    out.push(host)
  }
  return out
}

const parsedHosts = computed(() => parseServerHosts(form.value.host))
const showPrimaryHostOptions = computed(() => form.value.type === 'stack' && parsedHosts.value.length > 1)

function syncPrimaryHost(): void {
  if (form.value.type !== 'stack') return
  const hosts = parsedHosts.value
  if (hosts.length <= 1) {
    form.value.primaryHost = hosts[0] ?? ''
    return
  }
  if (!hosts.includes(form.value.primaryHost)) form.value.primaryHost = ''
}

watch(() => form.value.host, () => syncPrimaryHost())

function onServerTypeChange(): void {
  if (form.value.type === 'stack') {
    syncPrimaryHost()
    return
  }
  const hosts = parsedHosts.value
  if (hosts.length > 1) form.value.host = form.value.primaryHost || hosts[0] || ''
  form.value.primaryHost = ''
}

function submittedHostFields(): { host: string; hosts: string[] } {
  const hosts = parsedHosts.value
  if (form.value.type !== 'stack') {
    return { host: form.value.host.trim(), hosts: [] }
  }
  const primary = hosts.length > 1 ? form.value.primaryHost : (hosts[0] ?? '')
  return { host: primary, hosts }
}

function serverTypeLabel(type: string | undefined): string {
  return t(serverTypeOptions.find((opt) => opt.value === normalizeServerType(type))!.labelKey)
}

const formErrors = ref({
  name: '',
  host: '',
  primaryHost: '',
  port: '',
  user: '',
  appUser: '',
  credentialId: '',
})

const formBanner = ref('')
const formSubmitting = ref(false)

const saveQueries=computed(()=>[modalMode.value==='add'?createQuery:{action:'server.edit',resourceId:editingId.value??''},{action:'credential.use',resourceId:form.value.credentialId}])
const canSave=computed(()=>saveQueries.value.every(q=>permissions.allowed(permissions.activeTeam,q)))
const orderedServers = computed(() =>
  servers.value.slice().sort((a, b) => compareHostnames(a.name || a.host, b.name || b.host)),
)
const visibleServers=computed(()=>orderedServers.value.filter(s=>permits('server.inspect',s.id)))
const credentialOptions=computed(()=>sshCredentials.value.map(c=>({value:c.id,label:c.name})))

// ─── delete confirm ─────────────────────────────────────────────────────────

const deleteModalOpen = ref(false)
const deletingServer = ref<Server | null>(null)
const deleteSubmitting = ref(false)
const deleteBanner = ref('')

// ─── test connection / status probe ─────────────────────────────────────────

const testingId = ref<string | null>(null)
const testResults = ref<Record<string, ServerTestResult>>({})
const testingEngineId = ref<string | null>(null)
const engineTestResults = ref<Record<string, ServerEngineApiTestResult>>({})
const drainingManagersId = ref<string | null>(null)
const drainErrors = ref<Record<string, string>>({})
type ProbeState = 'online' | 'offline'
const probeState = ref<Record<string, ProbeState>>({})
const probeErrors = ref<Record<string, string>>({})

async function probeServerStatus(s: Server, probeAt: number): Promise<void> {
  if (!permits('server.inspect', s.id)) return
  let next: ProbeState = 'offline'
  let errorText = ''
  try {
    // Login-free TCP SYN half-open probe (SYN → SYN-ACK/RST → RST). It does not
    // use credentials or open an SSH session, unlike the manual test button.
    const result = await probeServer(s.id, requestOptions())
    const ok = result.ok === true || (result as unknown as { reachable?: boolean }).reachable === true
    next = ok ? 'online' : 'offline'
    errorText = ok ? '' : (result.error ?? '')
  } catch (err) {
    errorText = err instanceof HttpError ? (err.apiError?.message ?? '') : ''
  }
  if (probeAt !== probeGeneration || !permits('server.inspect', s.id)) return
  probeState.value = { ...probeState.value, [s.id]: next }
  probeErrors.value = { ...probeErrors.value, [s.id]: errorText }
}

async function probeVisibleServers(): Promise<void> {
  if (probing || loadState.value !== 'idle') return
  const probeAt = probeGeneration
  probing = true
  try {
    await Promise.all(visibleServers.value.map((s) => probeServerStatus(s, probeAt)))
  } finally {
    if (probeAt === probeGeneration) probing = false
  }
}

function startProbeTimer(): void {
  if (probeTimer !== null) return
  probeTimer = setInterval(() => {
    if (!document.hidden) void probeVisibleServers()
  }, PROBE_INTERVAL_MS)
}

onMounted(() => {
  if (probeTimer === null && loadState.value === 'idle') startProbeTimer()
})

// ─── helpers ────────────────────────────────────────────────────────────────

const hasSSHCredentials = computed(() => sshCredentials.value.length > 0)

function credentialLabel(id: string): string {
  const c = sshCredentials.value.find((c) => c.id === id)
  return c ? c.name : t('settingsServers.credentialDeleted')
}

// ─── data loading ────────────────────────────────────────────────────────────

async function loadServers(): Promise<void> {
  const current=generation,request=++loadRequest
  const options = requestOptions()
  loadState.value = 'loading'
  loadError.value = ''
  try {
    const [srv,creds]=await Promise.allSettled([listServers(options),listCredentials(options)])
    if(current!==generation||request!==loadRequest)return
    if(srv.status==='rejected')throw srv.reason
    servers.value=srv.value
    sshCredentials.value=creds.status==='fulfilled'?creds.value.filter(c=>c.type==='ssh_key'||c.type==='ssh_password'):[]
    probeState.value={};probeErrors.value={}
    loadState.value = 'idle'
    void probeVisibleServers()
    startProbeTimer()
  } catch (err) {
    if(current!==generation||request!==loadRequest)return
    servers.value=[];sshCredentials.value=[];testResults.value={};engineTestResults.value={};probeState.value={};probeErrors.value={}
    if (err instanceof HttpError) {
      if (err.status === 0) {
        loadError.value = t('settingsServers.errLoadConn')
      } else if (err.apiError?.code === 'vault_unconfigured') {
        loadError.value = t('settingsServers.errVaultUnconfigured')
      } else {
        loadError.value = err.apiError?.message ?? t('settingsServers.errLoadStatus', { status: err.status })
      }
    } else {
      loadError.value = t('settingsServers.errLoadRetry')
    }
    loadState.value = 'error'
  }
}

watch(()=>[session.user?.userId,session.user?.username,session.user?.multiTenant,session.user?.mustChangePassword,session.isNetworkError,permissions.activeTeam],()=>{
 requests.abort()
 requests = new AbortController()
 generation++;servers.value=[];sshCredentials.value=[];testResults.value={};engineTestResults.value={};testingEngineId.value=null;drainingManagersId.value=null;drainErrors.value={};modalOpen.value=false;deleteModalOpen.value=false;editingId.value=null;deletingServer.value=null;formSubmitting.value=false;deleteSubmitting.value=false;testingId.value=null;resetProbeState()
 if(session.user&&session.user.multiTenant!==undefined&&!session.user.mustChangePassword&&!session.isNetworkError&&(!session.user.multiTenant||permissions.activeTeam))void loadServers()
},{immediate:true,flush:'sync'})

// ─── modal open / close ─────────────────────────────────────────────────────

function openAddModal(): void {
 if(!permissions.allowed(permissions.activeTeam,createQuery))return
  modalMode.value = 'add'
  editingId.value = null
  form.value = {
    name: '',
    type: 'vm',
    host: '',
    primaryHost: '',
    port: 22,
    user: '',
    appUser: '',
    showInStackApi: false,
    credentialId: sshCredentials.value[0]?.id ?? '',
  }
  clearFormErrors()
  formBanner.value = ''
  modalOpen.value = true
}

function openEditModal(s: Server): void {
 if(!permits("server.edit",s.id))return
  modalMode.value = 'edit'
  editingId.value = s.id
  const type = normalizeServerType(s.type)
  const savedHosts = s.hosts && s.hosts.length ? s.hosts : [s.host]
  form.value = {
    name: s.name,
    type,
    host: type === 'stack' ? savedHosts.join(';') : s.host,
    primaryHost: type === 'stack' ? s.host : '',
    port: s.port,
    user: s.user,
    appUser: s.appUser ?? '',
    showInStackApi: s.showInStackApi === true,
    credentialId: s.credentialId,
  }
  syncPrimaryHost()
  clearFormErrors()
  formBanner.value = ''
  modalOpen.value = true
}

function closeModal(): void {
  if (formSubmitting.value) return
  modalOpen.value = false
}

// ─── form validation ─────────────────────────────────────────────────────────

function clearFormErrors(): void {
  formErrors.value = { name: '', host: '', primaryHost: '', port: '', user: '', appUser: '', credentialId: '' }
}

function validateForm(): boolean {
  clearFormErrors()
  let ok = true
  if (!form.value.name.trim()) {
    formErrors.value.name = t('settingsServers.errNameRequired')
    ok = false
  }
  if (!form.value.host.trim()) {
    formErrors.value.host = t('settingsServers.errHostRequired')
    ok = false
  }
  if (showPrimaryHostOptions.value && !parsedHosts.value.includes(form.value.primaryHost)) {
    formErrors.value.primaryHost = t('settingsServers.errPrimaryHostRequired')
    ok = false
  }
  if (!form.value.user.trim()) {
    formErrors.value.user = t('settingsServers.errUserRequired')
    ok = false
  }
  if (!Number.isInteger(form.value.port) || form.value.port < 1 || form.value.port > 65535) {
    formErrors.value.port = t('settingsServers.errPortRange')
    ok = false
  }
  if (!form.value.credentialId) {
    formErrors.value.credentialId = t('settingsServers.errCredentialRequired')
    ok = false
  }
  if (form.value.appUser.trim() && !/^[A-Za-z_][A-Za-z0-9_-]{0,63}$/.test(form.value.appUser.trim())) {
    formErrors.value.appUser = t('settingsServers.errAppUserInvalid')
    ok = false
  }
  return ok
}

// ─── form submit ─────────────────────────────────────────────────────────────

async function handleFormSubmit(): Promise<void> {
  if (!canSave.value || formSubmitting.value || !validateForm()) return
 const current=generation
  formSubmitting.value = true
  formBanner.value = ''
  try {
    if (modalMode.value === 'add') {
      const payload: CreateServerInput = {
        name: form.value.name.trim(),
        type: form.value.type,
        ...submittedHostFields(),
        port: form.value.port,
        user: form.value.user.trim(),
        appUser: form.value.appUser.trim(),
        showInStackApi: form.value.type === 'stack' ? form.value.showInStackApi : false,
        credentialId: form.value.credentialId,
      }
      const created = await createServer(payload, requestOptions())
      if(current!==generation)return
      servers.value = [created, ...servers.value]
      void probeServerStatus(created, probeGeneration)
    } else if (editingId.value) {
      const payload: UpdateServerInput = {
        name: form.value.name.trim(),
        type: form.value.type,
        ...submittedHostFields(),
        port: form.value.port,
        user: form.value.user.trim(),
        appUser: form.value.appUser.trim(),
        showInStackApi: form.value.type === 'stack' ? form.value.showInStackApi : false,
        credentialId: form.value.credentialId,
      }
      const updated = await updateServer(editingId.value, payload, requestOptions())
      if(current!==generation)return
      servers.value = servers.value.map((s) => (s.id === updated.id ? updated : s))
      delete testResults.value[updated.id]
      delete engineTestResults.value[updated.id]
      void probeServerStatus(updated, probeGeneration)
    }
    modalOpen.value = false
  } catch (err) {
    if(current!==generation)return
    if (err instanceof HttpError) {
      if (err.status === 0) {
        formBanner.value = t('settingsServers.errConnRetry')
      } else {
        formBanner.value = err.apiError?.message ?? t('settingsServers.errSaveStatus', { status: err.status })
      }
    } else {
      formBanner.value = t('settingsServers.errSaveRetry')
    }
  } finally {
    if(current===generation)formSubmitting.value = false
  }
}

// ─── delete ──────────────────────────────────────────────────────────────────

function openDeleteModal(s: Server): void {
 if(!permits("server.delete",s.id))return
  deletingServer.value = s
  deleteBanner.value = ''
  deleteModalOpen.value = true
}

function closeDeleteModal(): void {
  if (deleteSubmitting.value) return
  deleteModalOpen.value = false
  deletingServer.value = null
}

async function confirmDelete(): Promise<void> {
  if (!deletingServer.value || deleteSubmitting.value || !permits("server.delete",deletingServer.value.id)) return
 const current=generation
  deleteSubmitting.value = true
  deleteBanner.value = ''
  const id = deletingServer.value.id
  try {
    await deleteServer(id, requestOptions())
    if(current!==generation)return
    servers.value = servers.value.filter((s) => s.id !== id)
    delete testResults.value[id]
    delete engineTestResults.value[id]
    delete probeState.value[id]
    delete probeErrors.value[id]
    modalOpen.value = false
    deleteModalOpen.value = false
    deletingServer.value = null
  } catch (err) {
    if(current!==generation)return
    if (err instanceof HttpError) {
      if (err.status === 0) {
        deleteBanner.value = t('settingsServers.errConnRetry')
      } else {
        deleteBanner.value = err.apiError?.message ?? t('settingsServers.errDeleteStatus', { status: err.status })
      }
    } else {
      deleteBanner.value = t('settingsServers.errDeleteRetry')
    }
  } finally {
    if(current===generation)deleteSubmitting.value = false
  }
}

// ─── test connection ──────────────────────────────────────────────────────────

async function handleTest(s: Server): Promise<void> {
 if(!executable(s)||testingId.value===s.id)return
 const current=generation
  testingId.value = s.id
  try {
    const result = await testServer(s.id, requestOptions())
    if(current!==generation||!executable(s))return
    testResults.value = { ...testResults.value, [s.id]: result }
    probeState.value = { ...probeState.value, [s.id]: result.ok ? 'online' : 'offline' }
    probeErrors.value = { ...probeErrors.value, [s.id]: result.ok ? '' : (result.error ?? '') }
  } catch (err) {
    if(current!==generation||!executable(s))return
    let message = t('settingsServers.errTestRetry')
    if (err instanceof HttpError) {
      message = err.apiError?.message ?? t('settingsServers.errTestStatus', { status: err.status })
    }
    testResults.value = {
      ...testResults.value,
      [s.id]: { ok: false, latencyMs: 0, output: '', error: message },
    }
    probeState.value = { ...probeState.value, [s.id]: 'offline' }
    probeErrors.value = { ...probeErrors.value, [s.id]: message }
  } finally {
    if (current===generation && testingId.value === s.id) testingId.value = null
  }
}

interface ManagerStatusTag {
  host: string
  leader: boolean
  reachable: boolean
  drain: boolean
}

function ipv4Number(host: string): number | null {
  const parts = host.split('.')
  if (parts.length !== 4) return null
  let value = 0
  for (const part of parts) {
    if (!/^\d{1,3}$/.test(part)) return null
    const n = Number(part)
    if (n > 255) return null
    value = value * 256 + n
  }
  return value
}

// manager 地址按 IP 数值排序(10.0.0.2 在 10.0.0.10 前),非 IPv4 回退字面排序。
function compareManagerHosts(a: string, b: string): number {
  const an = ipv4Number(a)
  const bn = ipv4Number(b)
  if (an !== null && bn !== null && an !== bn) return an < bn ? -1 : 1
  if (a !== b) return a < b ? -1 : 1
  return 0
}

// 解析服务器表缓存的 manager 状态:host:L|F:R|U,host:L|F:R|U
function managerInfos(raw: string | undefined): ManagerStatusTag[] {
  if (!raw) return []
  return raw
    .split(',')
    .map((entry) => entry.trim())
    .filter(Boolean)
    .map((entry) => {
      const parts = entry.split(':')
      let drain = false
      if (parts.length > 3 && parts[parts.length - 1] === 'D') {
        drain = true
        parts.pop()
      }
      const reach = parts.pop() ?? ''
      const leader = parts.pop() ?? ''
      const host = parts.join(':')
      return { host, leader: leader === 'L', reachable: reach === 'R', drain }
    })
    .filter((item) => item.host !== '')
    .sort((a, b) => compareManagerHosts(a.host, b.host))
}

function isCurrentManager(serverHost: string | undefined, managerHost: string): boolean {
  return (serverHost ?? '').trim().toLowerCase() === managerHost.trim().toLowerCase()
}

// 存在任意非 drain 状态的 Manager 时,允许“设为非服务部署节点”。
function hasDrainableManager(s: Server): boolean {
  return managerInfos(s.managers).some((m) => !m.drain)
}

async function handleDrainManagers(s: Server): Promise<void> {
  if (!permits('container.operate', s.id) || drainingManagersId.value === s.id || !hasDrainableManager(s)) return
  const current = generation
  drainingManagersId.value = s.id
  const nextErrors = { ...drainErrors.value }
  delete nextErrors[s.id]
  drainErrors.value = nextErrors
  try {
    const result = await drainStackApiManagers(s.id, requestOptions())
    if (current !== generation || !permits('container.operate', s.id)) return
    if (result.ok) {
      if (result.managers !== undefined) {
        servers.value = servers.value.map((item) =>
          item.id === s.id ? { ...item, managers: result.managers } : item,
        )
      }
    } else {
      drainErrors.value = { ...drainErrors.value, [s.id]: result.error || t('settingsServers.errDrainManagers') }
    }
  } catch (err) {
    if (current !== generation) return
    let message = t('settingsServers.errDrainManagers')
    if (err instanceof HttpError) {
      message = err.status === 0
        ? t('settingsServers.errConnRetry')
        : (err.apiError?.message ?? t('settingsServers.errDrainManagers'))
    }
    drainErrors.value = { ...drainErrors.value, [s.id]: message }
  } finally {
    if (current === generation && drainingManagersId.value === s.id) drainingManagersId.value = null
  }
}

// ─── test Docker Engine API (GET http://<host>:2375/version) ──────────────────

async function handleEngineApiTest(s: Server): Promise<void> {
  if (!permits('container.inspect', s.id) || testingEngineId.value === s.id) return
  const current = generation
  testingEngineId.value = s.id
  try {
    const result = await testServerStackApi(s.id, requestOptions())
    if (current !== generation || !permits('container.inspect', s.id)) return
    engineTestResults.value = { ...engineTestResults.value, [s.id]: result }
    if (result.ok && result.managers !== undefined) {
      servers.value = servers.value.map((item) =>
        item.id === s.id ? { ...item, managers: result.managers } : item,
      )
    }
  } catch (err) {
    if (current !== generation || !permits('container.inspect', s.id)) return
    let message = t('settingsServers.errEngineTestRetry')
    if (err instanceof HttpError) {
      message = err.status === 0
        ? t('settingsServers.errConnRetry')
        : (err.apiError?.message ?? t('settingsServers.errEngineTestStatus', { status: err.status }))
    }
    engineTestResults.value = {
      ...engineTestResults.value,
      [s.id]: { ok: false, latencyMs: 0, output: '', error: message },
    }
  } finally {
    if (current === generation && testingEngineId.value === s.id) testingEngineId.value = null
  }
}
</script>

<template>
  <div class="servers-root settings-page">
    <!-- ─── section header ──────────────────────────────────────────────────── -->
    <div class="section-head">
      <div class="section-head-text">
        <h2 class="section-title">{{ t('serverStatus.title') }}</h2>
        <p class="section-desc">
          {{ t('settingsServers.desc') }}
        </p>
      </div>
      <PermissionGate :query="createQuery"><button
        class="btn-primary"
        :disabled="loadState === 'loading' || !hasSSHCredentials"
        :title="!hasSSHCredentials ? t('settingsServers.addDisabledHint') : ''"
        @click="openAddModal"
      >
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" aria-hidden="true">
          <path d="M12 5v14M5 12h14" />
        </svg>
        {{ t('settingsServers.addServer') }}
      </button></PermissionGate>
    </div>

    <!-- ─── no-credential hint ────────────────────────────────────────────────── -->
    <div v-if="loadState === 'idle' && !hasSSHCredentials" class="banner banner--warn" role="status">
      <span>{{ t('settingsServers.noCredentialHint') }}</span>
    </div>

    <!-- ─── load error banner ─────────────────────────────────────────────────── -->
    <div v-if="loadState === 'error'" class="banner banner--error" role="alert">
      <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
        <circle cx="12" cy="12" r="9" /><path d="M12 8v4M12 16h.01" />
      </svg>
      <span>{{ loadError }}</span>
      <button class="banner-retry" @click="loadServers">↻ {{ t('settingsServers.retry') }}</button>
    </div>

    <!-- ─── servers panel ─────────────────────────────────────────────────────── -->
    <div class="panel" :class="{ 'panel--loading': loadState === 'loading' }">
      <div class="panel-head">
        <span>{{ t('settingsServers.registeredServers') }}</span>
        <span class="panel-meta" v-if="loadState === 'idle'">{{ t('settingsServers.serverCount', { n: visibleServers.length }) }}</span>
      </div>

      <template v-if="loadState === 'loading'">
        <div class="skel-row" v-for="i in 3" :key="i" aria-hidden="true">
          <div class="skel-bar" />
        </div>
      </template>

      <template v-else-if="loadState === 'idle' && servers.length === 0">
        <div class="empty-row" role="status">{{ t('settingsServers.emptyList') }}</div>
      </template>

      <ul v-else class="server-list">
        <PermissionGate v-for="s in orderedServers" :key="permissions.activeTeam+'/'+s.id" :query="{action:'server.inspect',resourceId:s.id}"><li class="server-row">
          <div class="server-main">
            <div class="server-name-line">
              <div class="server-name">{{ s.name }}</div>
              <span
                class="type-badge"
                :class="'type-badge--' + normalizeServerType(s.type)"
                :title="serverTypeLabel(s.type)"
              >
                <NIcon :size="15" class="type-badge__icon" aria-hidden="true">
                  <BrandDocker v-if="normalizeServerType(s.type) === 'container'" />
                  <Stack2 v-else-if="normalizeServerType(s.type) === 'stack'" />
                  <ServerIcon v-else />
                </NIcon>
                {{ serverTypeLabel(s.type) }}
              </span>
              <span
                v-if="probeState[s.id]"
                class="reach-badge"
                :class="probeState[s.id] === 'online' ? 'reach-badge--ok' : 'reach-badge--down'"
                role="status"
                :title="probeErrors[s.id] || undefined"
              >
                <span class="reach-badge__dot" aria-hidden="true" />
                {{ probeState[s.id] === 'online' ? t('opsServer.metrics.reachable') : t('opsServer.metrics.unreachable') }}
              </span>
            </div>
            <div class="server-addr">
              <span class="mono">{{ s.user }}@{{ s.host }}:{{ s.port }}</span>
              <span class="cred-tag">🔑 {{ credentialLabel(s.credentialId) }}</span>
              <span v-if="managerInfos(s.managers).length" class="manager-list">
                <template v-for="(m, idx) in managerInfos(s.managers)" :key="m.host">
                  <span v-if="idx > 0" class="manager-sep">,</span>
                  <span class="manager-item">
                    <span class="mono manager-host">{{ m.host }}</span>
                    <span v-if="m.leader" class="manager-tag manager-tag--leader">{{ t('settingsServers.managerLeader') }}</span>
                    <span class="manager-tag" :class="m.reachable ? 'manager-tag--reachable' : 'manager-tag--unreachable'">
                      {{ m.reachable ? t('settingsServers.managerReachable') : t('settingsServers.managerUnreachable') }}
                    </span>
                    <span v-if="m.drain" class="manager-tag manager-tag--drain">{{ t('settingsServers.managerDrain') }}</span>
                    <span v-if="isCurrentManager(s.host, m.host)" class="manager-tag manager-tag--current">{{ t('settingsServers.currentNode') }}</span>
                  </span>
                </template>
              </span>
            </div>
            <!-- test result -->
            <div
              v-if="testResults[s.id] && executable(s)"
              class="test-result"
              :class="testResults[s.id].ok ? 'test-result--ok' : 'test-result--fail'"
              role="status"
            >
              <template v-if="testResults[s.id].ok">
                ✓ {{ t('settingsServers.testOk', { ms: testResults[s.id].latencyMs }) }}
                <span class="mono uname">{{ testResults[s.id].output }}</span>
              </template>
              <template v-else>
                ✕ {{ testResults[s.id].error }}
              </template>
            </div>
            <!-- Docker Engine API test result -->
            <div v-if="drainErrors[s.id]" class="test-result test-result--fail" role="status">✕ {{ drainErrors[s.id] }}</div>
            <div
              v-if="engineTestResults[s.id] && permits('container.inspect', s.id)"
              class="test-result engine-api-result"
              :class="engineTestResults[s.id].ok ? 'test-result--ok' : 'test-result--fail'"
              role="status"
            >
              <template v-if="engineTestResults[s.id].ok">
                ✓ {{ t('settingsServers.engineApiTestOk', { ms: engineTestResults[s.id].latencyMs }) }}
                <span class="mono uname">{{ engineTestResults[s.id].output }}</span>
              </template>
              <template v-else>
                ✕ {{ engineTestResults[s.id].error }}
              </template>
            </div>
          </div>
          <div class="server-actions">
            <PermissionGate :query="executionQueries(s)"><button class="btn-ghost" :disabled="testingId === s.id" @click="handleTest(s)">
              {{ testingId === s.id ? t('settingsServers.testing') : t('settingsServers.testConnection') }}
            </button></PermissionGate>
            <template v-if="normalizeServerType(s.type) === 'stack'">
              <PermissionGate :query="{action:'container.inspect',resourceId:s.id}"><button class="btn-ghost" :disabled="testingEngineId === s.id" @click="handleEngineApiTest(s)">
                {{ testingEngineId === s.id ? t('settingsServers.testingEngineApi') : t('settingsServers.testEngineApi') }}
              </button></PermissionGate>
              <PermissionGate :query="{action:'container.operate',resourceId:s.id}"><button
                class="btn-ghost drain-managers-btn"
                :disabled="!hasDrainableManager(s) || drainingManagersId === s.id"
                data-action="drain-managers"
                @click="handleDrainManagers(s)"
              >
                {{ drainingManagersId === s.id ? t('settingsServers.drainingManagers') : t('settingsServers.setNonDeployNode') }}
              </button></PermissionGate>
            </template>
            <PermissionGate :query="{action:'server.edit',resourceId:s.id}"><button class="btn-ghost" @click="openEditModal(s)">{{ t('settingsServers.edit') }}</button></PermissionGate>
            <PermissionGate :query="{action:'server.delete',resourceId:s.id}"><button class="btn-ghost btn-danger" @click="openDeleteModal(s)">{{ t('settingsServers.delete') }}</button></PermissionGate>
          </div>
        </li></PermissionGate>
      </ul>
    </div>

    <Teleport to="body">
    <!-- ─── add / edit modal ──────────────────────────────────────────────────── -->
    <div v-if="modalOpen && (modalMode==='add'?permissions.allowed(permissions.activeTeam,createQuery):permits('server.edit',editingId??''))" class="modal-backdrop settings-dialog">
      <div class="modal modal--server-form" role="dialog" aria-modal="true" aria-labelledby="server-modal-title">
        <h3 id="server-modal-title" class="modal-title">
          {{ modalMode === 'add' ? t('settingsServers.addServer') : t('settingsServers.editServer') }}
        </h3>

        <div v-if="formBanner" class="banner banner--error" role="alert">{{ formBanner }}</div>

        <form @submit.prevent="handleFormSubmit">
          <div class="field type-field">
            <span id="server-type-label" class="field-label">{{ t('settingsServers.fieldType') }}</span>
            <div class="type-options" role="radiogroup" aria-labelledby="server-type-label">
              <label
                v-for="opt in serverTypeOptions"
                :key="opt.value"
                class="type-option"
                :class="{ 'type-option--active': form.type === opt.value }"
              >
                <input
                  v-model="form.type"
                  class="type-option__input"
                  type="radio"
                  name="server-type"
                  :value="opt.value"
                  @change="onServerTypeChange"
                />
                <NIcon :size="15" class="type-option__icon" aria-hidden="true">
                  <component :is="opt.icon" />
                </NIcon>
                <span>{{ t(opt.labelKey) }}</span>
              </label>
            </div>
          </div>

          <label class="field">
            <span class="field-label">{{ t('settingsServers.fieldName') }}</span>
            <input v-model="form.name" class="field-input" type="text" placeholder="web-prod-1" autocomplete="off" />
            <span v-if="formErrors.name" class="field-error">{{ formErrors.name }}</span>
          </label>

          <div class="field-row">
            <label class="field field-grow">
              <span class="field-label">{{ t('settingsServers.fieldHost') }}</span>
              <input v-model="form.host" class="field-input" type="text" placeholder="10.0.0.5" autocomplete="off" />
              <span v-if="formErrors.host" class="field-error">{{ formErrors.host }}</span>
            </label>
            <label class="field field-port">
              <span class="field-label">{{ t('settingsServers.fieldPort') }}</span>
              <input v-model.number="form.port" class="field-input" type="number" min="1" max="65535" />
              <span v-if="formErrors.port" class="field-error">{{ formErrors.port }}</span>
            </label>
          </div>

          <div v-if="showPrimaryHostOptions" class="field primary-host-field">
            <span id="server-primary-host-label" class="field-label">{{ t('settingsServers.fieldPrimaryHost') }}</span>
            <div class="primary-host-options" role="radiogroup" aria-labelledby="server-primary-host-label">
              <label
                v-for="host in parsedHosts"
                :key="host"
                class="primary-host-option"
                :class="{ 'primary-host-option--active': form.primaryHost === host }"
              >
                <input
                  v-model="form.primaryHost"
                  type="radio"
                  name="server-primary-host"
                  :value="host"
                  @change="formErrors.primaryHost = ''"
                />
                <span class="mono">{{ host }}</span>
              </label>
            </div>
            <span v-if="formErrors.primaryHost" class="field-error">{{ formErrors.primaryHost }}</span>
          </div>

          <label class="field">
            <span class="field-label">{{ t('settingsServers.fieldUser') }}</span>
            <input v-model="form.user" class="field-input" type="text" placeholder="deploy" autocomplete="off" />
            <span v-if="formErrors.user" class="field-error">{{ formErrors.user }}</span>
          </label>

          <label class="field">
            <span class="field-label">{{ t('settingsServers.fieldCredential') }}</span>
            <AppSelect v-model="form.credentialId" :options="credentialOptions" :placeholder="t('settingsServers.selectCredential')" portal />
            <span v-if="formErrors.credentialId" class="field-error">{{ formErrors.credentialId }}</span>
          </label>

          <label class="field">
            <span class="field-label">{{ t('settingsServers.fieldAppUser') }}</span>
            <input v-model="form.appUser" class="field-input" type="text" placeholder="deploy" autocomplete="off" />
            <span v-if="formErrors.appUser" class="field-error">{{ formErrors.appUser }}</span>
          </label>

          <label v-if="form.type === 'stack'" class="field-check show-in-stack-api">
            <input v-model="form.showInStackApi" type="checkbox" />
            <span>{{ t('settingsServers.fieldShowInStackApi') }}</span>
          </label>

          <div class="modal-actions">
            <button type="button" class="btn-ghost" :disabled="formSubmitting" @click="closeModal">{{ t('settingsServers.cancel') }}</button>
            <PermissionGate :query="saveQueries"><button type="submit" class="btn-primary" :disabled="formSubmitting">
              {{ formSubmitting ? t('settingsServers.saving') : t('settingsServers.save') }}
            </button></PermissionGate>
          </div>
        </form>
        <ServerExecutionAssignment v-if="editingId" :server-id="editingId" />
      </div>
    </div>

    <!-- ─── delete confirm modal ──────────────────────────────────────────────── -->
    <div v-if="deleteModalOpen && deletingServer && permits('server.delete',deletingServer.id)" class="modal-backdrop settings-dialog">
      <div class="modal" role="dialog" aria-modal="true" aria-labelledby="server-del-title">
        <h3 id="server-del-title" class="modal-title">{{ t('settingsServers.deleteServer') }}</h3>
        <div v-if="deleteBanner" class="banner banner--error" role="alert">{{ deleteBanner }}</div>
        <p class="modal-text">
          <i18n-t keypath="settingsServers.deleteConfirm" tag="span">
            <template #name><strong>{{ deletingServer?.name }}</strong></template>
          </i18n-t>
        </p>
        <div class="modal-actions">
          <button type="button" class="btn-ghost" :disabled="deleteSubmitting" @click="closeDeleteModal">{{ t('settingsServers.cancel') }}</button>
          <PermissionGate :query="{action:'server.delete',resourceId:deletingServer?.id??''}"><button type="button" class="btn-primary btn-danger" :disabled="deleteSubmitting" @click="confirmDelete">
            {{ deleteSubmitting ? t('settingsServers.deleting') : t('settingsServers.confirmDelete') }}
          </button></PermissionGate>
        </div>
      </div>
    </div>
    </Teleport>
  </div>
</template>

<style scoped>
.servers-root {
  display: flex;
  flex-direction: column;
  gap: var(--settings-page-gap);
}

.section-head {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 24px;
}

.section-title {
  font-size: var(--settings-title-size);
  font-weight: 600;
  color: var(--color-text);
}

.section-desc {
  font-size: var(--settings-text-size);
  color: var(--color-faint);
  margin-top: 6px;
  max-width: 60ch;
  line-height: 1.55;
}

.btn-primary {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 8px 14px;
  font-size: var(--settings-label-size);
  font-weight: 600;
  color: #fff;
  background: var(--color-primary);
  border: none;
  border-radius: var(--radius-md);
  cursor: pointer;
  white-space: nowrap;
  transition: filter var(--duration-fast);

  min-height: var(--settings-action-height);
}
.btn-primary:hover:not(:disabled) {
  filter: brightness(1.08);
}
.btn-primary:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.btn-ghost {
  padding: 6px 12px;
  font-size: var(--settings-label-size);
  font-weight: 500;
  color: var(--color-dim);
  background: transparent;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition:
    color var(--duration-fast),
    border-color var(--duration-fast),
    background var(--duration-fast);

  min-height: var(--settings-action-height);
  display: inline-flex;
  align-items: center;
  justify-content: center;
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
}
.btn-danger:hover:not(:disabled) {
  border-color: var(--color-danger, #d4503e);
  color: var(--color-danger, #d4503e);
}
.btn-primary.btn-danger {
  color: #fff;
  background: var(--color-danger, #d4503e);
}

.banner {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 14px;
  font-size: var(--text-label);
  border-radius: var(--radius-md);
}
.banner--error {
  color: var(--color-danger, #d4503e);
  background: color-mix(in oklch, var(--color-danger, #d4503e) 10%, transparent);
}
.banner--warn {
  color: var(--color-warn, #b88600);
  background: color-mix(in oklch, var(--color-warn, #b88600) 12%, transparent);
}
.banner-retry {
  margin-left: auto;
  background: none;
  border: none;
  color: inherit;
  font-weight: 600;
  cursor: pointer;
}

.panel {
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  overflow: hidden;
}
.panel--loading {
  opacity: 0.7;
}
.panel-head {
  display: flex;
  align-items: center;
  justify-content: flex-start;
  gap: 14px;
  min-height: 56px;
  box-sizing: border-box;
  padding: 16px 24px;
  font-size: var(--text-label);
  font-weight: 600;
  color: var(--color-dim);
  border-bottom: 1px solid var(--color-border);
}
.panel-meta {
  color: var(--color-faint);
  font-weight: 500;
}

.skel-row {
  padding: 16px 18px;
}
.skel-bar {
  height: 16px;
  border-radius: 4px;
  background: linear-gradient(90deg, var(--color-border) 25%, transparent 50%, var(--color-border) 75%);
  background-size: 200% 100%;
  animation: skel 1.4s ease-in-out infinite;
}
@keyframes skel {
  0% {
    background-position: 200% 0;
  }
  100% {
    background-position: -200% 0;
  }
}

.empty-row {
  padding: var(--settings-empty-padding);
  text-align: center;
  font-size: var(--text-label);
  color: var(--color-faint);
}

.server-list {
  list-style: none;
}
.server-row {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 16px;
  padding: 16px 18px;
  border-bottom: 1px solid var(--color-border);

  flex-wrap: wrap;
}
.server-row:last-child {
  border-bottom: none;
}
.server-main {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}
.server-name-line {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.server-name {
  font-size: var(--text-body);
  font-weight: 600;
  color: var(--color-text);
}
/* Type badge — same pill geometry/typography as the container page Docker badge. */
.type-badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
  font-size: var(--text-label);
  font-weight: 700;
  padding: 4px 11px 4px 9px;
  border-radius: 999px;
  border: 1px solid var(--color-border-strong);
  color: var(--color-dim);
  white-space: nowrap;
}
.type-badge__icon {
  display: inline-flex;
}
.type-badge--vm {
  color: var(--color-primary);
  background: var(--color-primary-soft);
  border-color: color-mix(in oklch, var(--color-primary) 35%, transparent);
}
.type-badge--container,
.type-badge--stack {
  color: var(--color-green);
  background: var(--color-green-soft);
  border-color: var(--color-green-line);
}
/* reachability badge — same semantics/style as the former server status overview */
.reach-badge {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
  font-size: var(--text-label);
  font-weight: 600;
  line-height: 1;
  padding: 3px 9px 3px 8px;
  border-radius: var(--rounded-md);
}
.reach-badge__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--rounded-full);
  flex-shrink: 0;
}
.reach-badge--ok {
  color: var(--color-green);
  background: var(--color-green-soft);
}
.reach-badge--ok .reach-badge__dot {
  background: var(--color-green);
}
.reach-badge--down {
  color: var(--color-red);
  background: var(--color-red-soft);
  border: 1px solid var(--color-red-line);
}
.reach-badge--down .reach-badge__dot {
  background: var(--color-red);
}
.server-addr {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  font-size: var(--text-label);
  color: var(--color-faint);
}
.mono {
  font-family: var(--font-mono, ui-monospace, monospace);
}
.cred-tag {
  color: var(--color-dim);
}
.manager-list {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.manager-sep {
  color: var(--color-faint);
}
.manager-item {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.manager-host {
  color: var(--color-dim);
}
.manager-tag {
  display: inline-flex;
  align-items: center;
  padding: 1px 7px;
  font-size: var(--text-micro);
  font-weight: 600;
  line-height: 1.5;
  border: 1px solid var(--color-border);
  border-radius: 999px;
  white-space: nowrap;
}
.manager-tag--leader {
  color: #b45309;
  background: color-mix(in oklch, #f59e0b 14%, transparent);
  border-color: color-mix(in oklch, #f59e0b 36%, transparent);
}
.manager-tag--reachable {
  color: var(--color-success, #16a34a);
  background: var(--color-green-soft, color-mix(in oklch, #16a34a 12%, transparent));
  border-color: var(--color-green-line, color-mix(in oklch, #16a34a 32%, transparent));
}
.manager-tag--unreachable {
  color: var(--color-danger, #d4503e);
  background: var(--color-red-soft, transparent);
  border-color: color-mix(in oklch, #d4503e 32%, transparent);
}
.manager-tag--drain {
  color: #7c3aed;
  background: color-mix(in oklch, #a78bfa 16%, transparent);
  border-color: color-mix(in oklch, #a78bfa 40%, transparent);
}
.manager-tag--current {
  color: var(--color-primary);
  background: var(--color-primary-soft);
  border-color: var(--color-primary);
}
.test-result {
  margin-top: 6px;
  font-size: var(--text-label);
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: baseline;
}
.test-result--ok {
  color: var(--color-success, #2e8b57);
}
.test-result--fail {
  color: var(--color-danger, #d4503e);
}
.uname {
  color: var(--color-faint);
  font-size: 0.85em;
  word-break: break-all;
}
.server-actions {
  display: flex;
  gap: 8px;
  flex-shrink: 1;

  flex-wrap: wrap;
  justify-content: flex-end;
}

/* modal */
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
  max-width: min(704px, 94vw);
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg);
  padding: 28px 28px 26px;
  display: flex;
  flex-direction: column;
  gap: 20px;
  box-shadow: var(--shadow-lg, 0 24px 60px rgba(0, 0, 0, 0.24));
}
.modal--wide {
  max-width: min(1536px, 96vw);
}
.modal--server-form {
  max-width: min(1056px, 95vw);
}
.logs-modal-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.logs-modal-sub {
  font-size: 0.78rem;
  color: var(--color-dim);
  margin-top: -8px;
}
.modal-title {
  font-size: var(--settings-dialog-title-size);
  font-weight: 600;
  color: var(--color-text);
}
.modal-text {
  font-size: var(--settings-text-size);
  color: var(--color-dim);
  line-height: 1.5;
}
.field-check {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: var(--text-label);
  color: var(--color-text);
  cursor: pointer;
}
.field-check input[type='checkbox'] {
  accent-color: var(--color-primary);
  cursor: pointer;
}
.modal-actions {
  display: flex;
  justify-content: flex-end;
  gap: 12px;
  margin-top: 12px;
}

.field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-bottom: 16px;
}
.type-field {
  min-inline-size: 0;
}
.type-options {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.type-option {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 34px;
  padding: 5px 10px;
  font-size: var(--settings-label-size);
  color: var(--color-dim);
  background: var(--color-inset);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  cursor: pointer;
  transition:
    color var(--duration-fast),
    border-color var(--duration-fast),
    background var(--duration-fast);
}
.type-option:hover {
  color: var(--color-text);
  border-color: var(--color-border-strong);
}
.type-option--active {
  color: var(--color-text);
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
}
.type-option__input {
  width: 14px;
  height: 14px;
  margin: 0;
  accent-color: var(--color-primary);
}
.type-option__icon {
  display: inline-flex;
}
.primary-host-options {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.primary-host-option {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-height: 30px;
  padding: 4px 10px;
  font-size: var(--settings-label-size);
  color: var(--color-dim);
  background: var(--color-inset);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  cursor: pointer;
  transition:
    color var(--duration-fast),
    border-color var(--duration-fast),
    background var(--duration-fast);
}
.primary-host-option:hover {
  color: var(--color-text);
  border-color: var(--color-border-strong);
}
.primary-host-option--active {
  color: var(--color-text);
  border-color: var(--color-primary);
  background: var(--color-primary-soft);
}
.primary-host-option input {
  width: 14px;
  height: 14px;
  margin: 0;
  accent-color: var(--color-primary);
}

@media (max-width: 480px) {
  .modal-backdrop {
    padding: 14px;
  }
  .modal {
    padding: 20px 18px;
  }
}
.field-row {
  display: flex;
  gap: 12px;
}
.field-grow {
  flex: 1;
}
.field-port {
  width: 96px;
}
.field-label {
  font-size: var(--settings-label-size);
  font-weight: 500;
  color: var(--color-dim);
}
.field-input {
  padding: 8px 12px;
  font-size: var(--settings-text-size);
  color: var(--color-text);
  background: var(--color-bg, var(--color-surface));
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  transition: border-color var(--duration-fast);

  min-height: var(--settings-control-height);
}
.field-input:focus {
  outline: none;
  border-color: var(--color-primary);
}
.field-error {
  font-size: var(--settings-help-size);
  color: var(--color-danger, #d4503e);
}
</style>
