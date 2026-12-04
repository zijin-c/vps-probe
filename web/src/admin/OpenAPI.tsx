import { useState } from 'react'
import { ICopy, IPlus, ITrash } from '../components/icons'
import { Field, Modal, copyText, useToast } from '../components/ui'
import { api, type ServerRow } from '../lib/api'
import { fmtAgo, fmtDate } from '../lib/format'
import { PageHead, useAction, useConfirmDelete, useList } from './common'

interface TokenView {
  id: number
  name: string
  scopes: string[]
  server_ids?: number[]
  expires_at?: string
  last_used_at?: string
  last_used_ip?: string
  created_at: string
}

const LEVELS = {
  read: { label: '只读', scopes: ['nezha:inventory:read', 'nezha:server:read', 'nezha:service:read'], desc: '查看服务器清单、状态与延迟' },
  exec: { label: '读取 + 执行命令', scopes: ['nezha:inventory:read', 'nezha:server:read', 'nezha:service:read', 'nezha:server:exec'], desc: '额外允许在开启了 enable_command 的服务器上执行命令（可用于整机备份）' },
} as const
type Level = keyof typeof LEVELS

const levelOf = (t: TokenView): string => (t.scopes.includes('nezha:server:exec') ? '读取 + 执行' : t.scopes.some((s) => s.includes('admin') || s === 'nezha:*') ? '完全权限' : '只读')

