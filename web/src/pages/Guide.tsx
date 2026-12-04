import { useEffect, useMemo, useState } from 'react'
import { api } from '../api'
import { appPath, rebaseWS } from '../base'
import { Button, Card, Segmented } from '../ui'
import type { Guide as GuideInfo } from '../types'

const platforms = [
  { id: 'linux', label: 'Linux', os: 'linux' },
  { id: 'darwin', label: 'macOS', os: 'darwin' },
  { id: 'windows', label: 'Windows', os: 'windows' },
] as const

type Platform = (typeof platforms)[number]['id']

function platformLabel(os: string): string {
  return platforms.find((p) => p.os === os)?.label ?? os
}

function archLabel(os: string, arch: string): string {
  if (os === 'darwin' && arch === 'arm64') return 'Apple Silicon'
  if (os === 'darwin' && arch === 'amd64') return 'Intel'
  return arch
}

function sizeText(bytes: number): string {
  if (bytes >= 1 << 20) return `${(bytes / (1 << 20)).toFixed(1)} MB`
  return `${Math.max(1, Math.round(bytes / 1024))} KB`
}

/** Synchronous first guess so the platform control does not flash before the
 *  async detection lands. */
function guessPlatform(): Platform {
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent.toLowerCase() : ''
  if (ua.includes('windows')) return 'windows'
  if (ua.includes('mac os') || ua.includes('macintosh')) return 'darwin'
  return 'linux'
}

/** What this browser is running on. userAgentData is the honest source where
 *  it exists; the UA string is the fallback. */
async function detectHost(): Promise<{ os: Platform | null; arch: string }> {
  const nav = navigator as Navigator & {
    userAgentData?: { platform?: string; getHighEntropyValues?: (h: string[]) => Promise<{ architecture?: string }> }
  }
  let os: Platform | null = null
  const ua = nav.userAgent.toLowerCase()
  const plat = (nav.userAgentData?.platform ?? '').toLowerCase()
  if (plat.includes('mac') || ua.includes('mac os')) os = 'darwin'
  else if (plat.includes('win') || ua.includes('windows')) os = 'windows'
  else if (plat.includes('linux') || ua.includes('linux')) os = 'linux'

  let arch = /aarch64|arm64/.test(ua) ? 'arm64' : 'amd64'
  try {
    const high = await nav.userAgentData?.getHighEntropyValues?.(['architecture'])
    if (high?.architecture === 'arm') arch = 'arm64'
    else if (high?.architecture === 'x86') arch = 'amd64'
  } catch {
    // No high-entropy hints; the UA guess stands.
  }
  // Windows and Linux builds here are amd64 only; macOS is Apple Silicon first.
  if (os === 'darwin' && !/intel/.test(ua)) arch = 'arm64'
  return { os, arch }
}

/** Browsers only expose the async clipboard API on secure contexts; a plain
 *  http LAN address needs the legacy path. */
async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // fall through to the textarea trick
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

function CopyButton({ text }: { text: string }) {
  const [state, setState] = useState<'idle' | 'ok' | 'fail'>('idle')
  const copy = () => {
    copyText(text).then((ok) => {
      setState(ok ? 'ok' : 'fail')
      setTimeout(() => setState('idle'), 1600)
    })
  }
  return (
    <Button onClick={copy} style={{ padding: '5px 11px', fontSize: '0.74rem' }}>
      <span aria-live="polite">{state === 'ok' ? '已复制' : state === 'fail' ? '复制失败' : '复制'}</span>
    </Button>
  )
}

function Command({ step, label, text, tone }: { step?: string; label: string; text: string; tone?: 'brass' }) {
  return (
    <div style={{ marginTop: 16 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12, marginBottom: 6 }}>
        <div style={{ display: 'flex', alignItems: 'baseline', gap: 8 }}>
          {step && (
            <span
              style={{
                fontFamily: 'var(--serif)',
                fontSize: '0.72rem',
                color: 'var(--brass)',
                border: '1px solid var(--brass-line)',
                borderRadius: 999,
                width: 18,
                height: 18,
                display: 'inline-grid',
                placeItems: 'center',
                flexShrink: 0,
              }}
            >
              {step}
            </span>
          )}
          <span style={{ fontSize: '0.78rem', color: 'var(--slate)' }}>{label}</span>
        </div>
        <CopyButton text={text} />
      </div>
      <pre
        style={{
          background: 'var(--ink-0)',
          border: '1px solid var(--line)',
          borderRadius: 'var(--r-md)',
          padding: '12px 14px',
          fontFamily: 'var(--mono)',
          fontSize: '0.78rem',
          lineHeight: 1.65,
          color: tone === 'brass' ? 'var(--brass-hi)' : 'var(--ivory-dim)',
          // Long one-line commands (Windows especially) wrap inside the card
          // instead of stretching the page: break anywhere, no horizontal scroll.
          whiteSpace: 'pre-wrap',
          wordBreak: 'break-word',
          overflowWrap: 'anywhere',
        }}
      >
        <code>{text}</code>
      </pre>
    </div>
  )
}

