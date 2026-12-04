import type { CSSProperties, ReactNode } from 'react'
import { useEffect, useRef, useState } from 'react'

/* ── Card ─────────────────────────────────────────────────────────────── */

export function Card({
  title,
  subtitle,
  actions,
  children,
  style,
}: {
  title?: string
  subtitle?: string
  actions?: ReactNode
  children: ReactNode
  style?: CSSProperties
}) {
  return (
    <section
      style={{
        background: 'var(--ink-1)',
        border: '1px solid var(--line)',
        borderRadius: 'var(--r-lg)',
        padding: '18px 20px',
        minWidth: 0,
        animation: 'fadeUp .25s ease both',
        ...style,
      }}
    >
      {(title || actions) && (
        <header
          style={{
            display: 'flex',
            alignItems: 'baseline',
            justifyContent: 'space-between',
            gap: 12,
            marginBottom: 14,
          }}
        >
          <div>
            {title && (
              <h2
                style={{
                  fontFamily: 'var(--serif)',
                  fontSize: '1.02rem',
                  fontWeight: 600,
                  letterSpacing: '0.01em',
                  color: 'var(--ivory)',
                }}
              >
                {title}
              </h2>
            )}
            {subtitle && (
              <p style={{ fontSize: '0.76rem', color: 'var(--slate)', marginTop: 2 }}>{subtitle}</p>
            )}
          </div>
          {actions && <div style={{ display: 'flex', gap: 8, flexShrink: 0 }}>{actions}</div>}
        </header>
      )}
      {children}
    </section>
  )
}

/* ── Stat ─────────────────────────────────────────────────────────────── */

export function Stat({ label, value, hint, tone }: { label: string; value: ReactNode; hint?: string; tone?: 'brass' | 'baize' | 'clay' }) {
  const color =
    tone === 'brass' ? 'var(--brass)' : tone === 'baize' ? 'var(--baize)' : tone === 'clay' ? 'var(--clay)' : 'var(--ivory)'
  return (
    <div style={{ minWidth: 0 }}>
      <div
        style={{
          fontSize: '0.68rem',
          textTransform: 'uppercase',
          letterSpacing: '0.1em',
          color: 'var(--slate)',
          marginBottom: 6,
        }}
      >
        {label}
      </div>
      <div
        style={{
          fontFamily: 'var(--serif)',
          fontSize: '2rem',
          lineHeight: 1,
          fontWeight: 600,
          color,
          fontVariantNumeric: 'tabular-nums',
          letterSpacing: '-0.01em',
        }}
      >
        {value}
      </div>
      {hint && <div style={{ fontSize: '0.72rem', color: 'var(--slate-dim)', marginTop: 6 }}>{hint}</div>}
    </div>
  )
}

/* ── Badge ────────────────────────────────────────────────────────────── */

export function Badge({ tone, children }: { tone: 'baize' | 'amber' | 'clay' | 'slate' | 'brass'; children: ReactNode }) {
  const map = {
    baize: { c: 'var(--baize)', bg: 'var(--baize-soft)' },
    amber: { c: 'var(--amber)', bg: 'var(--amber-soft)' },
    clay: { c: 'var(--clay)', bg: 'var(--clay-soft)' },
    brass: { c: 'var(--brass)', bg: 'var(--brass-soft)' },
    slate: { c: 'var(--slate)', bg: 'rgba(119,128,143,.1)' },
  }[tone]
  return (
    <span
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: 5,
        padding: '1.5px 7px',
        borderRadius: 999,
        fontSize: '0.7rem',
        fontWeight: 500,
        letterSpacing: '0.02em',
        color: map.c,
        background: map.bg,
        border: `1px solid ${map.c}33`,
        whiteSpace: 'nowrap',
      }}
    >
      {children}
    </span>
  )
}

