import { useEffect, useState } from 'react'
import { api } from '../api'
import { Badge, CapacityGrid, Card, Dot, EmptyRow, Stat, Table, Td } from '../ui'
import type { EngineConfig, SourceStatus, Status } from '../types'

function uptime(secs: number): string {
  const h = Math.floor(secs / 3600)
  const m = Math.floor((secs % 3600) / 60)
  const s = secs % 60
  return (h ? `${h}h ` : '') + `${m}m ${s}s`
}

function sourceKind(s: SourceStatus) {
  if (s.kind === 'engine') {
    return <Badge tone="brass">本地引擎</Badge>
  }
  return <Badge tone="slate">拨入算力</Badge>
}

export default function Overview({ status }: { status: Status | null }) {
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [engines, setEngines] = useState<EngineConfig[]>([])

  useEffect(() => {
    const load = () =>
      api.engines
        .list()
        .then(setEngines)
        .catch(() => {})
    load()
    const t = setInterval(load, 4000)
    return () => clearInterval(t)
  }, [])

  const toggle = (s: SourceStatus) => {
    setBusy(s.id)
    setError(null)
    if (s.kind === 'engine') {
      const next = engines.map((e) => (e.id === s.id ? { ...e, disabled: s.enabled } : e))
      api.engines
        .set(next)
        .then(setEngines)
        .catch((e: unknown) => setError(String(e)))
        .finally(() => setBusy(null))
      return
    }
    api.providers
      .setDisabled(s.id, s.enabled)
      .catch((e: unknown) => setError(String(e)))
      .finally(() => setBusy(null))
  }

  const s = status
  const available = s?.sources.filter((x) => x.available).length ?? 0
  const seats = s?.sources.reduce((n, x) => n + (x.capacity || 0), 0) ?? 0
  const used = s?.sources.reduce((n, x) => n + x.load, 0) ?? 0

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card title="运行概览" subtitle="实时状态，每 2 秒刷新">
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))', gap: 24 }}>
          <Stat label="Uptime" value={s ? uptime(s.uptime_sec) : '—'} hint={s?.addr} />
          <Stat label="在线会话" value={s?.sessions.length ?? 0} hint={`${used} 个算力席位在用`} tone={used ? 'baize' : undefined} />
          <Stat label="算力来源" value={s?.sources.length ?? 0} hint={`${available} 个可用`} tone={available ? 'baize' : 'clay'} />
          <Stat label="总席位" value={seats || '—'} hint="0 表示不限额" />
          <Stat label="协议" value="ws-ucinet/1" hint="WebSocket · JSON 信封" />
        </div>
      </Card>

      <Card
        title="算力来源"
        subtitle="本地引擎与拨入的算力端，只有启用的参与调度，按会话粒度分配"
        actions={error ? <span style={{ color: 'var(--clay)', fontSize: '0.74rem' }}>{error}</span> : undefined}
      >
        <Table headers={['来源', '类型', '席位', '已用', '待命链接', '状态', '操作']}>
          {s?.sources.length ? (
            s.sources.map((src) => (
              <tr key={`${src.kind}:${src.id}`}>
                <Td mono>{src.name}</Td>
                <Td>{sourceKind(src)}</Td>
                <Td mono>{src.capacity || '∞'}</Td>
                <Td>
                  <CapacityGrid used={src.load} max={src.capacity || undefined} />
                </Td>
                <Td mono>{src.kind === 'provider' ? src.parked ?? 0 : '—'}</Td>
                <Td>
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                    <Dot tone={src.available ? 'baize' : src.enabled ? 'amber' : 'clay'} />
                    {src.available ? '可接单' : src.enabled ? '满载/等待' : '已停用'}
                  </span>
                </Td>
                <Td>
                  <button
                    onClick={() => toggle(src)}
                    disabled={busy === src.id}
                    style={{
                      background: 'transparent',
                      border: '1px solid var(--line-mid)',
                      borderRadius: 'var(--r-sm)',
                      padding: '3px 9px',
                      fontSize: '0.72rem',
                      color: src.enabled ? 'var(--clay)' : 'var(--baize)',
                    }}
                  >
                    {src.enabled ? '停用' : '启用'}
                  </button>
                </Td>
              </tr>
            ))
          ) : (
            <EmptyRow colSpan={7} text="还没有算力。启动一个算力端：uci_shell --addr ... --mode server --engine-path ENGINE" />
          )}
        </Table>
      </Card>

      <Card title="在线会话" subtitle="每个客户端 shell 占一个席位">
        <Table headers={['会话', '落点', '命令', 'go', '最后活动']}>
          {s?.sessions.length ? (
            s.sessions.map((x) => (
              <tr key={x.id}>
                <Td mono>{x.id.slice(0, 8)}</Td>
                <Td mono>{x.backend || '等待算力'}</Td>
                <Td mono>{x.commands}</Td>
                <Td mono>{x.go_count}</Td>
                <Td mono>{x.last_active} ago</Td>
              </tr>
            ))
          ) : (
            <EmptyRow colSpan={5} text="暂无会话。客户端 shell 连上后会显示在这里。" />
          )}
        </Table>
      </Card>

      <Card title="端口速查" subtitle="两个协议、四种端口，按身份配对">
        <Table headers={['设备 / 模式', '公口（用电器）', '母口（供电器）']}>
          <tr>
            <Td mono>原生 UCI 引擎</Td>
            <Td>—</Td>
            <Td>stdio-uci</Td>
          </tr>
          <tr>
            <Td mono>棋类界面</Td>
            <Td>stdio-uci</Td>
            <Td>—</Td>
          </tr>
          <tr>
            <Td mono>uci_shell --mode client</Td>
            <Td>ws-ucinet（拨出）</Td>
            <Td>stdio-uci</Td>
          </tr>
          <tr>
            <Td mono>uci_shell --mode server</Td>
            <Td>stdio-uci（拉起引擎）</Td>
            <Td>ws-ucinet（拨出）</Td>
          </tr>
          <tr>
            <Td mono>uci_gateway</Td>
            <Td>stdio-uci（本地引擎）、ws-ucinet（接收拨入算力）</Td>
            <Td>ws-ucinet（服务拨入客户端）</Td>
          </tr>
        </Table>
        <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 10 }}>
          公母由 HELLO 声明的身份决定，与谁发起 TCP/WebSocket 连接无关；网关只监听，客户端与算力端都拨进来。
        </p>
      </Card>
    </div>
  )
}
