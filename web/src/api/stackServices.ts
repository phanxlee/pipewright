import { http, type HttpOptions } from './http'
import type { DockerStackService } from './containers'

export type StackServiceDeployScript = 'deploy.sh' | 'start.sh/stop.sh'
export type StackServiceTemplateMode = 'input' | 'read'
export type StackServiceTagMode = 'manual' | 'pipeline'

export interface StackServiceTagApplication {
  id: string
  label: string
}

export interface StackServiceTagBinding {
  name: string
  value?: string
  appId?: string
  appLabel?: string
}

export interface StackServiceRecord {
  id: string
  name: string
  purpose?: string
  template: string
  serverId: string
  scriptPackage: string
  deployScript: StackServiceDeployScript
  replicas: string
  deployRepoId?: string
  templateMode?: StackServiceTemplateMode
  templatePath?: string
  templateCommit?: string
  scriptPaths?: string[]
  envScriptPaths?: string[]
  tagMode?: StackServiceTagMode | ''
  tagValue?: string
  tagAppId?: string
  tagAppLabel?: string
  multiTag?: boolean
  tagBindings?: StackServiceTagBinding[]
  createdAt: string
  updatedAt: string
}

export interface StackServiceInput {
  name: string
  purpose?: string
  template: string
  serverId: string
  scriptPackage: string
  deployScript: StackServiceDeployScript
  replicas: string
  deployRepoId?: string
  templateMode?: StackServiceTemplateMode
  templatePath?: string
  templateCommit?: string
  scriptPaths?: string[]
  envScriptPaths?: string[]
  tagMode?: StackServiceTagMode | ''
  tagValue?: string
  tagAppId?: string
  tagAppLabel?: string
  multiTag?: boolean
  tagBindings?: StackServiceTagBinding[]
}

export type StackServiceActionKind = 'push' | 'validate' | 'deploy'

export interface StackServiceDeployPreview {
  stackName: string
  services?: Array<string | DockerStackService>
  serviceDetails?: DockerStackService[]
  runningServices?: DockerStackService[]
  error?: string
}

export async function getStackServiceDeployPreview(
  id: string,
  options: HttpOptions = {},
): Promise<StackServiceDeployPreview> {
  return http.get<StackServiceDeployPreview>(`/api/stack-services/${id}/deploy-preview`, {
    ...options,
    throwOnUnauthorized: true,
  })
}

export interface StackServiceCopyInput {
  sourceServerId: string
  targetServerId: string
  ids: string[]
}

export interface StackServiceCopyResult {
  items: StackServiceRecord[]
  created: number
  skipped: string[]
}

export async function copyStackServices(
  input: StackServiceCopyInput,
  options: HttpOptions = {},
): Promise<StackServiceCopyResult> {
  return http.post<StackServiceCopyResult>('/api/stack-services/copy', input, {
    ...options,
    throwOnUnauthorized: true,
  })
}

export interface StackServiceActionResult {
  ok: boolean
  output: string
  error: string
}

export async function listStackServices(options: HttpOptions = {}): Promise<StackServiceRecord[]> {
  const res = await http.get<{ items: StackServiceRecord[] }>('/api/stack-services', { ...options, throwOnUnauthorized: true })
  return res.items
}

export async function listStackServiceTagApplications(
  serverId: string,
  options: HttpOptions = {},
): Promise<StackServiceTagApplication[]> {
  const query = new URLSearchParams({ serverId })
  const res = await http.get<{ items: StackServiceTagApplication[] }>(
    `/api/stack-services/tag-applications?${query.toString()}`,
    { ...options, throwOnUnauthorized: true },
  )
  return res.items
}

export async function createStackService(input: StackServiceInput, options: HttpOptions = {}): Promise<StackServiceRecord> {
  return http.post<StackServiceRecord>('/api/stack-services', input, { ...options, throwOnUnauthorized: true })
}

export async function updateStackService(id: string, input: StackServiceInput, options: HttpOptions = {}): Promise<StackServiceRecord> {
  return http.put<StackServiceRecord>(`/api/stack-services/${id}`, input, { ...options, throwOnUnauthorized: true })
}

export async function deleteStackService(id: string, options: HttpOptions = {}): Promise<void> {
  return http.delete<void>(`/api/stack-services/${id}`, { ...options, throwOnUnauthorized: true })
}

export async function stackServiceAction(
  id: string,
  action: StackServiceActionKind,
  options: HttpOptions = {},
): Promise<StackServiceActionResult> {
  return http.post<StackServiceActionResult>(`/api/stack-services/${id}/action`, { action }, { ...options, throwOnUnauthorized: true })
}

export interface StackNodeLabelInput {
  action: 'add' | 'remove'
  stackName: string
  nodeIds: string[]
}

export interface StackNodeLabelResult {
  ok: boolean
  updated: number
  error: string
}

/** Apply/remove the `stack=<stackName>` label on selected swarm nodes via Engine API NodeUpdate. */
export async function updateStackNodeLabels(
  serverId: string,
  input: StackNodeLabelInput,
  options: HttpOptions = {},
): Promise<StackNodeLabelResult> {
  return http.post<StackNodeLabelResult>(`/api/servers/${serverId}/stack-api/node-labels`, input, { ...options, throwOnUnauthorized: true })
}

export interface StackServiceScaleNode {
  serverIp?: string
  nodeId: string
  role: string
  nodeIp: string
  hostname: string
  labels: Record<string, string>
  status: string
  availability: string
  managerStatus?: string
  engineVersion?: string
}

export interface StackServiceScaleTask {
  id: string
  name: string
  image: string
  node: string
  nodeId?: string
  desiredState: string
  currentState: string
  error: string
  ports: string
}

export interface StackServiceScaleInfo {
  serverId: string
  stackName: string
  serviceId: string
  service: {
    id: string
    name: string
    stackName?: string
    stopped?: boolean
    mode: string
    replicas: string
    image: string
    ports: string
    tasks?: StackServiceScaleTask[]
    tasksError?: string
  }
  nodes: StackServiceScaleNode[]
  currentReplicas: number
  running: number
  desired: number
  maxPerNode: number
  error?: string
}

export interface StackServiceScaleInput {
  serviceId: string
  stackName: string
  targetReplicas: number
  addNodeIds: string[]
  removeNodeIds: string[]
}

export interface StackServiceScaleResult {
  serverId: string
  stackName: string
  serviceId: string
  ok: boolean
  targetReplicas: number
  currentReplicas: number
  addedNodeIds?: string[]
  removedNodeIds?: string[]
  error: string
}

/** Load the Docker service and worker nodes used by the dynamic scaling dialog. */
export async function getStackServiceScaleInfo(
  serverId: string,
  stackName: string,
  options: HttpOptions = {},
): Promise<StackServiceScaleInfo> {
  const query = new URLSearchParams({ stackName })
  return http.get<StackServiceScaleInfo>(`/api/servers/${serverId}/stack-api/services/scale-info?${query.toString()}`, {
    ...options,
    throwOnUnauthorized: true,
  })
}

/** Validate and apply node label changes plus ServiceUpdate replicas via Docker Engine API. */
export async function scaleStackService(
  serverId: string,
  input: StackServiceScaleInput,
  options: HttpOptions = {},
): Promise<StackServiceScaleResult> {
  return http.post<StackServiceScaleResult>(`/api/servers/${serverId}/stack-api/services/scale`, input, {
    ...options,
    throwOnUnauthorized: true,
  })
}
