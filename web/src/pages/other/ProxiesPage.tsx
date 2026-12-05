import { ApiOutlined, ClearOutlined, CloudDownloadOutlined, SettingOutlined, DeleteOutlined, EditOutlined, MoreOutlined, ReloadOutlined, SearchOutlined, PlusOutlined } from '@ant-design/icons'
import { App, Button, Checkbox, Descriptions, Dropdown, Form, Input, Modal, Popover, Select, Space, Tag, Tooltip } from 'antd'
import { useMemo, useState } from 'react'

import { LOCAL } from '@/data/api'
import { DataTable } from '@/components/DataTable'
import { onServer, ServerSelect } from '@/components/ServerSelect'
import { useWorkspace } from '@/data/store'
import { usePersisted } from '@/data/persist'
import type { Proxy, SubStatus } from '@/data/types'
import { AddProxyModal } from './AddProxyModal'

/** 代理库：每条代理只存一份，设备只引用。底层用 mihomo，协议都支持。 */
export function ProxiesPage() {
  const ws = useWorkspace()
  const { message } = App.useApp()
  const [sid, setSid] = useState(LOCAL)
  const [tab, setTab] = useState<'proxies' | 'subs'>('proxies')
  const [query, setQuery] = useState('')
  const [typeFilter, setTypeFilter] = useState<string>('all')
  const [countryFilter, setCountryFilter] = useState<string>('all')
  const [selected, setSelected] = useState<string[]>([])
  const [adding, setAdding] = useState(false)
  const [importing, setImporting] = useState(false)
  const [importBusy, setImportBusy] = useState(false)
  const [importForm] = Form.useForm<{ url?: string; text?: string; note?: string }>()
  const [checking, setChecking] = useState<string[]>([])
  const [progress, setProgress] = useState<{ done: number; total: number }>()

  const all = onServer(ws.proxies, sid).filter((p) => p.id !== 'direct-dev')
  const subs = all.filter((p) => p.protocol === 'subscription')
  // 订阅来的节点放「订阅」页（点订阅前面的 + 展开）；「代理」页只放自己一条条加的
  const nodes = all.filter((p) => p.protocol !== 'subscription')
  const proxies = nodes.filter((p) => !p.sub)
  const subNodes = nodes.filter((p) => p.sub)
  const boundPhones = (id: string) => onServer(ws.phones, sid).filter((p) => p.proxyId === id)

  // 统计（只统计「代理」tab 里的）
  const ok = proxies.filter((p) => p.check?.ok).length
  const bad = proxies.filter((p) => p.check && !p.check.ok).length
  const unchecked = proxies.filter((p) => !p.check).length

  // 筛选下拉的可选项
  const types = [...new Set(proxies.map((p) => p.protocol))]
  const countries = [...new Set(proxies.map((p) => p.check?.country).filter(Boolean) as string[])]

  const shown = useMemo(() => proxies.filter((p) =>
    (typeFilter === 'all' || p.protocol === typeFilter) &&
    (countryFilter === 'all' || p.check?.country === countryFilter) &&
    (!query || `${p.name} ${p.address} ${p.check?.exitIp ?? ''} ${p.note ?? ''}`.toLowerCase().includes(query.toLowerCase()))
  ), [proxies, typeFilter, countryFilter, query])

  const filtering = typeFilter !== 'all' || countryFilter !== 'all' || !!query
  // 「代理」页按来源 / 备注分组折叠，点 + 展开这组（2026-12-05 用户要求，和订阅页一样）
  const groups: ProxyGroup[] = useMemo(() => {
    const m = new Map<string, Proxy[]>()
    for (const p of proxies) { const k = p.note?.trim() || '手动添加'; m.set(k, [...(m.get(k) ?? []), p]) }
    return [...m.entries()].map(([name, items]) => ({ key: name, name, items }))
  }, [proxies])

  const doImport = async (v: { url?: string; text?: string; note?: string }) => {
    if (!v.url?.trim() && !v.text?.trim()) { message.warning('填订阅地址，或者粘贴订阅内容'); return }
    setImportBusy(true)
    try {
      const r = await ws.importProxies(v, sid)
      const extra = [r.updated ? `${r.updated} 个换了地址已更新` : '', r.removed ? `${r.removed} 个已下线删掉` : '', r.duplicates ? `${r.duplicates} 个已存在跳过` : '', r.skipped?.length ? `${r.skipped.length} 个不支持跳过` : ''].filter(Boolean).join('，')
      message.success(`导入了 ${r.added} 个节点${extra ? `（${extra}）` : ''}${v.url?.trim() ? '；订阅已记住，之后每 6 小时自动更新' : ''}`)
      setImporting(false); importForm.resetFields()
    } catch (error) { message.error((error as Error).message) } finally { setImportBusy(false) }
  }

  const check = async (ids: string[]) => {
    if (!ids.length) return
    setChecking(ids)
    if (ids.length > 1) setProgress({ done: 0, total: ids.length })
    try {
      await ws.checkProxies(ids, sid, (done, total) => { if (total > 1) setProgress({ done, total }) })
    } finally { setChecking([]); setProgress(undefined) }
  }

  // 批量删：有手机在用（当前代理）的跳过，提示先换代理
  const delSelected = () => {
    const inUse = selected.filter((id) => boundPhones(id).length > 0)
    const ids = selected.filter((id) => !inUse.includes(id))
    if (!ids.length) { message.warning('选中的代理都有手机在用，先给那些手机换代理'); return }
    Modal.confirm({
      title: `删除选中的 ${ids.length} 条代理？`,
      content: inUse.length ? `另有 ${inUse.length} 条有手机在用，不删（先给那些手机换代理）。` : '删了不能恢复；订阅里的节点下次自动更新时还会加回来。',
      okText: '删除', okButtonProps: { danger: true },
      onOk: async () => { await ws.removeProxies(ids, sid); setSelected([]); message.success(`删好了`) },
    })
  }

  const delGroup = (g: ProxyGroup) => {
    const ids = g.items.filter((x) => boundPhones(x.id).length === 0).map((x) => x.id)
    const skip = g.items.length - ids.length
    if (!ids.length) { message.warning('这组的代理都有手机在用，先给那些手机换代理'); return }
    Modal.confirm({
      title: `删除「${g.name}」这组的 ${ids.length} 条代理？`,
      content: skip ? `另有 ${skip} 条有手机在用，不删。` : '删了不能恢复。',
      okText: '删除', okButtonProps: { danger: true },
      onOk: async () => { await ws.removeProxies(ids, sid); setSelected((prev) => prev.filter((id) => !ids.includes(id))); message.success('删好了') },
    })
  }

  const del = (p: Proxy) => {
    if (boundPhones(p.id).length > 0) { message.warning('还有设备在用这条代理，先给那些设备换代理'); return }
    if (p.protocol === 'subscription') {
      Modal.confirm({ title: `删除订阅「${p.name}」？`, content: '只删这条订阅（不再自动更新）；它下面的节点会移到「代理」页留着，不用的可以再批量删。', okButtonProps: { danger: true }, onOk: () => ws.removeProxy(p.id, sid) })
      return
    }
    Modal.confirm({ title: `删除代理「${p.name}」？`, okButtonProps: { danger: true }, onOk: () => ws.removeProxy(p.id, sid) })
  }

  const columns = [
    { key: 'type', title: '类型', width: 150, sortValue: (p: Proxy) => p.protocol, render: (_: unknown, p: Proxy) => (
      <div><Tag>{protoLabel(p)}</Tag><div className="pp-muted pp-small pp-ellip">{p.note || p.name}</div></div>
    ) },
    { key: 'addr', title: '代理地址', width: 220, sortValue: (p: Proxy) => proxyAddr(p), render: (_: unknown, p: Proxy) => <span className="pp-mono pp-small">{proxyAddr(p)}</span> },
    { key: 'exit', title: '出口 IP / 地区', width: 190, sortValue: (p: Proxy) => p.check?.exitIp ?? '', render: (_: unknown, p: Proxy) => (p.check?.ok ? (
      <div><div className="pp-small">{flag(p.check.country)} {p.check.exitIp}</div><div className="pp-muted pp-small pp-ellip">{[p.check.country, p.check.city].filter(Boolean).join(' · ')}</div></div>
    ) : <span className="pp-muted">—</span>) },
    { key: 'latency', title: '延迟', width: 90, sortValue: (p: Proxy) => p.check?.latencyMs ?? 1e9, render: (_: unknown, p: Proxy) => (p.check?.latencyMs ? `${p.check.latencyMs} ms` : <span className="pp-muted">—</span>) },
    { key: 'status', title: '状态', width: 100, sortValue: (p: Proxy) => (!p.check ? -1 : p.check.ok ? 1 : 0), render: (_: unknown, p: Proxy) => statusTag(p) },
    { key: 'bound', title: '绑定窗口', width: 150, sortValue: (p: Proxy) => boundPhones(p.id).length, render: (_: unknown, p: Proxy) => {
      const names = boundPhones(p.id).map((x) => x.name)
      return names.length ? <Tooltip title={names.join('、')}><span className="pp-ellip pp-small">{names.length === 1 ? names[0] : `${names.length} 台`}</span></Tooltip> : <span className="pp-muted">未绑定</span>
    } },
    { key: 'checked', title: '最后检测', width: 120, sortValue: (p: Proxy) => p.check?.checkedAt ?? '', render: (_: unknown, p: Proxy) => (p.check?.checkedAt ? <span className="pp-small">{shortTime(p.check.checkedAt)}</span> : <span className="pp-muted">—</span>) },
    { key: 'actions', title: '操作', width: 150, resizable: false, reorderable: false, render: (_: unknown, p: Proxy) => (
      <Space size={4}>
        <Button size="small" type="link" loading={!progress && checking.includes(p.id)} onClick={() => void check([p.id])}>检测</Button>
        <Button size="small" type="link" danger onClick={() => del(p)}>删除</Button>
      </Space>
    ) },
  ]

  return (
    <div className="pp-page">
      <div className="pp-page-head"><b>代理 IP</b><span className="pp-muted">统一管理代理，新建窗口时直接选用</span></div>
      <div className="pp-proxy-tabs">
        <button className={`pp-proxy-tab ${tab === 'proxies' ? 'pp-proxy-tab-active' : ''}`} onClick={() => setTab('proxies')}>代理 {proxies.length}</button>
        <button className={`pp-proxy-tab ${tab === 'subs' ? 'pp-proxy-tab-active' : ''}`} onClick={() => setTab('subs')}>订阅 {subs.length}</button>
      </div>

      {tab === 'proxies' && <div className="pp-toolbar">
        <Space wrap>
          <Button type="primary" icon={<PlusOutlined />} onClick={() => setAdding(true)}>添加代理</Button>
          <Button icon={<CloudDownloadOutlined />} onClick={() => setImporting(true)}>批量导入</Button>
          <Button icon={<ReloadOutlined />} loading={!!progress} onClick={() => void check(proxies.map((p) => p.id))}>{progress ? `检测中 ${progress.done}/${progress.total}` : '全部检测'}</Button>
          <Button disabled={!selected.length || !!progress} onClick={() => void check(selected)}>检测所选{selected.length ? `（${selected.length}）` : ''}</Button>
          <Button danger icon={<DeleteOutlined />} disabled={!selected.length || !!progress} onClick={delSelected}>删除所选{selected.length ? `（${selected.length}）` : ''}</Button>
          {bad > 0 && <Button type="link" onClick={() => { setSelected(proxies.filter((p) => p.check && !p.check.ok).map((p) => p.id)); }}>勾选全部失效（{bad}）</Button>}
        </Space>
        <Space wrap>
          <ServerSelect value={sid} onChange={setSid} />
          <Select style={{ width: 120 }} value={typeFilter} onChange={setTypeFilter} options={[{ value: 'all', label: '全部类型' }, ...types.map((t) => ({ value: t, label: t.toUpperCase() }))]} />
          <Select style={{ width: 130 }} value={countryFilter} onChange={setCountryFilter} options={[{ value: 'all', label: '全部国家' }, ...countries.map((c) => ({ value: c, label: `${flag(c)} ${c}` }))]} />
          <Input allowClear prefix={<SearchOutlined />} placeholder="搜索 IP / 备注" value={query} onChange={(e) => setQuery(e.target.value)} style={{ width: 180 }} />
        </Space>
      </div>}

      {tab === 'proxies' ? (
        <>
          <div className="pp-stats">
            <Stat label="代理总数" value={proxies.length} />
            <Stat label="可用" value={ok} tone="success" />
            <Stat label="失效" value={bad} tone={bad ? 'danger' : undefined} />
            <Stat label="未检测" value={unchecked} />
          </div>
          {filtering ? <DataTable<Proxy>
            tableId="proxies"
            rowKey="id"
            dataSource={shown}
            pagination={false}
            scroll={{ x: 1150 }}
            rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys as string[]) }}
            columns={columns}
          /> : <DataTable<ProxyGroup>
            tableId="proxy-groups"
            rowKey="key"
            dataSource={groups}
            pagination={false}
            scroll={{ x: 900 }}
            locale={{ emptyText: '还没有代理。点「添加代理」一条条加，或者到「订阅」页添加订阅。' }}
            expandable={{
              expandedRowRender: (g: ProxyGroup) => (
                <DataTable<Proxy>
                  tableId="proxies" rowKey="id" size="small" dataSource={g.items} pagination={false} scroll={{ x: 1150 }} columns={columns}
                  rowSelection={{
                    selectedRowKeys: selected.filter((id) => g.items.some((x) => x.id === id)),
                    onChange: (keys) => { const mine = new Set(g.items.map((x) => x.id)); setSelected((prev) => [...prev.filter((id) => !mine.has(id)), ...(keys as string[])]) },
                  }}
                />
              ),
            }}
            columns={[
              { key: 'name', title: '分组（来源 / 备注）', width: 240, sortValue: (g: ProxyGroup) => g.name, render: (_: unknown, g: ProxyGroup) => <b>{g.name}</b> },
              { key: 'count', title: '代理数', width: 150, sortValue: (g: ProxyGroup) => g.items.length, render: (_: unknown, g: ProxyGroup) => <span>{g.items.length}<span className="pp-muted pp-small">（可用 {g.items.filter((x) => x.check?.ok).length}，失效 {g.items.filter((x) => x.check && !x.check.ok).length}）</span></span> },
              { key: 'bound', title: '绑定窗口', width: 180, render: (_: unknown, g: ProxyGroup) => {
                const names = [...new Set(g.items.flatMap((x) => boundPhones(x.id).map((ph) => ph.name)))]
                return names.length ? <Tooltip title={names.join('、')}><span className="pp-ellip pp-small">{names.length <= 2 ? names.join('、') : `${names.length} 台`}</span></Tooltip> : <span className="pp-muted">未绑定</span>
              } },
              { key: 'actions', title: '操作', width: 220, resizable: false, reorderable: false, render: (_: unknown, g: ProxyGroup) => (
                <Space size={0}>
                  <Button size="small" type="link" disabled={!!progress} onClick={() => void check(g.items.map((x) => x.id))}>检测这组</Button>
                  <Button size="small" type="link" onClick={() => setSelected((prev) => [...new Set([...prev, ...g.items.map((x) => x.id)])])}>全选这组</Button>
                  <Button size="small" type="link" danger onClick={() => delGroup(g)}>删除这组</Button>
                </Space>
              ) },
            ]}
          />}
        </>
      ) : (
        <SubsPanel
          subs={subs}
          nodes={subNodes}
          sid={sid}
          columns={columns}
          boundPhones={boundPhones}
          onAdd={() => { importForm.resetFields(); setImporting(true) }}
          onCheck={check}
          checkProgress={progress}
          onDelete={del}
          legacy={proxies.filter((p) => p.protocol === 'clash' && boundPhones(p.id).length === 0)}
        />
      )}

      <AddProxyModal open={adding} onClose={() => setAdding(false)} serverId={sid} />

      <Modal open={importing} title={tab === 'subs' ? '添加订阅' : '批量导入 / 订阅'} okText="导入" confirmLoading={importBusy} onCancel={() => setImporting(false)} onOk={() => importForm.submit()} destroyOnHidden>
        <p className="pp-muted pp-small">订阅里的节点会拆成代理库里的一条条代理，每台云手机固定用其中一个。支持 Clash 订阅和分享链接列表；已经有的节点自动跳过。</p>
        <p className="pp-muted pp-small">填订阅地址的会记住（「订阅」页），之后每 6 小时自动更新：机场换了服务器地址，节点原地跟着改，手机不用重新选代理。</p>
        <Form form={importForm} layout="vertical" onFinish={(v) => void doImport(v)}>
          <Form.Item label="订阅地址" name="url" extra="由服务器去下载"><Input placeholder="https://…" /></Form.Item>
          <Form.Item label="或者粘贴订阅内容 / 多行分享链接" name="text"><Input.TextArea autoSize={{ minRows: 3, maxRows: 10 }} placeholder={'vless://…\ntrojan://…'} /></Form.Item>
          <Form.Item label="备注（可选）" name="note"><Input placeholder="例如：XX 机场 美国" /></Form.Item>
        </Form>
      </Modal>
    </div>
  )
}

