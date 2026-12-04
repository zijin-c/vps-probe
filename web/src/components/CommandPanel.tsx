// 后台「执行命令」：终端窗口样式。管理员向这台服务器下发非交互命令（Linux sh -c / Windows cmd /c），同步显示输出。
// Agent 需在本机 config.yml 设置 enable_command: true，否则会直接回拒绝。
import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { api, type ExecResult } from '../lib/api'
import { clsx } from '../lib/format'

const LINUX_PRESETS: [string, string][] = [
  ['运行时间', 'uptime'],
  ['磁盘', 'df -h'],
  ['内存', 'free -m'],
  ['进程 Top', 'top -bn1 | head -n 15'],
  ['失败服务', 'systemctl --failed --no-pager'],
  ['连接统计', 'ss -s'],
  ['公网 IP', 'curl -s4 --max-time 5 ip.sb'],
]
const WINDOWS_PRESETS: [string, string][] = [
  ['系统版本', 'ver'],
  ['主机名', 'hostname'],
  ['网卡', 'ipconfig'],
  ['进程', 'tasklist /fo table | more +3'],
  ['磁盘', 'wmic logicaldisk get caption,freespace,size'],
  ['连接', 'netstat -an | find /c "ESTABLISHED"'],
]
const TIMEOUTS = [30, 300, 1800]

/** 看起来有破坏性的命令先确认一次 */
const RISKY = /\b(rm|reboot|shutdown|poweroff|halt|init\s+[06]|mkfs\w*|dd|kill(all)?|pkill|userdel|passwd|iptables\s+-F|chmod\s+-R|chown\s+-R|format|del|rd)\b|>\s*\/(etc|boot|dev)\//

interface Entry {
  id: number
  cmd: string
  at: Date
  res?: ExecResult
  err?: string
}

export default function CommandPanel({ id, online, name = 'server', windows = false }: { id: number; online: boolean; name?: string; windows?: boolean }) {
  const [cmd, setCmd] = useState('')
  const [busy, setBusy] = useState(false)
  const [log, setLog] = useState<Entry[]>([])
  const [timeout, setTimeoutSec] = useState(30)
  const inputRef = useRef<HTMLInputElement>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const hist = useRef<string[]>([])
  const histIdx = useRef(-1)
  const seq = useRef(0)
  const presets = windows ? WINDOWS_PRESETS : LINUX_PRESETS
  const host = name.replace(/\s+/g, '-')
  const prompt = windows ? `C:\\Users\\${host}>` : `root@${host}:~#`

  useEffect(() => { if (online && !busy) inputRef.current?.focus() }, [online, busy])
  useEffect(() => { bodyRef.current?.scrollTo({ top: bodyRef.current.scrollHeight }) }, [log, busy])

  const run = async (raw: string) => {
    const c = raw.trim()
    if (!c || busy) return
    if (c === 'clear' || c === 'cls') { setLog([]); return }
    if (RISKY.test(c) && !window.confirm(`这条命令可能有破坏性，确定在服务器上执行？\n\n${c}`)) return
    hist.current = [c, ...hist.current.filter((x) => x !== c)].slice(0, 50)
    histIdx.current = -1
    const entry: Entry = { id: ++seq.current, cmd: c, at: new Date() }
    setLog((l) => [...l, entry].slice(-50))
    setBusy(true)
    try {
      const res = await api<ExecResult>(`/probe/exec/${id}`, { method: 'POST', body: { command: c, timeout_seconds: timeout } })
      setLog((l) => l.map((e) => (e.id === entry.id ? { ...e, res } : e)))
    } catch (err) {
      setLog((l) => l.map((e) => (e.id === entry.id ? { ...e, err: (err as Error).message } : e)))
    } finally {
      setBusy(false)
    }
  }

  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') { e.preventDefault(); const c = cmd; setCmd(''); run(c); return }
    if (e.key === 'l' && e.ctrlKey) { e.preventDefault(); setLog([]); return }
    if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
      const h = hist.current
      if (!h.length) return
      e.preventDefault()
      const n = e.key === 'ArrowUp' ? Math.min(h.length - 1, histIdx.current + 1) : Math.max(-1, histIdx.current - 1)
      histIdx.current = n
      setCmd(n < 0 ? '' : h[n])
    }
  }

  return (
    <div className="term">
      <div className="term-bar">
        <span className="term-lights" aria-hidden="true"><i /><i /><i /></span>
        <span className="term-title">{windows ? 'cmd' : 'sh'} — {name}</span>
        <span className={clsx('term-state', online ? 'on' : 'off')}>{online ? '已连接' : '离线'}</span>
        <label className="term-to" title="单条命令的最长执行时间">
          超时
          <select value={timeout} onChange={(e) => setTimeoutSec(Number(e.target.value))}>
            {TIMEOUTS.map((t) => <option key={t} value={t}>{t < 60 ? `${t} 秒` : `${t / 60} 分钟`}</option>)}
          </select>
        </label>
      </div>

      <div className="term-body" ref={bodyRef} onClick={() => { if (!window.getSelection()?.toString()) inputRef.current?.focus() }}>
        <div className="term-dim">已连接到 {name}。命令以非交互方式执行，不支持 vim / top 等交互程序；输入 clear 或 Ctrl+L 清屏，↑↓ 翻历史。</div>
        {log.map((e) => (
          <div key={e.id} className="term-entry">
            <div className="term-line"><span className="term-ps">{prompt}</span> <span className="term-cmd">{e.cmd}</span></div>
            {e.err && <pre className="term-out err">{e.err}</pre>}
            {e.res?.error && <pre className="term-out err">{e.res.error}</pre>}
            {e.res && !e.res.error && (
              <>
                {e.res.stdout && <pre className="term-out">{e.res.stdout.replace(/^(\s*\n)+/, '').replace(/\s+$/, '')}</pre>}
                {e.res.stdout_truncated && <div className="term-dim">…输出过长，已截断</div>}
                {e.res.stderr && <pre className="term-out err">{e.res.stderr.replace(/\s+$/, '')}</pre>}
                <div className={clsx('term-meta', e.res.exit_code === 0 ? 'ok' : 'bad')}>
                  {e.res.timed_out ? '超时 · ' : ''}exit {e.res.exit_code} · {e.res.duration_ms} ms · {e.at.toLocaleTimeString()}
                </div>
              </>
            )}
            {!e.res && !e.err && <div className="term-dim term-wait">执行中<span className="term-dots" /></div>}
          </div>
        ))}
        <div className={clsx('term-line term-input', (!online || busy) && 'idle')}>
          <span className="term-ps">{prompt}</span>
          <input ref={inputRef} value={cmd} onChange={(e) => setCmd(e.target.value)} onKeyDown={onKey}
            disabled={!online || busy} placeholder={online ? '' : '服务器离线'}
            spellCheck={false} autoComplete="off" autoCapitalize="off" aria-label="命令" />
        </div>
      </div>

      <div className="term-foot">
        {presets.map(([label, c]) => (
          <button key={c} disabled={!online || busy} title={c} onClick={() => run(c)}>{label}</button>
        ))}
      </div>
    </div>
  )
}
