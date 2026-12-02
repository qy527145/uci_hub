import { useEffect, useState } from 'react'
import { api } from '../api'
import { Badge, Button, Card, CapacityGrid, EmptyRow, Field, Input, Modal, Table, Td, useToast } from '../ui'
import type { BackendConfig, BackendStatus } from '../types'

export default function Backends() {
  const [list, setList] = useState<BackendStatus[]>([])
  const [open, setOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [form, setForm] = useState<BackendConfig & { weightStr: string; maxStr: string }>({
    addr: '',
    engine_type: 'pikafish',
    token: '',
    weight: 1,
    max_sessions: 0,
    weightStr: '1',
    maxStr: '0',
  })
  const toast = useToast()

  const load = (signal?: AbortSignal) =>
    api.backends.list(signal).then(setList).catch((e: unknown) => {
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
        addr: form.addr.trim(),
        engine_type: form.engine_type?.trim() || undefined,
        token: form.token?.trim() || undefined,
        weight: Number(form.weightStr) || 1,
        max_sessions: Number(form.maxStr) || 0,
      })
      toast.show('后端已添加')
      setOpen(false)
      setForm({ addr: '', engine_type: 'pikafish', token: '', weight: 1, max_sessions: 0, weightStr: '1', maxStr: '0' })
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

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card
        title="算力后端"
        subtitle="下游 Node 或 Gateway。修改立即生效并持久化到状态文件。"
        actions={<Button variant="primary" onClick={() => setOpen(true)}>+ 添加后端</Button>}
      >
        <Table headers={['地址', '引擎类型', '容量', '会话', '状态', '操作']}>
          {list.length === 0 ? (
            <EmptyRow colSpan={6} text="尚无后端 — 点击「添加后端」接入第一台算力服务器" />
          ) : (
            list.map((b) => (
              <tr key={b.addr}>
                <Td mono>{b.addr}</Td>
                <Td>{b.engine_type || '—'}</Td>
                <Td>
                  <CapacityGrid used={b.sessions} />
                </Td>
                <Td mono>{b.sessions}</Td>
                <Td>{b.available ? <Badge tone="baize">可用</Badge> : <Badge tone="clay">满载</Badge>}</Td>
                <Td>
                  <Button variant="danger" onClick={() => remove(b.addr)}>
                    移除
                  </Button>
                </Td>
              </tr>
            ))
          )}
        </Table>
      </Card>

      <Modal open={open} title="添加算力后端" onClose={() => setOpen(false)}>
        <div style={{ display: 'grid', gap: 14 }}>
          <Field label="地址" hint="HOST:PORT，或 ws://HOST:PORT">
            <Input
              autoFocus
              placeholder="127.0.0.1:11717"
              value={form.addr}
              onChange={(e) => setForm({ ...form, addr: e.target.value })}
            />
          </Field>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 12 }}>
            <Field label="引擎类型">
              <Input value={form.engine_type} onChange={(e) => setForm({ ...form, engine_type: e.target.value })} />
            </Field>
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
      {toast.node}
    </div>
  )
}
