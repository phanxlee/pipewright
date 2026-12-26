import { http, type HttpOptions } from './http'

export interface DeploymentRepository {
  id: string
  name: string
  repoUrl: string
  defaultBranch: string
  credentialId: string
  credentialName: string
  appUser: string
  insecureSkipTls?: boolean
  createdAt: string
  updatedAt: string
}

export interface DeploymentRepositoryInput {
  name: string
  repoUrl: string
  defaultBranch?: string
  credentialId: string
  appUser: string
  insecureSkipTls?: boolean
}

export interface DeploymentRepositoryUpdateInput {
  name?: string
  repoUrl?: string
  defaultBranch?: string
  credentialId?: string
  appUser?: string
  insecureSkipTls?: boolean
}

export interface DeploymentRepositoryFile {
  path: string
  name: string
  size?: number
}

export interface DeploymentRepositoryFiles {
  ref: string
  commit: string
  files: DeploymentRepositoryFile[]
}

export interface DeploymentRepositoryBlob {
  ref: string
  path: string
  size: number
  binary: boolean
  truncated: boolean
  content: string
  commit: string
}

export async function listDeploymentRepositories(options: HttpOptions = {}): Promise<DeploymentRepository[]> {
  const res = await http.get<{ items: DeploymentRepository[] }>('/api/deployment-repositories', {
    ...options,
    throwOnUnauthorized: true,
  })
  return res.items ?? []
}

export async function createDeploymentRepository(
  input: DeploymentRepositoryInput,
  options: HttpOptions = {},
): Promise<DeploymentRepository> {
  return http.post<DeploymentRepository>('/api/deployment-repositories', input, {
    ...options,
    throwOnUnauthorized: true,
  })
}

export async function updateDeploymentRepository(
  id: string,
  input: DeploymentRepositoryUpdateInput,
  options: HttpOptions = {},
): Promise<DeploymentRepository> {
  return http.put<DeploymentRepository>(`/api/deployment-repositories/${id}`, input, {
    ...options,
    throwOnUnauthorized: true,
  })
}

export async function deleteDeploymentRepository(id: string, options: HttpOptions = {}): Promise<void> {
  return http.delete<void>(`/api/deployment-repositories/${id}`, {
    ...options,
    throwOnUnauthorized: true,
  })
}

export async function listDeploymentRepositoryFiles(
  id: string,
  options: HttpOptions = {},
): Promise<DeploymentRepositoryFiles> {
  return http.get<DeploymentRepositoryFiles>(`/api/deployment-repositories/${id}/files`, {
    ...options,
    throwOnUnauthorized: true,
  })
}

export async function readDeploymentRepositoryFile(
  id: string,
  filePath: string,
  options: HttpOptions = {},
): Promise<DeploymentRepositoryBlob> {
  const qs = `?path=${encodeURIComponent(filePath)}`
  return http.get<DeploymentRepositoryBlob>(`/api/deployment-repositories/${id}/blob${qs}`, {
    ...options,
    throwOnUnauthorized: true,
  })
}
