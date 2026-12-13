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
