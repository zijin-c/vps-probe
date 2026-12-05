// 主题「极简」：Apple 风格的白色大圆角卡片，宽高约 3:4。
// 信息分块：标题与标签 → 四项指标 → 网络与账单 → 三网延迟/丢包 → 三网去回程。
import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { priceText } from '../../lib/billing'
import { bytesParts, clsx, fmtAgo, fmtBytes, pct } from '../../lib/format'
import type { LatencyLine } from '../../lib/hooks'
import { CARRIERS, coreCount } from '../../components/ServerCard'
import { Flag } from '../../components/brand'
import { isPremiumRoute, regionBaseline, toneOfMs } from '../matrix/shared'
import type { CardProps } from '../registry'

export const SAMPLES = 24

export const fmtDays = (sec: number) => {
  const s = Math.max(0, sec)
  const d = Math.floor(s / 86400)
  if (d > 0) return `${d} 天`
  const h = Math.floor(s / 3600)
  return h > 0 ? `${h} 小时` : `${Math.max(1, Math.floor(s / 60))} 分钟`
}

function Speed({ v }: { v?: number }) {
  const [n, u] = bytesParts(v)
  return <>{n}<small>{(u.replace(/i?B$/, '') || '') + 'B/s'}</small></>
}

export const isV6 = (name: string) => /v6/i.test(name)

export function pickLine(lines: LatencyLine[] | undefined, carrier: string, v6: boolean) {
  return lines?.find((l) => l.name.includes(carrier) && isV6(l.name) === v6)
}

/** 丢包方块的颜色：无丢包绿、零星丢包黄、过半失败红 */
const lossTone = (v: number) => (v >= 50 ? 'bad' : v > 0 ? 'warn' : 'ok')

/** 最近 n 个点：延迟模式传延迟（null = 失败）按快慢着色；丢包模式传每个点的丢包百分比 */
export function Pills({ values, base, mode, n = SAMPLES }: { values: (number | null)[]; base: number; mode: 'ms' | 'loss'; n?: number }) {
  const pts = values.slice(-n)
  return (
    <span className={clsx('ap-pills', mode)} style={{ ['--n' as string]: n }} aria-hidden="true">
      {Array.from({ length: n - pts.length }, (_, i) => <i key={`p${i}`} />)}
      {pts.map((v, i) => <i key={i} className={v == null ? 'bad' : mode === 'loss' ? lossTone(v) : toneOfMs(v, base)} />)}
    </span>
  )
}

function Metric({ k, value, p, sub, tone }: { k: string; value: string; p: number; sub: string; tone: string }) {
  return (
    <div className={clsx('ap-m', tone)}>
      <span className="ap-k">{k}</span>
      <b className="ap-v">{value}</b>
      <span className="ap-bar"><i style={{ width: `${Math.min(100, Math.max(p > 0 ? 2 : 0, p))}%` }} /></span>
      <span className="ap-sub">{sub}</span>
    </div>
  )
}

/** IPv4 / IPv6 小分段控件 */
export function FamSeg({ v6, set }: { v6: boolean; set: (v: boolean) => void }) {
  return (
    <span className="ap-seg" onClick={(e) => e.stopPropagation()} role="group" aria-label="协议">
      <button className={clsx(!v6 && 'on')} onClick={() => set(false)}>IPv4</button>
      <button className={clsx(v6 && 'on')} onClick={() => set(true)}>IPv6</button>
    </span>
  )
}