/** Download + run as one copyable block. The POSIX variant folds long lines
 *  with trailing backslashes; Windows gets one line per command, because a
 *  folded command pasted into cmd.exe runs in pieces. */
function buildCommands(url: string, platform: Platform, ws: string, token: string) {
  const win = platform === 'windows'
  const fetch = win ? `curl.exe -fLo uci_cli.exe ${url}` : `curl -fLo uci_cli ${url}`
  const run = win ? '.\\uci_cli.exe' : './uci_cli'
  const posix = (tail: string[], fold = false) =>
    `${fetch} \\\n  && chmod +x uci_cli \\\n  && ${run} ${tail[0]}${fold ? ' \\\n' + tail.slice(1).map((a) => `       ${a}`).join(' \\\n') : ' ' + tail.slice(1).join(' ')}`
  if (win) {
    // One line, no backtick continuations: cmd.exe has no line-continuation
    // character and a multi-line paste may execute before the whole command
    // is in.
    const one = (tail: string) => `${fetch} && ${run} ${tail}`
    const server = `--addr ${ws} --mode server --engine-path ENGINE_PATH${token}`
    return {
      client: one(`--addr ${ws}${token}`),
      clientInit: one(`init --addr ${ws}${token}`),
      compute: one(server),
      computeInit: one(`init ${server}`),
    }
  }
  return {
    client: posix(['--addr', ws], false) + token,
    clientInit: posix(['init', '--addr', ws], false) + token,
    compute: posix(['--addr', ws, '--mode', 'server', '--engine-path', 'ENGINE_PATH'], true) + token,
    computeInit: posix(['init', '--addr', ws, '--mode', 'server', '--engine-path', 'ENGINE_PATH'], true) + token,
  }
}

