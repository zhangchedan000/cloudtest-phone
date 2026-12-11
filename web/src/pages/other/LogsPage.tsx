import { CloseCircleFilled, DeleteOutlined, ExclamationCircleFilled, InfoCircleFilled, ReloadOutlined, SearchOutlined } from '@ant-design/icons'
import { App, Button, Empty, Input, Segmented, Select, Tooltip } from 'antd'
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { PageHeader } from '@/components/bits'
import { ServerSelect } from '@/components/ServerSelect'
import { api, LOCAL, type AgentEvent, type AIAction } from '@/data/api'
import { usePersisted } from '@/data/persist'
import { useWorkspace } from '@/data/store'
import { TOOL_NAMES } from './AIPage'

/**
 * 「日志」页（2026-12-11 用户要求：左边栏单独一个日志页，分几类，方便排查问题）。
 * 数据：管家的事件日志（GET /api/events：管理页操作 + 管家运行日志按来源归类）+ AI 操作记录（GET /api/ai/log），合在一起按时间排。
 */

type Cat = 'op' | 'phone' | 'net' | 'system' | 'ai'
type Level = 'info' | 'warn' | 'error'
interface Row { time: string; cat: Cat; level: Level; msg: string; phone?: string; src?: string; ip?: string; keyId?: string; keyName?: string; act?: string }

const CATS: { key: Cat | 'all'; label: string; hint: string }[] = [
  { key: 'all', label: '全部', hint: '所有日志，新的在前' },
  { key: 'op', label: '操作记录', hint: '在管理页上点过的：开关机、新建删除、改参数、换代理、装 App…（谁在哪台电脑上点的）' },
  { key: 'phone', label: '手机', hint: '手机开机过程、开机后设置、备份恢复、传感器、蓝牙等' },
  { key: 'net', label: '网络和代理', hint: '上网检查、断网待机、代理检测、WiFi、订阅更新' },
  { key: 'system', label: '系统', hint: '管家启动、在线升级、内存保护、自动重启、宿主机' },
  { key: 'ai', label: 'AI 操作', hint: 'AI（Claude 等）用钥匙做过的操作' }
]
const CAT_LABEL: Record<Cat, string> = { op: '操作', phone: '手机', net: '网络', system: '系统', ai: 'AI' }

const LEVEL_ICON: Record<Level, ReactNode> = {
  error: <CloseCircleFilled className="pp-log-ico error" />,
  warn: <ExclamationCircleFilled className="pp-log-ico warn" />,
  info: <InfoCircleFilled className="pp-log-ico info" />
}

/** 演示模式（没连管家）给几条样子货，页面能看出长什么样。 */
function demoRows(): Row[] {
  const t = (minAgo: number) => new Date(Date.now() - minAgo * 60000).toISOString()
  return [
    { time: t(1), cat: 'op', level: 'info', msg: '测试-A01：开机', phone: 'p-a01', ip: '192.168.68.147' },
    { time: t(2), cat: 'net', level: 'warn', msg: '代理「res-la」连续 45 秒不通，测试-B01 自动待机', src: 'netfreeze.go' },
    { time: t(5), cat: 'phone', level: 'info', msg: '测试-A01 开机完成，用时 17.7 秒', src: 'fakes.go' },
    { time: t(9), cat: 'ai', level: 'info', msg: '默认钥匙：截图 · 测试-A01', keyId: 'k1', keyName: '默认钥匙' },
    { time: t(12), cat: 'op', level: 'error', msg: '测试-A02：开机，失败：代理不通，不能开机', phone: 'p-a02', ip: '192.168.68.147' },
    { time: t(60), cat: 'system', level: 'info', msg: 'prism-phone-agent 0ec72d3 监听 :8099', src: 'main.go' },
    { time: t(1500), cat: 'system', level: 'warn', msg: '内存快满了：把最久没用的待机手机转成休眠', src: 'tiering.go' }
  ]
}

function aiRow(a: AIAction, phoneName: (id: string) => string): Row {
  const phone = typeof a.args?.phone === 'string' ? a.args.phone : undefined
  const what = TOOL_NAMES[a.tool] ?? a.tool
  return {
    time: a.time, cat: 'ai', level: a.ok ? 'info' : 'error', phone, ip: a.ip, keyId: a.keyId || a.key, keyName: a.key, act: what,
    msg: `${a.key ? `${a.key}：` : ''}${what}${phone ? ` · ${phoneName(phone)}` : ''}${a.ok ? '' : `，失败：${a.error ?? ''}`}`
  }
}

