import {
  CheckCircleFilled, CloseCircleFilled, CopyOutlined, DeleteOutlined, EditOutlined, EyeInvisibleOutlined, EyeOutlined,
  FileSearchOutlined, GlobalOutlined, KeyOutlined, LoadingOutlined, PlusOutlined, ReloadOutlined, StopOutlined,
  SyncOutlined, UnorderedListOutlined, RightOutlined, LinkOutlined, HomeOutlined, RobotOutlined
} from '@ant-design/icons'
import { App, Button, Checkbox, Empty, Input, InputNumber, Modal, Radio, Select, Space, Switch, Tabs, Tag, Tooltip } from 'antd'
import { PageHeader } from '@/components/bits'
import { Fragment, useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, LOCAL, type AIAction, type AIActionKind, type AIInfo, type AIKey, type AIKeyInput } from '@/data/api'
import { usePersisted } from '@/data/persist'
import { useWorkspace } from '@/data/store'

/**
 * 「API」页（2026-12-04 用户要求，2026-12-06 改成多钥匙管理）：让 AI（Claude 等）操作云手机的接入口。
 * 2026-12-06 用户要求拆成二级菜单：
 *   接入说明 —— 总开关、连法、照着填到 AI 里
 *   钥匙管理 —— 新建（起名字）/ 改权限 / 换口令 / 停用 / 删除
 *   操作日志 —— 下面按钥匙列出子菜单（全部、秘钥1、秘钥2……），点开看这把钥匙做过的操作
 * 用户不是程序员，所以按「使用者」的思路排。后端接口在 agent/internal/api/aisettings.go。
 */

/** 复制到剪贴板：http 页面（局域网打开）里 navigator.clipboard 用不了，退回老办法。 */
async function copyText(text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    return
  } catch { /* 退回下面 */ }
  const ta = document.createElement('textarea')
  ta.value = text
  ta.style.position = 'fixed'
  ta.style.opacity = '0'
  document.body.appendChild(ta)
  ta.select()
  const ok = document.execCommand('copy')
  document.body.removeChild(ta)
  if (!ok) throw new Error('复制失败')
}

export const TOOL_NAMES: Record<string, string> = {
  list_phones: '看手机列表', phone_start: '开机', phone_stop: '关机', screenshot: '截图',
  ui_elements: '读屏幕上的文字和按钮', tap: '点了一下', long_press: '长按', swipe: '滑动',
  type_text: '打字', press_key: '按键', list_apps: '看应用列表', launch_app: '打开应用', wait: '等待',
  // 2026-12-11 新加的（和 agent/internal/api/mcptools2.go、mcptools3.go 的 title 一致）
  phone_info: '手机详情', get_clipboard: '读剪贴板', set_clipboard: '写剪贴板', phone_restart: '重启', phone_suspend: '待机',
  set_location: '虚拟定位', clear_location: '关虚拟定位', receive_sms: '收短信', shake: '摇一摇', install_apk_url: '从网址装 APK',
  uninstall_app: '卸载应用', push_file_url: '从网址传文件', list_proxies: '代理列表', switch_proxy: '换代理', list_groups: '分组列表',
  update_phone: '改手机信息', list_models: '机型列表', create_phone: '新建手机', renew_phone: '一键新机', reset_phone: '重置',
  delete_phone: '删除手机', list_backups: '备份列表', backup_phone: '备份', restore_phone: '从备份恢复', phone_logs: '手机系统日志',
  agent_events: '管家日志', add_proxy: '新增代理', import_proxies: '导入订阅', update_proxy: '修改代理', delete_proxy: '删除代理',
  check_proxy: '检测代理', refresh_subscription: '更新订阅', create_group: '新建分组', rename_group: '改分组',
  delete_group: '删除分组', list_param_fields: '参数项说明', set_phone_params: '改机型参数', import_params: '导入真机参数',
  pin_phone: '置顶 / 常驻', phone_hibernate: '休眠', clear_camera_image: '摄像头恢复默认', delete_backup: '删除备份',
  list_trash: '回收站', delete_trash: '清回收站一项', reload_models: '重新读机型', set_host_name: '改主机名', set_oled: '正面小屏',
  set_net_freeze: '断网冻结', set_auto_sink: '自动下沉', do_update: '在线升级管家', list_servers: '服务器列表', add_server: '接入服务器',
  update_server: '改服务器', delete_server: '移除服务器', ai_info: 'API 设置和钥匙', set_ai_enabled: '开关 AI 控制',
  set_ai_tunnel: '外网入口', create_ai_key: '新建钥匙', update_ai_key: '改钥匙', rotate_ai_key: '换钥匙口令',
  delete_ai_key: '删除钥匙', ai_log: 'AI 操作日志', get_phone_params: '看机型参数', set_camera_image: '摄像头放图片',
  batch_install_apk_url: '批量装 APK', batch_push_file_url: '批量传文件', import_model_url: '导入机型',
  system_status: '主机和系统状态'
}
const KEY_NAMES: Record<string, string> = { back: '返回', home: '回桌面', recents: '最近任务', volume_up: '音量+', volume_down: '音量-', enter: '回车', delete: '删除', power: '电源' }

/** 细分权限（和后端 aisettings.go 的 act* 一一对应）。AI 接口把所有工具都列出来，钥匙没勾的调用会被拒，所以改权限不用重新加连接器。 */
const ACTIONS: { key: AIActionKind; label: string; desc: string; admin?: boolean; danger?: boolean }[] = [
  { key: 'view', label: '查看', desc: '手机列表和详情、截图、读屏幕、应用列表、读剪贴板' },
  { key: 'control', label: '控制屏幕', desc: '点、滑、打字、按键、打开应用、写剪贴板' },
  { key: 'power', label: '开关机', desc: '开机、关机、重启、待机、休眠' },
  { key: 'sim', label: '模拟', desc: '虚拟定位、收短信、摇一摇' },
  { key: 'apps', label: '装卸应用', desc: '从网址装 APK（可一次装多台）、卸载应用' },
  { key: 'files', label: '传文件', desc: '从网址下载文件放进手机（可一次传多台）' },
  { key: 'proxy', label: '换代理', desc: '看代理列表、给手机换代理' },
  { key: 'edit', label: '改手机信息', desc: '改名字、备注、分组、置顶' },
  { key: 'create', label: '新建手机', desc: '看机型列表、新建手机' },
  { key: 'reset', label: '重置 / 一键新机', desc: '换身份、清空数据、刷机', danger: true },
  { key: 'delete', label: '删除手机', desc: '删掉手机（数据进回收站）', danger: true },
  { key: 'backup', label: '备份和恢复', desc: '备份手机、从备份恢复' },
  // 管理类（2026-12-11 用户要求：先全接上，默认都不给；「能编辑」也不含）
  { key: 'logs', label: '看日志', desc: '手机系统日志、管家日志', admin: true },
  { key: 'proxy_admin', label: '管理代理', desc: '新增、导入订阅、修改、删除、检测代理', admin: true },
  { key: 'groups', label: '管理分组', desc: '新建、改名、删除分组', admin: true },
  { key: 'params', label: '改机型参数', desc: '看 / 改机型参数、换机型、谷歌服务、ADB、导入真机参数', admin: true },
  { key: 'media', label: '摄像头画面', desc: '给手机摄像头放一张图', admin: true },
  { key: 'cleanup', label: '删备份和回收站', desc: '删除备份、清回收站（删了找不回）', admin: true, danger: true },
  { key: 'models', label: '导入机型', desc: '从网址导入机型包、重新读机型', admin: true },
  { key: 'system', label: '主机和系统', desc: '主机名、正面小屏、断网冻结、自动下沉、在线升级、接入别的服务器', admin: true, danger: true },
  { key: 'ai_admin', label: '管理 API 和钥匙', desc: '开关 AI、外网入口、新建 / 改 / 删钥匙、看 AI 日志——有了它 AI 能改自己的权限', admin: true, danger: true }
]
const ACTION_LABEL: Record<string, string> = Object.fromEntries(ACTIONS.map((a) => [a.key, a.label]))
/** 两个预设：只能操作（看、点、开关机、模拟）/ 能编辑（手机相关的 12 项，不含管理类）。 */
const OP_PRESET: AIActionKind[] = ['view', 'control', 'power', 'sim']
const ALL_ACTIONS: AIActionKind[] = ACTIONS.filter((a) => !a.admin).map((a) => a.key)
const PHONE_ACTS = ACTIONS.filter((a) => !a.admin)
const ADMIN_ACTS = ACTIONS.filter((a) => a.admin)
const sameSet = (a: string[], b: string[]) => a.length === b.length && a.every((x) => b.includes(x))
const presetOf = (acts: string[]): 'op' | 'all' | 'custom' => (sameSet(acts, OP_PRESET) ? 'op' : sameSet(acts, ALL_ACTIONS) ? 'all' : 'custom')

