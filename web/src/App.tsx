import { useEffect, useState } from 'react'

interface SessionStatus {
  id: string
  engine_type: string
  attached: boolean
  go_count: number
  last_active: string
}

interface BackendStatus {
  addr: string
  engine_type: string
  sessions: number
  available: boolean
}

interface Status {
  addr: string
  version: string
  uptime_sec: number
  sessions: SessionStatus[]
  backends: BackendStatus[]
}

const token = new URLSearchParams(location.search).get('token') ?? ''

function fmt(v: unknown): string {
  return v === undefined || v === null || v === '' ? '—' : String(v)
}

function uptime(secs: number): string {
  const h = Math.floor(secs / 3600)
  const m = Math.floor((secs % 3600) / 60)
  const s = secs % 60
  return (h ? h + 'h ' : '') + m + 'm ' + s + 's'
}

function Badge({ ok, label }: { ok: boolean; label?: string }) {
  return (
    <span
      style={{
        display: 'inline-block',
        padding: '2px 8px',
        borderRadius: 999,
        fontSize: '0.72rem',
        fontWeight: 500,
        background: ok ? 'var(--green-bg)' : '#1f2937',
        color: ok ? 'var(--green)' : '#6b7280',
      }}
    >
      {label ?? (ok ? 'yes' : 'no')}
    </span>
  )
}

function Stat({ label, value }: { label: string; value: string | number }) {
  return (
    <div
      style={{
        background: 'var(--surface2)',
        border: '1px solid var(--border)',
        borderRadius: 'var(--radius-sm)',
        padding: '12px 16px',
        minWidth: 120,
      }}
    >
      <div style={{ fontSize: '0.68rem', color: 'var(--muted)', textTransform: 'uppercase', letterSpacing: '0.06em' }}>
        {label}
      </div>
      <div style={{ fontSize: '1.4rem', fontWeight: 600, color: '#f1f5f9', marginTop: 2, fontVariantNumeric: 'tabular-nums' }}>
        {value}
      </div>
    </div>
  )
}

function Card({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section
      style={{
        background: 'var(--surface)',
        border: '1px solid var(--border)',
        borderRadius: 'var(--radius)',
        padding: 16,
        marginBottom: 16,
      }}
    >
      <h2
        style={{
          fontSize: '0.72rem',
          fontWeight: 600,
          textTransform: 'uppercase',
          letterSpacing: '0.08em',
          color: '#94a3b8',
          marginBottom: 12,
        }}
      >
        {title}
      </h2>
      {children}
    </section>
  )
}

function Table({ headers, rows }: { headers: string[]; rows: React.ReactNode[][] }) {
  return (
    <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '0.82rem' }}>
      <thead>
        <tr>
          {headers.map((h) => (
            <th
              key={h}
              style={{
                textAlign: 'left',
                fontWeight: 500,
                color: 'var(--muted)',
                padding: '6px 10px',
                borderBottom: '1px solid var(--border)',
              }}
            >
              {h}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {rows.length === 0 ? (
          <tr>
            <td colSpan={headers.length} style={{ color: '#475569', padding: '10px' }}>
              无
            </td>
          </tr>
        ) : (
          rows.map((row, i) => (
            <tr key={i}>
              {row.map((cell, j) => (
                <td key={j} style={{ padding: '7px 10px', borderBottom: '1px solid #1a1f2e', color: '#cbd5e1' }}>
                  {cell}
                </td>
              ))}
            </tr>
          ))
        )}
      </tbody>
    </table>
  )
}

export default function App() {
  const [status, setStatus] = useState<Status | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let alive = true
    const load = async () => {
      try {
        const url = '/api/status' + (token ? '?token=' + encodeURIComponent(token) : '')
        const res = await fetch(url)
        if (!res.ok) throw new Error('HTTP ' + res.status)
        const d = await res.json()
        if (alive) {
          setStatus(d)
          setError(null)
        }
      } catch (e) {
        if (alive) setError(e instanceof Error ? e.message : String(e))
      }
    }
    load()
    const t = setInterval(load, 2000)
    return () => {
      alive = false
      clearInterval(t)
    }
  }, [])

  if (error) {
    return (
      <div>
        <h1 style={{ fontSize: '1.2rem', fontWeight: 600, marginBottom: 8 }}>uci_hub gateway</h1>
        <p style={{ color: '#f87171', fontSize: '0.85rem' }}>加载状态失败: {error}</p>
      </div>
    )
  }
  if (!status) {
    return (
      <div>
        <h1 style={{ fontSize: '1.2rem', fontWeight: 600 }}>uci_hub gateway</h1>
        <p style={{ color: 'var(--muted)', fontSize: '0.85rem' }}>加载中…</p>
      </div>
    )
  }

  return (
    <div>
      <h1 style={{ fontSize: '1.25rem', fontWeight: 600, color: 'var(--heading)', marginBottom: 4 }}>uci_hub gateway</h1>
      <p style={{ fontSize: '0.8rem', color: 'var(--muted)', marginBottom: 24 }}>
        {status.addr} — {status.version}
      </p>

      <Card title="Overview">
        <div style={{ display: 'flex', gap: 16, flexWrap: 'wrap' }}>
          <Stat label="Uptime" value={uptime(status.uptime_sec)} />
          <Stat label="Sessions" value={status.sessions.length} />
          <Stat label="Backends" value={status.backends.length} />
        </div>
      </Card>

      <Card title="Sessions">
        <Table
          headers={['ID', 'Engine type', 'Attached', 'Go count', 'Last active']}
          rows={status.sessions.map((s) => [
            <code key="id" style={{ fontSize: '0.75rem' }}>{s.id.slice(0, 8)}…</code>,
            fmt(s.engine_type),
            <Badge key="att" ok={s.attached} />,
            s.go_count,
            fmt(s.last_active),
          ])}
        />
      </Card>

      <Card title="Backends">
        <Table
          headers={['Address', 'Engine type', 'Sessions', 'Available']}
          rows={status.backends.map((b) => [
            <code key="addr" style={{ fontSize: '0.78rem' }}>{b.addr}</code>,
            fmt(b.engine_type),
            b.sessions,
            <Badge key="av" ok={b.available} />,
          ])}
        />
      </Card>
    </div>
  )
}