const dayLabel = (d: Date) => {
  const today = new Date(); today.setHours(0, 0, 0, 0)
  const day = new Date(d); day.setHours(0, 0, 0, 0)
  const diff = Math.round((today.getTime() - day.getTime()) / 86400000)
  return diff === 0 ? '今天' : diff === 1 ? '昨天' : d.toLocaleDateString('zh-CN', { month: 'long', day: 'numeric', weekday: 'short' })
}

export function LogsPage() {
  const ws = useWorkspace()
  const { message, modal } = App.useApp()
  const [serverId, setServerId] = useState(LOCAL)
  const [cat, setCat] = usePersisted<Cat | 'all'>('pp.logs.cat', 'all')
  const [level, setLevel] = usePersisted<'all' | 'problem' | 'error'>('pp.logs.level', 'all')
  const [phone, setPhone] = useState('')
  // 跟着类别变的筛选项（2026-12-11 用户要求：选了哪类就给哪类能用的筛选）
  const [keyId, setKeyId] = useState('') // AI：哪把钥匙
  const [act, setAct] = useState('')     // 操作记录 / AI：做了什么
  const [ip, setIp] = useState('')       // 操作记录 / AI：从哪台电脑
  const [src, setSrc] = useState('')     // 手机 / 网络 / 系统：哪个模块记的
  useEffect(() => { setKeyId(''); setAct(''); setIp(''); setSrc('') }, [cat])
  const [query, setQuery] = useState('')
  const [rows, setRows] = useState<Row[]>()
  const [err, setErr] = useState('')
  const [loading, setLoading] = useState(false)
  const [limit, setLimit] = useState(300)
  const [liveKeys, setLiveKeys] = useState<Set<string>>()

  const phoneName = useCallback((id: string) => ws.phones.find((p) => p.id === id || p.name === id)?.name ?? id, [ws.phones])
  const sid = serverId === LOCAL ? undefined : serverId

  const load = useCallback(() => {
    if (ws.mode === 'demo') { setRows(demoRows()); return Promise.resolve() }
    setLoading(true)
    return Promise.all([api.events(5000, sid), api.aiLogOn(3000, sid).catch(() => [] as AIAction[])])
      .then(([ev, ai]) => {
        if (!sid) api.ai().then((info) => setLiveKeys(new Set((info.keys ?? []).flatMap((k) => [k.id, k.name])))).catch(() => setLiveKeys(undefined))
        const list: Row[] = [...ev.events.map((e: AgentEvent) => ({ ...e }) as Row), ...ai.map((a) => aiRow(a, phoneName))]
        list.sort((a, b) => (a.time < b.time ? 1 : a.time > b.time ? -1 : 0))
        setRows(list); setErr('')
      })
      .catch((e: Error) => setErr(e.message))
      .finally(() => setLoading(false))
  }, [ws.mode, sid, phoneName])
  useEffect(() => { void load() }, [load])
  // 开着这页时每 15 秒自动刷新一次
  useEffect(() => { const t = setInterval(() => { if (!document.hidden) void load() }, 15000); return () => clearInterval(t) }, [load])
  useEffect(() => { setLimit(300) }, [cat, level, phone, query, serverId, keyId, act, ip, src])

  const count = useMemo(() => {
    const m: Record<string, [number, number]> = { all: [0, 0] }
    for (const r of rows ?? []) {
      for (const k of ['all', r.cat]) {
        const c = m[k] ?? [0, 0]
        c[0]++
        if (r.level === 'error') c[1]++
        m[k] = c
      }
    }
    return m
  }, [rows])

  // 消息里出现的手机 ID 换成名字（运行日志里打的多是 ID）
  const idToName = useMemo(() => ws.phones.map((p) => [p.id, p.name] as const).filter(([id]) => id.length >= 6), [ws.phones])
  const pretty = (msg: string) => idToName.reduce((m, [id, name]) => (m.includes(id) ? m.split(id).join(`「${name}」`) : m), msg)
  const mentions = (r: Row, id: string) => r.phone === id || r.msg.includes(id) || r.msg.includes(phoneName(id))

  // 操作记录的「做了什么」：消息是「手机名：开机」或「开机」，后面可能带「，失败：…」
  const actOf = (r: Row) => r.act ?? (r.cat === 'op' ? r.msg.split('，失败')[0].split('：').pop()?.trim() : undefined)
  // 下拉选项都从当前类别的记录里收集（删掉的钥匙、手机也在，方便查历史），按次数多少排
  const inCat = useMemo(() => (rows ?? []).filter((r) => cat === 'all' || r.cat === cat), [rows, cat])
  const optionsBy = (get: (r: Row) => string | undefined, label?: (v: string, r: Row) => string) => {
    const m = new Map<string, { label: string; n: number }>()
    for (const r of inCat) {
      const v = get(r)
      if (!v) continue
      const x = m.get(v)
      if (x) x.n++
      else m.set(v, { label: label ? label(v, r) : v, n: 1 })
    }
    return [...m.entries()].sort((a, b) => b[1].n - a[1].n).map(([value, x]) => ({ value, label: `${x.label}（${x.n}）` }))
  }
  // 钥匙：现在还在的排前面；删掉的钥匙留着记录（查历史用），标「已删除」放最后
  const keyOptions = useMemo(() => {
    const opts = optionsBy((r) => r.keyId, (v, r) => r.keyName || v)
    if (!liveKeys) return opts
    const alive = (v: string) => liveKeys.has(v) || v === 'admin' || v === '管理口令'
    return [...opts.filter((o) => alive(o.value)), ...opts.filter((o) => !alive(o.value)).map((o) => ({ ...o, label: `${o.label} · 已删除` }))]
  }, [inCat, liveKeys])
  const actOptions = useMemo(() => optionsBy(actOf), [inCat])
  const ipOptions = useMemo(() => optionsBy((r) => r.ip), [inCat])
  const srcOptions = useMemo(() => optionsBy((r) => r.src?.replace(/\.go$/, '')), [inCat])
  const show = {
    phone: cat !== 'system',
    key: cat === 'ai',
    // 用户 12-12：筛选别太啰嗦，原来的「哪台手机」上面只给 AI 操作加一个「哪把钥匙」就够了
    act: false,
    ip: false,
    src: false
  }
  const q = query.trim().toLowerCase()
  const shown = (rows ?? []).filter((r) => (cat === 'all' || r.cat === cat)
    && (level === 'all' || (level === 'error' ? r.level === 'error' : r.level !== 'info'))
    && (!phone || mentions(r, phone))
    && (!keyId || r.keyId === keyId)
    && (!act || actOf(r) === act)
    && (!ip || r.ip === ip)
    && (!src || r.src?.replace(/\.go$/, '') === src)
    && (!q || pretty(r.msg).toLowerCase().includes(q) || (r.src ?? '').toLowerCase().includes(q) || (r.ip ?? '').includes(q)))
  const page = shown.slice(0, limit)

  const clear = () => modal.confirm({
    title: '清空日志？', content: '清掉这台服务器上的操作记录和运行日志（AI 操作记录不动，在「API → 操作日志」里单独清）。清空后找不回来。',
    okText: '清空', okButtonProps: { danger: true }, cancelText: '取消',
    onOk: () => api.clearEvents(sid).then(() => { message.success('已清空'); return load() }).catch((e: Error) => message.error(e.message))
  })

  let lastDay = ''
  return (
    <div className="pp-page pp-logs">
      <PageHeader title="日志" sub="管家记下的所有事情，新的在前。出问题时先来这里看：按类别、只看出错的、或者挑一台手机，很快就能找到原因。"
        actions={<>
          <ServerSelect value={serverId} onChange={setServerId} />
          <Button icon={<ReloadOutlined />} loading={loading} onClick={() => void load()}>刷新</Button>
          <Button danger icon={<DeleteOutlined />} disabled={ws.mode === 'demo'} onClick={clear}>清空</Button>
        </>} />

      <div className="pp-chips pp-log-cats">
        {CATS.map((c) => {
          const [n, bad] = count[c.key] ?? [0, 0]
          return (
            <Tooltip key={c.key} title={c.hint} mouseEnterDelay={0.5}>
              <button type="button" className={`pp-fchip ${cat === c.key ? 'on' : ''}`} onClick={() => setCat(c.key)}>
                {c.label}<b>{n}</b>{bad > 0 && <em className="pp-log-badcount">{bad} 错</em>}
              </button>
            </Tooltip>
          )
        })}
      </div>

      <div className="pp-log-filters">
        <Segmented value={cat === 'ai' && level === 'problem' ? 'error' : level} onChange={(v) => setLevel(v as typeof level)} options={cat === 'ai' ? [
          { value: 'all', label: '全部' },
          { value: 'error', label: '只看失败' }
        ] : [
          { value: 'all', label: '全部' },
          { value: 'problem', label: '出错和提醒' },
          { value: 'error', label: '只看出错' }
        ]} />
        {show.key && <Select allowClear showSearch optionFilterProp="label" placeholder="哪把钥匙" style={{ width: 170 }} value={keyId || undefined}
          onChange={(v?: string) => setKeyId(v ?? '')} options={keyOptions} notFoundContent="还没有 AI 操作记录" />}
        {show.phone && <Select allowClear showSearch optionFilterProp="label" placeholder="哪台手机" style={{ width: 170 }} value={phone || undefined}
          onChange={(v?: string) => setPhone(v ?? '')} options={ws.phones.filter((p) => (p.serverId ?? LOCAL) === serverId).map((p) => ({ value: p.id, label: p.name }))} />}
        {show.act && <Select allowClear showSearch optionFilterProp="label" placeholder="做了什么" style={{ width: 170 }} value={act || undefined}
          onChange={(v?: string) => setAct(v ?? '')} options={actOptions} notFoundContent="没有记录" />}
        {show.ip && <Select allowClear showSearch optionFilterProp="label" placeholder="从哪台电脑（IP）" style={{ width: 190 }} value={ip || undefined}
          onChange={(v?: string) => setIp(v ?? '')} options={ipOptions} notFoundContent="没有记录" />}
        {show.src && <Select allowClear showSearch optionFilterProp="label" placeholder="哪个模块记的" style={{ width: 180 }} value={src || undefined}
          onChange={(v?: string) => setSrc(v ?? '')} options={srcOptions} notFoundContent="没有记录" />}
        <Input allowClear prefix={<SearchOutlined />} placeholder="搜内容" value={query} onChange={(e) => setQuery(e.target.value)} style={{ width: 180 }} />
        <span className="pp-muted pp-small pp-log-total">共 {shown.length} 条</span>
      </div>

      <section className="pp-log-list">
        {err ? <div className="pp-log-empty pp-danger-text">读不到日志：{err}{/404|not found/i.test(err) ? '（这台管家版本太旧，升级后才有日志页）' : ''}</div>
          : !rows ? <div className="pp-log-empty pp-muted">正在读取…</div>
            : shown.length === 0 ? <Empty className="pp-log-empty" image={Empty.PRESENTED_IMAGE_SIMPLE} description={rows.length ? '没有符合条件的日志' : '还没有日志'} />
              : page.map((r, i) => {
                const d = new Date(r.time)
                const day = dayLabel(d)
                const head = day !== lastDay
                lastDay = day
                return (
                  <div key={`${r.time}-${i}`}>
                    {head && <div className="pp-log-day">{day}</div>}
                    <div className={`pp-log-row ${r.level}`}>
                      <span className="pp-log-time">{d.toLocaleTimeString('zh-CN', { hour12: false })}</span>
                      {LEVEL_ICON[r.level]}
                      <span className={`pp-log-cat cat-${r.cat}`}>{CAT_LABEL[r.cat]}</span>
                      <span className="pp-log-msg">{pretty(r.msg)}</span>
                      <span className="pp-log-meta">{r.ip ? `来自 ${r.ip}` : r.src ?? ''}</span>
                    </div>
                  </div>
                )
              })}
        {shown.length > limit && <div className="pp-log-more"><Button onClick={() => setLimit((n) => n + 500)}>再显示 {Math.min(500, shown.length - limit)} 条</Button></div>}
      </section>
    </div>
  )
}
