import { useEffect, useState } from 'react'
import { discover } from '../api'
import type { DiscoveredServer } from '../types'

interface Props {
  onSelect: (uri: string, token?: string) => void
}

export default function Discovery({ onSelect }: Props) {
  const [servers, setServers] = useState<DiscoveredServer[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [token, setToken] = useState('')
  const [scanPaths, setScanPaths] = useState('.')
  const [portRange, setPortRange] = useState('')

  const runDiscover = async () => {
    setLoading(true)
    setError('')
    try {
      const res = await discover({
        ports: '9495,9494',
        port_range: portRange || undefined,
        scan_paths: scanPaths || undefined,
        scan_depth: 3,
        timeout_ms: 500,
        token: token || undefined,
      })
      setServers(res.servers)
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    runDiscover()
  }, [])

  const handleSelect = (s: DiscoveredServer) => {
    if (s.type === 'running' && s.uri) {
      onSelect(s.uri, s.token)
    }
  }

  return (
    <div>
      <div className="card">
        <div className="card-title">发现选项</div>
        <div className="form-grid">
          <div className="form-row">
            <label>扫描端口范围（可选，如 9490-9500）</label>
            <input value={portRange} onChange={(e) => setPortRange(e.target.value)} placeholder="9490-9500" />
          </div>
          <div className="form-row">
            <label>扫描路径（逗号分隔）</label>
            <input value={scanPaths} onChange={(e) => setScanPaths(e.target.value)} placeholder=".,/opt/lqs" />
          </div>
          <div className="form-row">
            <label>探测 token（可选，用于取版本）</label>
            <input value={token} onChange={(e) => setToken(e.target.value)} placeholder="留空则不取版本" type="password" />
          </div>
        </div>
        <button className="btn btn-primary" onClick={runDiscover} disabled={loading}>
          {loading ? <span className="spinner" /> : '重新发现'}
        </button>
      </div>

      {error && <div className="error-box">{error}</div>}

      <div className="card">
        <div className="card-title">发现结果（{servers.length}）</div>
        {servers.length === 0 && !loading && (
          <p className="muted">未发现 DuckDB Quack 服务器。点击「重新发现」重试。</p>
        )}
        <div className="server-list">
          {servers.map((s) => (
            <div
              key={s.id}
              className="server-item"
              onClick={() => handleSelect(s)}
              style={{ cursor: s.type === 'running' ? 'pointer' : 'default' }}
            >
              <div className="server-info">
                <div className="server-name">
                  <span className={`status-dot ${s.reachable ? 'status-ok' : 'status-off'}`} />
                  {s.name}
                </div>
                <div className="server-meta">
                  {s.type === 'running' ? (
                    <>
                      <span className={`badge badge-running`}>运行中</span>
                      {' '}
                      {s.uri}
                      {s.version && ` · ${s.version}`}
                      {s.token ? (
                        <span className="badge badge-token">token 已就绪</span>
                      ) : (
                        <span className="badge badge-token-missing">需手动填 token</span>
                      )}
                    </>
                  ) : (
                    <>
                      <span className="badge badge-potential">可启动</span>
                      {' '}
                      {s.cli_path}
                      {s.platform && ` · ${s.platform}/${s.duckdb_version}`}
                      {s.error && ` · ${s.error}`}
                    </>
                  )}
                </div>
              </div>
              {s.type === 'running' && (
                <button className="btn" onClick={(e) => { e.stopPropagation(); handleSelect(s) }}>
                  使用此连接
                </button>
              )}
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}
