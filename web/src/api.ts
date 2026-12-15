import type { ConfigView, DiscoveredServer, EngineStatus, WorkerQueryResult } from './types'

// 跟随 Vite base（/lqs/），保证生产与开发态路径一致。
const API = `${import.meta.env.BASE_URL}api`.replace(/\/$/, '')

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const resp = await fetch(`${API}${path}`, {
    headers: { 'Content-Type': 'application/json' },
    ...init,
  })
  const text = await resp.text()
  let data: any
  try {
    data = JSON.parse(text)
  } catch {
    throw new Error(text || `HTTP ${resp.status}`)
  }
  if (!resp.ok) {
    throw new Error(data.error || `HTTP ${resp.status}`)
  }
  return data as T
}

export async function discover(params?: {
  ports?: string
  port_range?: string
  scan_paths?: string
  scan_depth?: number
  timeout_ms?: number
  token?: string
}): Promise<{ ok: boolean; servers: DiscoveredServer[] }> {
  const qs = new URLSearchParams()
  if (params?.ports) qs.set('ports', params.ports)
  if (params?.port_range) qs.set('port_range', params.port_range)
  if (params?.scan_paths) qs.set('scan_paths', params.scan_paths)
  if (params?.scan_depth) qs.set('scan_depth', String(params.scan_depth))
  if (params?.timeout_ms) qs.set('timeout_ms', String(params.timeout_ms))
  if (params?.token) qs.set('token', params.token)
  return request<{ ok: boolean; servers: DiscoveredServer[] }>(`/discover?${qs.toString()}`)
}

export async function getEngineStatus(): Promise<EngineStatus> {
  return request<EngineStatus>('/engine/status')
}

export async function getConfig(): Promise<ConfigView> {
  return request<ConfigView>('/config')
}

export async function saveConfig(cfg: {
  uri: string
  token?: string
  allowed_file_roots?: string[]
  max_rows?: number
  timeout_ms?: number
}): Promise<ConfigView> {
  return request<ConfigView>('/config', {
    method: 'POST',
    body: JSON.stringify(cfg),
  })
}

export async function runQuery(req: {
  uri?: string
  token?: string
  sql: string
  max_rows?: number
  timeout_ms?: number
}): Promise<{ ok: boolean; data?: WorkerQueryResult; error?: string }> {
  return request('/query', {
    method: 'POST',
    body: JSON.stringify(req),
  })
}
