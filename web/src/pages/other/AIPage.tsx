import {
  CheckCircleFilled, CloseCircleFilled, CopyOutlined, DeleteOutlined, EditOutlined, EyeInvisibleOutlined, EyeOutlined,
  FileSearchOutlined, GlobalOutlined, HomeOutlined, KeyOutlined, LoadingOutlined, PlusOutlined, ReloadOutlined, RobotOutlined, StopOutlined,
  SyncOutlined, UnorderedListOutlined, LinkOutlined, ReadOutlined
} from '@ant-design/icons'
import { App, Button, Checkbox, Empty, Input, InputNumber, Menu, Modal, Radio, Select, Switch, Tabs, Tag, Tooltip, type MenuProps } from 'antd'
import { PageHeader } from '@/components/bits'
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api, type AIAction, type AIActionKind, type AIInfo, type AIKey, type AIKeyInput } from '@/data/api'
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

const TOOL_NAMES: Record<string, string> = {
  list_phones: '看手机列表', phone_start: '开机', phone_stop: '关机', screenshot: '截图',
  ui_elements: '读屏幕上的文字和按钮', tap: '点了一下', long_press: '长按', swipe: '滑动',
  type_text: '打字', press_key: '按键', list_apps: '看应用列表', launch_app: '打开应用', wait: '等待'
}
const KEY_NAMES: Record<string, string> = { back: '返回', home: '回桌面', recents: '最近任务', volume_up: '音量+', volume_down: '音量-', enter: '回车', delete: '删除', power: '电源' }

