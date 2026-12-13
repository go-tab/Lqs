import { useEffect, useState } from 'react'
import { runQuery } from '../api'
import type { WorkerQueryResult } from '../types'

export default function QueryConsole() {
  const [uri, setURI] = useState('')
  const [token, setToken] = useState('')
  const [sql, setSQL] = useState('SELECT 1 AS one')
  const [maxRows, setMaxRows] = useState(5000)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState<WorkerQueryResult | null>(null)

  // 从 Discovery 页跳转过来时，自动填入 URI 和 token
  useEffect(() => {
    const pendingURI = (window as any).__pendingURI
    const pendingToken = (window as any).__pendingToken
    if (pendingURI) {
      setURI(pendingURI)
      delete (window as any).__pendingURI
    }
    if (pendingToken) {
      setToken(pendingToken)
      delete (window as any).__pendingToken
    }
  }, [])

  const handleRun = async () => {
    setLoading(true)
    setError('')
    setResult(null)
    try {
      const res = await runQuery({
        uri: uri || undefined,
        token: token || undefined,
        sql,
        max_rows: maxRows,
      })
      if (res.ok && res.data) {
        setResult(res.data)
      } else {
        setError(res.error || '查询失败')
      }
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setLoading(false)
    }
  }

  return (
    <div>
      <div className="card">
        <div className="card-title">连接信息</div>
        <div className="form-row">
          <label>Quack URI</label>
          <input value={uri} onChange={(e) => setURI(e.target.value)} placeholder="quack://127.0.0.1:9495" />
        </div>
        <div className="form-row">
          <label>Token</label>
          <input value={token} onChange={(e) => setToken(e.target.value)} placeholder="留空则使用已保存的 token；内嵌服务由 Lqs 自动提供" type="password" />
        </div>
      </div>

      <div className="card">
        <div className="card-title">SQL 查询</div>
        <div className="form-row">
          <textarea value={sql} onChange={(e) => setSQL(e.target.value)} placeholder="输入只读 SQL" />
        </div>
        <div style={{ display: 'flex', gap: 12, alignItems: 'center' }}>
          <button className="btn btn-primary" onClick={handleRun} disabled={loading}>
            {loading ? <span className="spinner" /> : '执行查询'}
          </button>
          <label className="muted">
            最大行数：
            <input
              type="number"
              value={maxRows}
              onChange={(e) => setMaxRows(Number(e.target.value))}
              style={{ width: 100, marginLeft: 8, padding: '4px 8px' }}
            />
          </label>
        </div>
      </div>

      {error && <div className="error-box">{error}</div>}

      {result && (
        <div className="card">
          <div className="card-title">
            查询结果（{result.row_count} 行{result.truncated ? '，已截断' : ''}，耗时 {result.duration_ms}ms）
          </div>
          <div style={{ overflowX: 'auto' }}>
            <table className="results-table">
              <thead>
                <tr>
                  {result.columns.map((c) => (
                    <th key={c}>{c}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {result.rows.slice(0, 100).map((row, i) => (
                  <tr key={i}>
                    {result.columns.map((c) => (
                      <td key={c}>{formatValue(row[c])}</td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {result.rows.length > 100 && (
            <p className="muted" style={{ marginTop: 8 }}>
              仅显示前 100 行，共 {result.rows.length} 行
            </p>
          )}
        </div>
      )}
    </div>
  )
}

function formatValue(v: unknown): string {
  if (v === null || v === undefined) return ''
  if (typeof v === 'object') return JSON.stringify(v)
  return String(v)
}
