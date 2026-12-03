import { useEffect, useMemo, useState } from 'react'
import { api } from '../api'
import { appPath, rebaseText, rebaseWS } from '../base'
import { Badge, Button, Card, Segmented } from '../ui'
import type { Guide } from '../types'

type OS = 'macos' | 'linux' | 'windows'

const detectOS = (): OS => {
  const ua = navigator.userAgent.toLowerCase()
  if (ua.includes('win')) return 'windows'
  if (ua.includes('mac')) return 'macos'
  return 'linux'
}

const binaries: Record<OS, { file: string; label: string }[]> = {
  macos: [
    { file: 'uci_shell-darwin-arm64', label: 'Apple Silicon' },
    { file: 'uci_shell-darwin-amd64', label: 'Intel' },
  ],
  linux: [
    { file: 'uci_shell-linux-amd64', label: 'x86_64' },
    { file: 'uci_shell-linux-arm64', label: 'ARM64' },
  ],
  windows: [{ file: 'uci_shell-windows-amd64.exe', label: 'x64' }],
}

function Code({ children, onCopy }: { children: string; onCopy?: () => void }) {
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
          onCopy?.()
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

/** A numbered step, styled like a move in a scoresheet: "1." in serif brass. */
function Step({ n, title, children }: { n: number; title: string; children: React.ReactNode }) {
  return (
    <div style={{ display: 'grid', gridTemplateColumns: '40px 1fr', gap: 12, padding: '14px 0' }}>
      <div
        style={{
          fontFamily: 'var(--serif)',
          fontSize: '1.5rem',
          color: 'var(--brass)',
          lineHeight: 1.1,
          fontVariantNumeric: 'tabular-nums',
        }}
      >
        {n}.
      </div>
      <div>
        <div style={{ fontWeight: 500, marginBottom: 8, color: 'var(--ivory)' }}>{title}</div>
        {children}
      </div>
    </div>
  )
}

export default function Onboarding() {
  const [guide, setGuide] = useState<Guide | null>(null)
  const [os, setOS] = useState<OS>(detectOS())

  useEffect(() => {
    const ctrl = new AbortController()
    api.guide(ctrl.signal).then(setGuide).catch((e: unknown) => {
      if (e instanceof DOMException && e.name === 'AbortError') return
    })
    return () => ctrl.abort()
  }, [])

  // The gateway only knows the Host header, which carries no reverse-proxy
  // prefix; rebase onto the address the console was actually opened from.
  const wsURL = rebaseWS(guide?.ws_url)
  const available = guide?.downloads ?? []
  const offered = binaries[os].filter(
    (b) => available.length === 0 || available.includes(b.file),
  )
  const exe = os === 'windows' ? 'uci_shell.exe' : './uci_shell'
  const cmd = useMemo(() => {
    const tok = guide?.auth ? ' --token YOUR_TOKEN' : ''
    return `${exe} --addr ${wsURL}${tok}`
  }, [exe, wsURL, guide?.auth])
  const initCmd = useMemo(
    () => rebaseText(guide?.init_cmd ?? `./uci_shell init --addr ${wsURL}`, guide?.ws_url, wsURL),
    [guide?.init_cmd, guide?.ws_url, wsURL],
  )

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card
        title="客户端接入引导"
        subtitle="三步把云端引擎接入你的棋类 GUI（Sharkfish、象棋巫师、Arena、Cute Chess 等）"
        actions={
          <Segmented
            value={os}
            onChange={(v) => setOS(v as OS)}
            options={[
              { value: 'macos', label: 'macOS' },
              { value: 'linux', label: 'Linux' },
              { value: 'windows', label: 'Windows' },
            ]}
          />
        }
      >
        <Step n={1} title="下载 uci_shell">
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
            {(offered.length ? offered : binaries[os]).map((b) => (
              <a key={b.file} href={appPath(`/downloads/${b.file}`)} download>
                <Button variant="ghost">
                  ↓ {b.file} <span style={{ color: 'var(--slate)', marginLeft: 4 }}>{b.label}</span>
                </Button>
              </a>
            ))}
          </div>
          <p style={{ fontSize: '0.72rem', color: 'var(--slate)', marginTop: 8 }}>
            下载链接由 Gateway 的 <code style={{ fontFamily: 'var(--mono)' }}>downloads/</code> 目录提供；运维可用{' '}
            <code style={{ fontFamily: 'var(--mono)' }}>bun run build:linux</code> 等命令生成后放入。
          </p>
          {os !== 'windows' && (
            <div style={{ marginTop: 10 }}>
              <Code>{`chmod +x uci_shell-*\n${os === 'macos' ? 'xattr -d com.apple.quarantine uci_shell-* 2>/dev/null\n' : ''}mv uci_shell-* uci_shell`}</Code>
            </div>
          )}
        </Step>

        <Step n={2} title="验证连接">
          <Code>{`printf 'uci\\nisready\\nquit\\n' | ${cmd}`}</Code>
          <p style={{ fontSize: '0.72rem', color: 'var(--slate)', marginTop: 8 }}>
            看到 <code style={{ fontFamily: 'var(--mono)' }}>uciok</code> 和{' '}
            <code style={{ fontFamily: 'var(--mono)' }}>readyok</code> 即表示链路通畅。
          </p>
        </Step>

        <Step n={3} title="在 GUI 中添加引擎">
          <p style={{ fontSize: '0.8rem', color: 'var(--ivory-dim)', marginBottom: 8 }}>
            在 GUI 的「添加引擎」里选择 uci_shell 可执行文件，命令行参数填写：
          </p>
          <Code>{cmd.replace(`${exe} `, '')}</Code>
          <p style={{ fontSize: '0.76rem', color: 'var(--ivory-dim)', marginTop: 10, marginBottom: 6 }}>
            很多 GUI 添加引擎时不能传参数。先运行一次 init，把地址和令牌写入用户配置目录，之后直接选择{' '}
            <code style={{ fontFamily: 'var(--mono)' }}>{os === 'windows' ? 'uci_shell.exe' : 'uci_shell'}</code> 即可，
            启动时会自动读取：
          </p>
          <Code>{initCmd}</Code>
        </Step>
      </Card>

      <Card title="连接信息">
        <div style={{ display: 'grid', gridTemplateColumns: '140px 1fr', rowGap: 10, fontSize: '0.8rem' }}>
          <span style={{ color: 'var(--slate)' }}>WebSocket</span>
          <code style={{ fontFamily: 'var(--mono)', color: 'var(--brass-hi)' }}>{wsURL}</code>
          <span style={{ color: 'var(--slate)' }}>本地引擎</span>
          <code style={{ fontFamily: 'var(--mono)' }}>{guide?.engine_path || '未配置（仅调度）'}</code>
          <span style={{ color: 'var(--slate)' }}>鉴权</span>
          <span>{guide?.auth ? <Badge tone="brass">需要 token</Badge> : <Badge tone="slate">开放（个人自建）</Badge>}</span>
          <span style={{ color: 'var(--slate)' }}>协议版本</span>
          <code style={{ fontFamily: 'var(--mono)' }}>{guide?.version ?? '—'}</code>
        </div>
      </Card>
    </div>
  )
}