/** 钥匙里存的手机已经删了：下拉里显示「已删除的手机」，别露一串 ID。 */
const withGone = (opts: { value: string; label: string }[], ids?: string[]) =>
  [...opts, ...(ids ?? []).filter((id) => !opts.some((o) => o.value === id)).map((id) => ({ value: id, label: `已删除的手机（${id.slice(0, 6)}）` }))]

const mask = (t: string) => (t.length > 10 ? `${t.slice(0, 6)}${'•'.repeat(16)}${t.slice(-4)}` : '•'.repeat(12))

/** 一把钥匙现在能不能用（没停用、没过期）。 */
function keyUsable(k: AIKey): boolean {
  if (k.disabled) return false
  if (k.expiresAt && new Date(k.expiresAt).getTime() <= Date.now()) return false
  return true
}

/** 钥匙状态标签（永久 / 剩 N 天 / 已过期 / 已停用）。 */
function keyStatus(k: AIKey): { text: string; color: string } {
  if (k.disabled) return { text: '已停用', color: 'default' }
  if (k.expiresAt) {
    const ms = new Date(k.expiresAt).getTime() - Date.now()
    if (ms <= 0) return { text: '已过期', color: 'error' }
    const days = Math.ceil(ms / 86400000)
    return { text: `剩 ${days} 天`, color: days <= 7 ? 'warning' : 'success' }
  }
  return { text: '永久', color: 'success' }
}

