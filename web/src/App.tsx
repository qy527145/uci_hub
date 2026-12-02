import { useEffect, useState } from 'react'
import { api } from './api'
import { Dot } from './ui'
import type { Status } from './types'
import Overview from './pages/Overview'
import Backends from './pages/Backends'
import Policies from './pages/Policies'
import Onboarding from './pages/Onboarding'
import ServerOnboarding from './pages/ServerOnboarding'
import { Billing, Tenants } from './pages/Reserved'

type Page = 'overview' | 'backends' | 'policies' | 'onboarding' | 'server' | 'billing' | 'tenants'

const nav: { group: string; items: { id: Page; label: string; glyph: string }[] }[] = [
  {
    group: '运行',
    items: [
      { id: 'overview', label: '概览', glyph: '♔' },
      { id: 'backends', label: '算力后端', glyph: '♖' },
      { id: 'policies', label: '服务策略', glyph: '♗' },
    ],
  },
  {
    group: '接入',
    items: [
      { id: 'onboarding', label: '客户端引导', glyph: '♘' },
      { id: 'server', label: '服务端接入', glyph: '♜' },
    ],
  },
  {
    group: '商业化（预留）',
    items: [
      { id: 'billing', label: '计量计费', glyph: '♙' },
      { id: 'tenants', label: '租户', glyph: '♕' },
    ],
  },
]

function pageFromHash(): Page {
  const h = location.hash.replace('#/', '') as Page
  return nav.some((g) => g.items.some((i) => i.id === h)) ? h : 'overview'
}

export default function App() {
  const [page, setPage] = useState<Page>(pageFromHash())
  const [status, setStatus] = useState<Status | null>(null)
  const [online, setOnline] = useState<boolean | null>(null)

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
        .then((s) => {
          setStatus(s)
          setOnline(true)
        })
        .catch((e: unknown) => {
          if (e instanceof DOMException && e.name === 'AbortError') return
          setOnline(false)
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

  const title = nav.flatMap((g) => g.items).find((i) => i.id === page)?.label

  return (
    <div style={{ display: 'grid', gridTemplateColumns: '232px 1fr', minHeight: '100vh' }}>
      <aside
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
          <div style={{ fontSize: '0.7rem', color: 'var(--slate)', marginTop: 2 }}>云端引擎网关 · 管理后台</div>
        </div>

        <nav style={{ flex: 1, display: 'grid', alignContent: 'start', gap: 18 }}>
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

        <div
          style={{
            borderTop: '1px solid var(--line)',
            padding: '14px 10px 0',
            fontSize: '0.72rem',
            color: 'var(--slate)',
            display: 'grid',
            gap: 6,
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <Dot tone={online === false ? 'clay' : online ? 'baize' : 'amber'} />
            {online === false ? '网关不可达' : online ? '网关在线' : '连接中…'}
          </div>
          <code style={{ fontFamily: 'var(--mono)', color: 'var(--slate-dim)' }}>{status?.addr ?? '—'}</code>
        </div>
      </aside>

      <main style={{ padding: '28px 34px 48px', minWidth: 0 }}>
        <header style={{ marginBottom: 22 }}>
          <h1 style={{ fontFamily: 'var(--serif)', fontSize: '1.6rem', fontWeight: 600, letterSpacing: '-0.005em' }}>{title}</h1>
        </header>
        <div style={{ maxWidth: 1080 }}>
          {page === 'overview' && <Overview status={status} />}
          {page === 'backends' && <Backends />}
          {page === 'policies' && <Policies />}
          {page === 'onboarding' && <Onboarding />}
          {page === 'server' && <ServerOnboarding />}
          {page === 'billing' && <Billing />}
          {page === 'tenants' && <Tenants />}
        </div>
      </main>
    </div>
  )
}
