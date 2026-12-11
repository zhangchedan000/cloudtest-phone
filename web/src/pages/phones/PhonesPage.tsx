import { AppstoreAddOutlined, AppstoreOutlined, CaretRightOutlined, ClearOutlined, ControlOutlined, DeleteOutlined, EditOutlined, LockOutlined, MoreOutlined, PauseOutlined, PlusOutlined, PoweroffOutlined, ReloadOutlined, SearchOutlined, SettingOutlined, SwapOutlined, TeamOutlined, UnlockOutlined, UnorderedListOutlined, UpOutlined, UploadOutlined } from '@ant-design/icons'
import { Alert, App, Button, Checkbox, Dropdown, Empty, Input, Modal, Popover, Segmented, Select, Slider, Space, Table, Tag, Tooltip } from 'antd'
import { useEffect, useMemo, useRef, useState } from 'react'
import { batchUpload, type BatchResult } from '@/data/api'
import { usePersisted } from '@/data/persist'
import { DataTable, type DataColumn } from '@/components/DataTable'
import { PhoneScreen } from '@/components/PhoneScreen'
import { IssueBadge, PageHeader, ProxyCell, StatusPip, StatusTag } from '@/components/bits'
import { blocksStart, type Issue } from '@/data/consistency'
import { screenOf } from '@/data/groupControl'
import { useWorkspace } from '@/data/store'
import type { Host, Phone } from '@/data/types'
import { AddServerModal } from '../other/AddServerModal'
import { NewPhoneModal } from './NewPhoneModal'
import { FloatWindow, FLOAT_PCT_MAX, FLOAT_PCT_MIN, floatPct, setFloatPct } from './FloatWindow'
import { PhoneDrawer } from './PhoneDrawer'
import { proxyOptions } from './ProxySwitcher'
import { ConsolePage } from './ConsolePage'

/** 状态筛选标签各自的判断（「有问题」= 异常、上不了网、或检查出错误）。 */
const STATUS_TESTS: Record<string, (p: Phone, issues: Issue[]) => boolean> = {
  running: (p) => p.status === 'running' || p.status === 'starting',
  sleep: (p) => p.status === 'suspended' || p.status === 'hibernated',
  stopped: (p) => p.status === 'stopped',
  problem: (p, issues) => p.status === 'error' || (p.status === 'running' && !!p.net && !p.net.ok) || issues.some((i) => i.level === 'error')
}