export default function Guide() {
  const [info, setInfo] = useState<GuideInfo | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [host, setHost] = useState<{ os: Platform | null; arch: string } | null>(null)
  const [platform, setPlatform] = useState<Platform>(guessPlatform)

  useEffect(() => {
    detectHost().then(setHost)
    api
      .guide()
      .then(setInfo)
      .catch((e: unknown) => setError(String(e)))
  }, [])

  useEffect(() => {
    if (host?.os) setPlatform(host.os)
  }, [host])

  const ws = rebaseWS()
  const token = info?.auth ? ' --token YOUR_TOKEN' : ''
  const downloads = info?.downloads ?? []
  const available = platforms.filter((p) => downloads.some((d) => d.os === p.os))

  // Prefer the detected architecture, then whatever build exists.
  const picked = useMemo(() => {
    const candidates = downloads.filter((d) => d.os === platform)
    if (!candidates.length) return undefined
    return candidates.find((d) => d.arch === host?.arch) ?? candidates[0]
  }, [downloads, platform, host])

  const url = picked ? `${location.origin}${appPath(`/downloads/${picked.name}`)}` : ''
  const detected = host?.os === platform
  const hostText = host?.os
    ? `${platformLabel(host.os)} · ${archLabel(host.os, host.arch)}`
    : '未能识别当前系统，请手动选择'

  const cmds = picked ? buildCommands(url, platform, ws, token) : null
  const clientCmd = cmds?.client ?? ''
  const clientInit = cmds?.clientInit ?? ''
  const computeCmd = cmds?.compute ?? ''
  const computeInit = cmds?.computeInit ?? ''
  const runOnly = platform === 'windows' ? '.\\uci_cli.exe' : './uci_cli'

  return (
    <div style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr)', gap: 18 }}>
      <Card
        title="下载 shell"
        subtitle="同一个二进制既是客户端也是算力端"
        actions={
          available.length ? (
            <Segmented
              value={platform}
              options={available.map((p) => ({ value: p.id, label: p.label }))}
              onChange={(v) => setPlatform(v as Platform)}
            />
          ) : undefined
        }
      >
        {downloads.length ? (
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 20,
              flexWrap: 'wrap',
              minHeight: 62,
            }}
          >
            <div>
              <div style={{ fontSize: '0.8rem', color: 'var(--ivory-dim)' }}>
                {detected ? '已自动检测到' : '当前选择'} {hostText}
              </div>
              <div style={{ fontSize: '0.76rem', color: 'var(--slate)', marginTop: 3 }}>
                {picked ? (
                  <>
                    {picked.name} · {sizeText(picked.size)}
                  </>
                ) : (
                  '这个系统暂时没有对应的构建，切换其他平台看看'
                )}
              </div>
            </div>
            {picked && (
              <a
                href={appPath(`/downloads/${picked.name}`)}
                download
                style={{
                  display: 'inline-flex',
                  alignItems: 'center',
                  padding: '9px 20px',
                  borderRadius: 'var(--r-md)',
                  background: 'var(--brass)',
                  color: '#1a1408',
                  fontSize: '0.84rem',
                  fontWeight: 600,
                  whiteSpace: 'nowrap',
                }}
              >
                下载 uci_cli
              </a>
            )}
          </div>
        ) : (
          <p style={{ fontSize: '0.8rem', color: 'var(--slate)' }}>
            网关的 downloads 目录里还没有 shell 二进制。把 <code style={{ fontFamily: 'var(--mono)' }}>uci_cli-linux-amd64</code>{' '}
            之类的文件放进去（或设置 <code style={{ fontFamily: 'var(--mono)' }}>UCI_HUB_DOWNLOADS</code>），刷新本页即可出现。
          </p>
        )}
      </Card>

      <Card title="客户端 shell" subtitle="棋类 GUI 把它当普通引擎加载；它把 stdio-uci 母口给 GUI，用 ws-ucinet 公口拨向网关">
        {clientCmd ? (
          <>
            <Command step="1" label="下载并启动" text={clientCmd} tone="brass" />
            <Command step="2" label="GUI 不能传参数时：下载并写入 init 配置" text={clientInit} />
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 12 }}>
              init 把地址和令牌写入二进制同级的 <code style={{ fontFamily: 'var(--mono)' }}>shell.toml</code>，之后在 GUI 里直接选择它即可。
              已经下载好时，运行 <code style={{ fontFamily: 'var(--mono)' }}>{runOnly} --addr {ws}</code>。
            </p>
          </>
        ) : (
          <p style={{ fontSize: '0.8rem', color: 'var(--slate)' }}>暂无可下载的 shell，先在上面的 downloads 目录放一份。</p>
        )}
      </Card>

      <Card title="算力端 shell" subtitle="把这台机器的引擎变成网关的算力；它用 ws-ucinet 母口拨向网关，用 stdio-uci 公口拉起引擎">
        {computeCmd ? (
          <>
            <div
              style={{
                padding: '12px 14px',
                background: 'var(--ink-0)',
                border: '1px solid var(--line)',
                borderLeft: '2px solid var(--brass-line)',
                borderRadius: 'var(--r-md)',
              }}
            >
              <div style={{ fontSize: '0.8rem', color: 'var(--ivory-dim)' }}>先准备一个 UCI 引擎</div>
              <p style={{ fontSize: '0.76rem', color: 'var(--slate)', marginTop: 4, lineHeight: 1.7 }}>
                shell 不附带引擎，命令里的 <code style={{ fontFamily: 'var(--mono)' }}>ENGINE_PATH</code>{' '}
                换成引擎可执行文件的路径（相对、绝对皆可）。没有的话可以用皮卡鱼（Pikafish），从{' '}
                <a href="https://www.pikafish.com" target="_blank" rel="noreferrer">
                  pikafish.com
                </a>{' '}
                按系统下载对应构建；皮卡鱼还需要同目录的 <code style={{ fontFamily: 'var(--mono)' }}>.nnue</code>{' '}
                评估文件，可在 <code style={{ fontFamily: 'var(--mono)' }}>shell.toml</code> 的{' '}
                <code style={{ fontFamily: 'var(--mono)' }}>[engine.options]</code> 里用{' '}
                <code style={{ fontFamily: 'var(--mono)' }}>EvalFile</code> 指定。
              </p>
            </div>
            <Command step="1" label="下载并启动" text={computeCmd} tone="brass" />
            <Command step="2" label="下载并写入 init 配置" text={computeInit} />
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 12 }}>
              一个 <code style={{ fontFamily: 'var(--mono)' }}>--max-sessions</code> 链接对应一个并发会话；引擎在网关第一次发命令时才拉起，
              空闲链接不占资源。
            </p>
          </>
        ) : (
          <p style={{ fontSize: '0.8rem', color: 'var(--slate)' }}>暂无可下载的 shell。</p>
        )}
      </Card>

      <Card title="端口模型" subtitle="公母由身份决定，与连接方向无关">
        <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '0.8rem' }}>
          <tbody>
            {[
              ['uci_cli --mode client', 'stdio-uci 母口（GUI 接入）', 'ws-ucinet 公口（拨向网关）'],
              ['uci_cli --mode server', 'stdio-uci 公口（拉起引擎）', 'ws-ucinet 母口（拨向网关）'],
              ['uci_hub', 'stdio-uci 公口（本地引擎）', 'ws-ucinet 母口（服务拨入的客户端）'],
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

      {error && <div style={{ color: 'var(--clay)', fontSize: '0.8rem' }}>{error}</div>}
    </div>
  )
}
