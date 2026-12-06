import { CloudDownloadOutlined, DesktopOutlined, HddOutlined, LoadingOutlined } from '@ant-design/icons'
import { App, Button, Modal, Progress } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { api } from '@/data/api'
import { useWorkspace } from '@/data/store'

/** 桌面客户端（Electron）注入的接口；浏览器里打开时没有。老版本客户端只有 checkUpdate。 */
interface ClientStatus { current: string; latest?: string; canUpdate: boolean; updating?: boolean; note?: string }
interface ClientBridge {
  checkUpdate?: () => void
  clientUpdateStatus?: () => Promise<ClientStatus>
  clientUpdate?: () => Promise<{ ok: boolean; error?: string }>
  onClientUpdateProgress?: (cb: (p: number) => void) => () => void
  openReleasePage?: () => void
}
const bridge = (): ClientBridge | undefined => (window as unknown as { pp?: ClientBridge }).pp
const RELEASE_PAGE = 'https://github.com/zhangchedan000/cloudtest-phone/releases/tag/client-latest'

type BoardStatus = { current: string; latest?: string; canUpdate: boolean; note?: string }

/**
 * 升级（2026-11-27 用户要求一键升级；2026-12-04 用户要求把「板子」和「电脑客户端」的升级分开写清楚、都放这里）。
 * 左侧栏底部「升级」：弹窗上半块是板子上的管家程序（管理界面跟着它走），下半块是电脑上的客户端（只在客户端里打开时有）。
 * 有任一可升级时按钮上有角标。
 */