/** 三类动作权限（和后端 view/control/power 对应）。 */
const ACTIONS: { key: AIActionKind; label: string; desc: string }[] = [
  { key: 'view', label: '查看', desc: '看屏幕、读屏幕上的文字按钮、看应用列表' },
  { key: 'control', label: '控制', desc: '点、滑、打字、按键、打开应用' },
  { key: 'power', label: '开关机', desc: '开机 / 关机' }
]
const ACTION_LABEL: Record<string, string> = { view: '查看', control: '控制', power: '开关机' }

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
  const [pickId, setPickId] = useState('') // 「填到 AI 里」选哪把钥匙

  const load = useCallback((probe: boolean) => {
    if (probe) setProbing(true)
    return api.ai(probe).then((r) => { setInfo(r); setLoadErr('') })
      .catch((e: Error) => setLoadErr(e.message))
      .finally(() => setProbing(false))
  }, [])
  const loadLog = useCallback(() => {
    setLogLoading(true)
    return api.aiLog(LOG_N).then(setLog).catch(() => setLog([])).finally(() => setLogLoading(false))
  }, [])
  useEffect(() => { void load(true); void loadLog() }, [load, loadLog])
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
      <div className="pp-settings">
        <PageHeader title="API 接入" sub="让 AI（比如 Claude）直接帮你操作云手机：看屏幕、点、打字、开 App。" />
        {loadErr ? <div className="pp-set-card pp-ai-empty"><CloseCircleFilled className="pp-ai-bad" /> 读不到 AI 设置：{loadErr}<Button size="small" onClick={() => void load(true)}>重试</Button></div>
          : <div className="pp-set-card pp-ai-empty"><LoadingOutlined /> 正在读取…</div>}
      </div>
    )
  }

  // 停在一把已经不存在的钥匙的日志上（比如在别的电脑上删了）：只要日志里还有它就照样能看，否则回到「全部」
  const logKeyId = sub === 'log' ? '' : sub.startsWith(LOG_ALL) ? sub.slice(LOG_ALL.length) : null
  const view: 'guide' | 'keys' | 'log' = logKeyId !== null ? 'log' : sub === 'keys' ? 'keys' : 'guide'

  const total = log?.length ?? 0
  const countLabel = (n: number) => <span className="pp-ai-nav-count">{n}</span>
  const menuItems: MenuProps['items'] = [
    { key: 'guide', icon: <ReadOutlined />, label: '接入说明' },
    { key: 'keys', icon: <KeyOutlined />, label: <span className="pp-ai-nav-label">钥匙管理{countLabel(keys.length)}</span> },
    {
      key: 'log', icon: <UnorderedListOutlined />, label: '操作日志',
      children: [
        { key: LOG_ALL, label: <span className="pp-ai-nav-label">全部{countLabel(total)}</span> },
        ...keys.map((k) => ({
          key: LOG_ALL + k.id,
          label: <span className={`pp-ai-nav-label ${keyUsable(k) ? '' : 'off'}`} title={k.name}><span className="pp-ai-nav-name">{k.name}</span>{countLabel(logCount.get(k.id)?.count ?? 0)}</span>
        })),
        ...deletedKeys.map((g) => ({
          key: LOG_ALL + g.id,
          label: <span className="pp-ai-nav-label off" title={`${g.name}（钥匙已删除，记录还在）`}><span className="pp-ai-nav-name">{g.name}（已删）</span>{countLabel(g.count)}</span>
        }))
      ]
    }
  ]
  const selected = view === 'log' ? LOG_ALL + (logKeyId ?? '') : view

  const go = (s: Sub) => setSub(s)

  let body: ReactNode
  if (view === 'keys') {
    body = <KeysView keys={keys} revealed={revealed} onReveal={toggleReveal} onCopy={copy} onEdit={(k) => setEditor({ open: true, key: k })}
      onNew={() => setEditor({ open: true })} onReload={() => load(false)} onRevealAdd={(id) => setRevealed((p) => new Set(p).add(id))}
      logCount={(id) => logCount.get(id)?.count ?? 0} onOpenLog={(id) => go(LOG_ALL + id)} />
  } else if (view === 'log') {
    const k = keys.find((x) => x.id === logKeyId)
    const delName = deletedKeys.find((g) => g.id === logKeyId)?.name
    body = <LogView keyId={logKeyId ?? ''} keyObj={k} deletedName={delName} log={log} loading={logLoading}
      onReload={() => void loadLog()} onCleared={() => { setLog([]); go(LOG_ALL) }} onEditKey={(kk) => setEditor({ open: true, key: kk })} />
  } else {
    body = <GuideView info={info} keys={keys} mode={mode} setMode={setMode} probing={probing} busy={busy} setBusy={setBusy}
      setInfo={setInfo} load={load} copy={copy} revealed={revealed} pickId={pickId} setPickId={setPickId} onGoKeys={() => go('keys')}
      modal={modal} message={message} />
  }

  return (
    <div className="pp-ai-shell">
      <nav className="pp-ai-nav">
        <div className="pp-ai-nav-title"><RobotOutlined /> API</div>
        <Menu mode="inline" selectedKeys={[selected]} defaultOpenKeys={['log']} items={menuItems}
          onClick={(e) => go(e.key)} inlineIndent={14} />
      </nav>
      <div className="pp-ai-body">
        {body}
      </div>
      <KeyEditor
        open={editor.open}
        edit={editor.key}
        phones={ws.phones.map((p) => ({ value: p.id, label: p.name }))}
        onClose={() => setEditor({ open: false })}
        onSaved={() => { setEditor({ open: false }); void load(false) }}
      />
    </div>
  )
}

type Msg = ReturnType<typeof App.useApp>['message']
type Mdl = ReturnType<typeof App.useApp>['modal']

