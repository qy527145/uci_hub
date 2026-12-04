import { useEffect, useState } from 'react'
import { api, adminToken, clearAdminToken, setAdminToken } from '../api'
import { Badge, Button, Card, EmptyRow, Field, Input, Table, Td } from '../ui'
import type { SourceStatus, Status } from '../types'
import Engine from './Engine'

function Providers() {
  const [status, setStatus] = useState<Status | null>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    const load = () =>
      api
        .status()
        .then(setStatus)
        .catch(() => {})
    load()
    const t = setInterval(load, 4000)
    return () => clearInterval(t)
  }, [])

  const toggle = (s: SourceStatus) => {
    setBusy(s.id)
    setError(null)
    api.providers
      .setDisabled(s.id, s.enabled)
      .then(() => api.status().then(setStatus))
      .catch((e: unknown) => setError(String(e)))
      .finally(() => setBusy(null))
  }

  const nodes = status?.sources.filter((s) => s.kind === 'provider') ?? []

  return (
    <Card
      title="拨入算力节点"
      subtitle="算力端用 uci_cli --mode server 拨上来；停用只拒绝新会话"
      actions={error ? <span style={{ color: 'var(--clay)', fontSize: '0.74rem' }}>{error}</span> : undefined}
    >
      <Table headers={['节点', '会话上限', '已用', '待命链接', '状态', '操作']}>
        {nodes.length ? (
          nodes.map((s) => (
            <tr key={s.id}>
              <Td mono>{s.id}</Td>
              <Td mono>{s.max_sessions || '∞'}</Td>
              <Td mono>{s.load}</Td>
              <Td mono>{s.parked ?? 0}</Td>
              <Td>
                <Badge tone={s.enabled ? (s.available ? 'baize' : 'amber') : 'slate'}>
                  {s.enabled ? (s.available ? '可接单' : '满载/等待') : '已停用'}
                </Badge>
              </Td>
              <Td>
                <Button
                  variant={s.enabled ? 'danger' : 'ghost'}
                  onClick={() => toggle(s)}
                  disabled={busy === s.id}
                >
                  {s.enabled ? '停用' : '启用'}
                </Button>
              </Td>
            </tr>
          ))
        ) : (
          <EmptyRow
            colSpan={6}
            text="还没有算力端接入。在目标机器上运行：uci_cli --addr ws://… --mode server --engine-path ENGINE"
          />
        )}
      </Table>
    </Card>
  )
}

export default function Admin() {
  const [needsToken, setNeedsToken] = useState<boolean | null>(null)
  const [authed, setAuthed] = useState<boolean | null>(null)
  const [candidate, setCandidate] = useState('')
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    api
      .guide()
      .then((g) => setNeedsToken(g.admin))
      .catch((e: unknown) => setError(String(e)))
  }, [])

  useEffect(() => {
    if (needsToken === null) return
    if (!needsToken) {
      setAuthed(true)
      return
    }
    const saved = adminToken()
    if (!saved) {
      setAuthed(false)
      return
    }
    api.admin
      .check(saved)
      .then(() => setAuthed(true))
      .catch(() => {
        clearAdminToken()
        setAuthed(false)
      })
  }, [needsToken])

  const unlock = () => {
    const tok = candidate.trim()
    if (!tok) {
      setError('请输入管理令牌')
      return
    }
    api.admin
      .check(tok)
      .then(() => {
        setAdminToken(tok)
        setAuthed(true)
        setError(null)
      })
      .catch(() => setError('令牌不正确'))
  }

  const signOut = () => {
    clearAdminToken()
    setCandidate('')
    setAuthed(false)
  }

  if (authed === null) {
    return <div style={{ color: 'var(--slate)', fontSize: '0.8rem' }}>正在检查管理权限…</div>
  }

  if (!authed) {
    return (
      <Card title="管理后台" subtitle="引擎配置和算力节点开关需要管理令牌">
        <div style={{ display: 'grid', gap: 14, maxWidth: 420 }}>
          <Field label="管理令牌" hint="网关启动时由 ADMIN_TOKEN 环境变量或 --admin-token 指定">
            <Input
              type="password"
              value={candidate}
              onChange={(e) => setCandidate(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && unlock()}
              placeholder="ADMIN_TOKEN"
              autoFocus
            />
          </Field>
          <div style={{ display: 'flex', gap: 10, alignItems: 'center' }}>
            <Button variant="primary" onClick={unlock}>
              进入管理后台
            </Button>
            {error && <span style={{ color: 'var(--clay)', fontSize: '0.75rem' }}>{error}</span>}
          </div>
        </div>
      </Card>
    )
  }

  return (
    <div style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr)', gap: 18 }}>
      {needsToken && (
        <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
          <Button onClick={signOut}>退出管理后台</Button>
        </div>
      )}
      <Engine />
      <Providers />
      <Card title="服务策略" subtitle="预留：并发上限、权重、按引擎能力匹配等高级配置">
        <p style={{ fontSize: '0.8rem', color: 'var(--slate)' }}>
          目前调度规则是「启用中的本地引擎按负载从低到高，再取拨入算力」。更细的策略会加在这一页。
        </p>
      </Card>
    </div>
  )
}
