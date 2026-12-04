import {
  CheckCircleFilled, CloseCircleFilled, CopyOutlined, DeleteOutlined, EyeInvisibleOutlined, EyeOutlined,
  GlobalOutlined, HomeOutlined, KeyOutlined, LoadingOutlined, ReloadOutlined, RobotOutlined, SyncOutlined,
  UnorderedListOutlined, LinkOutlined
} from '@ant-design/icons'
import { App, Button, Empty, Switch, Tabs, Tag, Tooltip } from 'antd'
import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { api, type AIAction, type AIInfo } from '@/data/api'
import { usePersisted } from '@/data/persist'
import { useWorkspace } from '@/data/store'

/**
 * 「API」页（2026-12-04 用户要求）：让 AI（Claude 等）操作云手机的接入口。
 * 用户不是程序员，所以按「使用者」的思路排：先选连法 → 拿钥匙 → 照着填到 AI 里 → 看 AI 做了什么。
 * 后端接口在 agent/internal/api/aisettings.go。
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

const mask = (t: string) => (t.length > 10 ? `${t.slice(0, 6)}${'•'.repeat(16)}${t.slice(-4)}` : '•'.repeat(12))

export function AIPage() {
  const { message, modal } = App.useApp()
  const ws = useWorkspace()
  const [info, setInfo] = useState<AIInfo>()
  const [loadErr, setLoadErr] = useState('')
  const [probing, setProbing] = useState(false)
  const [busy, setBusy] = useState('')
  const [showToken, setShowToken] = useState(false)
  const [mode, setMode] = usePersisted<'lan' | 'public'>('pp.aiMode', 'public')
  const [log, setLog] = useState<AIAction[]>()

  const load = useCallback((probe: boolean) => {
    if (probe) setProbing(true)
    return api.ai(probe).then((r) => { setInfo(r); setLoadErr('') })
      .catch((e: Error) => setLoadErr(e.message))
      .finally(() => setProbing(false))
  }, [])
  const loadLog = useCallback(() => api.aiLog(100).then(setLog).catch(() => setLog([])), [])
  useEffect(() => { void load(true); void loadLog() }, [load, loadLog])

  const copy = (text: string, what: string) => { copyText(text).then(() => message.success(`已复制${what}`)).catch(() => message.error('复制失败，请手动选中复制')) }

  if (!info) {
    return (
      <div className="pp-settings">
        <Head />
        {loadErr ? <div className="pp-set-card pp-ai-empty"><CloseCircleFilled className="pp-ai-bad" /> 读不到 AI 设置：{loadErr}<Button size="small" onClick={() => void load(true)}>重试</Button></div>
          : <div className="pp-set-card pp-ai-empty"><LoadingOutlined /> 正在读取…</div>}
      </div>
    )
  }

  const t = info.tunnel
  const hasPublic = t.configured && !!info.publicUrl
  const lanUrl = info.lanUrl || 'http://板子IP:8099/mcp'
  const pubUrl = info.publicUrl || ''
  const useMode: 'lan' | 'public' = hasPublic ? mode : 'lan'
  const url = useMode === 'public' ? pubUrl : lanUrl
  const token = info.token
  const tokenOr = token || '<先在第二步生成钥匙>'

  const setEnabled = (on: boolean) => {
    const go = () => {
      setBusy('enabled')
      api.setAIEnabled(on).then(() => { setInfo((p) => p && { ...p, enabled: on }); message.success(on ? 'AI 控制已打开' : 'AI 控制已关闭，所有 AI 都连不上了') })
        .catch((e: Error) => message.error(e.message)).finally(() => setBusy(''))
    }
    if (on) go()
    else modal.confirm({ title: '关闭 AI 控制？', content: '关掉后，所有 AI（局域网和外网）都连不上这台板子。钥匙不变，以后再打开就能接着用。', okText: '关闭', cancelText: '取消', onOk: go })
  }
  const setTunnel = (on: boolean) => {
    const go = () => {
      setBusy('tunnel')
      api.setAITunnel(on).then((tn) => { setInfo((p) => p && { ...p, tunnel: { ...tn } }); message.success(on ? '外网入口已打开，正在检测…' : '外网入口已关闭'); if (on) setTimeout(() => void load(true), 3000) })
        .catch((e: Error) => message.error(e.message)).finally(() => setBusy(''))
    }
    if (on) go()
    else modal.confirm({ title: '关闭外网入口？', content: '关掉后，只有和板子在同一个网络里的电脑能连；Claude 网页版 / 手机 App 就用不了了。板子重启后也保持关闭。', okText: '关闭', cancelText: '取消', onOk: go })
  }
  const newToken = () => modal.confirm({
    title: token ? '换一把新钥匙？' : '生成钥匙？',
    content: token ? '旧钥匙马上失效。已经接好的 AI 要把新钥匙重新填一遍（第三步的内容会自动换成新的，重新复制即可）。' : '生成后照第三步填到 AI 里就能用。',
    okText: token ? '换新钥匙' : '生成', cancelText: '取消',
    onOk: () => api.newAIToken().then((r) => { setInfo((p) => p && { ...p, token: r.token }); setShowToken(true); message.success('新钥匙已生成') }).catch((e: Error) => { message.error(e.message) })
  })
  const clearLog = () => modal.confirm({
    title: '清空 AI 操作记录？', content: '清空后无法恢复。', okText: '清空', okButtonProps: { danger: true }, cancelText: '取消',
    onOk: () => api.clearAILog().then(() => { setLog([]); message.success('已清空') }).catch((e: Error) => { message.error(e.message) })
  })

  // 外网状态灯
  const pubState: { color: string; text: string; icon: ReactNode } = !t.running
    ? { color: 'default', text: '已关闭', icon: <CloseCircleFilled /> }
    : probing ? { color: 'processing', text: '检测中', icon: <SyncOutlined spin /> }
      : t.reachable === 'ok' ? { color: 'success', text: '畅通', icon: <CheckCircleFilled /> }
        : t.reachable ? { color: 'error', text: '不通', icon: <CloseCircleFilled /> }
          : { color: 'processing', text: '已打开', icon: <CheckCircleFilled /> }

  // 第三步的内容：复制的是完整钥匙；屏幕上跟第二步一样默认藏起来（防截图泄露）
  const build = (k: string) => ({
    urlWithToken: `${pubUrl}/${k}`,
    cmd: `claude mcp add --transport http yuncs ${url} --header "Authorization: Bearer ${k}"`,
    json: JSON.stringify({ mcpServers: { yuncs: { type: 'http', url, headers: { Authorization: `Bearer ${k}` } } } }, null, 2)
  })
  const real = build(tokenOr)
  const shown = showToken || !token ? real : build(mask(token))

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

  return (
    <div className="pp-settings pp-ai">
      <Head />

      {/* 总开关 */}
      <section className={`pp-set-card pp-ai-master ${info.enabled ? 'on' : 'off'}`}>
        <div className="pp-set-row">
          <div className="pp-set-row-ico"><RobotOutlined /></div>
          <div className="pp-set-row-main">
            <div className="pp-set-row-title">允许 AI 控制手机</div>
            <div className="pp-set-row-desc">{info.enabled ? 'AI 现在可以看屏幕、点、滑、打字、开关机、打开应用（删不了手机、改不了设置）' : '已关闭：所有 AI 都连不上'}</div>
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

      {/* 第二步：钥匙 */}
      <section className="pp-set-card">
        <div className="pp-set-card-head"><KeyOutlined /><span>第二步：钥匙（AI 专用口令）</span></div>
        <div className="pp-ai-sub pp-muted">AI 要带着这把钥匙才能连进来。它只能用来操作手机，开不了这个管理页。<b>别发给别人</b>，泄露了就点「换一把新的」。</div>
        {token ? (
          <div className="pp-ai-token">
            <span className="pp-mono">{showToken ? token : mask(token)}</span>
            <Tooltip title={showToken ? '隐藏' : '显示'}><Button size="small" icon={showToken ? <EyeInvisibleOutlined /> : <EyeOutlined />} onClick={() => setShowToken(!showToken)} /></Tooltip>
            <Button size="small" icon={<CopyOutlined />} onClick={() => copy(token, '钥匙')}>复制</Button>
            <Button size="small" icon={<SyncOutlined />} onClick={newToken}>换一把新的</Button>
          </div>
        ) : (
          <div className="pp-ai-token"><span className="pp-muted">还没有钥匙</span><Button type="primary" size="small" icon={<KeyOutlined />} onClick={newToken}>生成钥匙</Button></div>
        )}
      </section>

      {/* 第三步：填到 AI 里 */}
      <section className="pp-set-card">
        <div className="pp-set-card-head"><RobotOutlined /><span>第三步：填到 AI 里（照着做就行）</span></div>
        <div className="pp-ai-sub pp-muted">下面的内容已经按你选的「{useMode === 'public' ? '外网' : '局域网'}」和你的钥匙填好了，点「复制」就是完整的（钥匙在屏幕上藏着，第二步点小眼睛才显示）。</div>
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
      </section>

      {/* AI 操作记录 */}
      <section className="pp-set-card">
        <div className="pp-set-card-head pp-ai-loghead"><UnorderedListOutlined /><span>AI 最近做了什么</span>
          <span className="pp-ai-loghead-btns">
            <Button size="small" type="text" icon={<ReloadOutlined />} onClick={() => void loadLog()}>刷新</Button>
            <Button size="small" type="text" danger icon={<DeleteOutlined />} disabled={!log?.length} onClick={clearLog}>清空</Button>
          </span>
        </div>
        {!log ? <div className="pp-ai-empty"><LoadingOutlined /></div>
          : !log.length ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="AI 还没操作过" />
            : (
              <div className="pp-ai-log">
                {log.map((a, i) => (
                  <div key={i} className="pp-ai-log-row">
                    <span className="pp-ai-log-time pp-muted">{new Date(a.time).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit' })}</span>
                    {a.ok ? <CheckCircleFilled className="pp-ai-good" /> : <CloseCircleFilled className="pp-ai-bad" />}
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

function Head() {
  return (
    <div className="pp-settings-head">
      <h2>API 接入</h2>
      <p className="pp-muted">让 AI（比如 Claude）直接帮你操作云手机：看屏幕、点、打字、开 App。照着下面三步接上就能用。</p>
    </div>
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
