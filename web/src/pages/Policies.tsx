import { useEffect, useState } from 'react'
import { api } from '../api'
import { Button, Card, Field, Input, Segmented, Select, useToast } from '../ui'
import type { Policy } from '../types'

const empty: Policy = {
  lifecycle: 'on_demand',
  allocation: 'exclusive',
  scheduler: 'least_load',
  resume_window: 60,
  queue_timeout: 30,
  shell_path: '',
}

function Row({ title, desc, children }: { title: string; desc: string; children: React.ReactNode }) {
  return (
    <div
      style={{
        display: 'grid',
        gridTemplateColumns: 'minmax(200px, 1fr) minmax(240px, 1.2fr)',
        gap: 24,
        padding: '16px 0',
        borderBottom: '1px solid var(--line)',
        alignItems: 'start',
      }}
    >
      <div>
        <div style={{ fontWeight: 500, color: 'var(--ivory)' }}>{title}</div>
        <div style={{ fontSize: '0.74rem', color: 'var(--slate)', marginTop: 3, lineHeight: 1.5 }}>{desc}</div>
      </div>
      <div>{children}</div>
    </div>
  )
}

export default function Policies() {
  const [p, setP] = useState<Policy>(empty)
  const [saved, setSaved] = useState<Policy>(empty)
  const [saving, setSaving] = useState(false)
  const toast = useToast()

  useEffect(() => {
    const ctrl = new AbortController()
    api.policy
      .get(ctrl.signal)
      .then((x) => {
        setP(x)
        setSaved(x)
      })
      .catch((e: unknown) => {
        if (e instanceof DOMException && e.name === 'AbortError') return
      })
    return () => ctrl.abort()
  }, [])

  const dirty = JSON.stringify(p) !== JSON.stringify(saved)

  const save = async () => {
    setSaving(true)
    try {
      const next = await api.policy.set(p)
      setP(next)
      setSaved(next)
      toast.show('策略已保存并生效')
    } catch (e) {
      toast.show(e instanceof Error ? e.message : '保存失败', 'clay')
    } finally {
      setSaving(false)
    }
  }

  return (
    <div style={{ display: 'grid', gap: 18 }}>
      <Card
        title="服务策略"
        subtitle="调度、分配与会话保留。保存后对新会话立即生效。"
        actions={
          <>
            <Button onClick={() => setP(saved)} disabled={!dirty}>
              还原
            </Button>
            <Button variant="primary" onClick={save} disabled={!dirty || saving}>
              {saving ? '保存中…' : '保存'}
            </Button>
          </>
        }
      >
        <Row title="调度算法" desc="新会话如何在多台后端之间选择。">
          <Select
            value={p.scheduler}
            onChange={(v) => setP({ ...p, scheduler: v })}
            options={[
              { value: 'least_load', label: '最少负载 · least_load' },
              { value: 'round_robin', label: '轮询 · round_robin' },
              { value: 'weighted', label: '加权随机 · weighted' },
              { value: 'affinity', label: '引擎亲和 · affinity' },
            ]}
          />
        </Row>
        <Row title="分配方式" desc="后端满载时：独占立即拒绝；排队/配额在超时内等待空位。">
          <Segmented
            value={p.allocation}
            onChange={(v) => setP({ ...p, allocation: v })}
            options={[
              { value: 'exclusive', label: '独占' },
              { value: 'queue', label: '排队' },
              { value: 'quota', label: '配额' },
            ]}
          />
        </Row>
        <Row title="生命周期" desc="按需：会话到来时才连接后端。预热池：提前建立连接，减少首步延迟（需重启生效）。">
          <Segmented
            value={p.lifecycle}
            onChange={(v) => setP({ ...p, lifecycle: v })}
            options={[
              { value: 'on_demand', label: '按需' },
              { value: 'pool', label: '预热池' },
            ]}
          />
        </Row>
        <Row title="会话保留窗口" desc="客户端断线后保留引擎与输出缓冲的秒数，窗口内重连可无损恢复。">
          <Input
            inputMode="numeric"
            value={String(p.resume_window)}
            onChange={(e) => setP({ ...p, resume_window: Number(e.target.value) || 0 })}
            style={{ maxWidth: 160 }}
          />
        </Row>
        <Row title="排队超时" desc="排队 / 配额模式下等待空位的最长秒数。">
          <Input
            inputMode="numeric"
            value={String(p.queue_timeout)}
            onChange={(e) => setP({ ...p, queue_timeout: Number(e.target.value) || 0 })}
            style={{ maxWidth: 160 }}
          />
        </Row>
        <div style={{ paddingTop: 16 }}>
          <Field label="级联 Shell 路径（可选）" hint="设置后，Gateway 为每个会话启动 uci_shell 进程连接后端，即「把 Shell 插进引擎位」的级联形态。">
            <Input
              value={p.shell_path}
              placeholder="/usr/local/bin/uci_shell"
              onChange={(e) => setP({ ...p, shell_path: e.target.value })}
            />
          </Field>
        </div>
      </Card>
      {toast.node}
    </div>
  )
}
