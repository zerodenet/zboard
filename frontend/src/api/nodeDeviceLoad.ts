import { authenticatedAPI as api } from './client'

export interface DeviceCapacity {
  used_bytes: number
  total_bytes: number
  available_bytes: number
}

interface DeviceNetwork {
  name: string
  display_name?: string
  rx_bytes_per_second: number | null
  tx_bytes_per_second: number | null
}

export interface DeviceLoadSample {
  sampled_at_unix_ms: number
  cpu_percent: number | null
  memory: DeviceCapacity | null
  filesystem: DeviceCapacity | null
  network: DeviceNetwork[] | null
}

export interface NodeDeviceLoad {
  supported: boolean
  now: string
  range_minutes: number
  sample_seconds: number
  stale: boolean
  current: DeviceLoadSample | null
  points: DeviceLoadSample[]
}

export async function fetchNodeDeviceLoad(id: number, range: number, signal?: AbortSignal): Promise<NodeDeviceLoad> {
  const response = await api.get(`/nodes/${id}/device-load`, { params: { range }, signal })
  return response.data.data
}