/** 接入说明：总开关 → 第一步选连法 → 第二步填到 AI 里。 */
function GuideView({ info, keys, mode, setMode, probing, busy, setBusy, setInfo, load, copy, revealed, pickId, setPickId, onGoKeys, modal, message }: {
  info: AIInfo; keys: AIKey[]; mode: 'lan' | 'public'; setMode: (m: 'lan' | 'public') => void; probing: boolean; busy: string; setBusy: (b: string) => void
  setInfo: (f: (p?: AIInfo) => AIInfo | undefined) => void; load: (probe: boolean) => Promise<void>; copy: (t: string, w: string) => void
  revealed: Set<string>; pickId: string; setPickId: (id: string) => void; onGoKeys: () => void; modal: Mdl; message: Msg
}) {
  const t = info.tunnel
  const hasPublic = t.configured && !!info.publicUrl
  const lanUrl = info.lanUrl || 'http://板子IP:8099/mcp'
  const pubUrl = info.publicUrl || ''
  const useMode: 'lan' | 'public' = hasPublic ? mode : 'lan'
  const url = useMode === 'public' ? pubUrl : lanUrl
  const usable = keys.filter(keyUsable)
  const currentKey = keys.find((k) => k.id === pickId) ?? usable[0] ?? keys[0]

  const setEnabled = (on: boolean) => {
    const goOn = () => {
      setBusy('enabled')
      api.setAIEnabled(on).then(() => { setInfo((p) => p && { ...p, enabled: on }); message.success(on ? 'AI 控制已打开' : 'AI 控制已关闭，所有 AI 都连不上了') })
        .catch((e: Error) => message.error(e.message)).finally(() => setBusy(''))
    }
    if (on) goOn()
    else modal.confirm({ title: '关闭 AI 控制？', content: '关掉后，所有 AI（局域网和外网）都连不上这台板子。钥匙都还在，以后再打开就能接着用。', okText: '关闭', cancelText: '取消', onOk: goOn })
  }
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
  const real = build(secret || '<先在「钥匙管理」里建一把钥匙>')
  const curRevealed = currentKey ? revealed.has(currentKey.id) : false
  const shown = curRevealed || !secret ? real : build(mask(secret))

  return (
    <div className="pp-settings pp-ai">
      <PageHeader title="接入说明" sub="让 AI（比如 Claude）直接帮你操作云手机：看屏幕、点、打字、开 App。照着下面两步接上就能用。" />

      {/* 总开关 */}
      <section className={`pp-set-card pp-ai-master ${info.enabled ? 'on' : 'off'}`}>
        <div className="pp-set-row">
          <div className="pp-set-row-ico"><RobotOutlined /></div>
          <div className="pp-set-row-main">
            <div className="pp-set-row-title">允许 AI 控制手机</div>
            <div className="pp-set-row-desc">{info.enabled ? 'AI 带钥匙就能看屏幕、点、滑、打字、开关机、打开应用（删不了手机、改不了设置）' : '已关闭：所有 AI 都连不上'}</div>
          </div>
          <div className="pp-set-row-right"><Switch loading={busy === 'enabled'} checked={info.enabled} onChange={setEnabled} /></div>
        </div>
      </section>

      {/* 第一步：连法 */}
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
            <div className="pp-ai-mode-fit">经过新加坡服务器转一下，比局域网慢一点</div>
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

      {/* 第二步：填到 AI 里 */}
      <section className="pp-set-card">
        <div className="pp-set-card-head"><RobotOutlined /><span>第二步：填到 AI 里（照着做就行）</span></div>
        {keys.length === 0 ? (
          <div className="pp-ai-warn pp-muted">还没有钥匙。先去 <Button size="small" type="link" icon={<KeyOutlined />} onClick={onGoKeys}>钥匙管理</Button> 建一把，这里才会生成要填的内容。</div>
        ) : (<>
          <div className="pp-ai-pick">
            <span className="pp-muted">用哪把钥匙：</span>
            <Select
              size="small" style={{ minWidth: 180 }}
              value={currentKey?.id}
              onChange={setPickId}
              options={keys.map((k) => ({ value: k.id, label: keyUsable(k) ? k.name : `${k.name}（${keyStatus(k).text}）`, disabled: !keyUsable(k) }))}
            />
            {currentKey && !keyUsable(currentKey) && <span className="pp-ai-bad">这把钥匙现在不能用（{keyStatus(currentKey).text}）</span>}
            <Button size="small" type="link" icon={<KeyOutlined />} onClick={onGoKeys}>管理钥匙</Button>
          </div>
          <div className="pp-ai-sub pp-muted">下面已经按你选的「{useMode === 'public' ? '外网' : '局域网'}」和「{currentKey?.name}」填好了，点「复制」就是完整的（口令在屏幕上藏着，在「钥匙管理」里点小眼睛才显示）。</div>
          <Tabs size="small" items={[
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
        </>)}
      </section>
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
  const phoneScopeText = (k: AIKey) => (!k.phones || k.phones.length === 0 ? '所有手机' : `${k.phones.length} 台指定`)

  return (
    <div className="pp-settings pp-ai">
      <PageHeader title="钥匙管理" sub="钥匙是给 AI 的通行证。每把可以单独设名字、能操作哪些手机、能做哪些动作、能用多久；给不同的 AI / 不同的人发不同的钥匙，在「操作日志」里就能分开看。"
        actions={<Button type="primary" icon={<PlusOutlined />} onClick={onNew}>添加钥匙</Button>} />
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
                      {phoneScopeText(k)} · {k.actions.map((a) => ACTION_LABEL[a] ?? a).join('/')}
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

  const title = !keyId ? '操作日志 · 全部' : `操作日志 · ${keyObj?.name ?? deletedName ?? '（未知钥匙）'}`
  const st = keyObj ? keyStatus(keyObj) : undefined
  const sub = !keyId ? '所有钥匙做过的操作，新的在前。点左边某把钥匙只看它的。'
    : keyObj ? `这把钥匙做过的操作，新的在前。${keyObj.lastUsed ? `最近一次用：${fmtTime(keyObj.lastUsed)}。` : ''}`
      : '这把钥匙已经删了，下面是它以前的操作记录。'

  return (
    <div className="pp-settings pp-ai">
      <PageHeader title={<>{title}{st && <Tag bordered={false} color={st.color} className="pp-ai-title-tag">{st.text}</Tag>}</>} sub={sub}
        actions={keyObj && <Button icon={<EditOutlined />} onClick={() => onEditKey(keyObj)}>修改这把钥匙</Button>} />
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
  const [actions, setActions] = useState<AIActionKind[]>(['view', 'control', 'power'])
  const [expiry, setExpiry] = useState<'never' | 'days' | 'date'>('never')
  const [days, setDays] = useState<number>(30)
  const [date, setDate] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    if (!open) return
    if (edit) {
      setName(edit.name)
      setScope(edit.phones && edit.phones.length > 0 ? 'some' : 'all')
      setPickPhones(edit.phones ?? [])
      setActions(edit.actions?.length ? edit.actions : ['view'])
      if (edit.expiresAt) { setExpiry('date'); setDate(new Date(edit.expiresAt).toISOString().slice(0, 10)) }
      else { setExpiry('never'); setDate('') }
      setDays(30)
    } else {
      setName(''); setScope('all'); setPickPhones([]); setActions(['view', 'control', 'power']); setExpiry('never'); setDays(30); setDate('')
    }
  }, [open, edit])

  const save = () => {
    if (!name.trim()) { message.error('先给钥匙起个备注名（比如 秘钥1）'); return }
    if (actions.length === 0) { message.error('至少选一种权限'); return }
    if (scope === 'some' && pickPhones.length === 0) { message.error('选了「指定手机」就至少挑一台，或改成「所有手机」'); return }
    if (expiry === 'date' && !date) { message.error('选一个到期日期'); return }
    const req: AIKeyInput = {
      name: name.trim(),
      phones: scope === 'all' ? [] : pickPhones,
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
          <Input value={name} maxLength={40} placeholder="给它起个好认的名，比如 秘钥1、给Claude用的" onChange={(e) => setName(e.target.value)} onPressEnter={save} />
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
              options={phones} optionFilterProp="label" showSearch
              notFoundContent="还没有手机" />
          )}
        </div>

        <div className="pp-ai-field">
          <label>能做哪些动作</label>
          <Checkbox.Group value={actions} onChange={(v) => setActions(v as AIActionKind[])}>
            <div className="pp-ai-checks">
              {ACTIONS.map((a) => (
                <Checkbox key={a.key} value={a.key}>
                  <b>{a.label}</b><span className="pp-muted"> —— {a.desc}</span>
                </Checkbox>
              ))}
            </div>
          </Checkbox.Group>
          <div className="pp-ai-field-hint pp-muted">删手机、改设置、进这个管理页这些都不开放给钥匙，不用管。</div>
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