export function Dot({ tone }: { tone: 'baize' | 'amber' | 'clay' }) {
  const c = tone === 'baize' ? 'var(--baize)' : tone === 'amber' ? 'var(--amber)' : 'var(--clay)'
  return (
    <span
      style={{
        width: 6,
        height: 6,
        borderRadius: '50%',
        background: c,
        boxShadow: `0 0 0 3px ${c}22`,
        display: 'inline-block',
        animation: tone === 'clay' ? 'pulse 1.6s ease-in-out infinite' : undefined,
      }}
    />
  )
}

/* ── Session grid: sessions as board squares ──────────────────────────── */

// SessionGrid draws one square per session slot. With a real limit every one is
// drawn; without one (unlimited) it draws used seats plus a few spare, which
// is a hint rather than a bound.
export function SessionGrid({ used, max }: { used: number; max?: number }) {
  const limited = max !== undefined && max > 0
  const total = limited ? Math.min(max, 32) : Math.min(Math.max(used + 4, 8), 32)
  const full = limited && used >= max
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
      <div style={{ display: 'flex', gap: 3, flexWrap: 'wrap', maxWidth: 190 }}>
        {Array.from({ length: total }, (_, i) => {
          const filled = i < used
          return (
            <span
              key={i}
              title={filled ? '占用' : '空闲'}
              style={{
                width: 10,
                height: 10,
                borderRadius: 2,
                background: filled ? (full ? 'var(--clay)' : 'var(--brass)') : 'transparent',
                border: `1px solid ${filled ? (full ? 'var(--clay)' : 'var(--brass)') : 'var(--line-strong)'}`,
                opacity: filled ? 0.9 : 0.55,
                transition: 'all .15s ease',
              }}
            />
          )
        })}
      </div>
      <span style={{ fontSize: '0.7rem', color: full ? 'var(--clay)' : 'var(--slate)', fontFamily: 'var(--mono)', whiteSpace: 'nowrap' }}>
        {limited ? `${used}/${max}` : used > 0 ? `${used}` : '—'}
      </span>
    </div>
  )
}

/* ── Button ───────────────────────────────────────────────────────────── */

export function Button({
  children,
  onClick,
  variant = 'ghost',
  type = 'button',
  disabled,
  style,
}: {
  children: ReactNode
  onClick?: () => void
  variant?: 'primary' | 'ghost' | 'danger'
  type?: 'button' | 'submit'
  disabled?: boolean
  style?: CSSProperties
}) {
  const [hover, setHover] = useState(false)
  const base: CSSProperties = {
    padding: '7px 14px',
    borderRadius: 'var(--r-md)',
    fontSize: '0.8rem',
    fontWeight: 500,
    border: '1px solid transparent',
    transition: 'all .15s ease',
    opacity: disabled ? 0.45 : 1,
    cursor: disabled ? 'not-allowed' : 'pointer',
    ...style,
  }
  const variants = {
    primary: {
      background: hover ? 'var(--brass-hi)' : 'var(--brass)',
      color: '#1a1408',
      border: '1px solid var(--brass)',
    },
    ghost: {
      background: hover ? 'var(--ink-4)' : 'var(--ink-3)',
      color: 'var(--ivory)',
      border: '1px solid var(--line-mid)',
    },
    danger: {
      background: hover ? 'var(--clay-soft)' : 'transparent',
      color: 'var(--clay)',
      border: '1px solid rgba(209,104,92,.3)',
    },
  } as const
  return (
    <button
      type={type}
      onClick={onClick}
      disabled={disabled}
      onMouseEnter={() => setHover(true)}
      onMouseLeave={() => setHover(false)}
      style={{ ...base, ...variants[variant] }}
    >
      {children}
    </button>
  )
}

/* ── Field / Input / Select / Segmented ───────────────────────────────── */

const controlStyle: CSSProperties = {
  width: '100%',
  padding: '8px 11px',
  background: 'var(--ink-0)',
  border: '1px solid var(--line-mid)',
  borderRadius: 'var(--r-md)',
  fontSize: '0.82rem',
  outline: 'none',
}

