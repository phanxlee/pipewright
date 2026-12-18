<script lang="ts">
import type { Server } from '../api/servers'
import type { ServerStackServices } from '../api/containers'

interface StacksSnapshot {
  identity: string
  nodes: Server[]
  results: Record<string, ServerStackServices>
  errors: Record<string, string>
}

// 保留最近一次 Stack 页结果(仅内存):重新进入页面先展示旧数据,同时后台刷新。
// 登录身份或团队变化时会被立即清空,不跨身份复用。
let stacksSnapshot: StacksSnapshot | null = null

function getStacksSnapshot(): StacksSnapshot | null {
  return stacksSnapshot
}
</script>

<script setup lang="ts">
/*
  Stacks.vue — Stack 节点服务总览。只展示属性为 stack 的服务器;页面加载时为每台节点
  执行一次只读 `docker service ls`(不轮询),手动「刷新」可重新获取。
  每台节点独立回显;重新进入页面时先展示上次结果再后台刷新。
*/
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { usePermissionStore } from '../stores/permissions'
import { useSessionStore } from '../stores/session'
import { listServers } from '../api/servers'
import { getServerStackServices } from '../api/containers'
import type { PermissionQuery } from '../api/access'
import { HttpError } from '../api/http'
import PermissionGate from '../components/PermissionGate.vue'
import AppButton from '../components/ui/AppButton.vue'
import EmptyState from '../components/ui/EmptyState.vue'
import ErrorState from '../components/ui/ErrorState.vue'
import SkeletonBlock from '../components/ui/SkeletonBlock.vue'
import { NIcon } from 'naive-ui'
import { Stack2 } from '@vicons/tabler'

const { t } = useI18n()
const router = useRouter()
const permissions = usePermissionStore()
const session = useSessionStore()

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
const savedSnapshot = getStacksSnapshot()
const restorable: StacksSnapshot | null =
  canCache() && savedSnapshot?.identity === initialIdentity ? savedSnapshot : null
if (savedSnapshot && (!canCache() || savedSnapshot.identity !== initialIdentity)) stacksSnapshot = null
const hasSession = !!session.user && !session.isNetworkError
const loadState = ref<LoadState>(restorable && restorable.nodes.length > 0 ? 'idle' : hasSession ? 'loading' : 'idle')
const loadError = ref('')
const refreshing = ref(false)
const nodes = ref<Server[]>(restorable?.nodes ?? [])
const results = ref<Record<string, ServerStackServices>>(restorable?.results ?? {})
const errors = ref<Record<string, string>>(restorable?.errors ?? {})

function persistSnapshot(identity: string): void {
  if (!canCache() || cacheIdentity() !== identity) return
  stacksSnapshot = {
    identity,
    nodes: nodes.value,
    results: results.value,
    errors: errors.value,
  }
}

const totalServices = computed(() =>
  Object.values(results.value).reduce((n, r) => n + r.services.length, 0),
)

function serverHost(s: Server): string {
  return `${s.user}@${s.host}:${s.port}`
}

function nodeServices(id: string): ServerStackServices['services'] {
  return results.value[id]?.services ?? []
}

function nodeUnavailable(id: string): boolean {
  const r = results.value[id]
  return !!r && (!r.reachable || !!r.error)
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
  const route = router.resolve({ name: 'server-terminal', params: { id: s.id }, query: { from: 'stacks' } })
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

async function load(): Promise<void> {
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
    nodes.value = stackNodes
    results.value = retained
    errors.value = {}
    loadState.value = 'idle'
    refreshing.value = stackNodes.length > 0
    persistSnapshot(cacheKey)
    // 每台节点各自回显:先返回的节点立即展示,不等待其它节点或最慢超时。
    await Promise.all(
      stackNodes.map(async (node) => {
        try {
          const value = await getServerStackServices(node.id, opts)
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
      }),
    )
  } catch (err) {
    if (current !== requestSequence || identity !== generation) return
    nodes.value = []
    results.value = {}
    errors.value = {}
    stacksSnapshot = null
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
    stacksSnapshot = null
    nodes.value = []
    results.value = {}
    errors.value = {}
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
  controller.abort()
  generation++
  requestSequence++
})
</script>

<template>
  <div class="stacks-view">
    <header class="view-header">
      <div class="view-header__text">
        <h1 class="view-title">{{ t('stacks.title') }}</h1>
        <p class="view-sub">
          {{ t('stacks.subtitle') }}
          <span v-if="nodes.length > 0" class="view-sub__count">
            {{ t('stacks.countSummary', { servers: nodes.length, services: totalServices }) }}
          </span>
        </p>
      </div>
      <div class="header-actions">
        <AppButton variant="default" :loading="loadState === 'loading' && nodes.length === 0" @click="load">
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
      @retry="load"
    />

    <EmptyState
      v-else-if="nodes.length === 0"
      :title="t('stacks.emptyTitle')"
      :description="t('stacks.emptyDesc')"
    />

    <section v-else class="stack-cards" :aria-busy="refreshing || undefined">
      <article v-for="node in nodes" :key="permissions.activeTeam + ':' + node.id" class="stack-card">
        <header class="stack-card__head">
          <div class="stack-card__id">
            <h2 class="stack-card__name">{{ node.name }}</h2>
            <span class="stack-card__host mono">{{ serverHost(node) }}</span>
          </div>
          <div class="stack-card__meta">
            <span class="stack-badge">
              <NIcon :size="15" class="stack-badge__icon" aria-hidden="true"><Stack2 /></NIcon>
              {{ t('stacks.nodeServices') }}
            </span>
            <span v-if="results[node.id]" class="stack-card__count mono">
              {{ t('stacks.serviceCount', { n: nodeServices(node.id).length }) }}
            </span>
            <PermissionGate :query="terminalQueries(node)">
              <AppButton variant="default" @click="openTerminal(node)">
                {{ t('stacks.terminal') }}
              </AppButton>
            </PermissionGate>
          </div>
        </header>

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
                <th>{{ t('stacks.colId') }}</th>
                <th>{{ t('stacks.colName') }}</th>
                <th>{{ t('stacks.colMode') }}</th>
                <th>{{ t('stacks.colReplicas') }}</th>
                <th>{{ t('stacks.colImage') }}</th>
                <th>{{ t('stacks.colPorts') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="svc in nodeServices(node.id)" :key="svc.id || svc.name">
                <td class="mono">{{ svc.id }}</td>
                <td class="mono stack-table__name">{{ svc.name }}</td>
                <td>{{ svc.mode }}</td>
                <td class="mono">{{ svc.replicas }}</td>
                <td class="mono stack-table__image" :title="svc.image">{{ svc.image }}</td>
                <td class="mono">{{ svc.ports || t('stacks.emptyPorts') }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </article>
    </section>
  </div>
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
.stack-card__count {
  font-size: var(--text-micro);
  color: var(--color-dim);
  font-variant-numeric: tabular-nums;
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
.stack-table tbody tr:last-child td {
  border-bottom: none;
}
.stack-table tbody tr:hover td {
  background: var(--color-card-2);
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
</style>
