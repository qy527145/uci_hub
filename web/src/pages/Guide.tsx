import { useEffect, useMemo, useState } from 'react'
import { api } from '../api'
import { appPath, rebaseWS } from '../base'
import { Button, Card, Segmented } from '../ui'
import type { DownloadInfo, Guide as GuideInfo } from '../types'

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

function CopyButton({ text, label }: { text: string; label?: string }) {
  const [state, setState] = useState<'idle' | 'ok' | 'fail'>('idle')
  const copy = () => {
    copyText(text).then((ok) => {
      setState(ok ? 'ok' : 'fail')
      setTimeout(() => setState('idle'), 1600)
    })
  }
  return (
    <Button onClick={copy} style={{ padding: '5px 11px', fontSize: '0.74rem' }}>
      <span aria-live="polite">{state === 'ok' ? '已复制' : state === 'fail' ? '复制失败' : label ?? '复制'}</span>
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
          overflowX: 'auto',
          whiteSpace: 'pre',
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
  const [host, setHost] = useState<{ os: Platform | null; arch: string } | null>(null)
  const [platform, setPlatform] = useState<Platform>(guessPlatform)
  const [copiedName, setCopiedName] = useState<string | null>(null)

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

  const ws = rebaseWS(info?.ws_url)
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

  const fetchPart = picked
    ? platform === 'windows'
      ? `curl.exe -fLo uci_shell.exe ${url}`
      : `curl -fLo uci_shell ${url} \\\n  && chmod +x uci_shell`
    : ''
  const runPart = platform === 'windows' ? '.\\uci_shell.exe' : './uci_shell'
  const join = platform === 'windows' ? ' ; ' : ' \\\n  && '

  const clientCmd = picked ? `${fetchPart}${join}${runPart} --addr ${ws}${token}` : ''
  const clientInit = picked ? `${fetchPart}${join}${runPart} init --addr ${ws}${token}` : ''
  const computeCmd = picked
    ? `${fetchPart}${join}${runPart} --addr ${ws} \\\n       --mode server \\\n       --engine-path ENGINE_PATH${token}`
    : ''
  const computeInit = picked
    ? `${fetchPart}${join}${runPart} init --addr ${ws} \\\n       --mode server \\\n       --engine-path ENGINE_PATH${token}`
    : ''

  const hostText = host?.os
    ? `${platformLabel(host.os)} · ${archLabel(host.os, host.arch)}`
    : '未能识别当前系统'
  const selectedIsDetected = !!picked && host?.os === picked.os && host?.arch === picked.arch

  const copyLink = (d: DownloadInfo) => {
    copyText(`${location.origin}${appPath(`/downloads/${d.name}`)}`).then((ok) => {
      setCopiedName(ok ? d.name : null)
      setTimeout(() => setCopiedName(null), 1500)
    })
  }

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card
        title="下载 shell"
        subtitle="同一个二进制既是客户端也是算力端，按运行它的系统选一份"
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
          <>
            <div
              style={{
                display: 'flex',
                alignItems: 'flex-end',
                justifyContent: 'space-between',
                gap: 20,
                flexWrap: 'wrap',
                paddingBottom: 18,
                borderBottom: '1px solid var(--line)',
              }}
            >
              <div>
                <div
                  style={{
                    fontSize: '0.68rem',
                    letterSpacing: '0.1em',
                    textTransform: 'uppercase',
                    color: 'var(--slate)',
                    marginBottom: 6,
                  }}
                >
                  当前系统
                </div>
                <div style={{ fontFamily: 'var(--serif)', fontSize: '1.32rem', fontWeight: 600 }}>{hostText}</div>
                <div style={{ fontSize: '0.78rem', color: 'var(--slate)', marginTop: 4 }}>
                  {picked ? (
                    <>
                      {selectedIsDetected ? '已为你选中' : '当前选择'} <code style={{ fontFamily: 'var(--mono)' }}>{picked.name}</code>
                      {' · '}
                      {sizeText(picked.size)}
                    </>
                  ) : (
                    '这个系统暂时没有对应的构建，可以切换到其他平台看看'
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
                    gap: 8,
                    padding: '9px 18px',
                    borderRadius: 'var(--r-md)',
                    background: 'var(--brass)',
                    color: '#1a1408',
                    fontSize: '0.84rem',
                    fontWeight: 600,
                  }}
                >
                  下载 {platformLabel(picked.os)} 版
                </a>
              )}
            </div>

            <div style={{ marginTop: 14 }}>
              {downloads.map((d) => {
                const active = d.os === platform
                return (
                  <div
                    key={d.name}
                    onClick={() => setPlatform(d.os as Platform)}
                    style={{
                      cursor: 'pointer',
                      display: 'flex',
                      alignItems: 'center',
                      gap: 14,
                      padding: '9px 10px',
                      borderRadius: 'var(--r-md)',
                      background: active ? 'var(--brass-soft)' : 'transparent',
                    }}
                  >
                    <span
                      style={{
                        fontFamily: 'var(--mono)',
                        fontSize: '0.8rem',
                        color: active ? 'var(--brass-hi)' : 'var(--ivory-dim)',
                        flex: 1,
                        minWidth: 0,
                        overflow: 'hidden',
                        textOverflow: 'ellipsis',
                        whiteSpace: 'nowrap',
                      }}
                    >
                      {d.name}
                    </span>
                    <span style={{ fontSize: '0.76rem', color: 'var(--slate)', whiteSpace: 'nowrap' }}>
                      {platformLabel(d.os)} · {archLabel(d.os, d.arch)}
                    </span>
                    <span style={{ fontSize: '0.76rem', color: 'var(--slate-dim)', whiteSpace: 'nowrap', width: 64, textAlign: 'right' }}>
                      {sizeText(d.size)}
                    </span>
                    <a
                      href={appPath(`/downloads/${d.name}`)}
                      download
                      onClick={(e) => e.stopPropagation()}
                      style={{ fontSize: '0.76rem', whiteSpace: 'nowrap' }}
                    >
                      下载
                    </a>
                    <button
                      onClick={(e) => {
                        e.stopPropagation()
                        copyLink(d)
                      }}
                      style={{
                        background: 'transparent',
                        border: 'none',
                        color: 'var(--slate)',
                        fontSize: '0.76rem',
                        whiteSpace: 'nowrap',
                      }}
                    >
                      {copiedName === d.name ? '已复制' : '复制链接'}
                    </button>
                  </div>
                )
              })}
            </div>
          </>
        ) : (
          <p style={{ fontSize: '0.8rem', color: 'var(--slate)' }}>
            网关的 downloads 目录里还没有 shell 二进制。把 <code style={{ fontFamily: 'var(--mono)' }}>uci_shell-linux-amd64</code>{' '}
            之类的文件放进去（或设置 <code style={{ fontFamily: 'var(--mono)' }}>UCI_HUB_DOWNLOADS</code>），刷新本页即可出现。
          </p>
        )}
      </Card>

      <Card title="客户端 shell" subtitle="棋类 GUI 把它当普通引擎加载；它把 stdio-uci 母口给 GUI，用 ws-ucinet 公口拨向网关">
        {clientCmd ? (
          <>
            <Command step="1" label="下载并启动" text={clientCmd} tone="brass" />
            <Command step="2" label="GUI 不能传参数时：只写 init 配置，之后在 GUI 里直接选它" text={clientInit} />
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 12 }}>
              init 把地址和令牌写入二进制同级的 <code style={{ fontFamily: 'var(--mono)' }}>shell.toml</code>，启动时自动读取。
              已经下载好时，第二步之后直接运行 <code style={{ fontFamily: 'var(--mono)' }}>{runPart} --addr {ws}</code> 即可。
            </p>
          </>
        ) : (
          <p style={{ fontSize: '0.8rem', color: 'var(--slate)' }}>暂无可下载的 shell，先在上面的 downloads 目录放一份。</p>
        )}
      </Card>

      <Card title="算力端 shell" subtitle="把这台机器的引擎变成网关的算力；它用 ws-ucinet 母口拨向网关，用 stdio-uci 公口拉起引擎">
        {computeCmd ? (
          <>
            <Command step="1" label="下载并启动" text={computeCmd} tone="brass" />
            <Command step="2" label="写入 init 配置，之后不带参数启动也会用它" text={computeInit} />
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 12 }}>
              把 <code style={{ fontFamily: 'var(--mono)' }}>ENGINE_PATH</code> 换成这台机器上的 UCI 引擎。
              一个 <code style={{ fontFamily: 'var(--mono)' }}>--slots</code> 链接对应一个并发会话；引擎在网关第一次发命令时才拉起。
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

      {error && <div style={{ color: 'var(--clay)', fontSize: '0.8rem' }}>{error}</div>}
    </div>
  )
}