export default function OpenAPI() {
  const { data, reload } = useList<TokenView>('/api-tokens')
  const { data: servers } = useList<ServerRow>('/server')
  const [creating, setCreating] = useState(false)
  const [plain, setPlain] = useState<string | null>(null)
  const { run } = useAction()
  const confirmDelete = useConfirmDelete()
  const toast = useToast()
  const origin = location.origin

  const del = async (t: TokenView) => {
    if (!(await confirmDelete(t.name, '使用这个 Token 的程序会立即失去访问权限。'))) return
    if (await run(() => api(`/api-tokens/${t.id}`, { method: 'DELETE' }), '已吊销')) reload()
  }

  const example = `# 服务器清单
curl -H "Authorization: Bearer <TOKEN>" ${origin}/api/v1/probe/open/servers

# 在全部服务器上执行（也可传 "server_ids": [1,2]）
curl -X POST -H "Authorization: Bearer <TOKEN>" -H "Content-Type: application/json" \\
  -d '{"all":true,"command":"df -h /","timeout_seconds":60}' \\
  ${origin}/api/v1/probe/open/exec

# 单台执行
curl -X POST -H "Authorization: Bearer <TOKEN>" -H "Content-Type: application/json" \\
  -d '{"command":"uptime"}' ${origin}/api/v1/probe/open/exec/1`

  return (
    <>
      <PageHead title="开放接口" desc="给 OpsHub、AI 助手或脚本用的 API Token。Token 只在创建时显示一次，面板只保存它的哈希。">
        <button className="btn primary" onClick={() => setCreating(true)}><IPlus />创建 Token</button>
      </PageHead>

      <div className="note warn" style={{ marginBottom: 14 }}>
        带「执行命令」权限的 Token 等同于能以 root 身份操作所有开启了 <span className="mono">enable_command</span> 的服务器。只交给你信任的程序，建议限定服务器并设置有效期；泄露后在这里吊销即可。
      </div>

      <div className="glass table-wrap">
        <table className="t stack">
          <thead><tr><th>名称</th><th>权限</th><th>服务器</th><th>有效期</th><th>最近使用</th><th>创建</th><th /></tr></thead>
          <tbody>
            {data === null && <tr><td colSpan={7} className="empty">加载中…</td></tr>}
            {data?.length === 0 && <tr><td colSpan={7} className="empty">还没有 Token</td></tr>}
            {data?.map((t) => (
              <tr key={t.id}>
                <td className="first"><b>{t.name}</b></td>
                <td data-l="权限"><span className={t.scopes.includes('nezha:server:exec') ? 'tag warn' : 'tag plain'}>{levelOf(t)}</span></td>
                <td data-l="服务器">{t.server_ids?.length ? t.server_ids.map((id) => servers?.find((s) => s.id === id)?.name || `#${id}`).join('、') : <span className="muted">全部</span>}</td>
                <td data-l="有效期" className="muted">{t.expires_at ? fmtDate(new Date(t.expires_at)) : '永久'}</td>
                <td data-l="最近使用" className="muted">{t.last_used_at ? `${fmtAgo(t.last_used_at)} · ${t.last_used_ip || ''}` : '从未'}</td>
                <td data-l="创建" className="muted">{fmtAgo(t.created_at)}</td>
                <td><div className="act"><button className="btn sm ghost danger" onClick={() => del(t)}><ITrash />吊销</button></div></td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <h3 className="sec-title" style={{ marginTop: 24 }}>调用示例</h3>
      <div className="code">{example}</div>
      <p className="muted" style={{ fontSize: 12.5 }}>
        命令用 <span className="mono">sh -c</span> 执行，<span className="mono">timeout_seconds</span> 最长 3600，<span className="mono">max_output_bytes</span> 最大 1 MiB。返回 <span className="mono">exit_code / stdout / stderr / duration_ms</span>。
        <button className="btn xs" style={{ marginLeft: 8 }} onClick={() => copyText(example).then(() => toast('已复制', 'ok'))}><ICopy />复制示例</button>
      </p>

      {creating && <CreateModal servers={servers || []} onClose={() => setCreating(false)} onCreated={(tok) => { setCreating(false); setPlain(tok); reload() }} />}
      {plain && (
        <Modal title="Token 已创建" onClose={() => setPlain(null)} width={560}>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            <p className="muted" style={{ margin: 0 }}>请立即复制保存，关闭后无法再次查看。</p>
            <div className="code">{plain}</div>
            <button className="btn primary" onClick={() => copyText(plain).then(() => toast('已复制 Token', 'ok'))}><ICopy />复制 Token</button>
          </div>
        </Modal>
      )}
    </>
  )
}

function CreateModal({ servers, onClose, onCreated }: { servers: ServerRow[]; onClose: () => void; onCreated: (token: string) => void }) {
  const [name, setName] = useState('OpsHub')
  const [level, setLevel] = useState<Level>('exec')
  const [days, setDays] = useState(0)
  const [ids, setIds] = useState<number[]>([])
  const { run, busy } = useAction()

  const submit = async () => {
    let token = ''
    const ok = await run(async () => {
      const r = await api<{ token: string }>('/api-tokens', { method: 'POST', body: { name: name.trim(), scopes: LEVELS[level].scopes, server_ids: ids.length ? ids : undefined, expires_in_days: days || undefined } })
      token = r.token
    })
    if (ok && token) onCreated(token)
  }

  return (
    <Modal title="创建 API Token" onClose={onClose} width={600}
      footer={<><button className="btn" onClick={onClose}>取消</button><button className="btn primary" disabled={busy || !name.trim()} onClick={submit}>创建</button></>}>
      <div className="form">
        <Field label="名称" hint="用来区分是谁在用，例如 OpsHub / AI 助手" full>
          <input className="input" value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field label="权限" full>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            {(Object.keys(LEVELS) as Level[]).map((k) => (
              <label key={k} className="check" style={{ alignItems: 'flex-start' }}>
                <input type="radio" name="lvl" checked={level === k} onChange={() => setLevel(k)} />
                <span><b>{LEVELS[k].label}</b><br /><span className="muted" style={{ fontSize: 12 }}>{LEVELS[k].desc}</span></span>
              </label>
            ))}
          </div>
        </Field>
        <Field label="有效期">
          <select className="select" value={days} onChange={(e) => setDays(Number(e.target.value))}>
            <option value={0}>永久</option>
            <option value={30}>30 天</option>
            <option value={90}>90 天</option>
            <option value={365}>1 年</option>
          </select>
        </Field>
        <Field label="限定服务器" hint="不选 = 全部服务器" full>
          <div className="wrap">
            {servers.map((s) => (
              <label key={s.id} className="check">
                <input type="checkbox" checked={ids.includes(s.id)} onChange={(e) => setIds(e.target.checked ? [...ids, s.id] : ids.filter((x) => x !== s.id))} />{s.name}
              </label>
            ))}
          </div>
        </Field>
      </div>
    </Modal>
  )
}
