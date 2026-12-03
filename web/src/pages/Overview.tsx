import { useState } from 'react'
import { rebaseWS } from '../base'
import { Badge, Button, Card, CapacityGrid, EmptyRow, Stat, Table, Td } from '../ui'
import type { Status } from '../types'

function uptime(secs: number): string {
  const h = Math.floor(secs / 3600)
  const m = Math.floor((secs % 3600) / 60)
  const s = secs % 60
  return (h ? `${h}h ` : '') + `${m}m ${s}s`
}

export default function Overview({ status }: { status: Status | null }) {
  const [code, setCode] = useState<string | null>(null)

  const copy = (text: string) => {
    navigator.clipboard?.writeText(text).then(
      () => {
        setCode('copied')
        setTimeout(() => setCode(null), 1600)
      },
      () => setCode('copy failed'),
    )
  }

  const s = status
  const initCmd = s?.init_cmd
  const attached = s?.sessions.filter((x) => x.attached).length ?? 0
  const available = s?.backends.filter((b) => b.available).length ?? 0
  // Derived from the browser address so a reverse-proxy prefix and https
  // termination are both respected.
  const wsURL = rebaseWS()

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card title="运行概览" subtitle="实时状态，每 2 秒刷新">
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))', gap: 24 }}>
          <Stat label="Uptime" value={s ? uptime(s.uptime_sec) : '—'} hint={s?.addr} />
          <Stat label="在线会话" value={s?.sessions.length ?? 0} hint={`${attached} 已连接`} tone={attached ? 'baize' : undefined} />
          <Stat label="算力后端" value={s?.backends.length ?? 0} hint={`${available} 可用`} tone={available ? 'baize' : undefined} />
          <Stat label="协议" value="uci_net/1" hint="WebSocket" />
        </div>
      </Card>

      <Card
        title="快速接入"
        subtitle="把下面命令作为引擎加载到棋类 GUI，或直接管道驱动"
        actions={
          <Button variant="primary" onClick={() => copy(`./uci_shell --addr ${wsURL}`)}>
            {code ?? '复制连接命令'}
          </Button>
        }
      >
        <pre
          style={{
            background: 'var(--ink-0)',
            border: '1px solid var(--line)',
            borderRadius: 'var(--r-md)',
            padding: '12px 14px',
            fontFamily: 'var(--mono)',
            fontSize: '0.78rem',
            color: 'var(--brass-hi)',
            overflowX: 'auto',
          }}
        >
          <code>./uci_shell --addr {wsURL}</code>
        </pre>
        <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 8 }}>
          WebSocket 与 Web 控制台共享同一端口；地址可省略协议前缀，<code style={{ fontFamily: 'var(--mono)' }}>HOST:11717</code> 会按 <code style={{ fontFamily: 'var(--mono)' }}>ws://</code> 处理。
        </p>

        <div style={{ marginTop: 18, paddingTop: 16, borderTop: '1px solid var(--line)' }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12, flexWrap: 'wrap' }}>
            <div>
              <div style={{ fontSize: '0.82rem', color: 'var(--ivory)' }}>一次性 init：GUI 不能传参数时用</div>
              <div style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 4 }}>
                先运行 init 把地址和令牌写入二进制同级的 <code style={{ fontFamily: 'var(--mono)' }}>shell.toml</code>，之后在 GUI 里直接选择 uci_shell 即可，启动时自动读取。
              </div>
            </div>
            {initCmd && (
              <Button onClick={() => copy(initCmd)}>{code === 'copied' ? '已复制' : '复制 init 命令'}</Button>
            )}
          </div>
          <pre
            style={{
              marginTop: 10,
              background: 'var(--ink-0)',
              border: '1px solid var(--line)',
              borderRadius: 'var(--r-md)',
              padding: '12px 14px',
              fontFamily: 'var(--mono)',
              fontSize: '0.78rem',
              color: 'var(--brass-hi)',
              overflowX: 'auto',
            }}
          >
            <code>{initCmd ?? `./uci_shell init --addr ${wsURL}`}</code>
          </pre>
          {initCmd && (
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 8 }}>
              之后不带参数运行 <code style={{ fontFamily: 'var(--mono)' }}>./uci_shell</code>（Windows 为 <code style={{ fontFamily: 'var(--mono)' }}>uci_shell.exe</code>），或在 GUI 的「添加引擎」里直接选这个可执行文件、参数留空。
            </p>
          )}
        </div>
      </Card>

      <Card title="在线会话" subtitle="按最近活跃排序">
        <Table headers={['会话 ID', '引擎类型', '状态', 'Go 次数', '最近活跃']}>
          {!s || s.sessions.length === 0 ? (
            <EmptyRow colSpan={5} text="暂无在线会话 — 客户端连接后自动出现" />
          ) : (
            [...s.sessions]
              .sort((a, b) => a.last_active.localeCompare(b.last_active))
              .map((x) => (
                <tr key={x.id}>
                  <Td mono>{x.id.slice(0, 8)}…</Td>
                  <Td>{x.engine_type || '—'}</Td>
                  <Td>
                    {x.attached ? <Badge tone="baize">已连接</Badge> : <Badge tone="amber">保留中</Badge>}
                  </Td>
                  <Td mono>{x.go_count}</Td>
                  <Td mono>{x.last_active} 前</Td>
                </tr>
              ))
          )}
        </Table>
      </Card>

      <Card title="算力后端健康" subtitle="方块数量表示并发上限，亮色为已占用，满载变红">
        <Table headers={['名称', '地址', '并发上限', '会话', '状态']}>
          {!s || s.backends.length === 0 ? (
            <EmptyRow colSpan={5} text="尚未配置后端 — 在「算力后端」中添加" />
          ) : (
            s.backends.map((b) => (
              <tr key={b.addr}>
                <Td>{b.name || '—'}</Td>
                <Td mono>{b.addr}</Td>
                <Td>
                  <CapacityGrid used={b.sessions} max={b.max_sessions} />
                </Td>
                <Td mono>{b.sessions}</Td>
                <Td>
                  {b.available ? <Badge tone="baize">可用</Badge> : <Badge tone="clay">满载</Badge>}
                </Td>
              </tr>
            ))
          )}
        </Table>
      </Card>
    </div>
  )
}