export function PhonesPage() {
  const ws = useWorkspace()
  const { message } = App.useApp()
  // 这些「偏好」存本地，关了重开保持（usePersisted）：视图、分组筛选、搜索、隐藏空坑位、窗口 / 投屏大小
  const [view, setView] = usePersisted<'cards' | 'list' | 'console'>('pp.phones.view', 'cards')
  const [statusKey, setStatusKey] = usePersisted('pp.phones.status', 'all')
  const [hiddenCols, setHiddenCols] = usePersisted<string[]>('pp.phones.hiddenCols', ['exitip', 'usage', 'host'])
  const [groupId, setGroupId] = usePersisted<string>('pp.phones.group', 'all')
  const [hostId, setHostId] = usePersisted<string>('pp.phones.host', 'all')
  const [query, setQuery] = usePersisted('pp.phones.query', '')
  const [selected, setSelected] = useState<string[]>([])
  const [slotW, setSlotW] = usePersisted('pp.phones.slotW2', 168)
  // 单台投屏大小：客户端（exe）里点「打开」是独立系统窗口，由客户端按屏幕高度百分比定大小；浏览器里是网页内浮窗
  const clientWin = (window as unknown as { pp?: { getPhoneSize?: () => Promise<number>; setPhoneSize?: (pct: number) => void } }).pp
  const [floatSize, setFloatSize] = useState(floatPct)
  useEffect(() => { void clientWin?.getPhoneSize?.().then((v) => { if (Number.isFinite(v)) setFloatSize(Math.max(FLOAT_PCT_MIN, Math.min(FLOAT_PCT_MAX, Math.round(v)))) }).catch(() => {}) }, [clientWin])
  const changeFloatSize = (v: number) => { setFloatSize(v); if (clientWin?.setPhoneSize) clientWin.setPhoneSize(v); else setFloatPct(v) }
  // 投屏大小 = 手机画面占卡片宽度的百分比（55~100）；画面始终竖屏 1:2，放大就整体按竖版变大
  const [open, setOpen] = useState<Phone>()
  const [openMode, setOpenMode] = useState<'view' | 'edit'>('view')
  const [floatIds, setFloatIds] = useState<string[]>([]) // 开着的浮窗（按叠放顺序，末尾=最上面）
  const raiseFloat = (id: string) => setFloatIds((ids) => (ids[ids.length - 1] === id ? ids : [...ids.filter((x) => x !== id), id]))
  const closeFloat = (id: string) => setFloatIds((ids) => ids.filter((x) => x !== id))
  // 打开手机（踩坑 #182）：
  //   - 桌面客户端里：开成「无边框独立系统窗口」（照魔云腾，能拖出客户端、拖到别的显示器）。
  //   - 普通浏览器里（出不了页面）：退回网页内浮窗（点一下置顶 100% 管用）。
  //   - 非 live（只读演示）：走抽屉。
  const view_ = (p: Phone) => {
    if (ws.mode !== 'live') { setOpenMode('view'); setOpen(p); return }
    const pp = (window as unknown as { pp?: { openPhone?: (id: string, title: string) => void } }).pp
    if (pp?.openPhone) { pp.openPhone(p.id, p.name || p.id); return } // 客户端：独立系统窗口
    raiseFloat(p.id) // 浏览器：网页内浮窗（已开着就置顶，没开就新开）
  }
  const edit = (p: Phone) => { setOpenMode('edit'); setOpen(p) }
  // 点卡片画面：关机的只开机（卡片状态变「开机中」即可，不自动弹窗口，2026-11-28 用户要求——
  // 想看画面等开好后再点一下卡片）；开着的点一下放大（打开大屏）。
  const clickScreen = (p: Phone) => {
    if (p.status === 'stopped' || p.status === 'error' || p.status === 'hibernated') {
      if (blocksStart(ws.issuesOf(p))) { message.warning('这台有错误没解决，禁止开机：点「编辑」看「检查」'); return }
      start([p.id]) // 休眠的点一下冷开（约45秒，造假成一直在线）
    } else if (p.status === 'suspended') {
      void ws.resume([p.id]) // 待机中点一下画面就恢复
    } else view_(p)
  }
  const [creating, setCreating] = useState(false)
  const [presetHost, setPresetHost] = useState<string>()
  const [presetName, setPresetName] = useState<string>()
  const addPhoneOn = (hid?: string, name?: string) => { setPresetHost(hid); setPresetName(name); setCreating(true) }
  const [addingDevice, setAddingDevice] = useState(false)
  // 批量装 App / 传文件：文件只上传一次，服务器分发到选中的每台
  const apkInput = useRef<HTMLInputElement>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const [batchBusy, setBatchBusy] = useState('')
  const [batchDone, setBatchDone] = useState<{ title: string; results: BatchResult[] }>()
  // 批量换代理 / 移分组：菜单里只放一项，点了弹小窗选（代理多了菜单会很长，把「删除」挤到看不见）
  const [pick, setPick] = useState<'proxy' | 'group'>()
  const [pickValue, setPickValue] = useState<string>()
  // 单台换代理（卡片 / 列表上点代理，或「···」第一项）：用同一个小窗，只改这一台
  const [pickFor, setPickFor] = useState<Phone>()
  const pickProxyFor = (p: Phone) => { setPickFor(p); setPickValue(p.proxyId || undefined); setPick('proxy') }
  const rename = (p: Phone) => {
    let v = p.name
    Modal.confirm({
      title: `重命名「${p.name}」`, icon: null, okText: '保存', cancelText: '取消',
      content: <Input autoFocus defaultValue={p.name} maxLength={40} onChange={(e) => { v = e.target.value }} />,
      onOk: () => {
        const n = v.trim()
        if (!n) { message.warning('名字不能空'); return Promise.reject(new Error('empty')) }
        if (n !== p.name) return ws.assign([p.id], { name: n })
      }
    })
  }

  // 「只显示运行中」开关（设置页里开）
  const [onlyRunning] = usePersisted('pp.onlyRunning', false)
  const list = useMemo(() => ws.phones.filter((p) =>
    (groupId === 'all' || `${p.serverId ?? 'local'}|${p.groupId}` === groupId) && (hostId === 'all' || p.hostId === hostId) &&
    (!onlyRunning || p.status === 'running' || p.status === 'starting') &&
    (STATUS_TESTS[statusKey] ?? (() => true))(p, ws.issuesOf(p)) &&
    (!query || `${p.name} ${String(ws.modelOf(p)?.values.marketName ?? '')}`.toLowerCase().includes(query.toLowerCase()))
  ), [ws, groupId, hostId, query, onlyRunning, statusKey])

  // 上网健康检查：运行中但连不上外网的手机（管家程序每 2 分钟查一次）
  const offline = ws.phones.filter((p) => p.status === 'running' && p.net && !p.net.ok)

  const start = (ids: string[]) => {
    const ok = ids.filter((id) => !blocksStart(ws.issuesOf(ws.phones.find((p) => p.id === id)!)))
    const skipped = ids.length - ok.length
    ws.setStatus(ok, 'running')
    message[skipped ? 'warning' : 'success'](skipped ? `开机 ${ok.length} 台，${skipped} 台有错误被跳过` : `开机 ${ok.length} 台（一台一台开，不会同时启动）`)
  }

  const runBatch = async (kind: 'apk' | 'file', file: File | undefined) => {
    if (!file) return
    const ids = selected.filter((id) => ws.phones.find((p) => p.id === id)?.status === 'running')
    const skipped = selected.length - ids.length
    if (!ids.length) { message.warning('选中的手机都没在运行，先开机'); return }
    const what = kind === 'apk' ? '安装' : '上传'
    try {
      setBatchBusy(`${file.name} 上传中 0%`)
      const results = await batchUpload(kind, ids, file, (pct) => setBatchBusy(pct < 100 ? `${file.name} 上传中 ${pct}%` : `上传完了，正在${what}到 ${ids.length} 台手机…`))
      setBatchDone({ title: `${what} ${file.name}：成功 ${results.filter((r) => r.ok).length} / ${results.length} 台${skipped ? `（另有 ${skipped} 台没开机，跳过）` : ''}`, results })
    } catch (error) {
      message.error((error as Error).message)
    } finally {
      setBatchBusy('')
    }
  }

  // 选中的手机在不在同一台服务器上（代理、分组每台服务器各一份，跨服务器不能一起换）
  const selServers = [...new Set(selected.map((id) => ws.phones.find((p) => p.id === id)?.serverId ?? 'local'))]
  const selSid = selServers.length === 1 ? selServers[0] : undefined
  const sameSel = <T extends { serverId?: string }>(x: T) => selSid !== undefined && (x.serverId ?? 'local') === selSid
  const batch = [
    { key: 'start', label: '开机', icon: <PoweroffOutlined />, onClick: () => start(selected) },
    { key: 'stop', label: '关机', icon: <PoweroffOutlined />, onClick: () => ws.setStatus(selected, 'stopped') },
    { key: 'renew', label: '一键新机（重新随机身份，保留机型和数据）', icon: <ReloadOutlined />, onClick: () => Modal.confirm({ title: `一键新机 ${selected.length} 台？`, content: '把序列号、WiFi/蓝牙 MAC、Android ID、广告 ID 等「随机」身份重新生成一遍（锁定的字段不变），机型、App 数据、代理都保留。重启这些手机后生效。', onOk: () => ws.renewPhones(selected) }) },
    { key: 'reset', label: '一键重置（清空数据，恢复出厂）', icon: <ReloadOutlined />, onClick: () => Modal.confirm({ title: `重置 ${selected.length} 台云手机？`, content: '手机里的 App、账号登录、相册全部清空，恢复成刚创建的样子。旧数据挪到服务器的回收站，误操作还能找回。参数和代理不变。', okButtonProps: { danger: true }, onOk: () => ws.resetPhones(selected) }) },
    { type: 'divider' as const },
    { key: 'apk', label: '安装 APK（选中的每台，只上传一次）', icon: <AppstoreAddOutlined />, onClick: () => apkInput.current?.click() },
    { key: 'files', label: '上传文件（图片视频进相册，其他进下载目录）', icon: <UploadOutlined />, onClick: () => fileInput.current?.click() },
    { type: 'divider' as const },
    { key: 'proxy', label: '换代理…', icon: <SwapOutlined />, disabled: selSid === undefined, onClick: () => { setPickFor(undefined); setPickValue(undefined); setPick('proxy') } },
    { key: 'group', label: '移到分组…', icon: <TeamOutlined />, disabled: selSid === undefined, onClick: () => { setPickFor(undefined); setPickValue(undefined); setPick('group') } },
    ...(selSid === undefined && selected.length ? [{ key: 'mixed', label: '选中的手机在不同服务器上：换分组、换代理要分开选', disabled: true }] : []),
    { type: 'divider' as const },
    { key: 'delete', label: '删除', danger: true, icon: <DeleteOutlined />, onClick: () => Modal.confirm({ title: `删除 ${selected.length} 台云手机？`, content: '数据（账号登录状态、App、相册）会一起删除；服务器上会先挪到回收站，误删还能找回。', okButtonProps: { danger: true }, onOk: () => { ws.removePhones(selected); setSelected([]) } }) }
  ]

  const toggle = (id: string, on: boolean) => setSelected((s) => (on ? [...s, id] : s.filter((x) => x !== id)))

  /** 卡片「···」里的次要操作（常用的两个直接放按钮上，其余都收进这里）。 */
  const moreMenu = (p: Phone, shown: string[]) => {
    const on = p.status === 'running' || p.status === 'suspended'
    const items = [
      { key: 'rename', label: '重命名…', icon: <EditOutlined /> },
      { key: 'proxy', label: '换代理…', icon: <SwapOutlined /> },
      { key: 'group', label: '换分组…', icon: <TeamOutlined /> },
      { type: 'divider' as const },
      !shown.includes('edit') && { key: 'edit', label: '编辑参数', icon: <EditOutlined /> },
      !shown.includes('open') && p.status === 'running' && { key: 'open', label: '打开画面' },
      p.status === 'running' && { key: 'suspend', label: '待机（冻住省内存，秒恢复）', icon: <PauseOutlined /> },
      on && { key: 'hibernate', label: '休眠（存到硬盘，约 45 秒开机）' },
      on && { key: 'pin', label: p.pinned ? '解除锁定待机' : '锁定在待机（内存满也不转休眠）', icon: p.pinned ? <UnlockOutlined /> : <LockOutlined /> },
      !shown.includes('stop') && (on || p.status === 'starting') && { key: 'stop', label: '关机', icon: <PoweroffOutlined /> },
      { type: 'divider' as const },
      { key: 'renew', label: '一键新机（换身份，保留数据）', icon: <ReloadOutlined /> },
      { key: 'reset', label: '一键重置（清空数据）', danger: true, icon: <ClearOutlined /> },
      { key: 'delete', label: '删除', danger: true, icon: <DeleteOutlined /> }
    ].filter(Boolean)
      // 中间一段都不显示时（比如关着的手机），两条分隔线会挨在一起：去掉重复的
      .filter((it, i, a) => !(it && 'type' in it && it.type === 'divider' && a[i - 1] && 'type' in (a[i - 1] as object) && (a[i - 1] as { type?: string }).type === 'divider')) as NonNullable<Parameters<typeof Dropdown>[0]['menu']>['items']
    const onClick = ({ key }: { key: string }) => {
      if (key === 'proxy') pickProxyFor(p)
      else if (key === 'group') { setPickFor(p); setPickValue(p.groupId || undefined); setPick('group') }
      else if (key === 'rename') rename(p)
      else if (key === 'edit') edit(p)
      else if (key === 'open') view_(p)
      else if (key === 'suspend') void ws.suspend([p.id])
      else if (key === 'hibernate') void ws.hibernate([p.id])
      else if (key === 'pin') void ws.pin(p.id, !p.pinned)
      else if (key === 'stop') void ws.setStatus([p.id], 'stopped')
      else if (key === 'renew') Modal.confirm({ title: `一键新机「${p.name}」？`, content: '重新随机序列号、MAC、Android ID 等身份（锁定的字段不变），机型、App 数据、代理都保留。重启后生效。', onOk: () => ws.renewPhones([p.id]) })
      else if (key === 'reset') Modal.confirm({ title: `重置「${p.name}」？`, content: '手机里的 App、账号、相册全部清空，旧数据挪到回收站。参数和代理不变。', okButtonProps: { danger: true }, onOk: () => ws.resetPhones([p.id]) })
      else if (key === 'delete') Modal.confirm({ title: `删除「${p.name}」？`, content: '数据会先挪到服务器回收站，误删还能找回。', okButtonProps: { danger: true }, onOk: () => { ws.removePhones([p.id]); setSelected((s) => s.filter((x) => x !== p.id)) } })
    }
    return { items, onClick }
  }

  /** 画面卡片上已经有的：关机、参数（打开 / 开机靠点画面），「···」里就不再重复。 */
  const CARD_SHOWN = ['stop', 'edit', 'open']

  /** 卡片上固定的两个按钮：开着的 = 打开 / 关机；关着的 = 开机 / 编辑。 */
  const mainActions = (p: Phone) => {
    const blocked = blocksStart(ws.issuesOf(p))
    switch (p.status) {
      case 'running': return { shown: ['open', 'stop'], el: <><Button size="small" type="primary" onClick={() => view_(p)}>打开</Button><Button size="small" onClick={() => ws.setStatus([p.id], 'stopped')}>关机</Button></> }
      case 'suspended': return { shown: ['stop'], el: <><Button size="small" type="primary" icon={<CaretRightOutlined />} onClick={() => ws.resume([p.id])}>恢复</Button><Button size="small" onClick={() => ws.setStatus([p.id], 'stopped')}>关机</Button></> }
      case 'starting': return { shown: ['stop', 'edit'], el: <><Button size="small" onClick={() => ws.setStatus([p.id], 'stopped')}>关机</Button><Button size="small" onClick={() => edit(p)}>编辑</Button></> }
      default: return { shown: ['edit'], el: <><Tooltip title={blocked ? '有错误没解决，不能开机：点「编辑」看检查结果' : ''}><Button size="small" type="primary" disabled={blocked} onClick={() => start([p.id])}>开机</Button></Tooltip><Button size="small" onClick={() => edit(p)}>编辑</Button></> }
    }
  }

  // 画面视图里的一张手机卡片（2026-12-07 用户嫌不好看后重排：去掉粗黑手机框，画面贴满卡片；
  // 顶上一行 编号 + 名字 + 状态，底下一行 机型 / 安卓版本 + 按钮，卡片默认更小、一行放更多台）
  const renderPhoneCard = (p: Phone, num: number) => {
    const issues = ws.issuesOf(p)
    const noNet = p.status === 'running' && p.net && !p.net.ok
    const group = ws.groupOf(p)
    const model = String(ws.modelOf(p)?.values.marketName ?? '未选机型')
    const scr = screenOf(ws.modelOf(p)?.values) // 画面框按这台手机自己的分辨率比例（2026-12-07 用户要求：手机多大就做多大）
    return (
      <div key={p.id} className={`pp-card pp-pcard ${selected.includes(p.id) ? 'pp-card-selected' : ''}`}>
        <div className="pp-pcard-head">
          <Checkbox className="pp-pcard-check" checked={selected.includes(p.id)} onChange={(e) => toggle(p.id, e.target.checked)} />
          <span className="pp-card-num">#{num}</span>
          <StatusPip status={p.status} extra={p.usage ? usageText(p.usage) : undefined} />
          <b className="pp-card-name" title={p.name}>{p.name}</b>
          {p.netFrozen ? <NetFrozenTag /> : noNet ? <Tooltip title={p.net?.error}><span className="pp-stag pp-stag-bad"><i />断网</span></Tooltip> : <IssueDot issues={issues} />}
          <Dropdown menu={moreMenu(p, CARD_SHOWN)} trigger={['click']} placement="bottomLeft"><Button size="small" type="text" className="pp-pcard-menu" aria-label="更多操作" icon={<MoreOutlined />} /></Dropdown>
        </div>
        <Tooltip title={p.status === 'running' ? '点击打开' : p.status === 'suspended' ? '点击恢复' : p.status === 'hibernated' ? '点击开机（约45秒）' : p.status === 'stopped' || p.status === 'error' ? '点击开机' : ''}>
          <div className="pp-card-screen" style={{ ['--screen-ar' as string]: `${scr.w} / ${scr.h}` }} onClick={() => clickScreen(p)} role="button" tabIndex={0}>
            <PhoneScreen id={p.id} status={p.status} name={p.name} seed={p.name.length + p.id.charCodeAt(5)} startHint startBlocked={blocksStart(issues)} />
          </div>
        </Tooltip>
        <div className="pp-pcard-foot">
          <div className="pp-pcard-meta" title={`${model} · Android ${p.androidVersion} · ${group?.name ?? '未分组'}`}>
            {group?.color && <i className="pp-pcard-gdot" style={{ background: group.color }} />}
            {model} · A{p.androidVersion}{group ? ` · ${group.name}` : ''}
          </div>
          {/* 2026-12-11 用户要求：卡片底下固定两个按钮「关机」「参数」（打开 / 开机 / 恢复都是点画面）；「···」挪到右上角 */}
          <div className="pp-pcard-actions">
            <Button size="small" disabled={!(p.status === 'running' || p.status === 'suspended' || p.status === 'starting')} onClick={() => ws.setStatus([p.id], 'stopped')}>关机</Button>
            <Button size="small" onClick={() => edit(p)}>参数</Button>
          </div>
        </div>
      </div>
    )
  }

  // 「+ 新建」磁贴：每台机器的网格最后只放一个
  const renderNewTile = (h: Host, num: number) => (
    <button key={`new-${h.id}`} className="pp-card pp-newtile" onClick={() => addPhoneOn(h.id, `手机-${num}`)}>
      <PlusOutlined className="pp-newtile-plus" />
      <span>新建云机</span>
    </button>
  )

  // 一台机器的一组卡片：只有一台机器时不显示组标题
  const renderHostSection = (h: Host) => {
    const mine = list.filter((p) => p.hostId === h.id)
    const ids = mine.map((p) => p.id)
    const sel = ids.filter((id) => selected.includes(id))
    const total = ws.phones.filter((p) => p.hostId === h.id).length
    return (
      <section key={h.id} className="pp-host-section">
        {shownHosts.length > 1 && (
          <div className="pp-host-section-head">
            <Checkbox
              checked={ids.length > 0 && sel.length === ids.length}
              indeterminate={sel.length > 0 && sel.length < ids.length}
              onChange={(e) => setSelected((s) => (e.target.checked ? [...new Set([...s, ...ids])] : s.filter((x) => !ids.includes(x))))}
            />
            <b>{h.name}</b>
            <span className="pp-muted pp-small">{total} 台 · 运行 {ws.phones.filter((p) => p.hostId === h.id && p.status === 'running').length}</span>
          </div>
        )}
        <div className="pp-grid" style={{ ['--slot-w' as string]: `${slotW}px`}}>
          {mine.map((p, i) => renderPhoneCard(p, i + 1))}
          {h.online && renderNewTile(h, total + 1)}
        </div>
      </section>
    )
  }

  const shownHosts = hostId === 'all' ? ws.hosts.filter((h) => h.online) : ws.hosts.filter((h) => h.id === hostId)

  // 状态筛选标签（带数量）
  const inScope = ws.phones.filter((p) => hostId === 'all' || p.hostId === hostId)
  const STATUS_CHIPS = [{ key: 'all', label: '全部' }, { key: 'running', label: '运行中' }, { key: 'sleep', label: '待机 / 休眠' }, { key: 'stopped', label: '已关机' }, { key: 'problem', label: '有问题' }]
  const countOf = (key: string) => (key === 'all' ? inScope.length : inScope.filter((p) => STATUS_TESTS[key](p, ws.issuesOf(p))).length)

  // 列表视图：可以选显示哪些列（记在本地）
  const allColumns: DataColumn<Phone>[] = [
    { key: 'name', title: '名称', dataIndex: 'name', width: 150, render: (name: string, p) => <a onClick={() => view_(p)}>{name}</a> },
    { key: 'status', title: '状态', width: 100, sortValue: (p) => p.status, render: (_, p) => <StatusTag status={p.status} /> },
    { key: 'model', title: '机型', width: 170, sortValue: (p) => String(ws.modelOf(p)?.values.marketName ?? ''), render: (_, p) => <Space size={4}>{String(ws.modelOf(p)?.values.marketName ?? '—')}{p.gapps && <span className="pp-stag pp-stag-brand">谷歌</span>}</Space> },
    { key: 'android', title: '安卓', width: 100, sortValue: (p) => p.androidVersion, render: (_, p) => `Android ${p.androidVersion}` },
    { key: 'proxy', title: '代理', width: 160, sortValue: (p) => ws.proxyOf(p)?.name ?? '', render: (_, p) => <ProxyLink phone={p} onPick={pickProxyFor} /> },
    { key: 'exitip', title: '出口 IP', width: 130, sortValue: (p) => ws.proxyOf(p)?.check?.exitIp ?? '', render: (_, p) => { const ip = ws.proxyOf(p)?.check?.exitIp; return ip ? <span className="pp-small">{ip}</span> : <span className="pp-muted">—</span> } },
    { key: 'net', title: '上网', width: 100, sortValue: (p) => (p.status !== 'running' || !p.net ? -1 : p.net.ok ? 1 : 0), render: (_, p) => (p.status !== 'running' || !p.net ? <span className="pp-muted">—</span> : p.net.ok ? <StatusTag tone="ok" text="正常" /> : <Tooltip title={p.net.error}><span><StatusTag tone="bad" text="上不了网" /></span></Tooltip>) },
    { key: 'group', title: '分组', width: 110, sortValue: (p) => ws.groupOf(p)?.name ?? '', render: (_, p) => ws.groupOf(p)?.name ?? '未分组' },
    { key: 'usage', title: '占用', width: 180, sortValue: (p) => p.usage?.cpuPercent ?? -1, render: (_, p) => (p.usage ? usageText(p.usage) : '—') },
    { key: 'host', title: '机器', width: 140, sortValue: (p) => ws.hostOf(p)?.name ?? '', render: (_, p) => ws.hostOf(p)?.name },
    { key: 'check', title: '检查', width: 110, sortValue: (p) => ws.issuesOf(p).length, render: (_, p) => (p.netFrozen ? <NetFrozenTag /> : <IssueBadge issues={ws.issuesOf(p)} />) },
    { key: 'actions', title: '', width: 170, fixed: 'right', resizable: false, reorderable: false, render: (_, p) => { const a = mainActions(p); return <Space size={4}>{a.el}<Dropdown menu={moreMenu(p, a.shown)} trigger={['click']}><Button size="small" aria-label="更多操作">···</Button></Dropdown></Space> } }
  ]
  const OPTIONAL = allColumns.filter((c) => c.key !== 'name' && c.key !== 'actions')
  const columns = allColumns.filter((c) => !hiddenCols.includes(String(c.key)))
  const tableWidth = columns.reduce((n, c) => n + Number(c.width ?? 120), 0)

  const columnPicker = (
    <div className="pp-display-pop">
      {OPTIONAL.map((c) => (
        <Checkbox key={String(c.key)} checked={!hiddenCols.includes(String(c.key))} onChange={(e) => setHiddenCols((h) => (e.target.checked ? h.filter((x) => x !== c.key) : [...h, String(c.key)]))}>{c.title as string}</Checkbox>
      ))}
    </div>
  )

  const runningCount = ws.phones.filter((p) => p.status === 'running').length
  const newPhone = () => { const hid = hostId === 'all' ? undefined : hostId; const n = ws.phones.filter((p) => !hid || p.hostId === hid).length + 1; addPhoneOn(hid, `手机-${n}`) }

  return (
    <div className={`pp-page pp-phones ${selected.length ? 'pp-phones-selecting' : ''}`}>
      <PageHeader
        title="云机"
        sub={`共 ${ws.phones.length} 台，运行中 ${runningCount} 台`}
        actions={<>
          <Button type="primary" icon={<PlusOutlined />} onClick={newPhone}>新建云机</Button>
        </>}
      />

      {ws.mode === 'live' && ws.hosts.filter((h) => h.netHealth && !h.netHealth.ok).map((h) => (
        <Alert key={`net-${h.id}`} type="error" showIcon className="pp-alert" title={`${h.name}：网络模块有问题，这台服务器上的云手机可能都上不了网`} description={(h.netHealth?.problems ?? []).join('；')} />
      ))}
      {ws.mode === 'live' && ws.hosts.filter((h) => !h.online).map((h) => (
        <Alert key={`off-${h.id}`} type="warning" showIcon className="pp-alert" title={`服务器「${h.name}」连不上，它的手机暂时不显示`} description={h.error} />
      ))}
      {ws.mode === 'live' && offline.length > 0 && (
        <Alert type="error" showIcon className="pp-alert" title={`${offline.length} 台运行中的手机上不了外网：${offline.map((p) => p.name).join('、')}`} description={<>
            {offline.map((p) => <div key={p.id}><b>{p.name}</b>：{p.net?.error}</div>)}
            <div className="pp-muted pp-small" style={{ marginTop: 4 }}>每 2 分钟从手机里试连一次外网；连不上时会自动重测这台的代理，找出是哪一段坏了。</div>
          </>} />
      )}
      {ws.mode === 'live' && ws.hosts[0] && !ws.hosts[0].networkEnabled && (
        <Alert type="warning" showIcon className="pp-alert" title="网络模块没开：云手机直接用服务器自己的网络，只适合开发测试。正式使用前在服务器上运行 host/network.sh，并给管家程序加 -mihomo-api 参数。" />
      )}

      <div className="pp-filterbar">
        <Segmented value={view} onChange={(v) => setView(v as 'cards' | 'list' | 'console')} options={[{ value: 'cards', icon: <AppstoreOutlined />, label: '画面' }, { value: 'list', icon: <UnorderedListOutlined />, label: '列表' }, { value: 'console', icon: <ControlOutlined />, label: '多控' }]} />
        {view !== 'console' && <>
          <div className="pp-chips">
            {STATUS_CHIPS.map((c) => (
              <button key={c.key} className={`pp-fchip ${statusKey === c.key ? 'on' : ''}`} onClick={() => setStatusKey(c.key)}>{c.label}<b>{countOf(c.key)}</b></button>
            ))}
          </div>
          <span className="pp-filterbar-gap" />
          {ws.hosts.length > 1 && <Select style={{ width: 150 }} value={hostId} onChange={setHostId} options={[{ value: 'all', label: '全部机器' }, ...ws.hosts.map((h) => ({ value: h.id, label: `${h.online ? '' : '（离线）'}${h.name}` }))]} />}
          <Select style={{ width: 140 }} value={groupId} onChange={setGroupId} options={[{ value: 'all', label: '全部分组' }, ...ws.groups.map((g) => ({ value: `${g.serverId ?? 'local'}|${g.id}`, label: ws.servers.length ? `${g.name}（${ws.serverName(g.serverId)}）` : g.name }))]} />
          <Input allowClear prefix={<SearchOutlined />} placeholder="名称 / 机型" value={query} onChange={(e) => setQuery(e.target.value)} style={{ width: 170 }} />
          {/* 两个大小滑块直接放在工具栏上，带百分比（2026-12-07 用户照参考图要的）：
              窗口大小 = 卡片（手机画面跟着卡片等比变）；单台投屏大小 = 点「打开」弹出的浮窗，开着的也跟着变 */}
          {/* 两个滑块包在一起：放不下时整组一起换行（靠右），不会一个在上一个在下 */}
          <div className="pp-size-sliders">
          {view === 'cards' && <div className="pp-size-slider"><span>窗口大小</span><Slider min={120} max={360} value={slotW} onChange={setSlotW} tooltip={{ open: false }} aria-label="窗口大小" /><b>{Math.round((slotW / 360) * 100)}%</b></div>}
          <div className="pp-size-slider"><span>单台投屏大小</span><Slider min={FLOAT_PCT_MIN} max={FLOAT_PCT_MAX} value={floatSize} onChange={changeFloatSize} tooltip={{ open: false }} aria-label="单台投屏大小" /><b>{floatSize}%</b></div>
          </div>
          {view === 'list' && <Popover trigger="click" placement="bottomRight" title="显示哪些列" content={columnPicker}><Button icon={<SettingOutlined />}>列</Button></Popover>}
        </>}
      </div>

      {view === 'console' ? <ConsolePage /> : view === 'list' ? (
        list.length === 0 ? <Empty description="没有符合条件的云机" /> : (
          <DataTable<Phone>
            tableId="phones"
            className="pp-nowrap-table"
            rowKey="id"
            dataSource={list}
            pagination={false}
            scroll={{ x: tableWidth }}
            rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys as string[]) }}
            onRow={(p) => ({ onDoubleClick: () => view_(p) })}
            columns={columns}
          />
        )
      ) : shownHosts.length === 0 ? (
        <Empty description="没有在线的机器">{ws.mode === 'live' && <Button onClick={() => setAddingDevice(true)}>添加设备</Button>}</Empty>
      ) : (
        <div className="pp-host-sections">{shownHosts.map(renderHostSection)}</div>
      )}

      {/* 底部批量操作条：勾选了手机才出现 */}
      {selected.length > 0 && view !== 'console' && (
        <div className="pp-selbar">
          <span className="pp-selbar-count">已选 <b>{selected.length}</b> 台</span>
          <Button size="small" type="link" onClick={() => setSelected([...new Set([...selected, ...list.map((p) => p.id)])])}>全选当前 {list.length} 台</Button>
          <Button size="small" type="link" onClick={() => setSelected([])}>取消选择</Button>
          <span className="pp-selbar-gap" />
          {batchBusy && <span className="pp-muted pp-small">{batchBusy}</span>}
          <Button icon={<PoweroffOutlined />} onClick={() => start(selected)}>开机</Button>
          <Button onClick={() => ws.setStatus(selected, 'stopped')}>关机</Button>
          <Button icon={<AppstoreAddOutlined />} loading={!!batchBusy} onClick={() => apkInput.current?.click()}>装 APK</Button>
          <Button icon={<UploadOutlined />} disabled={!!batchBusy} onClick={() => fileInput.current?.click()}>传文件</Button>
          <Dropdown menu={{ items: batch.filter((b) => !['start', 'stop', 'apk', 'files'].includes(('key' in b && b.key) || '')) }} placement="topRight"><Button>更多 <UpOutlined /></Button></Dropdown>
        </div>
      )}
      <input ref={apkInput} type="file" accept=".apk" hidden onChange={(e) => { void runBatch('apk', e.target.files?.[0]); e.target.value = '' }} />
      <input ref={fileInput} type="file" hidden onChange={(e) => { void runBatch('file', e.target.files?.[0]); e.target.value = '' }} />

      <Modal
        open={!!pick}
        width={380}
        destroyOnHidden
        title={pickFor ? `${pick === 'proxy' ? '换代理' : '换分组'}（${pickFor.name}）` : `${pick === 'proxy' ? '换代理' : '移到分组'}（选中的 ${selected.length} 台）`}
        okText="确定"
        okButtonProps={{ disabled: !pickValue || (!!pickFor && pickValue === (pick === 'proxy' ? pickFor.proxyId : pickFor.groupId)) }}
        onCancel={() => setPick(undefined)}
        afterClose={() => setPickFor(undefined)}
        onOk={() => {
          if (pickValue) {
            const ids = pickFor ? [pickFor.id] : selected
            void ws.assign(ids, pick === 'proxy' ? { proxyId: pickValue } : { groupId: pickValue })
            if (pickFor && pick === 'proxy') message.success(pickFor.netFrozen ? `已换代理；新代理通了，「${pickFor.name}」会自动恢复` : `「${pickFor.name}」已换代理`)
          }
          setPick(undefined)
        }}
      >
        <Select
          style={{ width: '100%' }}
          showSearch
          autoFocus
          optionFilterProp="label"
          placeholder={pick === 'proxy' ? '选一条代理（可以打字搜）' : '选一个分组（可以打字搜）'}
          value={pickValue}
          onChange={setPickValue}
          options={pick === 'proxy' ? proxyOptions(ws.proxies.filter(pickFor ? (x) => (x.serverId ?? 'local') === (pickFor.serverId ?? 'local') : sameSel)) : ws.groups.filter(pickFor ? (x) => (x.serverId ?? 'local') === (pickFor.serverId ?? 'local') : sameSel).map((x) => ({ value: x.id, label: x.name }))}
        />
        {pick === 'proxy' && <p className="pp-muted pp-small" style={{ marginTop: 10 }}>换了之后，开着的手机时区会马上跟着换{pickFor?.netFrozen ? '；这台是「断网待机」，新代理通了会自动恢复' : ''}。</p>}
      </Modal>
      <Modal open={!!batchDone} title={batchDone?.title} footer={null} onCancel={() => setBatchDone(undefined)}>
        <Table size="small" pagination={false} rowKey="id" dataSource={batchDone?.results ?? []} columns={[
          { title: '手机', render: (_, r: BatchResult) => ws.phones.find((p) => p.id === r.id)?.name ?? r.id },
          { title: '结果', render: (_, r: BatchResult) => (r.ok ? <Tag color="success">成功</Tag> : <Tag color="error">失败</Tag>) },
          { title: '说明', render: (_, r: BatchResult) => r.error ?? r.path ?? '' }
        ]} />
      </Modal>
      <PhoneDrawer phone={open} mode={openMode} onEdit={() => setOpenMode('edit')} onClose={() => setOpen(undefined)} />
      {floatIds.map((fid, i) => {
        const p = ws.phones.find((x) => x.id === fid)
        if (!p) return null // 手机被删了：浮窗自动消失
        return (
          <FloatWindow key={fid} index={i} z={500 + i} title={p.name || fid}
            onFocus={() => raiseFloat(fid)} onClose={() => closeFloat(fid)}>
            <PhoneDrawer phone={p} bare onClose={() => closeFloat(fid)} />
          </FloatWindow>
        )
      })}
      <NewPhoneModal open={creating} presetHostId={presetHost} presetName={presetName} onClose={() => setCreating(false)} />
      <AddServerModal open={addingDevice} onClose={() => setAddingDevice(false)} />
    </div>
  )
}

