// 与 Go 端 internal/discovery.DiscoveredServer 对齐
export type ServerType = 'running' | 'potential'

export interface DiscoveredServer {
  id: string
  type: ServerType
  name: string
  reachable: boolean
  // running
  address?: string
  port?: number
  uri?: string
  version?: string
  token?: string  // Lqs 已知时填充（如内嵌服务），外部发现的为空
  // potential
  cli_path?: string
  env_path?: string
  ext_dir?: string
  platform?: string
  duckdb_version?: string
  // common
  token_required: boolean
  error?: string
  discovered_at: string
}

export interface ConfigView {
  uri: string
  token_saved: boolean
  allowed_file_roots: string[]
  max_rows: number
  timeout_ms: number
}

export interface WorkerQueryResult {
  columns: string[]
  rows: Record<string, unknown>[]
  row_count: number
  truncated: boolean
  duration_ms: number
}

// 与 Go 端 engine.Status / engine.EngineEvent 对齐（只读快照）
export interface EngineEvent {
  at: string
  kind: string
  message: string
}

export interface EngineStatus {
  state: string
  port: number
  restarts: number
  last_error: string
  platform: string
  duckdb_version: string
  cli_path: string
  env_path: string
  extract_dir: string
  pid: number
  memory_limit: string
  max_temp_dir_size: string
  threads: number
  rss_bytes: number
  engine_memory_bytes: number
  temp_bytes: number
  last_sample_at: string
  active_connections: number
  max_connections: number
  events: EngineEvent[]
}
