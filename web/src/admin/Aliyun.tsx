import { useCallback, useEffect, useState } from 'react'
import { ICalendar, ICloud, IRefresh } from '../components/icons'
import { Field, Meter, useToast } from '../components/ui'
import {
  api,
  type AliyunECSInstance, type AliyunSnapshot, type ProbeConfigView, type ServerRow,
} from '../lib/api'
import { fmtAgo, fmtBytes, fmtDate, toneVar } from '../lib/format'
import { PageHead, useAction } from './common'

function parseStrList(raw: string): string[] {
  return raw
    .split(/[,，\s]+/)
    .map((x) => x.trim())
    .filter(Boolean)
}

function parseNumList(raw: string): number[] {
  return raw
    .split(/[,，\s]+/)
    .map((x) => x.trim())
    .filter(Boolean)
    .map(Number)
    .filter((n) => Number.isFinite(n))
}

function parseExpiryInfo(raw?: string): { text: string; days?: number; tone: 'ok' | 'warn' | 'bad' | 'neutral' } {
  if (!raw) return { text: '按量/无到期日', tone: 'neutral' }
  const d = new Date(raw)
  if (isNaN(d.getTime())) return { text: raw, tone: 'neutral' }
  const days = Math.ceil((d.getTime() - Date.now()) / 86400_000)
  const dateStr = fmtDate(d)
  if (days <= 0) return { text: `${dateStr}（已到期）`, days, tone: 'bad' }
  if (days <= 7) return { text: `${dateStr}（余 ${days} 天）`, days, tone: 'bad' }
  if (days <= 30) return { text: `${dateStr}（余 ${days} 天）`, days, tone: 'warn' }
  return { text: `${dateStr}（余 ${days} 天）`, days, tone: 'ok' }
}

const CHARGE_LABEL: Record<string, string> = {
  PrePaid: '包年包月',
  PostPaid: '按量付费',
}

