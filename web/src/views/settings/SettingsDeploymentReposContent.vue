<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useSessionStore } from '../../stores/session'
import { usePermissionStore } from '../../stores/permissions'
import { useToast } from '../../composables/useToast'
import { HttpError, type HttpOptions } from '../../api/http'
import { listCredentials, type Credential } from '../../api/credentials'
import { testClone } from '../../api/projects'
import CredentialSelect from '../../components/projects/CredentialSelect.vue'
import SkeletonBlock from '../../components/ui/SkeletonBlock.vue'
import {
  createDeploymentRepository,
  deleteDeploymentRepository,
  listDeploymentRepositories,
  updateDeploymentRepository,
  type DeploymentRepository,
  type DeploymentRepositoryInput,
} from '../../api/deploymentRepos'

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

const items = ref<DeploymentRepository[]>([])
const credentials = ref<Credential[]>([])
const loadState = ref<'loading' | 'idle' | 'error'>('loading')
const loadError = ref('')

function errorDetail(err: unknown, fallback: string): string {
  if (err instanceof HttpError) {
    if (err.status === 0) return t('deploymentRepos.errNetwork')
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
    const [list, creds] = await Promise.all([listDeploymentRepositories(opts), listCredentials(opts).catch(() => [])])
    if (current !== requestSequence || identity !== generation) return
    items.value = list
    credentials.value = creds
    loadState.value = 'idle'
  } catch (err) {
    if (current !== requestSequence || identity !== generation) return
    loadState.value = 'error'
    loadError.value = errorDetail(err, t('deploymentRepos.errLoad'))
  }
}

