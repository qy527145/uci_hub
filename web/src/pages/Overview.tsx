import { Badge, SessionGrid, Card, Dot, EmptyRow, Stat, Table, Td } from '../ui'
import type { SourceStatus, Status } from '../types'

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
  const s = status
  const available = s?.sources.filter((x) => x.available).length ?? 0
  const sources = s?.sources.length ?? 0
  // Only enabled sources take jobs, so the capacity roll-up ignores disabled
  // ones: counting a stopped 8-seat engine made idle capacity read 2/10.
  const enabled = s?.sources.filter((x) => x.enabled) ?? []
  const unlimited = enabled.some((x) => !x.max_sessions)
  const totalSeats = enabled.reduce((n, x) => n + (x.max_sessions || 0), 0)
  const freeSeats = enabled.reduce((n, x) => n + Math.max(0, (x.max_sessions || 0) - x.load), 0)
  const used = s?.sources.reduce((n, x) => n + x.load, 0) ?? 0

  return (
    <div style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr)', gap: 18 }}>
      <Card title="运行概览" subtitle="实时状态，每 2 秒刷新">
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))', gap: 24 }}>
          <Stat label="Uptime" value={s ? uptime(s.uptime_sec) : '—'} hint={s?.addr} />
          <Stat label="在线会话" value={s?.sessions.length ?? 0} hint={`${used} 个会话在用`} tone={used ? 'baize' : undefined} />
          <Stat
            label="算力来源"
            value={s ? `${available}/${sources}` : '—'}
            hint={`${available} 个可用`}
            tone={available ? 'baize' : 'clay'}
          />
          <Stat
            label="会话上限合计"
            value={!s || !enabled.length ? '0' : unlimited ? '∞' : `${freeSeats}/${totalSeats}`}
            hint={!s || !enabled.length ? '没有启用的算力' : unlimited ? '含不限额的算力' : '可用 / 总计'}
          />
          <Stat label="协议" value="ws-ucinet/1" hint="WebSocket · JSON 信封" />
        </div>
      </Card>

      <Card
        title="算力来源"
        subtitle="本地引擎与拨入的算力端，只有启用的参与调度；开关在管理后台"
      >
        <Table headers={['来源', '类型', '会话上限', '已用', '待命链接', '状态']}>
          {s?.sources.length ? (
            s.sources.map((src) => (
              <tr key={`${src.kind}:${src.id}`}>
                <Td mono>{src.name}</Td>
                <Td>{sourceKind(src)}</Td>
                <Td mono>{src.max_sessions || '∞'}</Td>
                <Td>
                  <SessionGrid used={src.load} max={src.max_sessions || undefined} />
                </Td>
                <Td mono>{src.kind === 'provider' ? src.parked ?? 0 : '—'}</Td>
                <Td>
                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                    <Dot tone={src.available ? 'baize' : src.enabled ? 'amber' : 'clay'} />
                    {src.available ? '可接单' : src.enabled ? '满载/等待' : '已停用'}
                  </span>
                </Td>
              </tr>
            ))
          ) : (
            <EmptyRow colSpan={6} text="还没有算力。启动一个算力端：uci_cli --addr ... --mode server --engine-path ENGINE" />
          )}
        </Table>
      </Card>

      <Card title="在线会话" subtitle="每个客户端 shell 占用一个会话">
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
            <Td mono>uci_cli --mode client</Td>
            <Td>ws-ucinet（拨出）</Td>
            <Td>stdio-uci</Td>
          </tr>
          <tr>
            <Td mono>uci_cli --mode server</Td>
            <Td>stdio-uci（拉起引擎）</Td>
            <Td>ws-ucinet（拨出）</Td>
          </tr>
          <tr>
            <Td mono>uci_hub</Td>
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
