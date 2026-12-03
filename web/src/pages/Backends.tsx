import { useEffect, useState } from 'react'
import { api } from '../api'
import { Badge, Button, Card, CapacityGrid, EmptyRow, Field, Input, Modal, Table, Td, useToast } from '../ui'
import type { BackendConfig, BackendStatus, EngineConfig } from '../types'

const emptyEngine: EngineConfig = { name: '', path: '', max_sessions: 4 }
const emptyBackend = { name: '', addr: '', token: '', weight: 1, weightStr: '1' }

// PillSwitch is the enable/disable pill on every backend row: the hub decides
// for itself which compute it uses.
function PillSwitch({ on, busy, label, onChange }: { on: boolean; busy?: boolean; label: string; onChange: (on: boolean) => void }) {
  const tone = on ? 'var(--baize)' : 'var(--slate)'
  return (
    <button
      type="button"
      role="switch"
      aria-checked={on}
      aria-label={on ? '禁用' + label : '启用' + label}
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
  const [saving, setSaving] = useState(false)
  const [engineSaving, setEngineSaving] = useState(false)
  const [toggling, setToggling] = useState<string | null>(null)
  // The console's own view of the local engine, which outlives the empty
  // engine response that comes back once the engine is switched off.
  const [localSpawnable, setLocalSpawnable] = useState(false)
  const [form, setForm] = useState<BackendConfig & { weightStr: string }>(emptyBackend)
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

  // The spawn fields stay as configured; only the path toggles on/off.
  const enginePayload = (e: EngineConfig, path: string): EngineConfig => ({
    name: e.name?.trim() || undefined,
    path,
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

  // The engine is configured only here, from the card above: the backend row
  // shows state, it does not edit the engine.
  const openEngine = () => {
    setEngineForm(dialogBase())
    setEngineOpen(true)
  }

  const localBusy = engineSaving || toggling !== null

  const toggleLocal = async (on: boolean) => {
    setToggling('local')
    try {
      const cur = localEngine()
      const saved = await api.engine.set(enginePayload(cur, on ? cur.path.trim() : ''))
      setEngine({ ...emptyEngine, ...saved })
      toast.show(on ? '本地引擎已启用' : '本地引擎已禁用')
      load()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '切换失败', 'clay')
    } finally {
      setToggling(null)
    }
  }

  // A provider node is switched by the hub alone: its capacity and liveness
  // are declared by the compute machine, so the only choice left here is
  // whether the hub uses it.
  const toggleProvider = async (addr: string, on: boolean) => {
    setToggling(addr)
    try {
      await api.backends.setDisabled(addr, !on)
      toast.show(on ? '已启用 ' + addr : '已禁用 ' + addr)
      load()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '切换失败', 'clay')
    } finally {
      setToggling(null)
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
        subtitle="由算力机主动拨入的节点。并发上限由算力机自己声明；这里只需决定启用哪些、给多少权重。"
        actions={<Button variant="primary" onClick={() => setOpen(true)}>+ 添加后端</Button>}
      >
        <Table headers={['名称', '来源', '并发上限', '权重', '健康', '状态', '启用', '操作']}>
          {list.length === 0 ? (
            <EmptyRow colSpan={8} text="尚无后端 — 配置本地引擎，或去「服务端接入」让算力机拨入" />
          ) : (
            list.map((b) => (
              <tr key={b.addr}>
                {/* The address is an implementation detail for a provider node
                    (a derived node id) and a literal "local" for the engine
                    this Gateway spawns, so the name carries the row and the
                    address only appears where it is still an identity: a
                    statically configured downstream. */}
                <Td>
                  {b.local ? (
                    b.name || '本地'
                  ) : b.provider ? (
                    b.name || b.addr
                  ) : (
                    <div style={{ display: 'grid', gap: 2 }}>
                      <span>{b.name || b.addr}</span>
                      {b.name && (
                        <span style={{ fontFamily: 'var(--mono)', fontSize: '0.68rem', color: 'var(--slate)' }}>
                          {b.addr}
                        </span>
                      )}
                    </div>
                  )}
                </Td>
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
                    <Badge tone="clay">异常</Badge>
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
                    <span
                      title={
                        b.max_sessions
                          ? `会话已占满 ${b.sessions}/${b.max_sessions}，新客户端会排队或等超时`
                          : b.provider && !b.slots
                            ? '算力机当前没有空闲连接，客户端会排队'
                            : '会话已占满'
                      }
                    >
                      <Badge tone="clay">满载</Badge>
                    </span>
                  )}
                </Td>
                <Td>
                  {b.local ? (
                    <PillSwitch on={localOn} busy={localBusy} label="本地引擎" onChange={toggleLocal} />
                  ) : (
                    <PillSwitch
                      on={!b.disabled}
                      busy={toggling === b.addr}
                      label={b.name || b.addr}
                      onChange={(on) => toggleProvider(b.addr, on)}
                    />
                  )}
                </Td>
                <Td>
                  {/* A provider node is inbound-only: it cannot be probed by
                      address and its row returns by itself, so the only
                      action is the switch. */}
                  {b.local || b.provider ? (
                    <span style={{ fontSize: '0.7rem', color: 'var(--slate)' }}>—</span>
                  ) : (
                    <div style={{ display: 'flex', gap: 6 }}>
                      <Button onClick={() => probe(b.addr)}>探活</Button>
                      <Button variant="danger" onClick={() => remove(b.addr)}>
                        移除
                      </Button>
                    </div>
                  )}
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
          <Field label="引擎路径" hint="留空即关闭本地算力">
            <Input
              placeholder="/usr/local/bin/pikafish"
              value={engineForm.path ?? ''}
              onChange={(e) => setEngineForm({ ...engineForm, path: e.target.value })}
            />
          </Field>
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