watch(
  [() => session.user, () => session.isNetworkError, () => permissions.activeTeam],
  () => {
    controller.abort()
    controller = new AbortController()
    generation++
    requestSequence++
    items.value = []
    credentials.value = []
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

const gitCredentials = computed(() =>
  credentials.value.filter((c) => c.type === 'git_token' || c.type === 'git_http' || c.type === 'ssh_key' || c.type === 'ssh_password'),
)

const modalOpen = ref(false)
const modalMode = ref<'add' | 'edit'>('add')
const editingId = ref('')
const saving = ref(false)
const formBanner = ref('')
const testing = ref(false)
const testOk = ref(false)
const testError = ref('')
const form = ref({
  name: '',
  repoUrl: '',
  credentialId: '',
  appUser: '',
  defaultBranch: '',
  insecureSkipTls: false,
})
const formErrors = ref({ name: '', repoUrl: '', credentialId: '', appUser: '' })

function clearErrors(): void {
  formErrors.value = { name: '', repoUrl: '', credentialId: '', appUser: '' }
}

function openAddModal(): void {
  modalMode.value = 'add'
  editingId.value = ''
  form.value = { name: '', repoUrl: '', credentialId: '', appUser: '', defaultBranch: '', insecureSkipTls: false }
  clearErrors()
  formBanner.value = ''
  testOk.value = false
  testError.value = ''
  modalOpen.value = true
}

function openEditModal(item: DeploymentRepository): void {
  modalMode.value = 'edit'
  editingId.value = item.id
  form.value = {
    name: item.name,
    repoUrl: item.repoUrl,
    credentialId: item.credentialId,
    appUser: item.appUser,
    defaultBranch: item.defaultBranch || '',
    insecureSkipTls: item.insecureSkipTls === true,
  }
  clearErrors()
  formBanner.value = ''
  testOk.value = false
  testError.value = ''
  modalOpen.value = true
}

function closeModal(): void {
  if (saving.value) return
  modalOpen.value = false
}

function validateForm(): boolean {
  clearErrors()
  let ok = true
  if (!form.value.name.trim()) {
    formErrors.value.name = t('deploymentRepos.errNameRequired')
    ok = false
  }
  if (!form.value.repoUrl.trim()) {
    formErrors.value.repoUrl = t('deploymentRepos.errRepoRequired')
    ok = false
  }
  if (!form.value.credentialId) {
    formErrors.value.credentialId = t('deploymentRepos.errCredentialRequired')
    ok = false
  }
  if (!/^[A-Za-z_][A-Za-z0-9_-]{0,63}$/.test(form.value.appUser.trim())) {
    formErrors.value.appUser = t('deploymentRepos.errAppUserInvalid')
    ok = false
  }
  return ok
}

async function handleTestClone(): Promise<void> {
  if (!form.value.repoUrl.trim() || !form.value.credentialId || testing.value) return
  const identity = generation
  testing.value = true
  testOk.value = false
  testError.value = ''
  const payload = {
    repoUrl: form.value.repoUrl.trim(),
    credentialId: form.value.credentialId,
    insecureSkipTls: form.value.insecureSkipTls,
  }
  console.log('[test-connection] start', payload)
  try {
    const result = await testClone(payload, requestOptions())
    console.log('[test-connection] success', { ...payload, defaultBranch: result.defaultBranch })
    if (identity !== generation) return
    testOk.value = true
    if (!form.value.defaultBranch.trim() && result.defaultBranch) {
      form.value.defaultBranch = result.defaultBranch
    }
  } catch (err) {
    const errorDetailText = errorDetail(err, t('deploymentRepos.testFailed'))
    console.log('[test-connection] failed', {
      ...payload,
      status: err instanceof HttpError ? err.status : undefined,
      code: err instanceof HttpError ? err.apiError?.code : undefined,
      error: errorDetailText,
    }, err)
    if (identity !== generation) return
    testError.value = errorDetailText
  } finally {
    if (identity === generation) testing.value = false
  }
}

async function handleSubmit(): Promise<void> {
  if (saving.value || !validateForm()) return
  saving.value = true
  formBanner.value = ''
  const identity = generation
  const input: DeploymentRepositoryInput = {
    name: form.value.name.trim(),
    repoUrl: form.value.repoUrl.trim(),
    credentialId: form.value.credentialId,
    appUser: form.value.appUser.trim(),
    insecureSkipTls: form.value.insecureSkipTls,
  }
  if (form.value.defaultBranch.trim()) input.defaultBranch = form.value.defaultBranch.trim()
  try {
    if (modalMode.value === 'add') {
      const created = await createDeploymentRepository(input, requestOptions())
      if (identity !== generation) return
      items.value = [...items.value, created].sort((a, b) => a.name.localeCompare(b.name))
      toast.success(t('deploymentRepos.created'), { detail: created.name })
    } else {
      const updated = await updateDeploymentRepository(editingId.value, input, requestOptions())
      if (identity !== generation) return
      items.value = items.value.map((item) => (item.id === updated.id ? updated : item))
      toast.success(t('deploymentRepos.saved'), { detail: updated.name })
    }
    modalOpen.value = false
  } catch (err) {
    if (identity !== generation) return
    formBanner.value = errorDetail(err, t('deploymentRepos.errSave'))
  } finally {
    if (identity === generation) saving.value = false
  }
}

const deleteOpen = ref(false)
const deleteTarget = ref<DeploymentRepository | null>(null)
const deleting = ref(false)
const deleteBanner = ref('')

function openDelete(item: DeploymentRepository): void {
  deleteTarget.value = item
  deleteBanner.value = ''
  deleteOpen.value = true
}

function closeDelete(): void {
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
    await deleteDeploymentRepository(target.id, requestOptions())
    if (identity !== generation) return
    items.value = items.value.filter((item) => item.id !== target.id)
    deleteOpen.value = false
    deleteTarget.value = null
  } catch (err) {
    if (identity !== generation) return
    deleteBanner.value = errorDetail(err, t('deploymentRepos.errDelete'))
  } finally {
    if (identity === generation) deleting.value = false
  }
}
</script>

<template>
  <div class="deployment-repos-view">
    <header class="view-head">
      <div>
        <h1 class="view-title">{{ t('deploymentRepos.title') }}</h1>
        <p class="view-desc">{{ t('deploymentRepos.desc') }}</p>
      </div>
      <button type="button" class="btn-primary" @click="openAddModal">
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" aria-hidden="true">
          <path d="M12 5v14M5 12h14" />
        </svg>
        {{ t('deploymentRepos.newRepo') }}
      </button>
    </header>

    <div v-if="loadState === 'error'" class="banner banner--error" role="alert">
      <span>{{ loadError }}</span>
      <button type="button" class="btn-link" @click="load">{{ t('deploymentRepos.retry') }}</button>
    </div>

    <template v-if="loadState === 'loading'">
      <div class="repo-grid" aria-busy="true">
        <div v-for="i in 3" :key="i" class="repo-card repo-card--skeleton" aria-hidden="true">
          <SkeletonBlock :height="18" width="60%" />
          <SkeletonBlock :height="14" width="90%" />
          <SkeletonBlock :height="14" width="45%" />
        </div>
      </div>
    </template>
    <div v-else-if="loadState === 'idle' && items.length === 0" class="empty-state" role="status">
      <p class="empty-title">{{ t('deploymentRepos.emptyTitle') }}</p>
      <p class="empty-desc">{{ t('deploymentRepos.emptyDesc') }}</p>
      <button type="button" class="btn-primary" @click="openAddModal">{{ t('deploymentRepos.newRepo') }}</button>
    </div>
    <ul v-else-if="loadState === 'idle'" class="repo-grid" role="list">
      <li v-for="item in items" :key="item.id" class="repo-card">
        <div class="repo-card__head">
          <h2 class="repo-name" :title="item.name">{{ item.name }}</h2>
          <span class="app-user-tag">{{ item.appUser }}</span>
        </div>
        <div class="repo-meta mono" :title="item.repoUrl">{{ item.repoUrl }}</div>
        <div class="repo-row">
          <span class="repo-label">{{ t('deploymentRepos.branch') }}</span>
          <span class="mono">{{ item.defaultBranch || '—' }}</span>
        </div>
        <div class="repo-row">
          <span class="repo-label">{{ t('deploymentRepos.credential') }}</span>
          <span>{{ item.credentialName || '—' }}</span>
        </div>
        <div class="repo-row">
          <span class="repo-label">{{ t('deploymentRepos.appUser') }}</span>
          <span class="mono">{{ item.appUser }}</span>
        </div>
        <div class="repo-card__actions">
          <button type="button" class="btn-ghost" @click="openEditModal(item)">{{ t('deploymentRepos.edit') }}</button>
          <button type="button" class="btn-ghost btn-danger" @click="openDelete(item)">{{ t('deploymentRepos.delete') }}</button>
        </div>
      </li>
    </ul>

    <Teleport to="body">
      <div v-if="modalOpen" class="modal-backdrop">
        <div class="modal" role="dialog" aria-modal="true" aria-labelledby="deployment-repo-modal-title">
          <h3 id="deployment-repo-modal-title" class="modal-title">
            {{ modalMode === 'add' ? t('deploymentRepos.newRepo') : t('deploymentRepos.editRepo') }}
          </h3>
          <p class="modal-sub">{{ t('deploymentRepos.modalSub') }}</p>
          <div v-if="formBanner" class="banner banner--error" role="alert">{{ formBanner }}</div>
          <form class="repo-form" novalidate @submit.prevent="handleSubmit">
            <label class="field">
              <span class="field-label">{{ t('deploymentRepos.fieldName') }}</span>
              <input v-model="form.name" class="field-input" type="text" autocomplete="off" :disabled="saving" @input="formErrors.name = ''" />
              <span v-if="formErrors.name" class="field-error" role="alert">{{ formErrors.name }}</span>
            </label>
            <label class="field">
              <span class="field-label">{{ t('deploymentRepos.fieldRepoUrl') }}</span>
              <input v-model="form.repoUrl" class="field-input mono" type="text" placeholder="https://gitee.com/org/repo.git" autocomplete="off" :disabled="saving" @input="formErrors.repoUrl = ''; testOk = false; testError = ''" />
              <span v-if="formErrors.repoUrl" class="field-error" role="alert">{{ formErrors.repoUrl }}</span>
            </label>
            <div class="field">
              <span class="field-label">{{ t('deploymentRepos.fieldCredential') }}</span>
              <CredentialSelect
                input-id="deployment-repo-credential"
                v-model="form.credentialId"
                :credentials="gitCredentials"
                :disabled="saving"
                :has-error="Boolean(formErrors.credentialId)"
                :placeholder="t('deploymentRepos.selectCredential')"
                :loading-label="t('deploymentRepos.loadingCredentials')"
                :empty-label="t('deploymentRepos.selectCredential')"
                @change="formErrors.credentialId = ''; testOk = false; testError = ''"
              />
              <span v-if="formErrors.credentialId" class="field-error" role="alert">{{ formErrors.credentialId }}</span>
            </div>
            <label class="field">
              <span class="field-label">{{ t('deploymentRepos.fieldAppUser') }}</span>
              <input v-model="form.appUser" class="field-input mono" type="text" placeholder="commuser" autocomplete="off" :disabled="saving" @input="formErrors.appUser = ''" />
              <span class="field-hint">{{ t('deploymentRepos.fieldAppUserHint') }}</span>
              <span v-if="formErrors.appUser" class="field-error" role="alert">{{ formErrors.appUser }}</span>
            </label>
            <label class="field">
              <span class="field-label">{{ t('deploymentRepos.fieldBranch') }}</span>
              <input v-model="form.defaultBranch" class="field-input mono" type="text" placeholder="main" autocomplete="off" :disabled="saving" />
            </label>
            <div class="test-row">
              <button type="button" class="btn-ghost" :disabled="saving || testing || !form.repoUrl.trim() || !form.credentialId" @click="handleTestClone">
                {{ testing ? t('deploymentRepos.testing') : t('deploymentRepos.testConnection') }}
              </button>
              <label class="skip-tls-check">
                <input
                  v-model="form.insecureSkipTls"
                  type="checkbox"
                  :disabled="saving || testing"
                  @change="testOk = false; testError = ''"
                />
                <span>{{ t('deploymentRepos.ignoreCertificateErrors') }}</span>
              </label>
              <span v-if="testOk" class="test-ok">{{ t('deploymentRepos.testOk') }}</span>
              <span v-else-if="testError" class="field-error" role="alert">{{ testError }}</span>
            </div>
            <div class="modal-actions">
              <button type="button" class="btn-ghost" :disabled="saving" @click="closeModal">{{ t('deploymentRepos.cancel') }}</button>
              <button type="submit" class="btn-primary" :disabled="saving">
                {{ saving ? t('deploymentRepos.saving') : modalMode === 'add' ? t('deploymentRepos.createRepo') : t('deploymentRepos.saveRepo') }}
              </button>
            </div>
          </form>
        </div>
      </div>

      <div v-if="deleteOpen && deleteTarget" class="modal-backdrop">
        <div class="modal modal--sm" role="dialog" aria-modal="true" aria-labelledby="deployment-repo-delete-title">
          <h3 id="deployment-repo-delete-title" class="modal-title">{{ t('deploymentRepos.deleteTitle') }}</h3>
          <div v-if="deleteBanner" class="banner banner--error" role="alert">{{ deleteBanner }}</div>
          <p class="modal-text">{{ t('deploymentRepos.deleteConfirm', { name: deleteTarget.name }) }}</p>
          <div class="modal-actions">
            <button type="button" class="btn-ghost" :disabled="deleting" @click="closeDelete">{{ t('deploymentRepos.cancel') }}</button>
            <button type="button" class="btn-primary btn-danger" :disabled="deleting" @click="confirmDelete">
              {{ deleting ? t('deploymentRepos.deleting') : t('deploymentRepos.confirmDelete') }}
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.deployment-repos-view {
  display: flex;
  flex-direction: column;
  gap: 18px;
}
.view-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 18px;
}
.view-title {
  margin: 0;
  font-size: 1.25rem;
  font-weight: 700;
  color: var(--color-text);
}
.view-desc {
  margin: 6px 0 0;
  font-size: var(--text-label);
  color: var(--color-dim);
}
.btn-primary,
.btn-ghost {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 7px 12px;
  font-size: var(--text-label);
  border-radius: var(--radius-sm);
  cursor: pointer;
  white-space: nowrap;
}
.btn-primary {
  font-weight: 600;
  color: #fff;
  background: var(--color-primary);
  border: 1px solid var(--color-primary);
}
.btn-primary:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}
.btn-ghost {
  color: var(--color-dim);
  background: transparent;
  border: 1px solid var(--color-border);
}
.btn-ghost:hover:not(:disabled) {
  color: var(--color-text);
  border-color: var(--color-dim);
}
.btn-danger {
  color: var(--color-danger, #d4503e);
}
.btn-link {
  background: transparent;
  border: none;
  color: inherit;
  text-decoration: underline;
  cursor: pointer;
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
  border-color: color-mix(in oklch, var(--color-danger, #d4503e) 35%, transparent);
}
.repo-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
  gap: 14px;
  margin: 0;
  padding: 0;
  list-style: none;
}
.repo-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 16px;
  background: var(--color-card);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg, 12px);
  min-width: 0;
}
.repo-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.repo-name {
  margin: 0;
  font-size: 1rem;
  font-weight: 650;
  color: var(--color-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.app-user-tag {
  flex: 0 0 auto;
  padding: 2px 8px;
  font-family: var(--font-mono, monospace);
  font-size: var(--text-micro);
  color: var(--color-primary);
  border: 1px solid var(--color-primary);
  border-radius: 999px;
}
.repo-meta {
  font-size: var(--text-micro);
  color: var(--color-dim);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.repo-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  font-size: var(--text-label);
  color: var(--color-dim);
}
.repo-label {
  color: var(--color-faint);
}
.repo-card__actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 4px;
}
.empty-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  padding: 40px 20px;
  text-align: center;
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-lg, 12px);
}
.empty-title {
  margin: 0;
  font-weight: 600;
  color: var(--color-text);
}
.empty-desc {
  margin: 0;
  font-size: var(--text-label);
  color: var(--color-dim);
}
.modal-backdrop {
  position: fixed;
  inset: 0;
  z-index: 100;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: color-mix(in oklch, var(--color-text) 40%, transparent);
}
.modal {
  width: 100%;
  max-width: min(896px, 94vw);
  max-height: 92vh;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 24px;
  background: var(--color-surface);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-lg, 12px);
}
.modal--sm {
  max-width: min(480px, 94vw);
}
.modal-title {
  margin: 0;
  font-size: var(--settings-dialog-title-size, 1.1rem);
  font-weight: 700;
  color: var(--color-text);
}
.modal-sub,
.modal-text {
  margin: 0;
  font-size: var(--text-label);
  color: var(--color-dim);
}
.repo-form {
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
.field-hint {
  font-size: var(--text-micro);
  color: var(--color-faint);
}
.field-error {
  font-size: var(--text-micro);
  color: var(--color-danger, #d4503e);
}
.mono {
  font-family: var(--font-mono, ui-monospace, monospace);
}
.test-row {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.skip-tls-check {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--text-label);
  color: var(--color-dim);
  cursor: pointer;
  white-space: nowrap;
}
.skip-tls-check input {
  accent-color: var(--color-primary);
  cursor: pointer;
}
.test-ok {
  font-size: var(--text-micro);
  color: var(--color-green, #2f9e44);
}
.modal-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
