import { useEffect, useState } from 'react'
import { discover, runQuery } from '../api'
import type { DiscoveredServer } from '../types'

interface Props {
  onSelect: (uri: string, token?: string) => void
}

// 单台服务器的本地状态：用户填入的 token、测试结果
interface ServerState {
  token: string
  testing: boolean
  testResult: 'idle' | 'ok' | 'fail'
  testError: string
}

export default function Discovery({ onSelect }: Props) {
  const [servers, setServers] = useState<DiscoveredServer[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [probeToken, setProbeToken] = useState('')
  const [scanPaths, setScanPaths] = useState('.')
  const [portRange, setPortRange] = useState('')
  const [states, setStates] = useState<Record<string, ServerState>>({})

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
        token: probeToken || undefined,
      })
      setServers(res.servers)
      // 初始化每台服务器的本地状态
      setStates((prev) => {
        const next: Record<string, ServerState> = {}
        for (const s of res.servers) {
          next[s.id] = prev[s.id] || {
            token: s.token || '',
            testing: false,
            testResult: s.token ? 'idle' : 'idle',
            testError: '',
          }
        }
        return next
      })
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    runDiscover()
  }, [])

  const setState = (id: string, patch: Partial<ServerState>) => {
    setStates((prev) => ({
      ...prev,
      [id]: { ...prev[id], ...patch },
    }))
  }

  // 就地测试连接：SELECT 1
  const testConnection = async (s: DiscoveredServer) => {
    const st = states[s.id]
    if (!s.uri) return
    setState(s.id, { testing: true, testResult: 'idle', testError: '' })
    try {
      const res = await runQuery({
        uri: s.uri,
        token: st.token || undefined,
        sql: 'SELECT 1 AS ok',
        max_rows: 1,
      })
      if (res.ok && res.data) {
        setState(s.id, { testing: false, testResult: 'ok', testError: '' })
      } else {
        setState(s.id, { testing: false, testResult: 'fail', testError: res.error || '连接失败' })
      }
    } catch (e) {
      setState(s.id, { testing: false, testResult: 'fail', testError: (e as Error).message })
    }
  }

  const handleUse = (s: DiscoveredServer) => {
    const st = states[s.id]
    if (s.type === 'running' && s.uri) {
      onSelect(s.uri, st.token || s.token)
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
            <input value={probeToken} onChange={(e) => setProbeToken(e.target.value)} placeholder="留空则不取版本" type="password" />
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
          {servers.map((s) => {
            const st = states[s.id]
            const isRunning = s.type === 'running'
            const hasToken = !!(st?.token || s.token)
            return (
              <div key={s.id} className="server-item server-item-expandable">
                <div className="server-info">
                  <div className="server-name">
                    <span className={`status-dot ${s.reachable ? 'status-ok' : 'status-off'}`} />
                    {s.name}
                  </div>
                  <div className="server-meta">
                    {isRunning ? (
                      <>
                        <span className="badge badge-running">运行中</span>
                        {' '}
                        <code>{s.uri}</code>
                        {s.version && <span className="muted"> · {s.version}</span>}
                        {hasToken ? (
                          <span className="badge badge-token">token 已就绪</span>
                        ) : (
                          <span className="badge badge-token-missing">需填入 token</span>
                        )}
                        {st?.testResult === 'ok' && <span className="badge badge-ok">连接正常</span>}
                        {st?.testResult === 'fail' && <span className="badge badge-fail">连接失败</span>}
                      </>
                    ) : (
                      <>
                        <span className="badge badge-potential">可启动</span>
                        {' '}
                        <code>{s.cli_path}</code>
                        {s.platform && <span className="muted"> · {s.platform}/{s.duckdb_version}</span>}
                        {s.error && <span className="muted"> · {s.error}</span>}
                      </>
                    )}
                  </div>
                </div>

                {isRunning && (
                  <div className="server-actions">
                    <div className="server-token-row">
                      <input
                        type="password"
                        className="server-token-input"
                        placeholder="填入 token（缺 token 时请联系服务器管理员获取）"
                        value={st?.token || ''}
                        onChange={(e) => setState(s.id, { token: e.target.value, testResult: 'idle', testError: '' })}
                      />
                      <button
                        className="btn btn-sm"
                        onClick={() => testConnection(s)}
                        disabled={st?.testing || !hasToken}
                      >
                        {st?.testing ? <span className="spinner spinner-sm" /> : '测试连接'}
                      </button>
                      <button
                        className="btn btn-sm btn-primary"
                        onClick={() => handleUse(s)}
                        disabled={!hasToken}
                      >
                        使用此连接
                      </button>
                    </div>
                    {st?.testError && (
                      <div className="server-test-error">{st.testError}</div>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}
