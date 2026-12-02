import { useEffect, useState } from 'react'
import { api } from '../api'
import { Badge, Card } from '../ui'
import type { ServerGuide } from '../types'

function Code({ children }: { children: string }) {
  const [done, setDone] = useState(false)
  return (
    <div style={{ position: 'relative' }}>
      <pre
        style={{
          background: 'var(--ink-0)',
          border: '1px solid var(--line)',
          borderRadius: 'var(--r-md)',
          padding: '12px 76px 12px 14px',
          fontFamily: 'var(--mono)',
          fontSize: '0.76rem',
          color: 'var(--ivory-dim)',
          whiteSpace: 'pre-wrap',
          wordBreak: 'break-all',
        }}
      >
        {children}
      </pre>
      <button
        onClick={() => {
          navigator.clipboard?.writeText(children)
          setDone(true)
          setTimeout(() => setDone(false), 1400)
        }}
        style={{
          position: 'absolute',
          top: 7,
          right: 7,
          padding: '4px 10px',
          fontSize: '0.7rem',
          borderRadius: 'var(--r-sm)',
          border: '1px solid var(--line-mid)',
          background: done ? 'var(--baize-soft)' : 'var(--ink-3)',
          color: done ? 'var(--baize)' : 'var(--ivory-dim)',
        }}
      >
        {done ? '已复制' : '复制'}
      </button>
    </div>
  )
}

function Step({ n, title, children }: { n: number; title: string; children: React.ReactNode }) {
  return (
    <div style={{ display: 'grid', gridTemplateColumns: '28px 1fr', gap: 12, alignItems: 'start' }}>
      <div
        style={{
          width: 24,
          height: 24,
          borderRadius: '50%',
          display: 'grid',
          placeItems: 'center',
          fontSize: '0.72rem',
          background: 'var(--brass-soft)',
          color: 'var(--brass-hi)',
          border: '1px solid var(--line-mid)',
        }}
      >
        {n}
      </div>
      <div style={{ display: 'grid', gap: 8 }}>
        <div style={{ fontSize: '0.82rem', color: 'var(--ivory)' }}>{title}</div>
        {children}
      </div>
    </div>
  )
}

export default function ServerOnboarding() {
  const [guide, setGuide] = useState<ServerGuide | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    api.serverGuide(ctrl.signal).then(setGuide).catch((e: unknown) => {
      if (e instanceof DOMException && e.name === 'AbortError') return
      setError(e instanceof Error ? e.message : '加载失败')
    })
    return () => ctrl.abort()
  }, [])

  const wsURL = guide?.ws_url ?? 'ws://HOST:11717'
  const initCmd = guide?.init_cmd ?? './uci_gateway init --upstream ' + wsURL + ' --engine-path ENGINE_PATH --engine-type pikafish'
  const runCmd = guide?.run_cmd ?? './uci_gateway'
  const toml = guide?.config_toml ?? '[engine]\npath = "ENGINE_PATH"\n\n[upstream]\nurl = "' + wsURL + '"\n'
  const curl = guide?.curl_cmd ?? 'curl -fsS -X POST http://HOST:11717/api/register -d ...'
  const install = guide?.install_cmd ?? 'sh scripts/install-gateway.sh'

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card
        title="把一台机器接入为算力"
        subtitle="在算力机器上运行 gateway，并让它向上游注册。注册是后台租约，失败不影响它自己对外服务。"
      >
        <div style={{ display: 'grid', gridTemplateColumns: '140px 1fr', rowGap: 10, fontSize: '0.8rem', marginBottom: 16 }}>
          <span style={{ color: 'var(--slate)' }}>上游地址</span>
          <code style={{ fontFamily: 'var(--mono)', color: 'var(--brass-hi)' }}>{wsURL}</code>
          <span style={{ color: 'var(--slate)' }}>注册接口</span>
          <code style={{ fontFamily: 'var(--mono)' }}>{guide?.register_url ?? '—'}</code>
          <span style={{ color: 'var(--slate)' }}>鉴权</span>
          <span>{guide?.auth ? <Badge tone="brass">需要 token</Badge> : <Badge tone="slate">开放（个人自建）</Badge>}</span>
          <span style={{ color: 'var(--slate)' }}>探活间隔</span>
          <span>{guide?.health_sec ? `${guide.health_sec}s` : '—'}</span>
        </div>

        {error && <p style={{ color: 'var(--clay)', fontSize: '0.78rem' }}>{error}</p>}

        <div style={{ display: 'grid', gap: 18 }}>
          <Step n={1} title="装上 uci_gateway">
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', margin: 0 }}>
              {guide?.downloads?.length
                ? '下载项：' + guide.downloads.join('、')
                : '下载 uci_gateway，或从源码构建：go build -o uci_gateway ./cmd/uci_gateway'}
            </p>
          </Step>
          <Step n={2} title="初始化：配好本地引擎和上游地址">
            <Code>{initCmd}</Code>
            <p style={{ fontSize: '0.72rem', color: 'var(--slate)', margin: 0 }}>
              把 ENGINE_PATH 换成真实的 pikafish / stockfish 路径。init 会写出 gateway.toml 和按实例派生的状态文件。
            </p>
          </Step>
          <Step n={3} title="启动">
            <Code>{runCmd}</Code>
            <p style={{ fontSize: '0.72rem', color: 'var(--slate)', margin: 0 }}>
              注册成功后，本机就会出现在上游的「算力后端」里，来源标记为「注册」。
            </p>
          </Step>
          <Step n={4} title="验证">
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', margin: 0 }}>
              上游会周期性做 WS 握手探活（HELLO / WELCOME / CLOSE），不启动引擎、不占会话槽。
              连续 3 次失败才会标记为不可用，恢复一次探活即恢复。
            </p>
          </Step>
        </div>
      </Card>

      <Card title="手动写进配置" subtitle="不使用 init 时，把这段拼进算力机的 gateway.toml">
        <Code>{toml}</Code>
      </Card>

      <Card title="不用常驻进程，手动注册一次" subtitle="用于排障：确认上游的注册接口可达且鉴权正确">
        <Code>{curl}</Code>
        <p style={{ fontSize: '0.72rem', color: 'var(--slate)', marginTop: 8, marginBottom: 0 }}>
          addr 填算力机自己可被上游拨到的地址。ttl_seconds 到期后条目会自动消失，所以常驻接入仍然建议用 [upstream]。
        </p>
      </Card>

      <Card title="一键脚本" subtitle="装二进制、拉引擎与 NNUE、写配置、装 systemd/launchd 服务">
        <Code>{install}</Code>
      </Card>
    </div>
  )
}