function Stat({ label, value, tone }: { label: string; value: number; tone?: 'success' | 'danger' }) {
  return <div className={`pp-stat ${tone ? `pp-stat-${tone}` : ''}`}><span>{label}</span><b>{value}</b></div>
}

function statusTag(p: Proxy) {
  if (!p.check) return <span className="pp-proxy-dot pp-dot-idle">● 未检测</span>
  if (p.check.ok) return <span className="pp-proxy-dot pp-dot-ok">● 可用</span>
  return <Tooltip title={p.check.error}><span className="pp-proxy-dot pp-dot-bad">● 失效</span></Tooltip>
}

/** 协议标签文字。Clash 节点显示底层类型。 */
function protoLabel(p: Proxy): string {
  if (p.protocol === 'clash') return `CLASH · ${clashNode(p.address).type?.toUpperCase() ?? '?'}`
  if (p.protocol === 'subscription') return '订阅链接'
  return p.protocol.toUpperCase()
}

/** 可读的 主机:端口（去掉账号密码）。 */
function proxyAddr(p: Proxy): string {
  if (p.protocol === 'clash') { const n = clashNode(p.address); return n.server ? `${n.server}:${n.port ?? ''}` : '（节点配置）' }
  const m = p.address.match(/^[a-z0-9]+:\/\/(?:[^@/]*@)?([^/?#\s]+)/i)
  if (m) return m[1]
  return p.address.length > 44 ? `${p.address.slice(0, 44)}…` : p.address
}

function clashNode(address: string): { type?: string; server?: string; port?: number } {
  try { return JSON.parse(address) as { type?: string; server?: string; port?: number } } catch { return {} }
}

/** 2 位国家码转国旗 emoji；不是 2 位就不显示。 */
function flag(cc?: string): string {
  if (!cc || cc.length !== 2 || !/^[a-z]{2}$/i.test(cc)) return ''
  return [...cc.toUpperCase()].map((c) => String.fromCodePoint(127397 + c.charCodeAt(0))).join('')
}

/** ISO 时间 → 「今天 10:38」或「11/09 13:58」。 */
function shortTime(iso: string): string {
  const d = new Date(iso); if (isNaN(d.getTime())) return '—'
  const hm = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
  const now = new Date()
  if (d.toDateString() === now.toDateString()) return `今天 ${hm}`
  return `${String(d.getMonth() + 1).padStart(2, '0')}/${String(d.getDate()).padStart(2, '0')} ${hm}`
}

function subSummary(s: SubStatus) {
  const parts = [s.added ? `新加 ${s.added}` : '', s.updated ? `换地址 ${s.updated}` : '', s.removed ? `下线删掉 ${s.removed}` : '', s.kept ? `下线但有手机在用先留着 ${s.kept}` : ''].filter(Boolean)
  return `${s.nodes} 个节点${parts.length ? `，${parts.join('，')}` : '，没有变化'}`
}

function SubStatusCell({ s }: { s?: SubStatus }) {
  if (!s) return <span className="pp-muted">还没更新过</span>
  const when = new Date(s.updatedAt).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  return s.ok
    ? <div><div className="pp-small">{when} · 成功</div><div className="pp-muted pp-small pp-ellip">{subSummary(s)}</div></div>
    : <Tooltip title={s.error}><div><div className="pp-small pp-danger-text">{when} · 失败</div><div className="pp-muted pp-small pp-ellip">{s.error}</div></div></Tooltip>
}

type ProxyGroup = { key: string; name: string; items: Proxy[] }

type Col = Parameters<typeof DataTable<Proxy>>[0]['columns']

/** 「订阅」页：每个订阅一行，前面 + 展开它的节点（样式照用户给的参考图，2026-12-05）。 */
function SubsPanel({ subs, nodes, sid, columns, boundPhones, onAdd, onCheck, checkProgress, onDelete, legacy }: {
  subs: Proxy[]; nodes: Proxy[]; sid: string; columns: Col
  boundPhones: (id: string) => { name: string }[]
  onAdd: () => void; onCheck: (ids: string[]) => Promise<void>; checkProgress?: { done: number; total: number }
  onDelete: (p: Proxy) => void
  /** 旧记录：以前一次性导入、没跟订阅关联、也没手机在用的订阅节点（在「代理」页里） */
  legacy: Proxy[]
}) {
  const ws = useWorkspace()
  const { message } = App.useApp()
  const [q, setQ] = useState('')
  const [busy, setBusy] = useState<string>() // 正在刷新的订阅 ID；'all' = 全部刷新
  const [editing, setEditing] = useState<Proxy>()
  // 批量删：勾选的订阅（第一层）、勾选的节点（第二层，跨订阅一起算）
  const [selSubs, setSelSubs] = useState<string[]>([])
  const [selNodes, setSelNodes] = useState<string[]>([])
  const [form] = Form.useForm<{ name: string; address: string }>()
  // 「订阅列」「节点列」：勾掉不想看的列（存本地）
  const [hideSub, setHideSub] = usePersisted<string[]>('pp.subs.hiddenCols', [])
  const [hideNode, setHideNode] = usePersisted<string[]>('pp.subnodes.hiddenCols', [])
  const nodesOf = (id: string) => nodes.filter((n) => n.sub === id)
  const ql = q.trim().toLowerCase()
  const nodeHit = (n: Proxy) => !ql || `${n.name} ${n.address} ${n.check?.exitIp ?? ''}`.toLowerCase().includes(ql)
  const shown = subs.filter((s) => !ql || s.name.toLowerCase().includes(ql) || nodesOf(s.id).some(nodeHit))
  const ok = nodes.filter((n) => n.check?.ok).length
  const bad = nodes.filter((n) => n.check && !n.check.ok).length

  const refresh = async (subsToDo: Proxy[], key: string) => {
    setBusy(key)
    const msgs: string[] = []
    try {
      for (const p of subsToDo) {
        try { msgs.push(`「${p.name}」${subSummary(await ws.refreshSubscription(p.id, sid))}`) } catch (e) { msgs.push(`「${p.name}」失败：${(e as Error).message}`) }
      }
      message.info(`更新好了：${msgs.join('；')}`)
    } finally { setBusy(undefined) }
  }

  const cleanLegacy = () => Modal.confirm({
    title: `清理 ${legacy.length} 条旧记录？`,
    content: '以前一次性导入的订阅节点（没跟任何订阅关联、也没手机在用），现在在「代理」页里。订阅里还有的节点，订阅自动更新会按名字认领、换成新地址；剩下的就是旧记录，可以删掉。',
    okText: '清理', okButtonProps: { danger: true },
    onOk: async () => { await ws.removeProxies(legacy.map((p) => p.id), sid); message.success('清理好了') },
  })

  const inUse = (id: string) => boundPhones(id).length > 0
  // 删订阅：默认连它下面的节点一起删（有手机在用的节点留着，移到「代理」页）
  const delSubs = () => {
    let withNodes = true
    const ns = nodes.filter((n) => n.sub && selSubs.includes(n.sub))
    Modal.confirm({
      title: `删除选中的 ${selSubs.length} 个订阅？`,
      content: <div>
        <p>删了就不再自动更新。</p>
        <Checkbox defaultChecked onChange={(e) => { withNodes = e.target.checked }}>连它们下面的 {ns.length} 个节点一起删（有手机在用的留着）</Checkbox>
      </div>,
      okText: '删除', okButtonProps: { danger: true },
      onOk: async () => {
        await ws.removeProxies(selSubs, sid)
        if (withNodes) { const ids = ns.filter((n) => !inUse(n.id)).map((n) => n.id); if (ids.length) await ws.removeProxies(ids, sid) }
        setSelSubs([]); setSelNodes([]); message.success('删好了')
      },
    })
  }
  const delNodes = () => {
    const ids = selNodes.filter((id) => !inUse(id))
    const skip = selNodes.length - ids.length
    if (!ids.length) { message.warning('选中的节点都有手机在用，先给那些手机换代理'); return }
    Modal.confirm({
      title: `删除选中的 ${ids.length} 个节点？`,
      content: `${skip ? `另有 ${skip} 个有手机在用，不删。` : ''}注意：订阅里还有的节点，下次刷新订阅时会加回来；不想要整个订阅就删订阅。`,
      okText: '删除', okButtonProps: { danger: true },
      onOk: async () => { await ws.removeProxies(ids, sid); setSelNodes([]); message.success('删好了') },
    })
  }

  const save = async (v: { name: string; address: string }) => {
    if (!editing) return
    try {
      await ws.updateProxy({ ...editing, name: v.name.trim(), address: v.address.trim() }, sid)
      message.success('已保存')
      setEditing(undefined)
    } catch (e) { message.error((e as Error).message) }
  }

  const subColumns = [
    { key: 'name', title: '订阅名称', width: 200, sortValue: (p: Proxy) => p.name, render: (_: unknown, p: Proxy) => <b>{p.name}</b> },
    { key: 'type', title: '类型', width: 110, render: () => '订阅链接' },
    { key: 'nodes', title: '节点数', width: 130, sortValue: (p: Proxy) => nodesOf(p.id).length, render: (_: unknown, p: Proxy) => {
      const ns = nodesOf(p.id); const good = ns.filter((n) => n.check?.ok).length
      return <span>{ns.length}<span className="pp-muted pp-small">（可用 {good}）</span></span>
    } },
    { key: 'bound', title: '绑定窗口', width: 160, render: (_: unknown, p: Proxy) => {
      const names = [...new Set(nodesOf(p.id).flatMap((n) => boundPhones(n.id).map((x) => x.name)))]
      return names.length ? <Tooltip title={names.join('、')}><span className="pp-ellip pp-small">{names.length <= 2 ? names.join('、') : `${names.length} 台`}</span></Tooltip> : <span className="pp-muted">未绑定</span>
    } },
    { key: 'updated', title: '最后更新', width: 240, sortValue: (p: Proxy) => p.subStatus?.updatedAt ?? '', render: (_: unknown, p: Proxy) => <SubStatusCell s={p.subStatus} /> },
    { key: 'actions', title: '操作', width: 200, resizable: false, reorderable: false, render: (_: unknown, p: Proxy) => (
      <Space size={0}>
        <Button size="small" type="link" loading={busy === p.id} disabled={!!busy && busy !== p.id} onClick={() => void refresh([p], p.id)}>刷新</Button>
        <Button size="small" type="link" disabled={!!checkProgress} onClick={() => void onCheck(nodesOf(p.id).map((n) => n.id))}>检测</Button>
        <Button size="small" type="link" icon={<EditOutlined />} onClick={() => { setEditing(p); form.setFieldsValue({ name: p.name, address: p.address }) }}>编辑</Button>
        <Dropdown trigger={['click']} menu={{ items: [{ key: 'del', danger: true, icon: <DeleteOutlined />, label: '删除订阅', onClick: () => onDelete(p) }] }}>
          <Button size="small" type="text" icon={<MoreOutlined />} />
        </Dropdown>
      </Space>
    ) },
  ]

  return (
    <>
      <div className="pp-stats">
        <Stat label="订阅总数" value={subs.length} />
        <Stat label="节点总数" value={nodes.length} />
        <Stat label="可用" value={ok} tone="success" />
        <Stat label="失效" value={bad} tone={bad ? 'danger' : undefined} />
      </div>
      <div className="pp-toolbar">
        <Space wrap>
          <Button type="primary" icon={<PlusOutlined />} onClick={onAdd}>添加订阅</Button>
          <Button icon={<ReloadOutlined />} loading={busy === 'all'} disabled={!subs.length || (!!busy && busy !== 'all')} onClick={() => void refresh(subs, 'all')}>全部刷新</Button>
          <Button icon={<ApiOutlined />} loading={!!checkProgress} disabled={!nodes.length} onClick={() => void onCheck(nodes.map((n) => n.id))}>{checkProgress ? `检测中 ${checkProgress.done}/${checkProgress.total}` : '全部检测'}</Button>
          <Button danger icon={<DeleteOutlined />} disabled={!selSubs.length} onClick={delSubs}>删除所选订阅{selSubs.length ? `（${selSubs.length}）` : ''}</Button>
          <Button danger icon={<DeleteOutlined />} disabled={!selNodes.length} onClick={delNodes}>删除所选节点{selNodes.length ? `（${selNodes.length}）` : ''}</Button>
        </Space>
        <Space wrap>
          <Button icon={<ClearOutlined />} disabled={!legacy.length} onClick={cleanLegacy}>清理旧记录 {legacy.length}</Button>
          <Input allowClear prefix={<SearchOutlined />} placeholder="搜索订阅 / 节点 / IP" value={q} onChange={(e) => setQ(e.target.value)} style={{ width: 240 }} />
          <ColPicker label="订阅列" cols={subColumns} hidden={hideSub} onChange={setHideSub} />
          <ColPicker label="节点列" cols={columns} hidden={hideNode} onChange={setHideNode} />
        </Space>
      </div>
      <DataTable<Proxy>
        tableId="proxy-subs-v2"
        rowKey="id"
        dataSource={shown}
        pagination={false}
        scroll={{ x: 1040 }}
        locale={{ emptyText: '还没有订阅。点「添加订阅」贴机场的订阅链接，之后每 6 小时自动更新。' }}
        expandable={{
          expandedRowRender: (p: Proxy) => (
            <DataTable<Proxy>
              tableId="proxies" rowKey="id" size="small" dataSource={nodesOf(p.id).filter(nodeHit)} pagination={false} scroll={{ x: 1150 }}
              columns={visible(columns, hideNode)}
              rowSelection={{
                selectedRowKeys: selNodes.filter((id) => nodesOf(p.id).some((n) => n.id === id)),
                onChange: (keys) => { const mine = new Set(nodesOf(p.id).map((n) => n.id)); setSelNodes((prev) => [...prev.filter((id) => !mine.has(id)), ...(keys as string[])]) },
              }}
              expandable={{ expandedRowRender: (n: Proxy) => <NodeDetail n={n} sub={p} phones={boundPhones(n.id).map((x) => x.name)} /> }}
            />
          ),
          rowExpandable: (p: Proxy) => nodesOf(p.id).length > 0,
          ...(ql ? { expandedRowKeys: shown.map((s) => s.id) } : {}),
        }}
        columns={visible(subColumns, hideSub)}
        rowSelection={{ selectedRowKeys: selSubs, onChange: (keys) => setSelSubs(keys as string[]) }}
      />
      <Modal open={!!editing} title="编辑订阅" okText="保存" onCancel={() => setEditing(undefined)} onOk={() => form.submit()} destroyOnHidden>
        <Form form={form} layout="vertical" onFinish={(v) => void save(v)}>
          <Form.Item label="名称" name="name" rules={[{ required: true, message: '填个名称' }]}><Input /></Form.Item>
          <Form.Item label="订阅地址" name="address" rules={[{ required: true, message: '填订阅地址' }]} extra="换了地址后点「刷新」重新拉一次"><Input /></Form.Item>
        </Form>
      </Modal>
    </>
  )
}

const colKey = (c: unknown) => String((c as { key?: string }).key ?? '')
const colTitle = (c: unknown) => String((c as { title?: unknown }).title ?? '')
/** 去掉被勾掉的列（「操作」列不让藏）。 */
function visible<C>(cols: C[] | undefined, hidden: string[]): C[] {
  return (cols ?? []).filter((c) => colKey(c) === 'actions' || !hidden.includes(colKey(c)))
}

/** 「订阅列」「节点列」按钮：勾选要显示的列。 */
function ColPicker({ label, cols, hidden, onChange }: { label: string; cols: unknown[] | undefined; hidden: string[]; onChange: (v: string[]) => void }) {
  const opts = (cols ?? []).filter((c) => colKey(c) !== 'actions')
  return (
    <Popover trigger="click" placement="bottomRight" content={
      <Checkbox.Group style={{ display: 'flex', flexDirection: 'column', gap: 6 }}
        value={opts.map(colKey).filter((k) => !hidden.includes(k))}
        onChange={(v) => onChange(opts.map(colKey).filter((k) => !(v as string[]).includes(k)))}
        options={opts.map((c) => ({ value: colKey(c), label: colTitle(c) }))} />
    }>
      <Button icon={<SettingOutlined />}>{label}</Button>
    </Popover>
  )
}

/** 第三层：一个节点的详细信息（不显示密码 / UUID 这类密钥）。 */
function NodeDetail({ n, sub, phones }: { n: Proxy; sub: Proxy; phones: string[] }) {
  const cfg = (() => { try { return JSON.parse(n.address) as Record<string, unknown> } catch { return {} as Record<string, unknown> } })()
  const c = n.check
  const v = (x: unknown) => (x === undefined || x === null || x === '' ? '—' : String(x))
  return (
    <Descriptions size="small" column={{ xs: 1, sm: 2, lg: 3 }} bordered className="pp-node-detail" items={[
      { label: '节点名称', children: n.name },
      { label: '所属订阅', children: sub.name },
      { label: '类型', children: v(cfg.type ?? n.protocol).toUpperCase() },
      { label: '服务器', children: <span className="pp-mono">{v(cfg.server)}:{v(cfg.port)}</span> },
      { label: '传输 / 伪装域名', children: [cfg.network, cfg.servername ?? cfg.sni].filter(Boolean).join(' · ') || '—' },
      { label: 'UDP', children: cfg.udp === true || c?.udp ? '支持' : cfg.udp === false ? '不支持' : '—' },
      { label: '出口 IP', children: c?.ok ? `${flag(c.country)} ${c.exitIp ?? ''}` : '—' },
      { label: '国家 / 地区 / 城市', children: c?.ok ? [c.country, c.region, c.city].filter(Boolean).join(' · ') : '—' },
      { label: '时区', children: v(c?.timezone) },
      { label: '延迟', children: c?.latencyMs ? `${c.latencyMs} ms` : '—' },
      { label: '最后检测', children: c?.checkedAt ? shortTime(c.checkedAt) : '还没检测' },
      { label: '状态', children: !c ? '未检测' : c.ok ? '可用' : <span className="pp-danger-text">失效：{c.error}</span> },
      { label: '绑定窗口', children: phones.length ? phones.join('、') : '未绑定', span: 3 },
    ]} />
  )
}
