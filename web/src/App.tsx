import { useEffect, useState } from 'react'
import Discovery from './components/Discovery'
import QueryConsole from './components/QueryConsole'
import Config from './components/Config'
import EngineStatus from './components/EngineStatus'

type Tab = 'discover' | 'query' | 'config' | 'engine'

const NAV_ITEMS: { key: Tab; label: string; icon: string; desc: string }[] = [
  { key: 'discover', label: '服务器发现', icon: '🔍', desc: '扫描端口与路径' },
  { key: 'query', label: '查询控制台', icon: '⚡', desc: '执行只读 SQL' },
  { key: 'engine', label: '引擎状态', icon: '📊', desc: '运行与资源快照' },
  { key: 'config', label: '连接配置', icon: '⚙️', desc: '持久化连接参数' },
]

const VALID_TABS = new Set<Tab>(['discover', 'query', 'config', 'engine'])

function tabFromHash(): Tab {
  const raw = window.location.hash.replace(/^#\/?/, '')
  return VALID_TABS.has(raw as Tab) ? (raw as Tab) : 'discover'
}

export default function App() {
  const [tab, setTab] = useState<Tab>(tabFromHash())

  // 监听 hash 变化（浏览器前进/后退）
  useEffect(() => {
    const onHash = () => setTab(tabFromHash())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  const go = (t: Tab) => {
    window.location.hash = t
    setTab(t)
  }

  return (
    <div className="layout">
      <aside className="sidebar">
        <div className="sidebar-brand">
          <div className="sidebar-logo">L</div>
          <div>
            <div className="sidebar-title">Lqs</div>
            <div className="sidebar-subtitle">Quack 管理台</div>
          </div>
        </div>

        <nav className="sidebar-nav">
          {NAV_ITEMS.map((item) => (
            <button
              key={item.key}
              className={`nav-item ${tab === item.key ? 'active' : ''}`}
              onClick={() => go(item.key)}
            >
              <span className="nav-icon">{item.icon}</span>
              <span className="nav-text">
                <span className="nav-label">{item.label}</span>
                <span className="nav-desc">{item.desc}</span>
              </span>
            </button>
          ))}
        </nav>

        <div className="sidebar-footer">
          <div className="sidebar-footer-title">DuckDB Quack</div>
          <div className="sidebar-footer-sub">只读 · 本机回环</div>
        </div>
      </aside>

      <main className="main">
        {tab === 'discover' && (
          <Discovery
            onSelect={(uri, token) => {
              ;(window as any).__pendingURI = uri
              if (token) (window as any).__pendingToken = token
              go('query')
            }}
          />
        )}
        {tab === 'query' && <QueryConsole />}
        {tab === 'engine' && <EngineStatus />}
        {tab === 'config' && <Config />}
      </main>
    </div>
  )
}