export default function MinimalCard({ s, traffic, latency, brief }: CardProps) {
  const nav = useNavigate()
  const h = s.host || {}
  const st = s.state || {}
  const b = s.billing
  const memP = pct(st.mem_used, h.mem_total)
  const diskP = pct(st.disk_used, h.disk_total)
  const hasV6 = !!latency?.some((l) => isV6(l.name))
  const [v6, setV6] = useState(false)
  const base = regionBaseline(s.country_code).base
  const open = () => nav(`/server/${s.id}`)

  const limited = !!traffic?.limit
  const tUsed = limited ? traffic!.used : (st.net_in_transfer || 0) + (st.net_out_transfer || 0)
  const tP = limited ? pct(traffic!.used, traffic!.limit) : 0
  const lines = CARRIERS.map((c) => ({ c, l: pickLine(latency, c, v6) })).filter((x) => x.l)
  const routes = CARRIERS.filter((c) => brief?.inbound?.[c] || brief?.routes?.[c])
  const price = priceText(b)
  const cores = coreCount(h.cpu)

  return (
    <article className={clsx('ap-card', !s.online && 'down')} onClick={open} role="link" tabIndex={0}
      onKeyDown={(e) => e.key === 'Enter' && open()} aria-label={s.name}>
      <header className="ap-head">
        <i className={clsx('ap-dot', s.online ? 'on' : 'off')} />
        <h3 className="ap-name" title={s.name}>{s.name}</h3>
        {brief?.ip_type && <span className={clsx('ap-badge', brief.ip_type === 'native' ? 'ok' : 'warn')}>{brief.ip_type === 'native' ? '原生' : '广播'}</span>}
        <span className="spacer" />
        <Flag code={s.country_code} className="ap-flag" />
      </header>

      <div className="ap-tags">
        <span>{s.online ? `在线 ${fmtDays(st.uptime || 0)}` : `离线 · ${fmtAgo(s.last_active)}`}</span>
        {price && <span>{price}</span>}
        {cores > 0 && <span>{cores} 核</span>}
      </div>

      <div className="ap-metrics">
        <Metric k="CPU" tone="cpu" value={`${(st.cpu || 0).toFixed(1)}%`} p={st.cpu || 0} sub={`负载 ${(st.load_1 ?? 0).toFixed(2)}`} />
        <Metric k="内存" tone="mem" value={`${memP.toFixed(1)}%`} p={memP} sub={`${fmtBytes(st.mem_used)} / ${fmtBytes(h.mem_total)}`} />
        <Metric k="硬盘" tone="disk" value={`${diskP.toFixed(1)}%`} p={diskP} sub={`${fmtBytes(st.disk_used)} / ${fmtBytes(h.disk_total)}`} />
        <Metric k="流量" tone="net" value={limited ? `${tP.toFixed(1)}%` : '不限'} p={tP}
          sub={`${fmtBytes(tUsed)} / ${limited ? fmtBytes(traffic!.limit, 0) : '∞'}`} />
      </div>

      <div className="ap-net">
        <div><span className="ap-k">实时</span><b className="up">↑ <Speed v={st.net_out_speed} /></b><b className="dn">↓ <Speed v={st.net_in_speed} /></b></div>
        <div><span className="ap-k">累计</span><b>↑ {fmtBytes(st.net_out_transfer)}</b><b>↓ {fmtBytes(st.net_in_transfer)}</b></div>
        <div><span className="ap-k">剩余</span><b className={b.daysLeft != null && b.daysLeft <= 7 ? 'bad' : ''}>{b.permanent ? '永久' : b.daysLeft != null ? `${Math.max(0, b.daysLeft)} 天` : '—'}</b><b className="muted">{b.remainingValue || '—'}</b></div>
      </div>

      {lines.length > 0 && (
        <section className="ap-lat">
          <div className="ap-sh"><span>三网延迟</span><span className="spacer" />{hasV6 && <FamSeg v6={v6} set={setV6} />}</div>
          {lines.map(({ c, l }) => (
            <div key={c} className="ap-lr" title={`${l!.name} · 平均 ${Math.round(l!.avg)} ms · 丢包 ${l!.loss.toFixed(1)}%`}>
              <span className="c">{c}</span>
              <b className={clsx('ms', toneOfMs(l!.latest, base))}>{l!.latest != null ? Math.round(l!.latest) : '超时'}{l!.latest != null && <small>ms</small>}</b>
              <Pills values={l!.delays} base={base} mode="ms" />
              <span className={clsx('loss', l!.loss >= 1 && 'bad')}>{l!.loss < 0.05 ? '0' : l!.loss < 10 ? l!.loss.toFixed(1) : Math.round(l!.loss)}%</span>
              <Pills values={l!.losses} base={base} mode="loss" n={12} />
            </div>
          ))}
        </section>
      )}

      {routes.length > 0 && (
        <section className="ap-route">
          <div className="ap-rr ap-rh"><span className="ap-sh-t">三网线路</span><span>去程</span><span>回程</span></div>
          {routes.map((c) => {
            const go = brief?.inbound?.[c]
            const back = brief?.routes?.[c]
            return (
              <div key={c} className="ap-rr">
                <span className="c">{c}</span>
                <span className={clsx('chip go', isPremiumRoute(go?.label, go?.premium) && 'prem', (!go || go.guess) && 'dim')} title={go?.guess ? '推测' : undefined}>{go?.label || '—'}</span>
                <span className={clsx('chip back', isPremiumRoute(back?.label, back?.premium) && 'prem', !back && 'dim')}>{back?.label || '—'}</span>
              </div>
            )
          })}
        </section>
      )}
    </article>
  )
}
