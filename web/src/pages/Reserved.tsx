import { useEffect, useState } from 'react'
import { api } from '../api'
import { Badge, Card } from '../ui'
import type { BillingInfo, TenantsInfo } from '../types'

function Reserved({ items }: { items: { title: string; desc: string }[] }) {
  return (
    <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))', gap: 12 }}>
      {items.map((it) => (
        <div
          key={it.title}
          style={{
            border: '1px dashed var(--line-strong)',
            borderRadius: 'var(--r-md)',
            padding: '14px 16px',
            background: 'repeating-linear-gradient(135deg, transparent 0 8px, rgba(236,228,214,.015) 8px 16px)',
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
            <span style={{ fontWeight: 500 }}>{it.title}</span>
            <Badge tone="slate">预留</Badge>
          </div>
          <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 6, lineHeight: 1.5 }}>{it.desc}</p>
        </div>
      ))}
    </div>
  )
}

export function Billing() {
  const [b, setB] = useState<BillingInfo | null>(null)
  useEffect(() => {
    const ctrl = new AbortController()
    api.billing(ctrl.signal).then(setB).catch((e: unknown) => {
      if (e instanceof DOMException && e.name === 'AbortError') return
    })
    return () => ctrl.abort()
  }, [])
  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card title="计量与计费" subtitle="当前已按会话计量 go 次数、bestmove 次数与搜索时长；账本与定价为后续阶段预留。">
        <div style={{ display: 'flex', gap: 24, marginBottom: 18, fontSize: '0.8rem' }}>
          <span>
            <span style={{ color: 'var(--slate)' }}>计量：</span>
            {b?.enabled ? <Badge tone="baize">已启用</Badge> : <Badge tone="slate">未启用</Badge>}
          </span>
          <span>
            <span style={{ color: 'var(--slate)' }}>口径：</span>
            <code style={{ fontFamily: 'var(--mono)' }}>{b?.metering ?? '—'}</code>
          </span>
        </div>
        <Reserved
          items={[
            { title: '用量账本', desc: '按租户 / token 汇总的时长与调用次数，支持按日导出。接口：GET /api/billing → ledger' },
            { title: '定价方案', desc: '按时长或次数计价，支持阶梯与包月。接口：GET /api/billing → plans' },
            { title: '账单与对账', desc: '周期出账、余额提醒、对账导出（CSV / JSONL）。' },
          ]}
        />
      </Card>
    </div>
  )
}

export function Tenants() {
  const [t, setT] = useState<TenantsInfo | null>(null)
  useEffect(() => {
    const ctrl = new AbortController()
    api.tenants(ctrl.signal).then(setT).catch((e: unknown) => {
      if (e instanceof DOMException && e.name === 'AbortError') return
    })
    return () => ctrl.abort()
  }, [])
  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card title="租户" subtitle="当前为单租户模式（共享 token）。多租户切面为后续阶段预留，接口形态已固定。">
        <div style={{ marginBottom: 18, fontSize: '0.8rem' }}>
          <span style={{ color: 'var(--slate)' }}>多租户：</span>
          {t?.enabled ? <Badge tone="baize">已启用</Badge> : <Badge tone="slate">未启用</Badge>}
          <span style={{ color: 'var(--slate)', marginLeft: 18 }}>租户数：</span>
          <code style={{ fontFamily: 'var(--mono)' }}>{t?.tenants.length ?? 0}</code>
        </div>
        <Reserved
          items={[
            { title: '租户与 token', desc: '每个租户独立 token，可吊销与轮换。接口：GET /api/tenants' },
            { title: '配额', desc: '按租户限制并发会话数、时长与引擎类型。接口：GET /api/tenants → quota' },
            { title: '隔离', desc: '租户专属后端池与调度策略，跨级联透传租户身份。' },
          ]}
        />
      </Card>
    </div>
  )
}