const fmtDate = (iso?: string) => (iso ? new Date(iso).toLocaleDateString('zh-CN') : '')
const fmtTime = (iso?: string) => (iso ? new Date(iso).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit' }) : '')

/** 二级菜单当前停在哪：guide / keys / log（全部）/ log:<钥匙ID>。 */
type Sub = string
const LOG_ALL = 'log:'
/** 日志最多拉这么多条（后端上限 3000，含滚动出去的旧日志）。 */
const LOG_N = 3000

export function AIPage() {
  const { message, modal } = App.useApp()
  const ws = useWorkspace()
  // 只列本机的手机 / 分组（本机的 serverId 是 LOCAL，不是空）
  const localPhones = ws.phones.filter((p) => (p.serverId ?? LOCAL) === LOCAL).map((p) => ({ value: p.id, label: p.name }))
  const localGroups = ws.groups.filter((g) => (g.serverId ?? LOCAL) === LOCAL).map((g) => ({ value: g.id, label: g.name }))
  const [info, setInfo] = useState<AIInfo>()
  const [loadErr, setLoadErr] = useState('')
  const [probing, setProbing] = useState(false)
  const [busy, setBusy] = useState('')
  const [mode, setMode] = usePersisted<'lan' | 'public'>('pp.aiMode', 'public')
  const [sub, setSub] = usePersisted<Sub>('pp.aiSub', 'guide')
  const [log, setLog] = useState<AIAction[]>()
  const [logLoading, setLogLoading] = useState(false)
  const [revealed, setRevealed] = useState<Set<string>>(new Set())
  const [editor, setEditor] = useState<{ open: boolean; key?: AIKey }>({ open: false })
  const [client, setClient] = usePersisted<'web' | 'code' | 'json'>('pp.aiClient', 'web') // 「你用哪个 AI」

  // probe=true 要从板子绕外网敲一圈（一两秒）；不检测的那次立刻回，先把页面显示出来。
  // 不检测的结果里没有「通不通」，沿用上一次检测的，免得「畅通」被冲掉。
  const load = useCallback((probe: boolean) => {
    if (probe) setProbing(true)
    return api.ai(probe).then((r) => {
      setInfo((p) => probe || !p || r.tunnel.reachable ? r
        : { ...r, tunnel: { ...r.tunnel, reachable: p.tunnel.reachable, detail: p.tunnel.detail } })
      setLoadErr('')
    })
      .catch((e: Error) => setLoadErr(e.message))
      .finally(() => { if (probe) setProbing(false) })
  }, [])
  const loadLog = useCallback(() => {
    setLogLoading(true)
    return api.aiLog(LOG_N).then(setLog).catch(() => setLog([])).finally(() => setLogLoading(false))
  }, [])
  useEffect(() => { setProbing(true); void load(false); void load(true); void loadLog() }, [load, loadLog])
  // 每次点进「操作日志」都刷新一下，看到的是最新的
  const isLog = sub === 'log' || sub.startsWith(LOG_ALL)
  useEffect(() => { if (isLog) void loadLog() }, [isLog, sub, loadLog])

  const copy = (text: string, what: string) => { copyText(text).then(() => message.success(`已复制${what}`)).catch(() => message.error('复制失败，请手动选中复制')) }
  const toggleReveal = (id: string) => setRevealed((prev) => { const n = new Set(prev); n.has(id) ? n.delete(id) : n.add(id); return n })

  const keys = info?.keys ?? []

  // 日志里出现过的钥匙（用日志自带的 keyId/key：删掉的钥匙也还能看它的历史）
  const logCount = useMemo(() => {
    const m = new Map<string, { name: string; count: number }>()
    for (const a of log ?? []) {
      const id = a.keyId ?? ''
      const g = m.get(id) ?? { name: a.key || '（未知）', count: 0 }
      g.count++
      if (a.key && g.count === 1) g.name = a.key // 日志新的在前：第一条就是最近用的名字
      m.set(id, g)
    }
    return m
  }, [log])
  const deletedKeys = useMemo(() => [...logCount.entries()]
    .filter(([id]) => !keys.some((k) => k.id === id))
    .map(([id, g]) => ({ id, name: g.name, count: g.count })), [logCount, keys])

  if (!info) {
    return (
      <div className="pp-page"><div className="pp-settings pp-ai-wrap">
        <PageHeader title="API" sub="让 AI（比如 Claude）直接帮你操作云手机：看屏幕、点、打字、开 App。" />
        {loadErr ? <div className="pp-set-card pp-ai-empty"><CloseCircleFilled className="pp-ai-bad" /> 读不到 AI 设置：{loadErr}<Button size="small" onClick={() => void load(true)}>重试</Button></div>
          : <div className="pp-set-card pp-ai-empty"><LoadingOutlined /> 正在读取…</div>}
      </div></div>
    )
  }

  // 停在一把已经不存在的钥匙的日志上（比如在别的电脑上删了）：只要日志里还有它就照样能看，否则回到「全部」
  const logKeyId = sub === 'log' ? '' : sub.startsWith(LOG_ALL) ? sub.slice(LOG_ALL.length) : null
  const view: 'guide' | 'keys' | 'log' = logKeyId !== null ? 'log' : sub === 'keys' ? 'keys' : 'guide'

  const total = log?.length ?? 0
  const go = (s: Sub) => setSub(s)

  // 总开关放在页头，三个标签页都看得到
  const setEnabled = (on: boolean) => {
    const goOn = () => {
      setBusy('enabled')
      api.setAIEnabled(on).then(() => { setInfo((p) => p && { ...p, enabled: on }); message.success(on ? 'AI 控制已打开' : 'AI 控制已关闭，所有 AI 都连不上了') })
        .catch((e: Error) => message.error(e.message)).finally(() => setBusy(''))
    }
    if (on) goOn()
    else modal.confirm({ title: '关闭 AI 控制？', content: '关掉后，所有 AI（局域网和外网）都连不上这台板子。钥匙都还在，以后再打开就能接着用。', okText: '关闭', cancelText: '取消', onOk: goOn })
  }

  // 操作日志：按钥匙筛选的一排标签（原来是左侧子菜单）
  const logChips = [
    { id: '', name: '全部', count: total, off: false, deleted: false },
    ...keys.map((k) => ({ id: k.id, name: k.name, count: logCount.get(k.id)?.count ?? 0, off: !keyUsable(k), deleted: false })),
    ...deletedKeys.map((g) => ({ id: g.id, name: g.name, count: g.count, off: true, deleted: true }))
  ]

  let body: ReactNode
  if (view === 'keys') {
    body = <KeysView keys={keys} revealed={revealed} onReveal={toggleReveal} onCopy={copy} onEdit={(k) => setEditor({ open: true, key: k })}
      onNew={() => setEditor({ open: true })} onReload={() => load(false)} onRevealAdd={(id) => setRevealed((p) => new Set(p).add(id))}
      logCount={(id) => logCount.get(id)?.count ?? 0} onOpenLog={(id) => go(LOG_ALL + id)} />
  } else if (view === 'log') {
    const k = keys.find((x) => x.id === logKeyId)
    const delName = deletedKeys.find((g) => g.id === logKeyId)?.name
    body = <>
      <div className="pp-chips pp-ai-logchips">
        {logChips.map((c) => (
          <button key={c.id || 'all'} type="button" title={c.deleted ? `${c.name}（钥匙已删除，记录还在）` : c.name}
            className={`pp-fchip ${(logKeyId ?? '') === c.id ? 'on' : ''} ${c.off ? 'pp-fchip-off' : ''}`} onClick={() => go(LOG_ALL + c.id)}>
            {c.deleted ? `${c.name}（已删）` : c.name}<b>{c.count}</b>
          </button>
        ))}
      </div>
      <LogView keyId={logKeyId ?? ''} keyObj={k} deletedName={delName} log={log} loading={logLoading}
        onReload={() => void loadLog()} onCleared={() => { setLog([]); go(LOG_ALL) }} onEditKey={(kk) => setEditor({ open: true, key: kk })} />
    </>
  } else {
    body = <GuideView info={info} keys={keys} mode={mode} setMode={setMode} probing={probing} busy={busy} setBusy={setBusy}
      setInfo={setInfo} load={load} copy={copy} revealed={revealed} onReveal={toggleReveal} onRevealAdd={(id) => setRevealed((p) => new Set(p).add(id))}
      client={client} setClient={setClient}
      phones={localPhones}
      groups={localGroups} onGoKeys={() => go('keys')}
      modal={modal} message={message} />
  }

  return (
    <div className="pp-page">
      <div className="pp-settings pp-ai-wrap">
        <PageHeader title="API" sub="让 AI（比如 Claude）直接帮你操作云手机：看屏幕、点、打字、开 App。"
          actions={<div className={`pp-ai-master2 ${info.enabled ? 'on' : 'off'}`}>
            <span>{info.enabled ? '允许 AI 控制手机' : 'AI 控制已关闭'}</span>
            <Switch loading={busy === 'enabled'} checked={info.enabled} onChange={setEnabled} />
          </div>} />
        <Tabs activeKey={view} onChange={(k) => go(k === 'log' ? LOG_ALL : k)} items={[
          { key: 'guide', label: '接入说明' },
          { key: 'keys', label: `钥匙管理 ${keys.length}` },
          { key: 'log', label: `操作日志 ${total}` }
        ]} />
        {!info.enabled && <div className="pp-ai-warn pp-ai-offbar">AI 控制已关闭：现在所有 AI 都连不上。右上角打开就能用。</div>}
        {body}
      </div>
      <KeyEditor
        open={editor.open}
        edit={editor.key}
        phones={localPhones}
        onClose={() => setEditor({ open: false })}
        onSaved={() => { setEditor({ open: false }); void load(false) }}
      />
    </div>
  )
}

type Msg = ReturnType<typeof App.useApp>['message']
type Mdl = ReturnType<typeof App.useApp>['modal']

/** 接入说明（2026-12-11 用户定：整体回到之前的两步）：第一步 局域网 / 外网两张卡片 → 第二步 钥匙、手机和权限（就在这里改，马上生效）+ 按 AI 软件分标签照着填。 */
function GuideView({ info, keys, mode, setMode, probing, busy, setBusy, setInfo, load, copy, revealed, onReveal, onRevealAdd, client, setClient, phones, groups, onGoKeys, modal, message }: {
  info: AIInfo; keys: AIKey[]; mode: 'lan' | 'public'; setMode: (m: 'lan' | 'public') => void; probing: boolean; busy: string; setBusy: (b: string) => void
  setInfo: (f: (p?: AIInfo) => AIInfo | undefined) => void; load: (probe: boolean) => Promise<void>; copy: (t: string, w: string) => void
  revealed: Set<string>; onReveal: (id: string) => void; onRevealAdd: (id: string) => void
  client: 'web' | 'code' | 'json'; setClient: (c: 'web' | 'code' | 'json') => void
  phones: { value: string; label: string }[]; groups: { value: string; label: string }[]; onGoKeys: () => void; modal: Mdl; message: Msg
}) {
  const t = info.tunnel
  const hasPublic = t.configured && !!info.publicUrl
  const lanUrl = info.lanUrl || 'http://板子IP:8099/mcp'
  const pubUrl = info.publicUrl || ''
  const useMode: 'lan' | 'public' = hasPublic ? mode : 'lan'
  const url = useMode === 'public' ? pubUrl : lanUrl
  // 第二步的钥匙：还没被 AI 用过的那把；AI 用它连上一次之后，管家给一把新的（用过的留在「钥匙管理」里一直能用）
  const [nextId, setNextId] = useState('')
  const [nextErr, setNextErr] = useState('')
  const shownKey = keys.find((k) => k.id === nextId)
  const needNext = !shownKey || !!shownKey.lastUsed || !keyUsable(shownKey)
  useEffect(() => {
    if (!needNext) return
    api.nextAIKey().then((k) => { setNextErr(''); setNextId(k.id); if (!keys.some((x) => x.id === k.id)) void load(false) })
      .catch((e: Error) => setNextErr(e.message))
  }, [needNext, keys, load])
  // 开着这页时每 10 秒看一眼：AI 刚用上这把，就换成新的
  useEffect(() => { const t = setInterval(() => { if (!document.hidden) void load(false) }, 10000); return () => clearInterval(t) }, [load])
  const currentKey = shownKey

  const setTunnel = (on: boolean) => {
    const goOn = () => {
      setBusy('tunnel')
      api.setAITunnel(on).then((tn) => { setInfo((p) => p && { ...p, tunnel: { ...tn } }); message.success(on ? '外网入口已打开，正在检测…' : '外网入口已关闭'); if (on) setTimeout(() => void load(true), 3000) })
        .catch((e: Error) => message.error(e.message)).finally(() => setBusy(''))
    }
    if (on) goOn()
    else modal.confirm({ title: '关闭外网入口？', content: '关掉后，只有和板子在同一个网络里的电脑能连；Claude 网页版 / 手机 App 就用不了了。板子重启后也保持关闭。', okText: '关闭', cancelText: '取消', onOk: goOn })
  }

  // 外网状态灯
  const pubState: { color: string; text: string; icon: ReactNode } = !t.running
    ? { color: 'default', text: '已关闭', icon: <CloseCircleFilled /> }
    : probing ? { color: 'processing', text: '检测中', icon: <SyncOutlined spin /> }
      : t.reachable === 'ok' ? { color: 'success', text: '畅通', icon: <CheckCircleFilled /> }
        : t.reachable ? { color: 'error', text: '不通', icon: <CloseCircleFilled /> }
          : { color: 'processing', text: '已打开', icon: <CheckCircleFilled /> }

  // 拿当前选中钥匙的口令拼出要填的内容
  const secret = currentKey?.secret ?? ''
  const build = (k: string) => ({
    urlWithToken: `${pubUrl}/${k}`,
    cmd: `claude mcp add --transport http yuncs ${url} --header "Authorization: Bearer ${k}"`,
    json: JSON.stringify({ mcpServers: { yuncs: { type: 'http', url, headers: { Authorization: `Bearer ${k}` } } } }, null, 2)
  })
  const real = build(secret || '<先建一把钥匙>')
  const curRevealed = currentKey ? revealed.has(currentKey.id) : false
  const shown = curRevealed || !secret ? real : build(mask(secret))

  return (
    <div className="pp-ai pp-ai-guide">
      {/* 第一步：连法（2026-12-11 用户定：回到之前的左右两张卡片） */}
      <section className="pp-set-card">
        <div className="pp-set-card-head"><LinkOutlined /><span>第一步：选一种连接方式</span></div>
        <div className="pp-ai-modes">
          <div className={`pp-ai-mode ${useMode === 'lan' ? 'on' : ''}`} onClick={() => setMode('lan')} role="button">
            <div className="pp-ai-mode-top"><HomeOutlined /><b>局域网</b><Tag bordered={false} color="success">随时可用</Tag></div>
            <div className="pp-ai-mode-desc">电脑和板子在<b>同一个网络</b>（家里 / 办公室）时用。速度快，不经过外网。</div>
            <div className="pp-ai-mode-fit">适合：电脑上装的 Claude Code、Cursor 等软件</div>
            <AddrLine url={lanUrl} onCopy={() => copy(lanUrl, '局域网地址')} />
          </div>
          <div className={`pp-ai-mode ${useMode === 'public' ? 'on' : ''} ${hasPublic ? '' : 'disabled'}`} onClick={() => hasPublic && setMode('public')} role="button">
            <div className="pp-ai-mode-top"><GlobalOutlined /><b>外网</b>
              {hasPublic ? <Tag bordered={false} color={pubState.color} icon={pubState.icon}>{pubState.text}</Tag> : <Tag bordered={false}>没配置</Tag>}
            </div>
            <div className="pp-ai-mode-desc"><b>在哪都能用</b>。Claude 网页版、手机 App 只能用这个。</div>
            <div className="pp-ai-mode-fit">经过服务器转一下，比局域网慢一点</div>
            {hasPublic ? <>
              <AddrLine url={pubUrl} onCopy={() => copy(pubUrl, '外网地址')} />
              <div className="pp-ai-mode-ctl" onClick={(e) => e.stopPropagation()}>
                <span>外网入口</span>
                <Switch size="small" loading={busy === 'tunnel'} checked={t.running} onChange={setTunnel} />
                {t.running && <Button size="small" type="link" icon={<ReloadOutlined />} loading={probing} onClick={() => void load(true)}>检测通不通</Button>}
              </div>
              {t.running && t.reachable && t.reachable !== 'ok' && <div className="pp-ai-warn">{t.detail || '外网连不上'}。等一分钟再点「检测通不通」；一直不通就把外网入口关了再开。</div>}
            </> : <div className="pp-ai-warn pp-muted">这台板子没配外网入口（要先在服务器上做一次准备，见使用说明「AI 控制」一节）。</div>}
          </div>
        </div>
      </section>

      {/* 第二步：钥匙、手机和权限（直接在这里改）+ 填到 AI 里 */}
      <section className="pp-set-card">
        <div className="pp-set-card-head"><RobotOutlined /><span>第二步：填到 AI 里（照着做就行）</span></div>
        <div className="pp-ai-sub pp-muted">这把钥匙只能用下面选的手机和权限，改了<b>马上生效</b>，不用重新复制。AI 用它连上一次之后，这里会自动换一把新的（每个连接一把，日志里分得清）；用过的钥匙留在「钥匙管理」里，一直能用。</div>
        {nextErr ? <div className="pp-ai-warn">{nextErr}</div>
          : !currentKey ? <div className="pp-muted pp-small">正在准备钥匙…</div>
            : <KeyInline k={currentKey} phones={phones} groups={groups} revealed={curRevealed} onReveal={() => onReveal(currentKey.id)}
              onCopy={() => copy(currentKey.secret, '钥匙')} onRevealAdd={onRevealAdd} onGoKeys={onGoKeys} onChanged={() => load(false)} />}
        {currentKey && <>
          <div className="pp-ai-sub pp-muted" style={{ marginTop: 18 }}>下面已经按你选的「{useMode === 'public' ? '外网' : '局域网'}」和「{currentKey.name}」填好了，点「复制」就是完整的（屏幕上藏着口令）。</div>
          <Tabs size="small" activeKey={client} onChange={(k) => setClient(k as 'web' | 'code' | 'json')} items={[
            {
              key: 'web', label: 'Claude 网页版 / 桌面版 / 手机 App',
              children: hasPublic ? (
                <ol className="pp-ai-steps">
                  <li>打开 Claude，点左下角头像 →「设置」→「连接器」（Connectors）</li>
                  <li>点「添加自定义连接器」（Add custom connector）</li>
                  <li>名字随便填，比如「云测机」；地址填下面这一行：<Snippet text={shown.urlWithToken} onCopy={() => copy(real.urlWithToken, '连接器地址')} />
                    <div className="pp-ai-note">这一行里已经带着钥匙，所以<b>别发给别人</b>。Claude 网页版在云端，只能走外网，选「局域网」也用这个地址。</div></li>
                  <li>保存，然后在对话框下方的工具里打开「云测机」，就能说「帮我看看有哪些手机」试试</li>
                </ol>
              ) : <div className="pp-ai-warn">Claude 网页版 / App 在云端，连不到你家局域网，要先配好外网入口才能用。</div>
            },
            {
              key: 'code', label: 'Claude Code（命令行）',
              children: (
                <ol className="pp-ai-steps">
                  <li>在装了 Claude Code 的电脑上，打开终端（Windows 是 PowerShell）</li>
                  <li>粘贴这一行，回车：<Snippet text={shown.cmd} onCopy={() => copy(real.cmd, '命令')} /></li>
                  <li>运行 <span className="pp-mono">claude</span>，输入 <span className="pp-mono">/mcp</span> 能看到 yuncs 显示已连接，就好了</li>
                </ol>
              )
            },
            {
              key: 'json', label: '其它软件（Cursor 等）',
              children: (
                <ol className="pp-ai-steps">
                  <li>在软件里找到 MCP 设置（一般叫「MCP Servers」，是一个 JSON 配置文件）</li>
                  <li>把下面这段放进去（已经有别的就只把 yuncs 那一段加进 mcpServers 里）：<Snippet text={shown.json} block onCopy={() => copy(real.json, '配置')} /></li>
                  <li>保存后重启这个软件</li>
                </ol>
              )
            }
          ]} />
        </>}
      </section>
    </div>
  )
}

/** 接入说明第二步：一把钥匙的口令、能用哪些手机、能做什么、能用多久——改了马上存。 */
function KeyInline({ k, phones, groups, revealed, onReveal, onCopy, onRevealAdd, onGoKeys, onChanged }: {
  k: AIKey; phones: { value: string; label: string }[]; groups: { value: string; label: string }[]; revealed: boolean
  onReveal: () => void; onCopy: () => void; onRevealAdd: (id: string) => void
  onGoKeys: () => void; onChanged: () => Promise<void>
}) {
  const { message, modal } = App.useApp()
  const [saving, setSaving] = useState('')
  const allPhones = !k.phones?.length && !k.groups?.length
  const [permOpen, setPermOpen] = useState(false)
  // 「指定手机」刚点上还没挑手机时，先只在页面上显示，挑了第一台再存
  const [pickSome, setPickSome] = useState(false)
  useEffect(() => { setPickSome(false) }, [k.id])
  const some = !allPhones || pickSome

  const save = (what: string, req: AIKeyInput) => {
    setSaving(what)
    return api.updateAIKey(k.id, req).then(() => onChanged())
      .catch((e: Error) => message.error(e.message)).finally(() => setSaving(''))
  }
  const rotate = () => modal.confirm({
    title: `给「${k.name}」换一个新口令？`,
    content: '旧口令马上失效，已经用它接好的 AI 要把第三步的内容重新复制一遍。名字、权限、有效期都不变。',
    okText: '换新口令', cancelText: '取消',
    onOk: () => api.rotateAIKey(k.id).then(() => { onRevealAdd(k.id); message.success('新口令已生成'); return onChanged() }).catch((e: Error) => message.error(e.message))
  })
  const [nameDraft, setNameDraft] = useState(k.name)
  useEffect(() => { setNameDraft(k.name) }, [k.id, k.name])
  const saveName = () => {
    const n = nameDraft.trim()
    if (!n) { setNameDraft(k.name); return }
    if (n !== k.name) void save('name', { name: n })
  }
  const st = keyStatus(k)
  const expiryValue = k.expiresAt ? 'cur' : 'never'

  return (
    <div className="pp-ai-keyform">
      <div className="pp-ai-row">
        <label>钥匙</label>
        <div className="pp-ai-row-main">
          <div className="pp-ai-keyline">
            <Input value={nameDraft} maxLength={40} style={{ width: 220 }} placeholder="给这把钥匙起个名字" disabled={saving === 'name'}
              onChange={(e) => setNameDraft(e.target.value)} onBlur={saveName} onPressEnter={(e) => e.currentTarget.blur()}
              prefix={<EditOutlined className="pp-muted" />} />
            <Tag bordered={false} color={st.color}>{st.text}</Tag>
            <span className="pp-muted pp-small">名字随便改，比如「给 Claude 网页版」；日志里按名字分</span>
          </div>
          <div className="pp-ai-keyline">
            <span className="pp-ai-secret pp-mono">{revealed ? k.secret : mask(k.secret)}</span>
            <Tooltip title={revealed ? '隐藏' : '显示'}><Button icon={revealed ? <EyeInvisibleOutlined /> : <EyeOutlined />} onClick={onReveal} /></Tooltip>
            <Button icon={<CopyOutlined />} onClick={onCopy}>复制</Button>
            <Tooltip title="旧口令马上失效"><Button icon={<SyncOutlined />} onClick={rotate}>换新口令</Button></Tooltip>
          </div>
        </div>
      </div>

      <div className="pp-ai-row">
        <label>能用的手机</label>
        <div className="pp-ai-row-main">
          <Radio.Group value={some ? 'some' : 'all'} onChange={(e) => {
            if (e.target.value === 'all') { setPickSome(false); void save('phones', { phones: [], groups: [] }) } else setPickSome(true)
          }}>
            <Radio value="all">全部手机<span className="pp-muted pp-small">（以后新建的也算）</span></Radio>
            <Radio value="some">选手机或分组</Radio>
          </Radio.Group>
          {some && <>
            <Select mode="multiple" allowClear showSearch optionFilterProp="label" placeholder="手机" style={{ width: '100%', maxWidth: 420 }}
              loading={saving === 'phones'} value={k.phones ?? []} options={withGone(phones, k.phones)}
              onChange={(ids: string[]) => { if (ids.length || k.groups?.length) void save('phones', { phones: ids }); else message.info('手机和分组至少选一个；不想限制就选「全部手机」') }} />
            <Select mode="multiple" allowClear showSearch optionFilterProp="label" placeholder="分组（分组里以后新加的手机也算）" style={{ width: '100%', maxWidth: 420 }}
              loading={saving === 'groups'} value={k.groups ?? []} options={groups} notFoundContent="还没有分组"
              onChange={(ids: string[]) => { if (ids.length || k.phones?.length) void save('groups', { groups: ids }); else message.info('手机和分组至少选一个；不想限制就选「全部手机」') }} />
          </>}
        </div>
      </div>

      <div className="pp-ai-row">
        <label>权限</label>
        <div className="pp-ai-row-main">
          <Radio.Group value={presetOf(k.actions)} disabled={saving === 'actions'} onChange={(e) => {
            if (e.target.value === 'op') void save('actions', { actions: OP_PRESET })
            else if (e.target.value === 'all') void save('actions', { actions: ALL_ACTIONS })
          }}>
            <Radio value="op">只能操作<span className="pp-muted pp-small">（看、点、开关机、模拟；新建、删除、改信息、换代理都会被拒）</span></Radio>
            <Radio value="all">能编辑<span className="pp-muted pp-small">（手机相关的都能做，<span className="pp-perm-danger-txt">含删除、重置</span>；管理类不含）</span></Radio>
            {presetOf(k.actions) === 'custom' && <Radio value="custom">自定义</Radio>}
          </Radio.Group>
          <div className={`pp-ai-permbox ${permOpen ? 'open' : ''}`}>
            <button type="button" className="pp-ai-permbox-head" onClick={() => setPermOpen(!permOpen)}>
              <RightOutlined className="pp-ai-permbox-caret" />细分权限<span className="pp-muted">（已选 {k.actions.length} / {ACTIONS.length} 项）</span>
            </button>
            {permOpen && <div className="pp-ai-perms">
              {[PHONE_ACTS, ADMIN_ACTS].map((list, gi) => (
                <Fragment key={gi}>
                  {gi === 1 && <div className="pp-ai-perms-sec">管理类<span className="pp-muted pp-small">（默认不给，要用时再勾；AI 那边已经接好，勾上马上能用）</span></div>}
                  {list.map((a) => {
                    const on = k.actions.includes(a.key)
                    return (
                      <Checkbox key={a.key} className={a.danger ? `pp-perm-danger ${on ? 'on' : ''}` : undefined} checked={on} disabled={saving === 'actions'} onChange={(e) => {
                        const next = e.target.checked ? [...k.actions, a.key] : k.actions.filter((x) => x !== a.key)
                        if (!next.length) { message.info('至少留一种'); return }
                        void save('actions', { actions: ACTIONS.map((x) => x.key).filter((x) => next.includes(x)) })
                      }}><b>{a.label}</b>{a.danger && <span className="pp-perm-danger-tag">危险</span>}<span className="pp-muted pp-small">（{a.desc}）</span></Checkbox>
                    )
                  })}
                </Fragment>
              ))}
            </div>}
          </div>
        </div>
      </div>

      <div className="pp-ai-row">
        <label>能用多久</label>
        <div className="pp-ai-row-main pp-ai-keyline">
          <Select value={expiryValue} style={{ width: 200 }} loading={saving === 'expiry'}
            onChange={(v: string) => { if (v !== 'cur') void save('expiry', { days: v === 'never' ? 0 : Number(v) }) }}
            options={[
              ...(k.expiresAt ? [{ value: 'cur', label: `到 ${fmtDate(k.expiresAt)}（${st.text}）` }] : []),
              { value: 'never', label: '永久' },
              { value: '1', label: '从今天起 1 天' },
              { value: '7', label: '从今天起 7 天' },
              { value: '30', label: '从今天起 30 天' },
              { value: '90', label: '从今天起 90 天' }
            ]} />
          <Switch checked={!k.disabled} loading={saving === 'disabled'} onChange={(on) => void save('disabled', { disabled: !on })} />
          <span className="pp-muted pp-small">{k.disabled ? '已停用' : '启用中'}</span>
        </div>
      </div>

      <div className="pp-ai-row">
        <label />
        <div className="pp-ai-row-main"><Button type="link" size="small" style={{ padding: 0 }} onClick={onGoKeys}>管理钥匙（改名、删除、看每把的操作日志）</Button></div>
      </div>
    </div>
  )
}

/** 钥匙管理：新建（起名字）、改名 / 改权限 / 改有效期、换口令、停用、删除；每把能直接跳到它的操作日志。 */
function KeysView({ keys, revealed, onReveal, onCopy, onEdit, onNew, onReload, onRevealAdd, logCount, onOpenLog }: {
  keys: AIKey[]; revealed: Set<string>; onReveal: (id: string) => void; onCopy: (t: string, w: string) => void
  onEdit: (k: AIKey) => void; onNew: () => void; onReload: () => Promise<void>; onRevealAdd: (id: string) => void
  logCount: (id: string) => number; onOpenLog: (id: string) => void
}) {
  const { message, modal } = App.useApp()
  const rotateKey = (k: AIKey) => modal.confirm({
    title: `给「${k.name}」换一个新口令？`,
    content: '这把钥匙的旧口令马上失效，已经用它接好的 AI 要把新口令重新填一遍（在「接入说明」里选中这把钥匙重新复制即可）。备注名、权限、有效期都不变。',
    okText: '换新口令', cancelText: '取消',
    onOk: () => api.rotateAIKey(k.id).then(() => { onRevealAdd(k.id); message.success('新口令已生成'); return onReload() }).catch((e: Error) => message.error(e.message))
  })
  const toggleDisabled = (k: AIKey) => {
    const on = !k.disabled
    api.updateAIKey(k.id, { disabled: on }).then(() => { message.success(on ? `已停用「${k.name}」` : `已启用「${k.name}」`); return onReload() }).catch((e: Error) => message.error(e.message))
  }
  const deleteKey = (k: AIKey) => modal.confirm({
    title: `删除「${k.name}」？`, content: '删掉后这把钥匙马上失效、无法恢复，用它接好的 AI 会断开。它的历史操作记录还在「操作日志」里，名字后面标「已删」。',
    okText: '删除', okButtonProps: { danger: true }, cancelText: '取消',
    onOk: () => api.deleteAIKey(k.id).then(() => { message.success('已删除'); return onReload() }).catch((e: Error) => message.error(e.message))
  })
  const phoneScopeText = (k: AIKey) => (!k.phones?.length && !k.groups?.length ? '所有手机' : [k.phones?.length ? `${k.phones.length} 台手机` : '', k.groups?.length ? `${k.groups.length} 个分组` : ''].filter(Boolean).join(' + '))

  return (
    <div className="pp-ai">
      <div className="pp-ai-bar">
        <span className="pp-muted">钥匙是给 AI 的通行证。每把可以单独设名字、能操作哪些手机、能做哪些动作、能用多久；给不同的 AI / 不同的人发不同的钥匙，在「操作日志」里就能分开看。</span>
        <Button type="primary" icon={<PlusOutlined />} onClick={onNew}>添加钥匙</Button>
      </div>
      <section className="pp-set-card">
        <div className="pp-set-card-head pp-ai-loghead"><KeyOutlined /><span>全部钥匙（{keys.length}）</span></div>
        <div className="pp-ai-sub pp-muted"><b>别把钥匙发给不该给的人</b>，不想用了就停用或删掉。</div>
        {keys.length === 0 ? (
          <div className="pp-ai-keys-empty"><Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有钥匙，点右上角「添加钥匙」建一把" /></div>
        ) : (
          <div className="pp-ai-keys">
            {keys.map((k) => {
              const st = keyStatus(k)
              const rev = revealed.has(k.id)
              const off = !keyUsable(k)
              const n = logCount(k.id)
              return (
                <div key={k.id} className={`pp-ai-key ${off ? 'off' : ''}`}>
                  <div className="pp-ai-key-top">
                    <span className="pp-ai-key-name"><KeyOutlined /> {k.name}</span>
                    <Tag bordered={false} color={st.color}>{st.text}</Tag>
                    <span className="pp-ai-key-perm pp-muted">
                      {phoneScopeText(k)} · {presetOf(k.actions) === 'op' ? '只能操作' : presetOf(k.actions) === 'all' ? '能编辑' : k.actions.map((a) => ACTION_LABEL[a] ?? a).join('/')}
                      {k.expiresAt && !k.disabled && <> · 到期 {fmtDate(k.expiresAt)}</>}
                      {k.createdAt && <> · 建于 {fmtDate(k.createdAt)}</>}
                      {k.lastUsed && <> · 最近用 {fmtTime(k.lastUsed)}</>}
                    </span>
                    <Button className="pp-ai-key-loglink" size="small" type="link" icon={<FileSearchOutlined />} onClick={() => onOpenLog(k.id)}>操作日志（{n}）</Button>
                  </div>
                  <div className="pp-ai-key-bot">
                    <span className="pp-mono pp-ai-key-secret">{rev ? k.secret : mask(k.secret)}</span>
                    <Tooltip title={rev ? '隐藏' : '显示'}><Button size="small" icon={rev ? <EyeInvisibleOutlined /> : <EyeOutlined />} onClick={() => onReveal(k.id)} /></Tooltip>
                    <Button size="small" icon={<CopyOutlined />} onClick={() => onCopy(k.secret, '钥匙')}>复制</Button>
                    <span className="pp-ai-key-acts">
                      <Tooltip title="改名 / 改权限 / 改有效期"><Button size="small" icon={<EditOutlined />} onClick={() => onEdit(k)}>修改</Button></Tooltip>
                      <Tooltip title="单独换一个新口令（旧的失效）"><Button size="small" icon={<SyncOutlined />} onClick={() => rotateKey(k)} /></Tooltip>
                      <Tooltip title={k.disabled ? '重新启用' : '暂停这把钥匙'}><Button size="small" icon={k.disabled ? <CheckCircleFilled /> : <StopOutlined />} onClick={() => toggleDisabled(k)} /></Tooltip>
                      <Tooltip title="删除"><Button size="small" danger icon={<DeleteOutlined />} onClick={() => deleteKey(k)} /></Tooltip>
                    </span>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </section>
    </div>
  )
}

/** 操作日志：全部，或某一把钥匙（含已删除的钥匙）做过的操作；可按手机、只看失败筛选。 */
function LogView({ keyId, keyObj, deletedName, log, loading, onReload, onCleared, onEditKey }: {
  keyId: string; keyObj?: AIKey; deletedName?: string; log?: AIAction[]; loading: boolean
  onReload: () => void; onCleared: () => void; onEditKey: (k: AIKey) => void
}) {
  const { message, modal } = App.useApp()
  const ws = useWorkspace()
  const [phone, setPhone] = useState('')
  const [onlyFail, setOnlyFail] = useState(false)
  useEffect(() => { setPhone(''); setOnlyFail(false) }, [keyId])

  const phoneName = (id: unknown) => (typeof id === 'string' ? ws.phones.find((p) => p.id === id || p.name === id)?.name ?? id : '')
  const describe = (a: AIAction) => {
    const g = a.args ?? {}
    const parts: string[] = []
    if (a.tool === 'launch_app' && g.package) parts.push(String(g.package))
    if (a.tool === 'type_text' && g.text) parts.push(`「${String(g.text)}」`)
    if (a.tool === 'press_key' && g.key) parts.push(KEY_NAMES[String(g.key)] ?? String(g.key))
    if ((a.tool === 'tap' || a.tool === 'long_press') && g.x !== undefined) parts.push(`(${String(g.x)}, ${String(g.y)})`)
    if (a.tool === 'wait' && g.seconds !== undefined) parts.push(`${String(g.seconds)} 秒`)
    return parts.join(' ')
  }

  const mine = useMemo(() => (log ?? []).filter((a) => !keyId || (a.keyId ?? '') === keyId), [log, keyId])
  const phonesInLog = useMemo(() => {
    const s = new Set<string>()
    for (const a of mine) { const p = a.args?.phone; if (typeof p === 'string' && p) s.add(p) }
    return [...s]
  }, [mine])
  const shown = mine.filter((a) => (!onlyFail || !a.ok) && (!phone || a.args?.phone === phone))
  const fails = mine.filter((a) => !a.ok).length

  const clearLog = () => modal.confirm({
    title: '清空全部 AI 操作记录？', content: '清空后无法恢复（所有钥匙的记录都会清掉）。', okText: '清空', okButtonProps: { danger: true }, cancelText: '取消',
    onOk: () => api.clearAILog().then(() => { onCleared(); message.success('已清空') }).catch((e: Error) => { message.error(e.message) })
  })

  const title = !keyId ? '全部钥匙' : (keyObj?.name ?? deletedName ?? '（未知钥匙）')
  const st = keyObj ? keyStatus(keyObj) : undefined
  const sub = !keyId ? '所有钥匙做过的操作，新的在前。点上面某把钥匙只看它的。'
    : keyObj ? `这把钥匙做过的操作，新的在前。${keyObj.lastUsed ? `最近一次用：${fmtTime(keyObj.lastUsed)}。` : ''}`
      : '这把钥匙已经删了，下面是它以前的操作记录。'

  return (
    <div className="pp-ai">
      <div className="pp-ai-bar">
        <span><b>{title}</b>{st && <Tag bordered={false} color={st.color} className="pp-ai-title-tag">{st.text}</Tag>}<span className="pp-muted pp-ai-bar-sub">{sub}</span></span>
        {keyObj && <Button icon={<EditOutlined />} onClick={() => onEditKey(keyObj)}>修改这把钥匙</Button>}
      </div>
      <section className="pp-set-card">
        <div className="pp-set-card-head pp-ai-loghead"><UnorderedListOutlined />
          <span>共 {mine.length} 条{fails > 0 && <span className="pp-ai-bad">（失败 {fails}）</span>}</span>
          <span className="pp-ai-loghead-btns">
            <Button size="small" type="text" icon={<ReloadOutlined />} loading={loading} onClick={onReload}>刷新</Button>
            {!keyId && <Button size="small" type="text" danger icon={<DeleteOutlined />} disabled={!log?.length} onClick={clearLog}>清空</Button>}
          </span>
        </div>
        {mine.length > 0 && (
          <div className="pp-ai-logfilter">
            <Select size="small" style={{ minWidth: 160 }} value={phone} onChange={setPhone}
              options={[{ value: '', label: '所有手机' }, ...phonesInLog.map((p) => ({ value: p, label: phoneName(p) }))]} />
            <Checkbox checked={onlyFail} onChange={(e) => setOnlyFail(e.target.checked)}>只看失败的</Checkbox>
            {(phone || onlyFail) && <span className="pp-muted">筛出 {shown.length} 条</span>}
          </div>
        )}
        {!log ? <div className="pp-ai-empty"><LoadingOutlined /></div>
          : !mine.length ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={keyId ? '这把钥匙还没操作过' : 'AI 还没操作过'} />
            : !shown.length ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有符合筛选的记录" />
              : (
                <div className={`pp-ai-log ${keyId ? 'one-key' : ''}`}>
                  {shown.map((a, i) => (
                    <div key={i} className="pp-ai-log-row">
                      <span className="pp-ai-log-time pp-muted">{fmtTime(a.time)}</span>
                      {a.ok ? <CheckCircleFilled className="pp-ai-good" /> : <CloseCircleFilled className="pp-ai-bad" />}
                      {!keyId && <span className="pp-ai-log-key"><Tag bordered={false}>{a.key || '（未知）'}</Tag></span>}
                      <span className="pp-ai-log-phone">{phoneName(a.args?.phone)}</span>
                      <span className="pp-ai-log-what"><b>{TOOL_NAMES[a.tool] ?? a.tool}</b> {describe(a)}{!a.ok && a.error && <span className="pp-ai-bad"> —— {a.error}</span>}</span>
                      <Tooltip title="从哪个网络地址来的"><span className="pp-ai-log-ip pp-muted pp-mono">{a.ip}</span></Tooltip>
                    </div>
                  ))}
                </div>
              )}
      </section>
    </div>
  )
}


/** 新建 / 修改钥匙的弹窗。 */
function KeyEditor({ open, edit, phones, onClose, onSaved }: {
  open: boolean; edit?: AIKey; phones: { value: string; label: string }[]; onClose: () => void; onSaved: () => void
}) {
  const { message } = App.useApp()
  const [name, setName] = useState('')
  const [scope, setScope] = useState<'all' | 'some'>('all')
  const [pickPhones, setPickPhones] = useState<string[]>([])
  const [actions, setActions] = useState<AIActionKind[]>(OP_PRESET)
  const [expiry, setExpiry] = useState<'never' | 'days' | 'date'>('never')
  const [days, setDays] = useState<number>(30)
  const [date, setDate] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (!open) return
    if (edit) {
      setName(edit.name)
      setScope(edit.phones?.length || edit.groups?.length ? 'some' : 'all')
      setPickPhones(edit.phones ?? [])
      setActions(edit.actions?.length ? edit.actions : ['view'])
      if (edit.expiresAt) { setExpiry('date'); setDate(new Date(edit.expiresAt).toISOString().slice(0, 10)) }
      else { setExpiry('never'); setDate('') }
      setDays(30)
    } else {
      setName(''); setScope('all'); setPickPhones([]); setActions(OP_PRESET); setExpiry('never'); setDays(30); setDate('')
    }
  }, [open, edit])

  const save = () => {
    if (actions.length === 0) { message.error('至少选一种权限'); return }
    if (scope === 'some' && pickPhones.length === 0 && !edit?.groups?.length) { message.error('选了「指定手机」就至少挑一台，或改成「所有手机」'); return }
    if (expiry === 'date' && !date) { message.error('选一个到期日期'); return }
    const req: AIKeyInput = {
      ...(name.trim() ? { name: name.trim() } : {}),
      phones: scope === 'all' ? [] : pickPhones,
      ...(scope === 'all' ? { groups: [] } : {}),
      actions
    }
    if (expiry === 'never') req.days = 0
    else if (expiry === 'days') req.days = days
    else req.expiresAt = date
    setSaving(true)
    const p = edit ? api.updateAIKey(edit.id, req) : api.createAIKey(req)
    p.then(() => { message.success(edit ? '已保存' : '钥匙已建好'); onSaved() })
      .catch((e: Error) => message.error(e.message))
      .finally(() => setSaving(false))
  }

  return (
    <Modal open={open} title={edit ? `修改「${edit.name}」` : '添加钥匙'} okText={edit ? '保存' : '建好'} cancelText="取消"
      confirmLoading={saving} onOk={save} onCancel={onClose} destroyOnHidden>
      <div className="pp-ai-form">
        <div className="pp-ai-field">
          <label>备注名</label>
          <Input value={name} maxLength={40} placeholder="不填就按序号叫「钥匙 N」；也可以起个好认的，比如 给Claude用的" onChange={(e) => setName(e.target.value)} onPressEnter={save} />
          <div className="pp-ai-field-hint pp-muted">操作记录就按这个名字分组显示。</div>
        </div>

        <div className="pp-ai-field">
          <label>能操作哪些手机</label>
          <Radio.Group value={scope} onChange={(e) => setScope(e.target.value)}>
            <Radio value="all">所有手机</Radio>
            <Radio value="some">只指定几台</Radio>
          </Radio.Group>
          {scope === 'some' && (
            <Select mode="multiple" style={{ width: '100%', marginTop: 8 }} placeholder="挑能操作的手机" value={pickPhones} onChange={setPickPhones}
              options={withGone(phones, pickPhones)} optionFilterProp="label" showSearch
              notFoundContent="还没有手机" />
          )}
        </div>

        <div className="pp-ai-field">
          <label>能做哪些动作</label>
          <Checkbox.Group value={actions} onChange={(v) => setActions(v as AIActionKind[])}>
            <div className="pp-ai-checks">
              {PHONE_ACTS.map((a) => (
                <Checkbox key={a.key} value={a.key} className={a.danger ? `pp-perm-danger ${actions.includes(a.key) ? 'on' : ''}` : undefined}>
                  <b>{a.label}</b>{a.danger && <span className="pp-perm-danger-tag">危险</span>}<span className="pp-muted"> —— {a.desc}</span>
                </Checkbox>
              ))}
              <div className="pp-ai-perms-sec">管理类<span className="pp-muted pp-small">（默认不给）</span></div>
              {ADMIN_ACTS.map((a) => (
                <Checkbox key={a.key} value={a.key} className={a.danger ? `pp-perm-danger ${actions.includes(a.key) ? 'on' : ''}` : undefined}>
                  <b>{a.label}</b>{a.danger && <span className="pp-perm-danger-tag">危险</span>}<span className="pp-muted"> —— {a.desc}</span>
                </Checkbox>
              ))}
            </div>
          </Checkbox.Group>
          <Space size={4} style={{ marginTop: 6 }}><Button size="small" onClick={() => setActions(OP_PRESET)}>只能操作</Button><Button size="small" onClick={() => setActions(ALL_ACTIONS)}>能编辑（手机相关）</Button></Space>
          <div className="pp-ai-field-hint pp-muted">管理类默认不给；勾了「管理 API 和钥匙」的钥匙能改自己的权限，慎给。</div>
        </div>

        <div className="pp-ai-field">
          <label>用多久（有效期）</label>
          <Radio.Group value={expiry} onChange={(e) => setExpiry(e.target.value)}>
            <Radio value="never">永久</Radio>
            <Radio value="days">固定天数</Radio>
            <Radio value="date">自选到期日</Radio>
          </Radio.Group>
          {expiry === 'days' && (
            <div className="pp-ai-exp"><InputNumber min={1} max={3650} value={days} onChange={(v) => setDays(v ?? 1)} /> 天后自动停用（停了还能续期）</div>
          )}
          {expiry === 'date' && (
            <div className="pp-ai-exp"><input type="date" className="pp-ai-date" value={date} min={new Date().toISOString().slice(0, 10)} onChange={(e) => setDate(e.target.value)} /> 这天之后自动停用</div>
          )}
          <div className="pp-ai-field-hint pp-muted">到期只是停用，钥匙还在，随时可以在这里改成永久或续几天。</div>
        </div>
      </div>
    </Modal>
  )
}

function AddrLine({ url, onCopy }: { url: string; onCopy: () => void }) {
  return (
    <div className="pp-ai-addr" onClick={(e) => e.stopPropagation()}>
      <span className="pp-mono">{url}</span>
      <Button size="small" icon={<CopyOutlined />} onClick={onCopy}>复制</Button>
    </div>
  )
}

function Snippet({ text, onCopy, block }: { text: string; onCopy: () => void; block?: boolean }) {
  return (
    <div className={`pp-ai-snippet ${block ? 'block' : ''}`}>
      <pre className="pp-mono" style={{ userSelect: 'none' }}>{text}</pre>
      <Button size="small" type="primary" icon={<CopyOutlined />} onClick={onCopy}>复制</Button>
    </div>
  )
}
