import { useEffect, useState } from 'react'
import { api } from '../api'
import { rebaseText, rebaseWS } from '../base'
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

  // The gateway reports its own Host header, which knows nothing about the
  // reverse-proxy prefix this console is served under; the compute machine
  // has to dial the address that is reachable from the browser.
  const wsURL = guide?.ws_url ? rebaseWS(guide.ws_url) : 'ws://HOST:11717'
  const launchCmd = rebaseText(
    guide?.launch_cmd ??
      './uci_gateway --upstream ' + wsURL + ' --upstream-mode provider --engine-path ENGINE_PATH --engine-max MAX_SESSIONS',
    guide?.ws_url,
    wsURL,
  )
  const initCmd = rebaseText(
    guide?.init_cmd ??
      './uci_gateway init --upstream ' + wsURL + ' --upstream-mode provider --engine-path ENGINE_PATH --engine-max MAX_SESSIONS',
    guide?.ws_url,
    wsURL,
  )
  const runCmd = guide?.run_cmd ?? './uci_gateway'
  const toml = rebaseText(
    guide?.config_toml ?? '[engine]\npath = "ENGINE_PATH"\n\n[upstream]\nurl = "' + wsURL + '"\n',
    guide?.ws_url,
    wsURL,
  )
  const install = rebaseText(guide?.install_cmd ?? 'sh scripts/install-gateway.sh', guide?.ws_url, wsURL)

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card
        title="把一台机器接入为算力"
        subtitle="在算力机器上运行 gateway，让它主动拨入本机并声明为 provider。算力机可以处在 NAT 之后，本机不需要能访问它。"
      >
        <div style={{ display: 'grid', gridTemplateColumns: '140px 1fr', rowGap: 10, fontSize: '0.8rem', marginBottom: 16 }}>
          <span style={{ color: 'var(--slate)' }}>上游地址</span>
          <code style={{ fontFamily: 'var(--mono)', color: 'var(--brass-hi)' }}>{wsURL}</code>
          <span style={{ color: 'var(--slate)' }}>连接方向</span>
          <span>算力机 → 本机（拨入）</span>
          <span style={{ color: 'var(--slate)' }}>鉴权</span>
          <span>{guide?.auth ? <Badge tone="brass">需要 token</Badge> : <Badge tone="slate">开放（个人自建）</Badge>}</span>
          <span style={{ color: 'var(--slate)' }}>槽位数</span>
          <span>{guide?.slots ?? '—'}（每台算力机按自己的 MAX_SESSIONS 拨入同样数量的连接）</span>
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
          <Step n={2} title="启动：两种方式选一种">
            <p style={{ fontSize: '0.72rem', color: 'var(--slate)', margin: 0 }}>
              把 ENGINE_PATH 换成真实的 pikafish / stockfish 路径，MAX_SESSIONS 换成这台机器能同时跑的引擎数。
              成立条件只有一个：算力机能访问本机地址。
            </p>

            <div style={{ display: 'grid', gap: 8, marginTop: 2 }}>
              <span style={{ fontSize: '0.76rem', color: 'var(--ivory)' }}>一键启动 · 参数全带上，不写配置文件</span>
              <Code>{launchCmd}</Code>
              <p style={{ fontSize: '0.7rem', color: 'var(--slate)', margin: 0 }}>
                前台运行，Ctrl-C 结束。适合先跑起来看看；配置不落盘，下次要重新带参数。
              </p>
            </div>

            <div style={{ display: 'grid', gap: 8, marginTop: 10 }}>
              <span style={{ fontSize: '0.76rem', color: 'var(--ivory)' }}>初始化再启动 · 配置写入 gateway.toml</span>
              <Code>{initCmd}</Code>
              <Code>{runCmd}</Code>
              <p style={{ fontSize: '0.7rem', color: 'var(--slate)', margin: 0 }}>
                先写 gateway.toml，之后不带参数启动即可；重启、装成系统服务都沿用这份配置。
              </p>
            </div>
          </Step>
          <Step n={3} title="首条连接建立后">
            <p style={{ fontSize: '0.72rem', color: 'var(--slate)', margin: 0 }}>
              算力机按 MAX_SESSIONS 拨入同样数量的长连接。首条连上后，它会以「拨入」出现于「算力后端」，
              槽位数就是当前空闲连接数；并发上限由算力机自己声明，本机只能决定启用或禁用这一份算力。
            </p>
          </Step>
          <Step n={4} title="验证">
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', margin: 0 }}>
              不需要探活：连接本身就是在职证明。连接断开即视为并发上限减少，算力机会按指数退避重连；
              本机重启后所有算力机会自动回来。
            </p>
          </Step>
        </div>
      </Card>

      <Card title="手动写进配置" subtitle="不使用 init 时，把这段拼进算力机的 gateway.toml">
        <Code>{toml}</Code>
        <p style={{ fontSize: '0.72rem', color: 'var(--slate)', marginTop: 8, marginBottom: 0 }}>
          mode = "provider" 表示本机是算力、上游是调度方。node_id 留空时按主机名与监听地址派生，重启后保持不变；
          同一台机器换个 node_id 就会被当成另一份算力。
        </p>
      </Card>

      <Card title="一键脚本" subtitle="装二进制、拉引擎与 NNUE、写配置、装 systemd/launchd 服务">
        <Code>{install}</Code>
      </Card>
    </div>
  )
}