/** 「CPU 12% · 内存 0.9 / 3 GB」 */
function usageText(u: NonNullable<Phone['usage']>): string {
  const gb = (mb: number) => (mb / 1024).toFixed(mb >= 10240 ? 0 : 1)
  return `CPU ${Math.round(u.cpuPercent)}% · 内存 ${gb(u.memMB)} / ${gb(u.memLimitMB)} GB`
}

/** 卡片顶上的小提醒：没问题不显示；有错误 / 提醒显示一个带数字的小圆点，鼠标放上去看具体内容。 */
function IssueDot({ issues }: { issues: Issue[] }) {
  const shown = issues.filter((i) => i.level !== 'info')
  if (!shown.length) return null
  const bad = shown.some((i) => i.level === 'error')
  return (
    <Tooltip title={shown.map((i) => i.message).join('\n')}>
      <span className={`pp-idot ${bad ? 'pp-idot-bad' : ''}`}>{shown.length}</span>
    </Tooltip>
  )
}

/** 「断网待机」标签：代理节点不通被管家自动待机了（phones/netfreeze.go）。 */
function NetFrozenTag() {
  return (
    <Tooltip title="代理节点连续不通，已自动待机（登录和 App 都保留）。节点恢复，或者给它换一个能用的代理，会自动恢复。">
      <span className="pp-stag pp-stag-bad"><i />断网待机</span>
    </Tooltip>
  )
}

/** 列表上的代理：点一下直接换代理（卡片上不显示，2026-12-07 用户要求去掉）（2026-12-07 用户要求：别再进编辑翻到最后才能换）。 */
function ProxyLink({ phone, onPick, className }: { phone: Phone; onPick: (p: Phone) => void; className?: string }) {
  const ws = useWorkspace()
  return (
    <button type="button" className={`pp-proxy-link ${className ?? ''}`} title="点击换代理" onClick={(e) => { e.stopPropagation(); onPick(phone) }}>
      <ProxyCell proxy={ws.proxyOf(phone)} />
      <SwapOutlined className="pp-proxy-link-ico" />
    </button>
  )
}
