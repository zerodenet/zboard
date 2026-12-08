import { authenticatedAPI as api, type ResourceDeletionCheck } from './client'

export type RetirementMode = 'delete' | 'retire' | 'detach'
export interface NodeRetirement {
  node_id: number
  node_name: string
  mode: RetirementMode
  state: string
  run_id: string
  attempt: number
  last_error?: string
  steps: { kind: string; id: number; label: string; state: string; message?: string }[]
}
export async function checkNodeDeletion(id: number, signal?: AbortSignal): Promise<ResourceDeletionCheck> {
  return (await api.get(`/admin/nodes/${id}/deletion-check`, { signal })).data.data
}
export async function fetchNodeRetirement(id: number, signal?: AbortSignal): Promise<NodeRetirement | null> {
  try { return (await api.get(`/admin/nodes/${id}/deletion`, { signal })).data.data }
  catch (cause: any) { if (cause?.response?.status === 404) return null; throw cause }
}
export async function startNodeRetirement(id: number, signal?: AbortSignal, keepRemainingDNS = false): Promise<NodeRetirement> {
  const input = keepRemainingDNS ? { mode: 'delete', keep_remaining_dns: true } : { mode: 'delete' }
  return (await api.post(`/admin/nodes/${id}/deletion`, input, { signal })).data.data
}