export function UpdateButton() {
  const ws = useWorkspace()
  const { message } = App.useApp()
  const [open, setOpen] = useState(false)
  const live = ws.mode === 'live'

  // ---- 板子（管家程序）----
  const [board, setBoard] = useState<BoardStatus | null>(null)
  const [boardLoading, setBoardLoading] = useState(false)
  const [boardPhase, setBoardPhase] = useState<'idle' | 'upgrading'>('idle')
  const [boardNew, setBoardNew] = useState(false)
  const poll = useRef<number | undefined>(undefined)

  // ---- 电脑客户端 ----
  const pp = bridge()
  const inClient = !!pp
  const clientNewApi = !!pp?.clientUpdateStatus
  const [client, setClient] = useState<ClientStatus | null>(null)
  const [clientLoading, setClientLoading] = useState(false)
  const [clientProgress, setClientProgress] = useState<number | null>(null)
  const [clientErr, setClientErr] = useState('')

  // 开着就悄悄查一次有没有新版本（给角标）；连不上 GitHub 就当没有，不打扰。
  useEffect(() => {
    let dead = false
    if (live) void api.updateStatus().then((r) => { if (!dead) setBoardNew(!!r.canUpdate) }).catch(() => {})
    void pp?.clientUpdateStatus?.().then((r) => { if (!dead) setClient(r) }).catch(() => {})
    return () => { dead = true }
  }, [live]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => () => { if (poll.current) window.clearInterval(poll.current) }, [])
  useEffect(() => pp?.onClientUpdateProgress?.((p) => setClientProgress(p)), []) // eslint-disable-line react-hooks/exhaustive-deps

  const refreshBoard = () => {
    if (!live) return
    setBoardLoading(true)
    void api.updateStatus().then((r) => { setBoard(r); setBoardNew(!!r.canUpdate); if (r.upgrading) setBoardPhase('upgrading') })
      .catch((e: Error) => setBoard({ current: '?', canUpdate: false, note: e.message }))
      .finally(() => setBoardLoading(false))
  }
  const refreshClient = () => {
    if (!pp?.clientUpdateStatus) return
    setClientLoading(true)
    void pp.clientUpdateStatus().then(setClient).catch((e: Error) => setClient({ current: '?', canUpdate: false, note: e.message })).finally(() => setClientLoading(false))
  }

  const onOpen = () => {
    setOpen(true); setBoard(null); setClientErr('')
    refreshBoard(); refreshClient()
  }

  // 板子升级：下发后管家会重启；这边每 3 秒问一次版本，等新版本起来就刷新页面（最多等 5 分钟）。
  const startBoard = () => {
    setBoardLoading(true)
    void api.startUpdate().then((r) => {
      message.success(`板子开始升级：${r.from || '当前'} → ${r.to}`)
      setBoardPhase('upgrading')
      const target = r.to
      const deadline = Date.now() + 5 * 60_000
      poll.current = window.setInterval(() => {
        if (Date.now() > deadline) {
          window.clearInterval(poll.current)
          setBoardPhase('idle')
          message.warning('5 分钟了新版本还没起来，可能已自动换回旧版。点「重新检查」看看当前版本。')
          return
        }
        void api.updateStatus().then((s) => {
          if (s.current && s.current === target) {
            window.clearInterval(poll.current)
            message.success('板子升级完成，正在刷新…')
            setTimeout(() => window.location.reload(), 1200)
          }
        }).catch(() => { /* 管家重启中，连不上是正常的 */ })
      }, 3000)
    }).catch((e: Error) => { message.error(e.message); setBoardPhase('idle') }).finally(() => setBoardLoading(false))
  }

  // 客户端升级：下载安装包 → 静默安装 → 客户端自己关掉重开。
  const startClient = () => {
    if (!pp?.clientUpdate) return
    setClientErr(''); setClientProgress(0)
    void pp.clientUpdate().then((r) => {
      if (!r.ok) { setClientErr(r.error || '更新失败'); setClientProgress(null) }
    })
  }
  const openReleasePage = () => { if (pp?.openReleasePage) pp.openReleasePage(); else window.open(RELEASE_PAGE, '_blank') }

  const hasNew = (boardNew && boardPhase === 'idle') || !!client?.canUpdate

  const section = (icon: React.ReactNode, title: string, desc: string, body: React.ReactNode) => (
    <div style={{ border: '1px solid var(--fb-line)', borderRadius: 8, padding: '12px 14px', marginBottom: 12 }}>
      <div style={{ fontWeight: 600, marginBottom: 2 }}>{icon} {title}</div>
      <div className="pp-muted pp-small" style={{ marginBottom: 8 }}>{desc}</div>
      {body}
    </div>
  )

  const boardBody = !live
    ? <p className="pp-muted">预览模式：连上板子后才能升级。</p>
    : boardPhase === 'upgrading'
      ? <div>
        <p><LoadingOutlined /> 正在升级，大约 20~60 秒。新版本起来后页面会<b>自动刷新</b>。</p>
        <p className="pp-muted pp-small">这期间页面可能断一下，是正常的，不用关窗口。运行中的手机不受影响。</p>
      </div>
      : boardLoading && !board
        ? <div><LoadingOutlined /> 查询中…</div>
        : <div>
          <div>当前版本：<b>{board?.current || '?'}</b>{board?.latest && <>　最新版本：<b>{board.latest}</b></>}</div>
          <div style={{ margin: '4px 0 8px', color: board?.canUpdate ? 'var(--fb-accent)' : undefined }} className={board?.canUpdate ? '' : 'pp-muted'}>
            {board?.canUpdate ? '有新版本，可以升级。' : (board?.note || '已是最新版本。')}
          </div>
          <div style={{ display: 'flex', gap: 8 }}>
            <Button type="primary" icon={<CloudDownloadOutlined />} loading={boardLoading} disabled={!board?.canUpdate} onClick={startBoard}>升级板子</Button>
            <Button onClick={refreshBoard} loading={boardLoading}>重新检查</Button>
          </div>
          <div className="pp-muted pp-small" style={{ marginTop: 8 }}>只换管家程序（管理界面跟着更新），不动手机、代理、数据。新版本起不来会自动换回旧的。</div>
        </div>

  const clientBody = !inClient
    ? <p className="pp-muted" style={{ margin: 0 }}>现在是在浏览器里打开的，不涉及客户端。用桌面客户端时可以在这里更新它。</p>
    : !clientNewApi
      ? <div>
        <p style={{ margin: '0 0 8px' }}>你的客户端版本较旧，这里还查不了它的版本。点「检查客户端更新」或去下载页装一次新版，以后就能在这里一键更新了。</p>
        <div style={{ display: 'flex', gap: 8 }}>
          <Button type="primary" icon={<CloudDownloadOutlined />} onClick={() => pp?.checkUpdate?.()}>检查客户端更新</Button>
          <Button onClick={openReleasePage}>打开下载页</Button>
        </div>
      </div>
      : clientProgress !== null
        ? <div>
          <p style={{ margin: '0 0 6px' }}><LoadingOutlined /> 正在下载新客户端…下载完会自动安装、客户端自己关掉再打开。</p>
          <Progress percent={Math.round(clientProgress * 100)} size="small" />
        </div>
        : clientLoading && !client
          ? <div><LoadingOutlined /> 查询中…</div>
          : <div>
            <div>当前版本：<b>{client?.current || '?'}</b>{client?.latest && <>　最新版本：<b>{client.latest}</b></>}</div>
            <div style={{ margin: '4px 0 8px', color: client?.canUpdate ? 'var(--fb-accent)' : undefined }} className={client?.canUpdate ? '' : 'pp-muted'}>
              {client?.canUpdate ? '有新版本，可以更新。' : (client?.note || '已是最新版本。')}
            </div>
            {clientErr && <div style={{ color: 'var(--fb-danger)', whiteSpace: 'pre-wrap', marginBottom: 8 }}>更新失败：{clientErr}<br />可以点「打开下载页」手动下载安装。</div>}
            <div style={{ display: 'flex', gap: 8 }}>
              <Button type="primary" icon={<CloudDownloadOutlined />} disabled={!client?.canUpdate} onClick={startClient}>更新客户端</Button>
              <Button onClick={refreshClient} loading={clientLoading}>重新检查</Button>
              <Button onClick={openReleasePage}>打开下载页</Button>
            </div>
          </div>

  return (
    <>
      {/* 2026-12-06 改版：平时不占侧边栏（升级在「设置 → 关于」里），有新版本 / 正在升级时才冒出来 */}
      {(hasNew || boardPhase === 'upgrading' || clientProgress !== null) && <button className="pp-rail-item" onClick={onOpen}>
        <span className="pp-rail-ico">
          {boardPhase === 'upgrading' || clientProgress !== null ? <LoadingOutlined /> : <CloudDownloadOutlined />}
          {hasNew && <span className="pp-rail-dot" />}
        </span>
        <span className="pp-rail-label">有更新</span>
      </button>}
      <Modal open={open} onCancel={() => setOpen(false)} footer={null} destroyOnHidden title="升级" width={480}>
        {section(<HddOutlined />, '板子（管家程序）', '板子上跑的管家程序，这个管理界面也跟着它更新。', boardBody)}
        {section(<DesktopOutlined />, '电脑客户端', '你电脑上装的「云测机」桌面程序。', clientBody)}
      </Modal>
    </>
  )
}