export default function Aliyun() {
  const toast = useToast()
  const { busy, run } = useAction()
  const [cfg, setCfg] = useState<ProbeConfigView | null>(null)
  const [snap, setSnap] = useState<AliyunSnapshot | null>(null)
  const [servers, setServers] = useState<ServerRow[]>([])
  const [refreshing, setRefreshing] = useState(false)
  const [syncingId, setSyncingId] = useState<string | null>(null)
  const [showConfig, setShowConfig] = useState(false)

  // 表单状态
  const [enabled, setEnabled] = useState(true)
  const [akId, setAkId] = useState('')
  const [akSecret, setAkSecret] = useState('')
  const [regions, setRegions] = useState('cn-hongkong')
  const [instanceIds, setInstanceIds] = useState('')
  const [billingEndpoint, setBillingEndpoint] = useState('business.ap-southeast-1.aliyuncs.com')
  const [cdtFreeGb, setCdtFreeGb] = useState(200)
  const [intervalMin, setIntervalMin] = useState(30)
  const [cdtAlerts, setCdtAlerts] = useState('80, 90, 95')
  const [balanceBelow, setBalanceBelow] = useState(0)
  const [exposeTraffic, setExposeTraffic] = useState(true)
  const [bindings, setBindings] = useState<Record<string, number>>({})

  const applyCfg = useCallback((v: ProbeConfigView) => {
    setCfg(v)
    const a = v.aliyun
    if (!a) return
    setEnabled(a.enabled)
    setAkId('')
    setAkSecret('')
    setRegions((a.regions || ['cn-hongkong']).join(', '))
    setInstanceIds((a.instance_ids || []).join(', '))
    setBillingEndpoint(a.billing_endpoint || 'business.ap-southeast-1.aliyuncs.com')
    setCdtFreeGb(a.cdt_free_gb || 200)
    setIntervalMin(a.interval_minutes || 30)
    setCdtAlerts((a.cdt_alert_percents || []).join(', '))
    setBalanceBelow(a.balance_alert_below || 0)
    setExposeTraffic(a.expose_traffic)
    setBindings(a.bindings || {})
    if (!a.has_access_key_id || !a.has_access_key_secret) {
      setShowConfig(true)
    }
  }, [])

  const loadAll = useCallback(() => {
    api<ProbeConfigView>('/probe/config').then(applyCfg).catch((e) => toast(e.message, 'err'))
    api<AliyunSnapshot | null>('/probe/aliyun').then(setSnap).catch(() => setSnap(null))
    api<ServerRow[]>('/server').then((d) => setServers(d || [])).catch(() => setServers([]))
  }, [applyCfg, toast])

  useEffect(() => { loadAll() }, [loadAll])

  const refreshNow = async () => {
    setRefreshing(true)
    try {
      const next = await api<AliyunSnapshot>('/probe/aliyun/refresh', { method: 'POST' })
      setSnap(next)
      if (next?.errors && Object.keys(next.errors).length > 0) {
        toast('已刷新，部分接口返回错误（见下方提示）', 'err')
      } else {
        toast('阿里云数据已更新', 'ok')
      }
    } catch (e) {
      toast(`刷新失败：${(e as Error).message}`, 'err')
    } finally {
      setRefreshing(false)
    }
  }

  const saveConfig = async (andRefresh = false) => {
    const body = {
      aliyun: {
        enabled,
        access_key_id: akId.trim() || undefined,
        access_key_secret: akSecret.trim() || undefined,
        regions: parseStrList(regions),
        instance_ids: parseStrList(instanceIds),
        billing_endpoint: billingEndpoint.trim() || 'business.ap-southeast-1.aliyuncs.com',
        cdt_free_gb: Number(cdtFreeGb) || 200,
        interval_minutes: Number(intervalMin) || 30,
        cdt_alert_percents: parseNumList(cdtAlerts),
        balance_alert_below: Math.max(0, Number(balanceBelow) || 0),
        expose_traffic: exposeTraffic,
        bindings,
      },
    }
    await run(async () => {
      const res = await api<{ config: ProbeConfigView }>('/probe/config', { method: 'PATCH', body })
      applyCfg(res.config)
      if (andRefresh && enabled) {
        await refreshNow()
      }
    }, andRefresh ? undefined : '阿里云配置已保存')
  }

  const updateBinding = async (instanceId: string, serverId: number) => {
    const next = { ...bindings }
    if (serverId > 0) next[instanceId] = serverId
    else delete next[instanceId]
    setBindings(next)
    try {
      const res = await api<{ config: ProbeConfigView }>('/probe/config', {
        method: 'PATCH',
        body: { aliyun: { bindings: next } },
      })
      applyCfg(res.config)
      const s = await api<AliyunSnapshot | null>('/probe/aliyun')
      setSnap(s)
      toast(serverId > 0 ? '已关联探针服务器' : '已切换为自动 IP 匹配', 'ok')
    } catch (e) {
      toast(`保存关联失败：${(e as Error).message}`, 'err')
    }
  }

  const syncExpiry = async (inst: AliyunECSInstance) => {
    const sid = bindings[inst.instance_id] || inst.server_id || 0
    if (!sid) {
      toast('请先在右侧下拉框为该 ECS 选择关联的探针服务器', 'err')
      return
    }
    setSyncingId(inst.instance_id)
    try {
      const endISO = await api<string>('/probe/aliyun/sync-expiry', {
        method: 'POST',
        body: { instance_id: inst.instance_id, server_id: sid },
      })
      toast(`已同步到期时间（${fmtDate(new Date(endISO))}）到服务器账单备注`, 'ok')
    } catch (e) {
      toast(`同步失败：${(e as Error).message}`, 'err')
    } finally {
      setSyncingId(null)
    }
  }

  if (!cfg) return <div className="empty">加载中…</div>

  const a = cfg.aliyun
  const configured = !!(a?.has_access_key_id && a?.has_access_key_secret)
  const cdt = snap?.cdt
  const bal = snap?.balance
  const bill = snap?.bill
  const instances = snap?.instances || []
  const cdtPct = cdt ? cdt.used_percent : 0
  const cdtTone: 'ok' | 'warn' | 'bad' = cdtPct >= 90 ? 'bad' : cdtPct >= 75 ? 'warn' : 'ok'
  const currency = bal?.currency || bill?.currency || 'USD'

  return (
    <>
      <PageHead
        title="阿里云监控"
        desc="只读 API 查询 ECS 状态与到期时间、账户余额、本月账单及 CDT 200 GB 共享免费公网流量。余额与账单仅管理后台可见。"
      >
        <button className="btn" onClick={() => setShowConfig((v) => !v)}>
          <ICloud />{showConfig ? '收起配置' : 'API 配置'}
        </button>
        <button className="btn primary" onClick={refreshNow} disabled={refreshing || !configured || !a?.enabled}>
          <IRefresh />{refreshing ? '拉取中…' : '立即刷新'}
        </button>
      </PageHead>

      {snap?.errors && Object.keys(snap.errors).length > 0 && (
        <div className="note warn" style={{ marginBottom: 14 }}>
          <strong>部分阿里云接口返回错误：</strong>
          <ul style={{ margin: '6px 0 0 18px', padding: 0 }}>
            {Object.entries(snap.errors).map(([k, v]) => (
              <li key={k}><code>{k}</code>：{v}</li>
            ))}
          </ul>
        </div>
      )}

      {/* 顶部指标卡片 */}
      <div className="ov-grid" style={{ marginBottom: 14 }}>
        <div className="glass sum c-ok">
          <div className="label">账户可用余额</div>
          <div className="big tnum">
            {bal ? bal.available_amount_raw : '—'}
            {bal && <small>{currency}</small>}
          </div>
          <div className="sub">
            {bal
              ? `现金 ${bal.available_cash_amount || '0'} · 信用 ${bal.credit_amount || '0'}`
              : configured ? '点击右上角「立即刷新」获取' : '尚未配置 AccessKey'}
          </div>
        </div>

        <div className="glass sum c-violet">
          <div className="label">本月账单{bill?.billing_cycle ? `（${bill.billing_cycle}）` : ''}</div>
          <div className="big tnum">
            {bill ? bill.total_pretax.toFixed(2) : '—'}
            {bill && <small>{currency}</small>}
          </div>
          <div className="sub">
            {bill
              ? `实付 ${bill.total_payment.toFixed(2)} · 券抵 ${bill.total_coupon.toFixed(2)}`
              : '按月汇总税前消费'}
          </div>
        </div>

        <div className="glass sum c-warn">
          <div className="label">CDT 免费公网流量（非中国内地共享）</div>
          <div className="big tnum" style={{ color: cdt && cdtPct >= 80 ? toneVar(cdtTone) : undefined }}>
            {cdt ? `${cdtPct.toFixed(1)}%` : '—'}
            {cdt && <small>/ {cdt.free_gb} GB</small>}
          </div>
          {cdt && (
            <div style={{ margin: '6px 0 4px' }}>
              <Meter value={cdtPct} tone={cdtTone} />
            </div>
          )}
          <div className="sub">
            {cdt
              ? `已用 ${fmtBytes(cdt.non_mainland_bytes)} · 剩余 ${fmtBytes(cdt.remaining_bytes)}`
              : '200 GB − 非中国内地出站用量'}
          </div>
        </div>

        <div className="glass sum">
          <div className="label">ECS 实例</div>
          <div className="big tnum">
            {snap ? instances.filter((x) => x.status === 'Running').length : '—'}
            {snap && <small>/ {instances.length}</small>}
          </div>
          <div className="sub">
            {snap?.updated_at ? `上次更新：${fmtAgo(snap.updated_at)}` : '等待首次拉取'}
          </div>
        </div>
      </div>

      {/* API 配置卡片 */}
      {showConfig && (
        <section className="glass card-pad" style={{ marginBottom: 14 }}>
          <div className="row" style={{ marginBottom: 14, flexWrap: 'wrap', gap: 8 }}>
            <h3 className="sec-title" style={{ margin: 0 }}>阿里云只读 API 配置</h3>
            {configured
              ? <span className="tag ok">已配置（{a?.access_key_id_masked}）</span>
              : <span className="tag plain">未配置密钥</span>}
            <span className="spacer" />
            <button className="btn sm" onClick={() => saveConfig(false)} disabled={busy}>仅保存</button>
            <button className="btn sm primary" onClick={() => saveConfig(true)} disabled={busy || refreshing}>
              保存并立即测试拉取
            </button>
          </div>
          <div className="note info" style={{ marginBottom: 14 }}>
            密钥仅保存在服务端 <code>data/probe.yaml</code>（<code>0600</code> 权限），绝不回显明文或暴露给前台访客。建议使用仅含 ECS / 账单 / CDT 只读权限的 RAM 子账号 AccessKey。
          </div>
          <div className="form">
            <div className="fld">
              <span>启用阿里云监控</span>
              <label className="check" style={{ height: 38 }}>
                <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
                开启定时拉取与 Telegram 告警
              </label>
            </div>
            <div className="fld">
              <span>前台卡片显示 CDT 流量</span>
              <label className="check" style={{ height: 38 }}>
                <input type="checkbox" checked={exposeTraffic} onChange={(e) => setExposeTraffic(e.target.checked)} />
                在已关联服务器的卡片上像普通周期流量一样显示 CDT 进度（不暴露余额与账单）
              </label>
            </div>
            <Field
              label={<>AccessKey ID {a?.has_access_key_id && <span className="tag ok" style={{ marginLeft: 6 }}>{a.access_key_id_masked}</span>}</>}
              hint="留空保持原值，填 - 清空"
            >
              <input className="input mono" placeholder={a?.has_access_key_id ? '留空保持原值' : 'LTAI5t…'} value={akId} onChange={(e) => setAkId(e.target.value)} />
            </Field>
            <Field
              label={<>AccessKey Secret {a?.has_access_key_secret && <span className="tag ok" style={{ marginLeft: 6 }}>已配置</span>}</>}
              hint="留空保持原值，填 - 清空"
            >
              <input className="input mono" type="password" placeholder={a?.has_access_key_secret ? '••••••••（留空保持原值）' : '输入 AccessKey Secret'} value={akSecret} onChange={(e) => setAkSecret(e.target.value)} />
            </Field>
            <Field label="ECS 地域" hint="多个用逗号分隔，默认 cn-hongkong">
              <input className="input mono" placeholder="cn-hongkong" value={regions} onChange={(e) => setRegions(e.target.value)} />
            </Field>
            <Field label="ECS 实例 ID（可选）" hint="逗号分隔，如 i-j6c7eggpvw3166fz28dq；留空则自动拉取所配地域全部实例">
              <input className="input mono" placeholder="留空查询全部，或填 i-xxx" value={instanceIds} onChange={(e) => setInstanceIds(e.target.value)} />
            </Field>
            <Field label="账单接口站点" hint="国际站 business.ap-southeast-1.aliyuncs.com，国内站 business.aliyuncs.com">
              <input className="input mono" value={billingEndpoint} onChange={(e) => setBillingEndpoint(e.target.value)} />
            </Field>
            <Field label="CDT 免费额度（GB）" hint="非中国内地每月共享免费额度，默认 200">
              <input className="input" type="number" min={1} value={cdtFreeGb} onChange={(e) => setCdtFreeGb(Number(e.target.value))} />
            </Field>
            <Field label="自动轮询间隔（分钟）" hint="范围 5 ~ 1440，默认 30 分钟">
              <input className="input" type="number" min={5} max={1440} value={intervalMin} onChange={(e) => setIntervalMin(Number(e.target.value))} />
            </Field>
            <Field label="CDT 流量 TG 告警阈值（%）" hint="逗号分隔，如 80, 90, 95；留空关闭">
              <input className="input mono" placeholder="80, 90, 95" value={cdtAlerts} onChange={(e) => setCdtAlerts(e.target.value)} />
            </Field>
            <Field label={`余额不足 TG 告警阈值（${currency}）`} hint="可用余额低于此值时每天提醒一次，0 表示关闭">
              <input className="input" type="number" min={0} step="0.5" value={balanceBelow} onChange={(e) => setBalanceBelow(Number(e.target.value))} />
            </Field>
          </div>
        </section>
      )}

      {/* ECS 实例列表 */}
      <section className="glass card-pad" style={{ marginBottom: 14 }}>
        <div className="row" style={{ marginBottom: 12 }}>
          <h3 className="sec-title" style={{ margin: 0 }}>ECS 实例</h3>
          <span className="muted" style={{ fontSize: 12 }}>关联探针服务器后，可一键同步到期时间，并在前台卡片自动展示 CDT 流量进度</span>
        </div>
        {instances.length === 0 ? (
          <div className="empty" style={{ padding: '24px 0' }}>
            {configured ? '暂无实例数据，请点击「立即刷新」或检查地域与实例 ID 配置' : '请先在上方填写阿里云 AccessKey 并保存'}
          </div>
        ) : (
          <div className="table-wrap">
            <table className="t">
              <thead>
                <tr>
                  <th>实例</th>
                  <th>状态</th>
                  <th>规格 / 公网 IP</th>
                  <th>到期时间</th>
                  <th>关联探针服务器</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {instances.map((inst) => {
                  const exp = parseExpiryInfo(inst.expired_time)
                  const boundVal = bindings[inst.instance_id] || 0
                  const effectiveSid = boundVal || inst.server_id || 0
                  return (
                    <tr key={inst.instance_id}>
                      <td>
                        <div style={{ fontWeight: 500 }}>{inst.instance_name || inst.instance_id}</div>
                        <div className="mono muted" style={{ fontSize: 12 }}>{inst.instance_id} · {inst.region_id}</div>
                      </td>
                      <td>
                        <span className={inst.status === 'Running' ? 'tag ok' : 'tag bad'}>
                          {inst.status === 'Running' ? '运行中' : inst.status}
                        </span>
                        <div className="muted" style={{ fontSize: 11, marginTop: 4 }}>
                          {CHARGE_LABEL[inst.charge_type] || inst.charge_type || '—'}
                        </div>
                      </td>
                      <td>
                        <div className="tnum">{inst.cpu} vCPU · {(inst.memory_mb / 1024).toFixed(inst.memory_mb % 1024 ? 1 : 0)} GB</div>
                        <div className="mono muted" style={{ fontSize: 12 }}>
                          {(inst.public_ips && inst.public_ips.length > 0) ? inst.public_ips.join(', ') : '无公网 IP'}
                        </div>
                      </td>
                      <td>
                        <span style={{ color: toneVar(exp.tone) }}>{exp.text}</span>
                      </td>
                      <td>
                        <select
                          className="input"
                          style={{ minWidth: 160, height: 32, padding: '0 8px' }}
                          value={boundVal}
                          onChange={(e) => updateBinding(inst.instance_id, Number(e.target.value))}
                        >
                          <option value={0}>
                            {inst.auto_matched && inst.server_name
                              ? `自动匹配：${inst.server_name}`
                              : '自动按公网 IP 匹配'}
                          </option>
                          {servers.map((s) => (
                            <option key={s.id} value={s.id}>{s.name} (#{s.id})</option>
                          ))}
                        </select>
                      </td>
                      <td>
                        <button
                          className="btn sm"
                          disabled={!effectiveSid || !inst.expired_time || syncingId === inst.instance_id}
                          onClick={() => syncExpiry(inst)}
                          title="把此 ECS 的到期时间写入对应探针服务器的公开备注（billingDataMod.endDate）"
                        >
                          <ICalendar />{syncingId === inst.instance_id ? '同步中…' : '同步到期时间'}
                        </button>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* 下方两列：CDT 明细 & 本月账单明细 */}
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 14 }}>
        <section className="glass card-pad">
          <h3 className="sec-title">CDT 本月公网出站明细</h3>
          {!cdt || !cdt.details || cdt.details.length === 0 ? (
            <div className="muted" style={{ fontSize: 13 }}>本月暂无 CDT 公网出站记录</div>
          ) : (
            <div className="table-wrap">
              <table className="t">
                <thead>
                  <tr><th>地域</th><th>线路类型</th><th>计入额度</th><th style={{ textAlign: 'right' }}>已用流量</th></tr>
                </thead>
                <tbody>
                  {cdt.details.map((d, idx) => (
                    <tr key={`${d.business_region_id}-${d.isp_type}-${idx}`}>
                      <td className="mono">{d.business_region_id}</td>
                      <td className="muted">{d.isp_type || '—'}</td>
                      <td>
                        <span className={d.non_mainland ? 'tag ok' : 'tag plain'}>
                          {d.non_mainland ? '非中国内地 200G' : '中国内地'}
                        </span>
                      </td>
                      <td className="tnum" style={{ textAlign: 'right' }}>{fmtBytes(d.traffic_bytes)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>

        <section className="glass card-pad">
          <h3 className="sec-title">本月账单明细{bill?.billing_cycle ? `（${bill.billing_cycle}）` : ''}</h3>
          {!bill || !bill.items || bill.items.length === 0 ? (
            <div className="muted" style={{ fontSize: 13 }}>本月暂无产生费用的账单项</div>
          ) : (
            <div className="table-wrap">
              <table className="t">
                <thead>
                  <tr><th>产品</th><th style={{ textAlign: 'right' }}>税前金额</th><th style={{ textAlign: 'right' }}>实付</th></tr>
                </thead>
                <tbody>
                  {bill.items.map((it, idx) => (
                    <tr key={`${it.product_code}-${idx}`}>
                      <td>
                        <div>{it.product_name || it.product_code}</div>
                        {it.product_detail && it.product_detail !== it.product_name && (
                          <div className="muted" style={{ fontSize: 11 }}>{it.product_detail}</div>
                        )}
                      </td>
                      <td className="tnum" style={{ textAlign: 'right' }}>{it.pretax_amount.toFixed(2)} {it.currency || currency}</td>
                      <td className="tnum muted" style={{ textAlign: 'right' }}>{it.payment_amount.toFixed(2)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      </div>
    </>
  )
}
