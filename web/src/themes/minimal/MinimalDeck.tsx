// 主题「极简」的首页概览横幅：总数与状态条 · 三网延迟 · 地区分布 · 实时流量曲线与资源均值。
import { useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Flag } from '../../components/brand'
import { ICalendar, IDown, ITraffic, IUp } from '../../components/icons'
import { CARRIERS } from '../../components/ServerCard'
import { bytesParts, clsx, fmtBytes, pct } from '../../lib/format'
import type { LatencyLine, LiveServer } from '../../lib/hooks'
import { regionBaseline, toneOfMs } from '../matrix/shared'
import { pickLine } from './MinimalCard'

type Filter = 'all' | 'online' | 'offline' | `g${number}`

interface Props {
  servers: LiveServer[]
  byServer: Map<number, LatencyLine[]>
  loaded: boolean
  filter: Filter
  setFilter: (f: Filter) => void
  region: string | null
  setRegion: (r: string | null) => void
}

const HIST = 48

/** 实时速率的小面积曲线，数据来自页面打开后每次推送的累加值 */
function Spark({ values, tone }: { values: number[]; tone: 'up' | 'dn' }) {
  const w = 120
  const h = 34
  if (values.length < 2) return <svg className={clsx('apd-spark', tone)} viewBox={`0 0 ${w} ${h}`} aria-hidden="true" />
  const max = Math.max(...values, 1)
  // 刚打开页面时样本少，按至少 16 个点的间距铺开，之后随样本增多逐渐变密
  const step = w / Math.max(values.length - 1, 15)
  const x0 = w - (values.length - 1) * step
  const pts = values.map((v, i) => [x0 + i * step, h - 2 - (v / max) * (h - 6)] as const)
  const line = pts.map(([x, y], i) => `${i ? 'L' : 'M'}${x.toFixed(1)},${y.toFixed(1)}`).join('')
  const area = `${line}L${w},${h}L${x0.toFixed(1)},${h}Z`
  return (
    <svg className={clsx('apd-spark', tone)} viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" aria-hidden="true">
      <path className="a" d={area} />
      <path className="l" d={line} />
    </svg>
  )
}

function Bar({ p, tone }: { p: number; tone: string }) {
  return <span className={clsx('apd-bar', tone)}><i style={{ width: `${Math.min(100, Math.max(p > 0 ? 2 : 0, p))}%` }} /></span>
}

