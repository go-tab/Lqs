import { useEffect, useState } from 'react'
import { getEngineStatus } from '../api'
import type { EngineStatus as Status } from '../types'

function bytes(n: number): string {
  if (!n) return '—'
  if (n >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)} GB`
  return `${(n / 1_000_000).toFixed(1)} MB`
}

function Field({ k, v }: { k: string; v: string | number }) {
  return (
    <div className="form-row" style={{ marginBottom: 0 }}>
      <label>{k}</label>
      <span>{v || '—'}</span>
    </div>
  )
}

// 引擎状态页：只读快照，30 秒自动刷新，无图表库、无历史库、无控制操作。
export default function EngineStatus() {
  const [s, setS] = useState<Status | null>(null)
  const [err, setErr] = useState('')

  const load = () => {
    getEngineStatus()
      .then((next) => { setS(next); setErr('') })
      .catch((e) => setErr((e as Error).message))
  }

  useEffect(() => {
    load()
    const id = setInterval(load, 30_000)
    return () => clearInterval(id)
  }, [])

  return (
    <div>
      <div className="card">
        <div className="card-title">
          运行状态 · 30 秒自动刷新 · 只读
          <button className="btn btn-sm" style={{ float: 'right' }} onClick={load}>刷新</button>
        </div>
        {err && <p className="server-test-error">{err}</p>}
        {!s ? <p>加载中…</p> : (
          <div className="form-grid">
            <Field k="状态" v={s.state} />
            <Field k="监听端口" v={s.port} />
            <Field k="进程号" v={s.pid} />
            <Field k="重启次数" v={s.restarts} />
            <Field k="最近采样" v={s.last_sample_at} />
            <Field k="最近错误" v={s.last_error} />
          </div>
        )}
      </div>

      {s && (
        <>
          <div className="card">
            <div className="card-title">部署位置</div>
            <div className="form-grid">
              <Field k="平台" v={s.platform} />
              <Field k="DuckDB 版本" v={s.duckdb_version} />
              <Field k="解压根目录" v={s.extract_dir} />
              <Field k="清单文件" v={s.env_path} />
              <Field k="CLI" v={s.cli_path} />
            </div>
          </div>

          <div className="card">
            <div className="card-title">资源与限额</div>
            <div className="form-grid">
              <Field k="内存限额" v={s.memory_limit} />
              <Field k="临时目录限额" v={s.max_temp_dir_size} />
              <Field k="线程数" v={s.threads} />
              <Field k="进程 RSS" v={bytes(s.rss_bytes)} />
              <Field k="引擎内内存" v={bytes(s.engine_memory_bytes)} />
              <Field k="临时目录占用" v={bytes(s.temp_bytes)} />
              <Field k="活动连接" v={s.active_connections} />
              <Field k="连接上限" v={s.max_connections} />
            </div>
          </div>

          <div className="card">
            <div className="card-title">最近守护事件</div>
            {s.events?.length ? (
              <table className="results-table">
                <thead><tr><th>时间</th><th>类别</th><th>说明</th></tr></thead>
                <tbody>
                  {s.events.slice().reverse().map((e, i) => (
                    <tr key={`${e.at}-${i}`}><td>{e.at}</td><td>{e.kind}</td><td>{e.message}</td></tr>
                  ))}
                </tbody>
              </table>
            ) : <p>暂无事件</p>}
          </div>
        </>
      )}
    </div>
  )
}
