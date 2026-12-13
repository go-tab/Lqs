import { useEffect, useState } from 'react'
import { getConfig, saveConfig } from '../api'
import type { ConfigView } from '../types'

export default function Config() {
  const [cfg, setCfg] = useState<ConfigView | null>(null)
  const [uri, setURI] = useState('')
  const [token, setToken] = useState('')
  const [allowedRoots, setAllowedRoots] = useState('')
  const [maxRows, setMaxRows] = useState(5000)
  const [timeoutMS, setTimeoutMS] = useState(30000)
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [msg, setMsg] = useState('')

  const load = async () => {
    setLoading(true)
    try {
      const c = await getConfig()
      setCfg(c)
      setURI(c.uri)
      setAllowedRoots(c.allowed_file_roots.join(','))
      setMaxRows(c.max_rows)
      setTimeoutMS(c.timeout_ms)
    } catch (e) {
      setMsg(`加载失败: ${(e as Error).message}`)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => { load() }, [])

  const handleSave = async () => {
    setSaving(true)
    setMsg('')
    try {
      const roots = allowedRoots.split(',').map((s) => s.trim()).filter(Boolean)
      const c = await saveConfig({
        uri,
        token: token || undefined,
        allowed_file_roots: roots,
        max_rows: maxRows,
        timeout_ms: timeoutMS,
      })
      setCfg(c)
      setToken('')
      setMsg('已保存')
    } catch (e) {
      setMsg(`保存失败: ${(e as Error).message}`)
    } finally {
      setSaving(false)
    }
  }

  if (loading) return <div className="card"><span className="spinner" /> 加载中...</div>

  return (
    <div className="card">
      <div className="card-title">连接配置</div>
      <p className="muted" style={{ marginBottom: 16 }}>
        配置保存在本机（权限 0600），token 不会回显到前端。
        {cfg?.token_saved && ' 当前已保存 token。'}
      </p>

      <div className="form-row">
        <label>Quack URI</label>
        <input value={uri} onChange={(e) => setURI(e.target.value)} placeholder="quack://127.0.0.1:9494" />
      </div>

      <div className="form-row">
        <label>Token（留空保留已保存的值，填 <code>__CLEAR__</code> 清除）</label>
        <input value={token} onChange={(e) => setToken(e.target.value)} type="password" />
      </div>

      <div className="form-row">
        <label>允许的文件根目录（逗号分隔，附件路径必须在这些目录内）</label>
        <input value={allowedRoots} onChange={(e) => setAllowedRoots(e.target.value)} placeholder="/data,/tmp" />
      </div>

      <div className="form-row">
        <label>最大返回行数</label>
        <input type="number" value={maxRows} onChange={(e) => setMaxRows(Number(e.target.value))} />
      </div>

      <div className="form-row">
        <label>查询超时（毫秒）</label>
        <input type="number" value={timeoutMS} onChange={(e) => setTimeoutMS(Number(e.target.value))} />
      </div>

      <div style={{ display: 'flex', gap: 12, alignItems: 'center' }}>
        <button className="btn btn-primary" onClick={handleSave} disabled={saving}>
          {saving ? <span className="spinner" /> : '保存配置'}
        </button>
        {msg && <span className="muted">{msg}</span>}
      </div>
    </div>
  )
}