export default function MinimalDeck({ servers, byServer, loaded, filter, setFilter, region, setRegion }: Props) {
  const nav = useNavigate()
  const online = servers.filter((s) => s.online)
  const offline = servers.length - online.length
  const up = online.reduce((a, s) => a + (s.state?.net_out_speed || 0), 0)
  const down = online.reduce((a, s) => a + (s.state?.net_in_speed || 0), 0)
  const totalOut = servers.reduce((a, s) => a + (s.state?.net_out_transfer || 0), 0)
  const totalIn = servers.reduce((a, s) => a + (s.state?.net_in_transfer || 0), 0)
  const total = totalIn + totalOut
  const expiring = servers.filter((s) => s.billing.daysLeft != null && s.billing.daysLeft <= 7)
  const avg = (f: (s: LiveServer) => number) => (online.length ? online.reduce((a, s) => a + f(s), 0) / online.length : 0)
  const cpu = avg((s) => s.state?.cpu || 0)
  const mem = avg((s) => pct(s.state?.mem_used, s.host?.mem_total))
  const disk = avg((s) => pct(s.state?.disk_used, s.host?.disk_total))

  // 上下行历史：每次推送记一笔，只保留最近 HIST 个
  const [hist, setHist] = useState<{ up: number[]; dn: number[] }>({ up: [], dn: [] })
  const last = useRef('')
  useEffect(() => {
    if (!loaded) return
    const stamp = online.map((s) => s.last_active).join()
    if (stamp === last.current) return
    last.current = stamp
    setHist((h) => ({ up: [...h.up, up].slice(-HIST), dn: [...h.dn, down].slice(-HIST) }))
  }, [loaded, up, down, online])

  // 三网延迟：所有在线节点该运营商 IPv4 线路的最新值取平均，阈值按各节点所在地区折算
  const carriers = useMemo(() => CARRIERS.map((c) => {
    let ms = 0, n = 0, loss = 0, ln = 0, base = 0, fail = 0
    for (const s of servers) {
      if (!s.online) continue
      const l = pickLine(byServer.get(s.id), c, false)
      if (!l) continue
      loss += l.loss; ln++
      if (l.latest == null) { fail++; continue }
      ms += l.latest; base += regionBaseline(s.country_code).base; n++
    }
    return { c, ms: n ? ms / n : null, base: n ? base / n : 100, loss: ln ? loss / ln : null, count: ln, fail }
  }).filter((x) => x.count > 0), [servers, byServer])

  // 地区分布：按国家统计，数量多的在前
  const regions = useMemo(() => {
    const m = new Map<string, { n: number; on: number }>()
    for (const s of servers) {
      const cc = (s.country_code || '').toLowerCase() || '—'
      const r = m.get(cc) || { n: 0, on: 0 }
      r.n++
      if (s.online) r.on++
      m.set(cc, r)
    }
    return [...m.entries()].sort((a, b) => b[1].n - a[1].n || a[0].localeCompare(b[0]))
  }, [servers])

  const health = !loaded ? '正在建立连接…' : offline ? null : servers.length ? '所有节点在线，运行平稳' : '暂无服务器'
  const busy = online.filter((s) => (s.state?.cpu || 0) >= 80).length

  return (
    <section className="deck apd">
      <div className="apd-top">
        <div className="apd-hero">
          <div className="eyebrow deck-eyebrow">Fleet status<span className="sep">/</span>节点总览</div>
          <div className="apd-count-row">
            <button type="button" className={clsx('deck-count', filter === 'online' && 'on', filter === 'offline' && 'on bad-on')}
              title={offline ? '点击切换：在线 / 离线 / 全部' : '点击只看在线'}
              onClick={() => setFilter(filter === 'all' ? (offline ? 'offline' : 'online') : filter === 'offline' ? 'online' : 'all')}>
              <span className="n">{online.length}</span>
              <span className="of">/{servers.length}</span>
            </button>
            <div className="apd-caption">
              <b>{health ?? <><span className="bad">{offline} 台离线</span>，其余节点在线运行</>}</b>
              <span>
                {regions.filter(([cc]) => cc !== '—').length} 个地区
                {busy > 0 && <> · <span className="warn">{busy} 台 CPU 繁忙</span></>}
                {expiring.length > 0 && <> · <span className="warn">{expiring.length} 台即将到期</span></>}
              </span>
            </div>
          </div>
          <div className="apd-strip" role="list" aria-label="节点状态">
            {servers.map((s) => {
              const c = s.state?.cpu || 0
              return (
                <i key={s.id} role="listitem" className={clsx(!s.online ? 'off' : c >= 80 ? 'bad' : c >= 50 ? 'warn' : 'ok')}
                  title={`${s.name} · ${s.online ? `CPU ${c.toFixed(1)}%` : '离线'}`} onClick={() => nav(`/server/${s.id}`)} />
              )
            })}
          </div>
        </div>

        <div className="apd-panel apd-lat">
          <div className="apd-ph">三网延迟<span>在线节点均值 · IPv4</span></div>
          {carriers.length ? carriers.map((x) => (
            <div key={x.c} className="apd-lr">
              <span className="c">{x.c}</span>
              <b className={clsx('ms', toneOfMs(x.ms, x.base))}>{x.ms != null ? (x.ms < 10 ? x.ms.toFixed(1) : Math.round(x.ms)) : '超时'}{x.ms != null && <small>ms</small>}</b>
              <Bar p={x.ms != null ? Math.min(100, (x.ms / (x.base * 2)) * 100) : 100} tone={toneOfMs(x.ms, x.base)} />
              <span className={clsx('loss', x.loss != null && x.loss >= 1 && 'bad')} title="平均丢包">{x.loss != null ? `${x.loss < 10 ? x.loss.toFixed(1) : Math.round(x.loss)}%` : '—'}</span>
            </div>
          )) : <div className="apd-empty">还没有三网监控</div>}
        </div>

        <div className="apd-panel apd-geo">
          <div className="apd-ph">
            地区分布
            <span>
              {region ? (
                <button type="button" className="apd-geo-clear" onClick={() => setRegion(null)}>
                  已选 {region === '—' ? '未知' : region.toUpperCase()} · 清除
                </button>
              ) : `${servers.length} 台`}
            </span>
          </div>
          <div className="apd-flags">
            {regions.map(([cc, r]) => {
              const active = region === cc
              return (
                <button
                  key={cc}
                  type="button"
                  className={clsx('apd-fl', r.on < r.n && 'part', active && 'on')}
                  aria-pressed={active}
                  title={`${cc === '—' ? '未知地区' : cc.toUpperCase()} · ${r.on}/${r.n} 在线 · ${active ? '点击取消筛选' : '点击只看该地区'}`}
                  onClick={() => setRegion(active ? null : cc)}
                >
                  {cc !== '—' ? <Flag code={cc} className="f" /> : <i className="f none" />}
                  <em>{cc !== '—' ? cc.toUpperCase() : '未知'}</em>
                  <b>{r.n}</b>
                </button>
              )
            })}
          </div>
        </div>
      </div>

      <dl className="apd-tiles">
        <div className="apd-t">
          <dt><IUp />上行</dt>
          <dd>{bytesParts(up)[0]}<small>{bytesParts(up)[1]}/s</small></dd>
          <Spark values={hist.up} tone="up" />
        </div>
        <div className="apd-t">
          <dt><IDown />下行</dt>
          <dd>{bytesParts(down)[0]}<small>{bytesParts(down)[1]}/s</small></dd>
          <Spark values={hist.dn} tone="dn" />
        </div>
        <div className="apd-t">
          <dt><ITraffic />累计流量</dt>
          <dd>{bytesParts(total)[0]}<small>{bytesParts(total)[1]}</small></dd>
          <span className="apd-split" aria-hidden="true"><i className="o" style={{ flex: totalOut || 1 }} /><i className="n" style={{ flex: totalIn || 1 }} /></span>
          <span className="apd-sub"><i className="o" />出 {fmtBytes(totalOut)}<i className="n" />入 {fmtBytes(totalIn)}</span>
        </div>
        <div className="apd-t apd-res">
          <dt>资源均值</dt>
          {[['CPU', cpu, 'cpu'], ['内存', mem, 'mem'], ['硬盘', disk, 'disk']].map(([k, v, t]) => (
            <div key={k as string} className="apd-rr"><span>{k}</span><Bar p={v as number} tone={t as string} /><b>{(v as number).toFixed(0)}%</b></div>
          ))}
        </div>
        <div className="apd-t">
          <dt><ICalendar />7 天内到期</dt>
          <dd className={clsx(expiring.length > 0 && 'warn')}>{expiring.length}<small>台</small></dd>
          <span className="apd-sub" title={expiring.map((s) => s.name).join('、')}>{expiring.length ? expiring.map((s) => s.name).join('、') : '近期无需续费'}</span>
        </div>
      </dl>
    </section>
  )
}
