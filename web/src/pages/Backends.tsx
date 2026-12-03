import { useEffect, useState } from 'react'
import { api } from '../api'
import { Badge, Button, Card, CapacityGrid, EmptyRow, Field, Input, Modal, Table, Td, useToast } from '../ui'
import type { BackendConfig, BackendStatus, EngineConfig } from '../types'

const emptyEngine: EngineConfig = { name: '', path: '', type: '', max_sessions: 4 }
const emptyBackend = { name: '', addr: '', token: '', weight: 1, max_sessions: 0, weightStr: '1', maxStr: '0' }

// PillSwitch is the enable/disable pill used for the local engine row.
function PillSwitch({ on, busy, onChange }: { on: boolean; busy?: boolean; onChange: (on: boolean) => void }) {
  const tone = on ? 'var(--baize)' : 'var(--slate)'
  return (
    <button
      type="button"
      role="switch"
      aria-checked={on}
      aria-label={on ? '禁用本地引擎' : '启用本地引擎'}
      disabled={busy}
      onClick={() => onChange(!on)}
      style={{
        position: 'relative',
        display: 'inline-flex',
        alignItems: 'center',
        width: 46,
        height: 24,
        padding: 2,
        borderRadius: 999,
        border: `1px solid ${tone}55`,
        background: on ? 'var(--baize-soft)' : 'rgba(119,128,143,.12)',
        cursor: busy ? 'wait' : 'pointer',
        opacity: busy ? 0.6 : 1,
        transition: 'background .15s, border-color .15s',
      }}
    >
      <span
        style={{
          width: 18,
          height: 18,
          borderRadius: '50%',
          background: on ? 'var(--baize)' : 'var(--slate)',
          transform: on ? 'translateX(22px)' : 'translateX(0)',
          transition: 'transform .15s',
        }}
      />
    </button>
  )
}

