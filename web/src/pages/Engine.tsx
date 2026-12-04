import { useEffect, useState } from 'react'
import { api } from '../api'
import { Badge, Button, Card, EmptyRow, Field, Input, Modal, Table, Td } from '../ui'
import type { EngineConfig, Status } from '../types'

function optionsToText(options: Record<string, string> | undefined): string {
  if (!options) return ''
  return Object.keys(options)
    .sort()
    .map((k) => `${k} = ${options[k]}`)
    .join('\n')
}

function textToOptions(text: string): Record<string, string> | undefined {
  const out: Record<string, string> = {}
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line || line.startsWith('#')) continue
    const i = line.indexOf('=')
    if (i < 0) continue
    const name = line.slice(0, i).trim()
    const value = line.slice(i + 1).trim()
    if (name) out[name] = value
  }
  return Object.keys(out).length ? out : undefined
}

// A draft is the editable form state for one row; id is empty when adding.
interface Draft {
  id: string
  name: string
  path: string
  max: string
  options: string
  disabled: boolean
}

const blank: Draft = { id: '', name: '', path: '', max: '4', options: '', disabled: false }

function draftOf(e: EngineConfig): Draft {
  return {
    id: e.id ?? '',
    name: e.name ?? '',
    path: e.path,
    max: String(e.max_sessions || 4),
    options: optionsToText(e.options),
    disabled: !!e.disabled,
  }
}

function entryOf(d: Draft, keep?: EngineConfig): EngineConfig {
  return {
    ...(d.id ? { id: d.id } : {}),
    name: d.name.trim(),
    path: d.path.trim(),
    disabled: d.disabled,
    args: keep?.args ?? [],
    env: keep?.env ?? [],
    options: textToOptions(d.options),
    max_sessions: Number(d.max) || 0,
  }
}

