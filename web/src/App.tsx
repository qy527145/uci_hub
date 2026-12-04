import { useEffect, useState } from 'react'
import { api } from './api'
import type { Status } from './types'
import Overview from './pages/Overview'
import Admin from './pages/Admin'
import Guide from './pages/Guide'

type Page = 'overview' | 'guide' | 'admin'

const pages: Page[] = ['overview', 'guide', 'admin']

const nav: { group: string; items: { id: Page; label: string; glyph: string }[] }[] = [
  {
    group: '运行',
    items: [{ id: 'overview', label: '概览', glyph: '♔' }],
  },
  {
    group: '接入',
    items: [{ id: 'guide', label: '接入引导', glyph: '♘' }],
  },
]

// The admin page has no nav entry on purpose: it is reached by URL
// (#/admin) and gated by the admin token. Normal visitors never see it.
const titles: Record<Page, string> = {
  overview: '概览',
  guide: '接入引导',
  admin: '管理后台',
}

const subtitles: Record<Page, string> = {
  overview: '网关与算力来源的实时状态，每 2 秒刷新',
  guide: '把客户端或算力端接到这台网关',
  admin: '配置本地引擎、拨入算力与服务策略',
}

function pageFromHash(): Page {
  const h = location.hash.replace('#/', '') as Page
  return pages.includes(h) ? h : 'overview'
}

export default function App() {
  const [page, setPage] = useState<Page>(pageFromHash())
  const [status, setStatus] = useState<Status | null>(null)

  useEffect(() => {
    const onHash = () => setPage(pageFromHash())
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  useEffect(() => {
    let ctrl = new AbortController()
    let t: ReturnType<typeof setInterval>
    const load = () => {
      ctrl.abort()
      ctrl = new AbortController()
      api
        .status(ctrl.signal)
        .then(setStatus)
        .catch((e: unknown) => {
          if (e instanceof DOMException && e.name === 'AbortError') return
        })
    }
    load()
    t = setInterval(load, 2000)
    return () => {
      clearInterval(t)
      ctrl.abort()
    }
  }, [])

  const go = (p: Page) => {
    location.hash = `#/${p}`
    setPage(p)
  }

  const title = titles[page]

  return (
    <div className="app-shell" style={{ display: 'grid', gridTemplateColumns: '232px minmax(0, 1fr)', minHeight: '100vh' }}>
      <aside
        className="app-aside"
        style={{
          borderRight: '1px solid var(--line)',
          padding: '22px 14px',
          position: 'sticky',
          top: 0,
          height: '100vh',
          display: 'flex',
          flexDirection: 'column',
        }}
      >
        <div style={{ padding: '0 10px 22px' }}>
          <div style={{ fontFamily: 'var(--serif)', fontSize: '1.25rem', fontWeight: 600, letterSpacing: '0.01em' }}>
            uci<span style={{ color: 'var(--brass)' }}>_</span>hub
          </div>
          <div style={{ fontSize: '0.7rem', color: 'var(--slate)', marginTop: 2 }}>ws-ucinet 云端引擎</div>
        </div>

        <nav aria-label="主导航" style={{ flex: 1, display: 'grid', alignContent: 'start', gap: 18 }}>
          {nav.map((g) => (
            <div key={g.group}>
              <div
                style={{
                  fontSize: '0.64rem',
                  textTransform: 'uppercase',
                  letterSpacing: '0.12em',
                  color: 'var(--slate-dim)',
                  padding: '0 10px 6px',
                }}
              >
                {g.group}
              </div>
              {g.items.map((it) => {
                const active = it.id === page
                return (
                  <button
                    key={it.id}
                    onClick={() => go(it.id)}
                    aria-current={active ? 'page' : undefined}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: 10,
                      width: '100%',
                      padding: '7px 10px',
                      border: 'none',
                      borderRadius: 'var(--r-md)',
                      background: active ? 'var(--ink-2)' : 'transparent',
                      color: active ? 'var(--ivory)' : 'var(--ivory-dim)',
                      fontSize: '0.84rem',
                      textAlign: 'left',
                      position: 'relative',
                      transition: 'background .15s',
                    }}
                    onMouseEnter={(e) => !active && (e.currentTarget.style.background = 'var(--ink-1)')}
                    onMouseLeave={(e) => !active && (e.currentTarget.style.background = 'transparent')}
                  >
                    {active && (
                      <span
                        style={{
                          position: 'absolute',
                          left: -14,
                          top: 8,
                          bottom: 8,
                          width: 2,
                          borderRadius: 2,
                          background: 'var(--brass)',
                        }}
                      />
                    )}
                    <span style={{ fontSize: '1rem', width: 16, color: active ? 'var(--brass)' : 'var(--slate)' }}>
                      {it.glyph}
                    </span>
                    {it.label}
                  </button>
                )
              })}
            </div>
          ))}
        </nav>

      </aside>

      <main className="app-main" style={{ padding: '28px 34px 48px', minWidth: 0 }}>
        <header style={{ marginBottom: 22 }}>
          <h1 style={{ fontFamily: 'var(--serif)', fontSize: '1.6rem', fontWeight: 600, letterSpacing: '-0.005em' }}>{title}</h1>
          <p style={{ fontSize: '0.78rem', color: 'var(--slate)', marginTop: 3 }}>{subtitles[page]}</p>
        </header>
        <div style={{ maxWidth: 1080 }}>
          {page === 'overview' && <Overview status={status} />}
          {page === 'guide' && <Guide />}
          {page === 'admin' && <Admin />}
        </div>
      </main>
    </div>
  )
}
