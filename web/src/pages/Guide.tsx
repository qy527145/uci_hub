import { useEffect, useState } from 'react'
import { api } from '../api'
import { rebaseText, rebaseWS } from '../base'
import { Button, Card } from '../ui'
import type { Guide as GuideInfo } from '../types'

function Command({ label, text, tone }: { label: string; text: string; tone?: 'brass' }) {
  const [copied, setCopied] = useState(false)
  const copy = () => {
    navigator.clipboard?.writeText(text).then(
      () => {
        setCopied(true)
        setTimeout(() => setCopied(false), 1500)
      },
      () => setCopied(false),
    )
  }
  return (
    <div style={{ marginTop: 14 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}>
        <div style={{ fontSize: '0.76rem', color: 'var(--slate)' }}>{label}</div>
        <Button onClick={copy}>{copied ? '已复制' : '复制'}</Button>
      </div>
      <pre
        style={{
          marginTop: 6,
          background: 'var(--ink-0)',
          border: '1px solid var(--line)',
          borderRadius: 'var(--r-md)',
          padding: '12px 14px',
          fontFamily: 'var(--mono)',
          fontSize: '0.78rem',
          color: tone === 'brass' ? 'var(--brass-hi)' : 'var(--ivory-dim)',
          overflowX: 'auto',
          whiteSpace: 'pre-wrap',
          wordBreak: 'break-all',
        }}
      >
        <code>{text}</code>
      </pre>
    </div>
  )
}

export default function Guide() {
  const [info, setInfo] = useState<GuideInfo | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    api
      .guide()
      .then(setInfo)
      .catch((e: unknown) => setError(String(e)))
  }, [])

  // Everything is rebased onto the address the page was actually loaded from,
  // so a reverse-proxy prefix and TLS termination both survive.
  const ws = rebaseWS(info?.ws_url)
  const rebase = (cmd: string) => rebaseText(cmd, info?.ws_url, ws)

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card title="客户端 shell" subtitle="棋类 GUI 把它当普通引擎加载；它把 stdio-uci 母口给 GUI，用 ws-ucinet 公口拨向网关">
        <Command label="直接运行" text={rebase(info?.client_cmd ?? `./uci_shell --addr ${ws}`)} tone="brass" />
        <Command label="一次性 init（GUI 不能传参数时）" text={rebase(info?.client_init ?? `./uci_shell init --addr ${ws}`)} />
        <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 10 }}>
          init 把地址和令牌写入二进制同级的 <code style={{ fontFamily: 'var(--mono)' }}>shell.toml</code>，之后在 GUI 里直接选择
          uci_shell 即可，启动时自动读取。
        </p>
      </Card>

      <Card title="算力端 shell" subtitle="把这台机器的引擎变成网关的算力；它用 ws-ucinet 母口拨向网关，用 stdio-uci 公口拉起引擎">
        <Command
          label="直接运行"
          text={rebase(info?.compute_cmd ?? `./uci_shell --addr ${ws} --mode server --engine-path ENGINE_PATH`)}
          tone="brass"
        />
        <Command
          label="一次性 init"
          text={rebase(info?.compute_init ?? `./uci_shell init --addr ${ws} --mode server --engine-path ENGINE_PATH`)}
        />
        <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 10 }}>
          一个 <code style={{ fontFamily: 'var(--mono)' }}>--slots</code> 链接对应一个并发会话；引擎在网关第一次发命令时才拉起，
          空闲链接不占资源。算力机可以在 NAT 后面，是它拨出去，网关从不回拨。
        </p>
      </Card>

      <Card title="端口模型" subtitle="公母由身份决定，与连接方向无关">
        <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '0.8rem' }}>
          <tbody>
            {[
              ['uci_shell --mode client', 'stdio-uci 母口（GUI 接入）', 'ws-ucinet 公口（拨向网关）'],
              ['uci_shell --mode server', 'stdio-uci 公口（拉起引擎）', 'ws-ucinet 母口（拨向网关）'],
              ['uci_gateway', 'stdio-uci 公口（本地引擎）', 'ws-ucinet 母口（服务拨入的客户端）'],
            ].map(([a, b, c]) => (
              <tr key={a}>
                <td style={{ padding: '8px 0', fontFamily: 'var(--mono)', color: 'var(--ivory-dim)' }}>{a}</td>
                <td style={{ padding: '8px 12px', color: 'var(--slate)' }}>{b}</td>
                <td style={{ padding: '8px 12px', color: 'var(--slate)' }}>{c}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </Card>

      {info?.downloads?.length ? (
        <Card title="下载" subtitle={`${ws} 端口上的二进制`}>
          <ul style={{ display: 'grid', gap: 6, fontSize: '0.8rem' }}>
            {info.downloads.map((f) => (
              <li key={f}>
                <a href={`downloads/${f}`}>{f}</a>
              </li>
            ))}
          </ul>
        </Card>
      ) : null}

      {error && <div style={{ color: 'var(--clay)', fontSize: '0.8rem' }}>{error}</div>}
    </div>
  )
}