export default function Engine() {
  const [list, setList] = useState<EngineConfig[] | null>(null)
  const [status, setStatus] = useState<Status | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  const load = () => {
    api.engines
      .list()
      .then(setList)
      .catch((e: unknown) => setError(String(e)))
    api
      .status()
      .then(setStatus)
      .catch(() => {})
  }

  useEffect(() => {
    load()
    const t = setInterval(load, 4000)
    return () => clearInterval(t)
  }, [])

  const sourceOf = (id: string | undefined) =>
    id ? status?.sources.find((s) => s.kind === 'engine' && s.id === id) : undefined

  const save = (next: EngineConfig[]) => {
    setBusy(true)
    setError(null)
    setNotice(null)
    api.engines
      .set(next)
      .then((saved) => {
        setList(saved)
        setDraft(null)
        setNotice('已保存；已在跑的会话继续用原来的进程，新会话按新配置分配')
        load()
      })
      .catch((e: unknown) => setError(String(e)))
      .finally(() => setBusy(false))
  }

  const submit = () => {
    if (!draft) return
    if (!draft.path.trim()) {
      setError('引擎路径不能为空；要停用请直接用「停用」')
      return
    }
    const rows = list ?? []
    const idx = rows.findIndex((e) => e.id === draft.id)
    const entry = entryOf(draft, idx >= 0 ? rows[idx] : undefined)
    const next = idx >= 0 ? rows.map((e, i) => (i === idx ? entry : e)) : [...rows, entry]
    save(next)
  }

  const toggle = (e: EngineConfig) => {
    if (!e.id) return
    save((list ?? []).map((x) => (x.id === e.id ? { ...x, disabled: !x.disabled } : x)))
  }

  const remove = (e: EngineConfig) => {
    if (!e.id) return
    if (!confirm(`删除引擎「${e.name || e.id}」？已绑定的会话会继续到结束。`)) return
    save((list ?? []).filter((x) => x.id !== e.id))
  }

  const rows = list ?? []

  return (
    <div style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr)', gap: 18 }}>
      <Card
        title="本地引擎"
        subtitle="每个引擎按 stdio-uci 公口拉起进程，每会话一个实例；只有启用的参与调度"
        actions={
          <Button variant="primary" onClick={() => setDraft({ ...blank })}>
            添加引擎
          </Button>
        }
      >
        <Table headers={['引擎', '路径', '会话上限', '已用', '状态', '操作']}>
          {rows.length ? (
            rows.map((e) => {
              const src = sourceOf(e.id)
              return (
                <tr key={e.id ?? e.path}>
                  <Td mono>{e.name || e.id || e.path}</Td>
                  <Td mono>{e.path}</Td>
                  <Td mono>{e.max_sessions || '∞'}</Td>
                  <Td mono>{src ? src.load : 0}</Td>
                  <Td>
                    {e.disabled ? (
                      <Badge tone="slate">已停用</Badge>
                    ) : src?.available ? (
                      <Badge tone="baize">可接单</Badge>
                    ) : (
                      <Badge tone="amber">满载</Badge>
                    )}
                  </Td>
                  <Td>
                    <span style={{ display: 'inline-flex', gap: 8 }}>
                      <Button onClick={() => setDraft(draftOf(e))} disabled={busy}>
                        编辑
                      </Button>
                      <Button variant={e.disabled ? 'ghost' : 'danger'} onClick={() => toggle(e)} disabled={busy}>
                        {e.disabled ? '启用' : '停用'}
                      </Button>
                      <Button variant="danger" onClick={() => remove(e)} disabled={busy}>
                        删除
                      </Button>
                    </span>
                  </Td>
                </tr>
              )
            })
          ) : (
            <EmptyRow
              colSpan={6}
              text="还没有本地引擎。也可以一个都不配，改用 uci_cli --mode server 拨入的算力。"
            />
          )}
        </Table>
        {(notice || error) && (
          <div style={{ marginTop: 12, fontSize: '0.75rem', color: error ? 'var(--clay)' : 'var(--baize)' }}>
            {error ?? notice}
          </div>
        )}
      </Card>

      <Card title="说明" subtitle="本地引擎只是众多算力来源之一">
        <p style={{ fontSize: '0.8rem', color: 'var(--slate)', lineHeight: 1.7 }}>
          会话优先落到启用中的本地引擎，按负载从低到高挑；都在满载或全部停用时，改用拨入的算力端；两者都没有，客户端会收到
          <code style={{ fontFamily: 'var(--mono)', color: 'var(--brass-hi)' }}> info string uci_hub: no compute available </code>
          并保持连接，等算力上线后再发命令即可。
        </p>
        <p style={{ fontSize: '0.8rem', color: 'var(--slate)', lineHeight: 1.7, marginTop: 8 }}>
          启用/停用和删除只影响新会话；已经绑定到某个引擎的会话继续运行到结束，会话释放后才会重新参与调度。
        </p>
      </Card>

      <Modal open={!!draft} title={draft?.id ? '编辑引擎' : '添加引擎'} onClose={() => setDraft(null)}>
        {draft && (
          <div style={{ display: 'grid', gap: 14 }}>
            <Field label="显示名" hint="只影响后台显示；留空时按可执行文件名生成">
              <Input value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} placeholder="pikafish" />
            </Field>
            <Field label="引擎路径" hint="可执行文件，例如 /usr/local/bin/pikafish">
              <Input value={draft.path} onChange={(e) => setDraft({ ...draft, path: e.target.value })} placeholder="/usr/local/bin/pikafish" />
            </Field>
            <Field label="并发会话上限" hint="每会话一个进程；0 按 4 处理">
              <Input
                value={draft.max}
                onChange={(e) => setDraft({ ...draft, max: e.target.value.replace(/[^0-9]/g, '') })}
                inputMode="numeric"
              />
            </Field>
            <Field label="引擎选项" hint="每行一个，Name = Value，启动时按 setoption 下发">
              <textarea
                value={draft.options}
                onChange={(e) => setDraft({ ...draft, options: e.target.value })}
                rows={5}
                placeholder={'Threads = 8\nHash = 1024'}
                style={{
                  width: '100%',
                  padding: '8px 11px',
                  background: 'var(--ink-0)',
                  border: '1px solid var(--line-mid)',
                  borderRadius: 'var(--r-md)',
                  fontSize: '0.8rem',
                  fontFamily: 'var(--mono)',
                  color: 'var(--ivory)',
                  resize: 'vertical',
                  outline: 'none',
                }}
              />
            </Field>
            <div style={{ display: 'flex', gap: 10, justifyContent: 'flex-end' }}>
              <Button onClick={() => setDraft(null)}>取消</Button>
              <Button variant="primary" onClick={submit} disabled={busy}>
                保存
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </div>
  )
}