export function Field({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) {
  return (
    <label style={{ display: 'block' }}>
      <div style={{ fontSize: '0.72rem', color: 'var(--slate)', marginBottom: 5, letterSpacing: '0.02em' }}>{label}</div>
      {children}
      {hint && <div style={{ fontSize: '0.68rem', color: 'var(--slate-dim)', marginTop: 4 }}>{hint}</div>}
    </label>
  )
}

export function Input(props: React.InputHTMLAttributes<HTMLInputElement>) {
  const [focus, setFocus] = useState(false)
  return (
    <input
      {...props}
      style={{
        ...controlStyle,
        borderColor: focus ? 'var(--brass-line)' : 'var(--line-mid)',
        boxShadow: focus ? '0 0 0 3px var(--brass-soft)' : undefined,
        transition: 'border-color .15s, box-shadow .15s',
        fontFamily: 'var(--mono)',
        ...props.style,
      }}
      onFocus={(e) => {
        setFocus(true)
        props.onFocus?.(e)
      }}
      onBlur={(e) => {
        setFocus(false)
        props.onBlur?.(e)
      }}
    />
  )
}

export function Select({
  value,
  onChange,
  options,
}: {
  value: string
  onChange: (v: string) => void
  options: { value: string; label: string }[]
}) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const onDoc = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDoc)
    return () => document.removeEventListener('mousedown', onDoc)
  }, [])
  const current = options.find((o) => o.value === value)
  return (
    <div ref={ref} style={{ position: 'relative' }}>
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        style={{
          ...controlStyle,
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          textAlign: 'left',
          borderColor: open ? 'var(--brass-line)' : 'var(--line-mid)',
        }}
      >
        <span>{current?.label ?? value}</span>
        <span style={{ color: 'var(--slate)', fontSize: '0.7rem', transform: open ? 'rotate(180deg)' : undefined, transition: 'transform .15s' }}>
          ▾
        </span>
      </button>
      {open && (
        <div
          style={{
            position: 'absolute',
            zIndex: 30,
            top: 'calc(100% + 4px)',
            left: 0,
            right: 0,
            background: 'var(--ink-2)',
            border: '1px solid var(--line-strong)',
            borderRadius: 'var(--r-md)',
            padding: 4,
            boxShadow: '0 12px 32px rgba(0,0,0,.5)',
            animation: 'fadeUp .12s ease both',
          }}
        >
          {options.map((o) => (
            <button
              key={o.value}
              type="button"
              onClick={() => {
                onChange(o.value)
                setOpen(false)
              }}
              style={{
                display: 'block',
                width: '100%',
                textAlign: 'left',
                padding: '7px 10px',
                borderRadius: 'var(--r-sm)',
                border: 'none',
                background: o.value === value ? 'var(--brass-soft)' : 'transparent',
                color: o.value === value ? 'var(--brass-hi)' : 'var(--ivory-dim)',
                fontSize: '0.8rem',
              }}
              onMouseEnter={(e) => {
                if (o.value !== value) e.currentTarget.style.background = 'var(--ink-3)'
              }}
              onMouseLeave={(e) => {
                if (o.value !== value) e.currentTarget.style.background = 'transparent'
              }}
            >
              {o.label}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

export function Segmented({
  value,
  onChange,
  options,
}: {
  value: string
  onChange: (v: string) => void
  options: { value: string; label: string }[]
}) {
  return (
    <div
      role="group"
      aria-label="选项"
      style={{
        display: 'inline-flex',
        background: 'var(--ink-0)',
        border: '1px solid var(--line-mid)',
        borderRadius: 'var(--r-md)',
        padding: 3,
        gap: 2,
      }}
    >
      {options.map((o) => {
        const active = o.value === value
        return (
          <button
            key={o.value}
            type="button"
            aria-pressed={active}
            onClick={() => onChange(o.value)}
            style={{
              padding: '5px 11px',
              border: 'none',
              borderRadius: 'var(--r-sm)',
              fontSize: '0.76rem',
              background: active ? 'var(--brass-soft)' : 'transparent',
              color: active ? 'var(--brass-hi)' : 'var(--slate)',
              transition: 'all .15s ease',
            }}
          >
            {o.label}
          </button>
        )
      })}
    </div>
  )
}

/* ── Table ────────────────────────────────────────────────────────────── */

export function Table({ headers, children }: { headers: string[]; children: ReactNode }) {
  return (
    <div style={{ overflowX: 'auto' }}>
      <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '0.8rem' }}>
        <thead>
          <tr>
            {headers.map((h) => (
              <th
                key={h}
                style={{
                  textAlign: 'left',
                  fontWeight: 500,
                  color: 'var(--slate)',
                  fontSize: '0.68rem',
                  textTransform: 'uppercase',
                  letterSpacing: '0.07em',
                  padding: '0 12px 8px',
                  borderBottom: '1px solid var(--line)',
                  whiteSpace: 'nowrap',
                }}
              >
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}

export function Td({ children, mono, style }: { children: ReactNode; mono?: boolean; style?: CSSProperties }) {
  return (
    <td
      style={{
        padding: '10px 12px',
        borderBottom: '1px solid var(--line)',
        color: 'var(--ivory-dim)',
        fontFamily: mono ? 'var(--mono)' : undefined,
        fontSize: mono ? '0.76rem' : undefined,
        verticalAlign: 'middle',
        ...style,
      }}
    >
      {children}
    </td>
  )
}

export function EmptyRow({ colSpan, text }: { colSpan: number; text: string }) {
  return (
    <tr>
      <td
        colSpan={colSpan}
        style={{ padding: '28px 12px', textAlign: 'center', color: 'var(--slate-dim)', fontSize: '0.8rem' }}
      >
        {text}
      </td>
    </tr>
  )
}

/* ── Modal ────────────────────────────────────────────────────────────── */

export function Modal({ open, title, onClose, children }: { open: boolean; title: string; onClose: () => void; children: ReactNode }) {
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [open, onClose])
  if (!open) return null
  return (
    <div
      onClick={onClose}
      style={{
        position: 'fixed',
        inset: 0,
        background: 'rgba(6,8,11,.7)',
        backdropFilter: 'blur(3px)',
        display: 'grid',
        placeItems: 'center',
        zIndex: 50,
        animation: 'fadeUp .15s ease both',
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
        style={{
          width: 460,
          maxWidth: 'calc(100vw - 32px)',
          background: 'var(--ink-1)',
          border: '1px solid var(--line-strong)',
          borderRadius: 'var(--r-lg)',
          padding: 22,
          boxShadow: '0 24px 64px rgba(0,0,0,.6)',
        }}
      >
        <h3 style={{ fontFamily: 'var(--serif)', fontSize: '1.1rem', marginBottom: 16 }}>{title}</h3>
        {children}
      </div>
    </div>
  )
}

/* ── Toast ────────────────────────────────────────────────────────────── */

export function useToast() {
  const [toast, setToast] = useState<{ msg: string; tone: 'baize' | 'clay' } | null>(null)
  const show = (msg: string, tone: 'baize' | 'clay' = 'baize') => {
    setToast({ msg, tone })
    setTimeout(() => setToast(null), 2600)
  }
  const node = toast ? (
    <div
      style={{
        position: 'fixed',
        bottom: 24,
        right: 24,
        zIndex: 60,
        padding: '10px 16px',
        borderRadius: 'var(--r-md)',
        background: 'var(--ink-2)',
        border: `1px solid ${toast.tone === 'baize' ? 'rgba(111,191,139,.4)' : 'rgba(209,104,92,.4)'}`,
        color: toast.tone === 'baize' ? 'var(--baize)' : 'var(--clay)',
        fontSize: '0.8rem',
        boxShadow: '0 12px 32px rgba(0,0,0,.5)',
        animation: 'fadeUp .2s ease both',
      }}
    >
      {toast.msg}
    </div>
  ) : null
  return { show, node }
}
