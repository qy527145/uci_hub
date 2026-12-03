import { useEffect, useState } from 'react'
import { api } from '../api'
import { Badge, Button, Card, CapacityGrid, EmptyRow, Field, Input, Modal, Table, Td, useToast } from '../ui'
import type { BackendConfig, BackendStatus, EngineConfig } from '../types'

const emptyEngine: EngineConfig = { name: '', path: '', type: '', max_sessions: 4 }
const emptyBackend = { name: '', addr: '', token: '', weight: 1, max_sessions: 0, weightStr: '1', maxStr: '0' }

export default function Backends() {
  const [list, setList] = useState<BackendStatus[]>([])
  const [engine, setEngine] = useState<EngineConfig>(emptyEngine)
  const [open, setOpen] = useState(false)
  const [engineOpen, setEngineOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [engineSaving, setEngineSaving] = useState(false)
  const [form, setForm] = useState<BackendConfig & { weightStr: string; maxStr: string }>(emptyBackend)
  const [engineForm, setEngineForm] = useState<EngineConfig>(emptyEngine)
  const toast = useToast()

  const load = (signal?: AbortSignal) =>
    Promise.all([api.backends.list(signal), api.engine.get(signal)])
      .then(([l, e]) => {
        setList(l)
        setEngine(e ?? emptyEngine)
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

  const openEngine = () => {
    setEngineForm({ ...emptyEngine, ...engine })
    setEngineOpen(true)
  }

  const submitEngine = async () => {
    setEngineSaving(true)
    try {
      const saved = await api.engine.set({
        ...engineForm,
        name: engineForm.name?.trim() || undefined,
        path: engineForm.path?.trim() ?? '',
        // Type stays out of the form but is preserved on save, so configs that
        // set it for engine-type affinity keep working.
        type: engine.type?.trim() || undefined,
        max_sessions: Number(engineForm.max_sessions) || 0,
      })
      setEngine(saved)
      toast.show(saved.path ? '本地引擎已保存' : '本地引擎已关闭')
      setEngineOpen(false)
      load()
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '保存失败', 'clay')
    } finally {
      setEngineSaving(false)
    }
  }

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card
        title={engine.path && engine.name ? engine.name : '本地引擎'}
        subtitle="设置引擎路径后，本 Gateway 每会话启动一个真实引擎；留空则只做调度。"
        actions={
          <Button onClick={openEngine}>{engine.path ? '修改引擎' : '配置引擎'}</Button>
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
          </div>
        ) : (
          <p style={{ fontSize: '0.8rem', color: 'var(--slate)' }}>
            未配置本地引擎，本 Gateway 不 spawn 进程，只把会话路由到下游后端。
          </p>
        )}
      </Card>

      <Card
        title="算力后端"
        subtitle="静态下游，或由算力机主动拨入的 provider 节点。静态修改立即生效并持久化。"
        actions={<Button variant="primary" onClick={() => setOpen(true)}>+ 添加后端</Button>}
      >
        <Table headers={['名称', '地址', '来源', '容量', '健康', '状态', '操作']}>
          {list.length === 0 ? (
            <EmptyRow colSpan={7} text="尚无后端 — 配置本地引擎，或添加另一台 Gateway" />
          ) : (
            list.map((b) => (
              <tr key={b.addr}>
                <Td>{b.name || '—'}</Td>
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
                  <CapacityGrid used={b.sessions} />
                </Td>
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
                <Td>{b.available ? <Badge tone="baize">可用</Badge> : <Badge tone="clay">满载</Badge>}</Td>
                <Td>
                  <div style={{ display: 'flex', gap: 6 }}>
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
            <Field label="权重" hint="加权调度时使用">
              <Input
                value={form.weightStr}
                onChange={(e) => setForm({ ...form, weightStr: e.target.value })}
                inputMode="numeric"
              />
            </Field>
          </div>
          <Field label="最大会话数" hint="0 表示不限制">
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
          <p style={{ fontSize: '0.72rem', color: 'var(--slate)' }}>
            运行时修改引擎路径需要先设置 token：这个接口等于远程执行任意程序，未鉴权时会被拒绝。
            已有会话不会被中断，新会话使用新引擎。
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
