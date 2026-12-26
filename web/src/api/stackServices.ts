import { http, type HttpOptions } from './http'

export type StackServiceDeployScript = 'deploy.sh' | 'start.sh/stop.sh'
export type StackServiceTemplateMode = 'input' | 'read'

export interface StackServiceRecord {
  id: string
  name: string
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
  createdAt: string
  updatedAt: string
}

export interface StackServiceInput {
  name: string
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
}

export type StackServiceActionKind = 'push' | 'validate' | 'deploy'

export interface StackServiceActionResult {
  ok: boolean
  output: string
  error: string
}

export async function listStackServices(options: HttpOptions = {}): Promise<StackServiceRecord[]> {
  const res = await http.get<{ items: StackServiceRecord[] }>('/api/stack-services', { ...options, throwOnUnauthorized: true })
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