export default function Backends() {
  const [list, setList] = useState<BackendStatus[]>([])
  const [engine, setEngine] = useState<EngineConfig>(emptyEngine)
  const [open, setOpen] = useState(false)
  const [engineOpen, setEngineOpen] = useState(false)
  const [enginePathEditable, setEnginePathEditable] = useState(false)
  const [saving, setSaving] = useState(false)
  const [engineSaving, setEngineSaving] = useState(false)
  const [localSaving, setLocalSaving] = useState(false)
  // The console's own view of the local engine, which outlives the empty
  // engine response that comes back once the engine is switched off.
  const [localSpawnable, setLocalSpawnable] = useState(false)
  const [form, setForm] = useState<BackendConfig & { weightStr: string; maxStr: string }>(emptyBackend)
  const [engineForm, setEngineForm] = useState<EngineConfig>(emptyEngine)
  const toast = useToast()

  const load = (signal?: AbortSignal) =>
    Promise.all([api.backends.list(signal), api.engine.get(signal)])
      .then(([l, e]) => {
        setList(l)
        if (e) setEngine(e)
        const row = l.find((b) => b.local)
        setLocalSpawnable(row ? !row.disabled : false)
      })
      .catch((e: unknown) => {
        if (e instanceof DOMException && e.name === 'AbortError') return
      })
  useEffect(() => {
    let ctrl = new AbortController()
    let t: ReturnType<typeof setInterval>
    const tick = () => {
      ctrl.abort()
      ctrl = new AbortController()
      load(ctrl.signal)
    }
    tick()
    t = setInterval(tick, 3000)
    return () => {
      clearInterval(t)
      ctrl.abort()
    }
  }, [])

  const submit = async () => {
    if (!form.addr.trim()) return toast.show('请填写后端地址', 'clay')
    setSaving(true)
    try {
      await api.backends.add({
        name: form.name?.trim() || undefined,
        addr: form.addr.trim(),
        token: form.token?.trim() || undefined,
        weight: Number(form.weightStr) || 1,
        max_sessions: Number(form.maxStr) || 0,
      })
      toast.show('后端已添加')
      setOpen(false)
      setForm(emptyBackend)
      load()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '添加失败', 'clay')
    } finally {
      setSaving(false)
    }
  }

  const remove = async (addr: string) => {
    try {
      await api.backends.remove(addr)
      toast.show('已移除 ' + addr)
      load()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '移除失败', 'clay')
    }
  }

  const probe = async (addr: string) => {
    try {
      await api.backends.probe(addr)
      toast.show('探活成功：' + addr)
      load()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '探活失败', 'clay')
      load()
    }
  }

  // The spawn fields stay as configured; type is preserved so configs that set
  // it for engine-type affinity keep working.
  const enginePayload = (e: EngineConfig, path: string): EngineConfig => ({
    name: e.name?.trim() || undefined,
    path,
    type: e.type?.trim() || undefined,
    args: e.args,
    env: e.env,
    options: e.options,
    max_sessions: Number(e.max_sessions) || 0,
    weight: Number(e.weight) || 1,
  })

  const submitEngine = async () => {
    setEngineSaving(true)
    try {
      const saved = await api.engine.set(enginePayload(engineForm, engineForm.path?.trim() ?? ''))
      setEngine({ ...emptyEngine, ...saved })
      toast.show(saved.path ? '本地引擎已保存' : '本地引擎已关闭')
      setEngineOpen(false)
      load()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '保存失败', 'clay')
    } finally {
      setEngineSaving(false)
    }
  }

  // The backend marked "local" is this Gateway's own engine backend: it can be
  // switched off without losing the engine config, and switched back on. While
  // off, the path to restore lives in last_path and the row stays listed.
  // Only the local engine leaves a row behind while switched off, so a session
  // must always be built on the engine we last loaded — never on a blank one
  // whose only field is last_path, or the edit would wipe the real config.
  const localOn = localSpawnable
  const localEngine = (): EngineConfig =>
    engine.path ? engine : { ...engine, path: engine.last_path ?? '' }

  const dialogBase = (): EngineConfig => {
    const base = engine.path ? engine : { ...engine, path: engine.last_path ?? '' }
    return {
      ...emptyEngine,
      ...base,
      args: base.args,
      env: base.env,
      options: base.options,
      ready_timeout: base.ready_timeout,
    }
  }

  const openEngineFor = (path: boolean) => {
    setEngineForm(dialogBase())
    setEnginePathEditable(path)
    setEngineOpen(true)
  }

  // Called from the backend row: the console edits the engine this Gateway
  // spawns, which is the same local engine configured above.
  const openLocalEdit = () => {
    if (!engine.path && !engine.last_path) {
      toast.show('本地引擎尚未配置，先在「本地引擎」卡片里设置引擎路径', 'clay')
      return
    }
    // A running engine edits its path like anywhere else; a switched-off one
    // edits its saved settings with the remembered path shown read-only.
    openEngineFor(engine.path !== '')
  }

  const openEngine = () => openEngineFor(true)

  const localBusy = engineSaving || localSaving

  const toggleLocal = async (on: boolean) => {
    setLocalSaving(true)
    try {
      const cur = localEngine()
      const saved = await api.engine.set(enginePayload(cur, on ? cur.path.trim() : ''))
      setEngine({ ...emptyEngine, ...saved })
      toast.show(on ? '本地引擎已启用' : '本地引擎已禁用')
      load()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '切换失败', 'clay')
    } finally {
      setLocalSaving(false)
    }
  }

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card
        title="本地引擎"
        subtitle="设置引擎路径后，本 Gateway 每会话启动一个真实引擎；留空则只做调度。"
        actions={
          <Button onClick={openEngine}>{engine.path || engine.last_path ? '修改引擎' : '配置引擎'}</Button>
        }
      >
        {engine.path ? (
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))', gap: 18 }}>
            <Field label="引擎名称">
              <span style={{ fontSize: '0.8rem' }}>{engine.name || '—'}</span>
            </Field>
            <Field label="引擎路径">
              <code style={{ fontFamily: 'var(--mono)', fontSize: '0.78rem', color: 'var(--brass-hi)', wordBreak: 'break-all' }}>
                {engine.path}
              </code>
            </Field>
            <Field label="并发上限">
              <span style={{ fontSize: '0.8rem' }}>{engine.max_sessions ? engine.max_sessions : '不限'}</span>
            </Field>
            <Field label="权重">
              <span style={{ fontSize: '0.8rem' }}>{engine.weight || 1}</span>
            </Field>
          </div>
        ) : (
          <>
            <p style={{ fontSize: '0.8rem', color: 'var(--slate)', margin: 0 }}>
              {localOn
                ? '本地引擎已禁用：配置仍保留，在下方「算力后端」列表里打开开关即可恢复。'
                : '未配置本地引擎，本 Gateway 不 spawn 进程，只把会话路由到下游后端。'}
            </p>
            {!localOn && (engine.name || engine.last_path) && (
              <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))', gap: 18, marginTop: 14, opacity: 0.75 }}>
                <Field label="引擎名称">
                  <span style={{ fontSize: '0.8rem' }}>{engine.name || '—'}</span>
                </Field>
                <Field label="引擎路径">
                  <code style={{ fontFamily: 'var(--mono)', fontSize: '0.78rem', color: 'var(--brass-hi)', wordBreak: 'break-all' }}>
                    {engine.last_path}
                  </code>
                </Field>
                <Field label="并发上限">
                  <span style={{ fontSize: '0.8rem' }}>{engine.max_sessions ? engine.max_sessions : '不限'}</span>
                </Field>
                <Field label="权重">
                  <span style={{ fontSize: '0.8rem' }}>{engine.weight || 1}</span>
                </Field>
              </div>
            )}
          </>
        )}
      </Card>

      <Card
        title="算力后端"
        subtitle="静态下游，或由算力机主动拨入的 provider 节点。静态修改立即生效并持久化。"
        actions={<Button variant="primary" onClick={() => setOpen(true)}>+ 添加后端</Button>}
      >
        <Table headers={['名称', '地址', '来源', '并发上限', '权重', '健康', '状态', '启用', '操作']}>
          {list.length === 0 ? (
            <EmptyRow colSpan={9} text="尚无后端 — 配置本地引擎，或添加另一台 Gateway" />
          ) : (
            list.map((b) => (
              <tr key={b.addr}>
                <Td>{b.local ? b.name || '本地' : b.name || '—'}</Td>
                <Td mono>{b.addr}</Td>
                <Td>
                  {b.local ? (
                    <Badge tone="brass">本地引擎</Badge>
                  ) : b.provider ? (
                    <Badge tone="amber">拨入 · {b.slots ?? 0} 槽</Badge>
                  ) : (
                    <Badge tone="slate">静态</Badge>
                  )}
                </Td>
                <Td>
                  <CapacityGrid used={b.sessions} max={b.max_sessions} />
                </Td>
                <Td mono>{b.weight ?? 1}</Td>
                <Td>
                  {b.healthy === false ? (
                    <Badge tone="clay" >异常</Badge>
                  ) : b.local ? (
                    <Badge tone="baize">本地</Badge>
                  ) : (
                    <Badge tone="baize">正常</Badge>
                  )}
                  {b.last_probe && (
                    <span style={{ marginLeft: 6, fontSize: '0.68rem', color: 'var(--slate)' }}>{b.last_probe} 前</span>
                  )}
                  {b.last_error && (
                    <div style={{ fontSize: '0.66rem', color: 'var(--clay)', marginTop: 4, maxWidth: 220, wordBreak: 'break-all' }}>
                      {b.last_error}
                    </div>
                  )}
                </Td>
                <Td>
                  {b.disabled ? (
                    <Badge tone="slate">已禁用</Badge>
                  ) : b.available ? (
                    <Badge tone="baize">可用</Badge>
                  ) : (
                    <span title={b.max_sessions ? `会话已占满 ${b.sessions}/${b.max_sessions}，新客户端会排队或等超时` : '会话已占满'}>
                      <Badge tone="clay">满载</Badge>
                    </span>
                  )}
                </Td>
                <Td>
                  {b.local ? (
                    <PillSwitch on={localOn} busy={localBusy} onChange={toggleLocal} />
                  ) : (
                    <span style={{ fontSize: '0.7rem', color: 'var(--slate)' }}>—</span>
                  )}
                </Td>
                <Td>
                  <div style={{ display: 'flex', gap: 6 }}>
                    {b.local && (
                      <Button onClick={openLocalEdit}>编辑</Button>
                    )}
                    <Button disabled={b.local} onClick={() => probe(b.addr)}>
                      探活
                    </Button>
                    <Button variant="danger" disabled={b.local} onClick={() => remove(b.addr)}>
                      移除
                    </Button>
                  </div>
                </Td>
              </tr>
            ))
          )}
        </Table>
      </Card>

      <Modal open={open} title="添加算力后端" onClose={() => setOpen(false)}>
        <div style={{ display: 'grid', gap: 14 }}>
          <Field label="名称" hint="可选，便于在列表里辨认这台算力机">
            <Input
              autoFocus
              placeholder="boinc-1"
              value={form.name}
              onChange={(e) => setForm({ ...form, name: e.target.value })}
            />
          </Field>
          <Field label="地址" hint="HOST:PORT，或 ws://HOST:PORT">
            <Input
              placeholder="127.0.0.1:11717"
              value={form.addr}
              onChange={(e) => setForm({ ...form, addr: e.target.value })}
            />
          </Field>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Field label="权重" hint="相对值，默认 1；只有「权重」调度器会按比例选它">
              <Input
                value={form.weightStr}
                onChange={(e) => setForm({ ...form, weightStr: e.target.value })}
                inputMode="numeric"
              />
            </Field>
          </div>
          <Field label="并发上限" hint="同时在用这个后端的会话数上限，0 表示不限制">
            <Input value={form.maxStr} onChange={(e) => setForm({ ...form, maxStr: e.target.value })} inputMode="numeric" />
          </Field>
          <Field label="访问 token（可选）">
            <Input
              type="password"
              value={form.token}
              onChange={(e) => setForm({ ...form, token: e.target.value })}
              placeholder="该后端要求的共享 token"
            />
          </Field>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, marginTop: 4 }}>
            <Button onClick={() => setOpen(false)}>取消</Button>
            <Button variant="primary" onClick={submit} disabled={saving}>
              {saving ? '添加中…' : '添加'}
            </Button>
          </div>
        </div>
      </Modal>

      <Modal open={engineOpen} title="本地引擎" onClose={() => setEngineOpen(false)}>
        <div style={{ display: 'grid', gap: 14 }}>
          <Field label="引擎名称" hint="可选，显示在列表与标题里">
            <Input
              autoFocus
              placeholder="主引擎"
              value={engineForm.name ?? ''}
              onChange={(e) => setEngineForm({ ...engineForm, name: e.target.value })}
            />
          </Field>
          {enginePathEditable ? (
            <Field label="引擎路径" hint="留空即关闭本地算力">
              <Input
                placeholder="/usr/local/bin/pikafish"
                value={engineForm.path ?? ''}
                onChange={(e) => setEngineForm({ ...engineForm, path: e.target.value })}
              />
            </Field>
          ) : (
            <Field label="引擎路径" hint="已禁用；保存后仍在禁用状态，用列表里的开关启用">
              <Input readOnly value={engineForm.path ?? ''} style={{ opacity: 0.75 }} />
            </Field>
          )}
          <Field label="并发上限" hint="0 表示不限制">
            <Input
              value={String(engineForm.max_sessions ?? 0)}
              onChange={(e) => setEngineForm({ ...engineForm, max_sessions: Number(e.target.value) || 0 })}
              inputMode="numeric"
            />
          </Field>
          <Field label="权重" hint="相对值，默认 1；只有「权重」调度器会按比例在本地引擎和下游后端之间选择">
            <Input
              value={String(engineForm.weight ?? 1)}
              onChange={(e) => setEngineForm({ ...engineForm, weight: Number(e.target.value) || 0 })}
              inputMode="numeric"
            />
          </Field>
          <p style={{ fontSize: '0.72rem', color: 'var(--slate)' }}>
            已有会话不会被中断，新会话使用新引擎。这张卡片只负责配置；启停与调度状态看下方「算力后端」里的本地一行。
          </p>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, marginTop: 4 }}>
            <Button onClick={() => setEngineOpen(false)}>取消</Button>
            <Button variant="primary" onClick={submitEngine} disabled={engineSaving}>
              {engineSaving ? '保存中…' : '保存'}
            </Button>
          </div>
        </div>
      </Modal>
      {toast.node}
    </div>
  )
}
