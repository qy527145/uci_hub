import { useEffect, useState } from 'react'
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

function sizeText(bytes: number): string {
  if (bytes >= 1 << 20) return `${(bytes / (1 << 20)).toFixed(1)} MB`
  return `${Math.max(1, Math.round(bytes / 1024))} KB`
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

function Command({ label, text, tone }: { label: string; text: string; tone?: 'brass' }) {
  const [copied, setCopied] = useState<'idle' | 'ok' | 'fail'>('idle')
  const copy = () => {
    copyText(text).then((ok) => {
      setCopied(ok ? 'ok' : 'fail')
      setTimeout(() => setCopied('idle'), 1500)
    })
  }
  return (
    <div style={{ marginTop: 14 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}>
        <div style={{ fontSize: '0.76rem', color: 'var(--slate)' }}>{label}</div>
        <Button onClick={copy}>{copied === 'ok' ? '已复制' : copied === 'fail' ? '复制失败' : '复制'}</Button>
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

/** Picks the best available build for a platform: prefer the arch the page is
 *  likely viewed from, otherwise the first configured build. */
function pickDownload(list: DownloadInfo[], platform: Platform): DownloadInfo | undefined {
  const candidates = list.filter((d) => d.os === platform)
  if (!candidates.length) return undefined
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent.toLowerCase() : ''
  const preferred = ua.includes('arm') || ua.includes('aarch') ? 'arm64' : 'amd64'
  return candidates.find((d) => d.arch === preferred) ?? candidates[0]
}

export default function Guide() {
  const [info, setInfo] = useState<GuideInfo | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [platform, setPlatform] = useState<Platform>('linux')
  const [copiedName, setCopiedName] = useState<string | null>(null)

  useEffect(() => {
    api
      .guide()
      .then((g) => {
        setInfo(g)
        // Land on the platform this browser runs on when a build exists.
        const ua = navigator.userAgent.toLowerCase()
        const guess: Platform = ua.includes('windows') ? 'windows' : ua.includes('mac') ? 'darwin' : 'linux'
        if (g.downloads.some((d) => d.os === guess)) setPlatform(guess)
      })
      .catch((e: unknown) => setError(String(e)))
  }, [])

  const ws = rebaseWS(info?.ws_url)
  const token = info?.auth ? ' --token YOUR_TOKEN' : ''
  const downloads = info?.downloads ?? []
  const choice = pickDownload(downloads, platform)
  const available = platforms.filter((p) => downloads.some((d) => d.os === p.os))

  const url = choice ? `${location.origin}${appPath(`/downloads/${choice.name}`)}` : ''

  const download = choice
    ? platform === 'windows'
      ? `curl.exe -fLo uci_shell.exe ${url}`
      : `curl -fLo uci_shell ${url} && chmod +x uci_shell`
    : ''
  const clientCmd = choice
    ? platform === 'windows'
      ? `${download}; .\\uci_shell.exe --addr ${ws}${token}`
      : `${download} && ./uci_shell --addr ${ws}${token}`
    : ''
  const clientInit = choice
    ? platform === 'windows'
      ? `${download}; .\\uci_shell.exe init --addr ${ws}${token}`
      : `${download} && ./uci_shell init --addr ${ws}${token}`
    : ''
  const computeCmd = choice
    ? platform === 'windows'
      ? `${download}; .\\uci_shell.exe --addr ${ws} --mode server --engine-path ENGINE_PATH${token}`
      : `${download} && ./uci_shell --addr ${ws} --mode server --engine-path ENGINE_PATH${token}`
    : ''
  const computeInit = choice
    ? platform === 'windows'
      ? `${download}; .\\uci_shell.exe init --addr ${ws} --mode server --engine-path ENGINE_PATH${token}`
      : `${download} && ./uci_shell init --addr ${ws} --mode server --engine-path ENGINE_PATH${token}`
    : ''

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
        subtitle="一个二进制同时是客户端和算力端，按运行它的系统选一份"
        actions={
          available.length > 1 ? (
            <Segmented
              value={platform}
              options={available.map((p) => ({ value: p.id, label: p.label }))}
              onChange={(v) => setPlatform(v as Platform)}
            />
          ) : undefined
        }
      >
        {downloads.length ? (
          <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '0.8rem' }}>
            <tbody>
              {downloads.map((d) => (
                <tr key={d.name}>
                  <td style={{ padding: '7px 0', fontFamily: 'var(--mono)', color: 'var(--ivory-dim)' }}>{d.name}</td>
                  <td style={{ padding: '7px 12px', color: 'var(--slate)', width: 90 }}>
                    {platforms.find((p) => p.os === d.os)?.label ?? d.os} · {d.arch}
                  </td>
                  <td style={{ padding: '7px 12px', color: 'var(--slate-dim)', width: 90 }}>{sizeText(d.size)}</td>
                  <td style={{ padding: '7px 0', textAlign: 'right', width: 150 }}>
                    <a
                      href={appPath(`/downloads/${d.name}`)}
                      download
                      style={{ color: 'var(--brass-hi)', marginRight: 14 }}
                    >
                      下载
                    </a>
                    <a href="#" onClick={(e) => (e.preventDefault(), copyLink(d))} style={{ color: 'var(--slate)' }}>
                      {copiedName === d.name ? '已复制' : '复制链接'}
                    </a>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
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
            <Command label="一条命令：下载并启动" text={clientCmd} tone="brass" />
            <Command label="一条命令：下载并写入 init 配置（GUI 不能传参数时）" text={clientInit} />
            <Command label="已经下载好时，直接运行" text={`./uci_shell --addr ${ws}${token}`} />
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 10 }}>
              init 把地址和令牌写入二进制同级的 <code style={{ fontFamily: 'var(--mono)' }}>shell.toml</code>，之后在 GUI 里直接选择
              uci_shell 即可，启动时自动读取。
            </p>
          </>
        ) : (
          <p style={{ fontSize: '0.8rem', color: 'var(--slate)' }}>暂无可下载的 shell，先在上面的 downloads 目录放一份。</p>
        )}
      </Card>

      <Card title="算力端 shell" subtitle="把这台机器的引擎变成网关的算力；它用 ws-ucinet 母口拨向网关，用 stdio-uci 公口拉起引擎">
        {computeCmd ? (
          <>
            <Command label="一条命令：下载并启动" text={computeCmd} tone="brass" />
            <Command label="一条命令：下载并写入 init 配置" text={computeInit} />
            <Command
              label="已经下载好时，直接运行"
              text={`./uci_shell --addr ${ws} --mode server --engine-path ENGINE_PATH${token}`}
            />
            <p style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 10 }}>
              一个 <code style={{ fontFamily: 'var(--mono)' }}>--slots</code> 链接对应一个并发会话；引擎在网关第一次发命令时才拉起，
              空闲链接不占资源。把 <code style={{ fontFamily: 'var(--mono)' }}>ENGINE_PATH</code> 换成这台机器上的 UCI 引擎。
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
