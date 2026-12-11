import { ApiOutlined, CloseOutlined, FileTextOutlined, DesktopOutlined, MobileOutlined, ProfileOutlined, RobotOutlined, SettingOutlined, TeamOutlined } from '@ant-design/icons'
import { Input, Spin } from 'antd'
import { useEffect, useRef, type ReactNode, type RefObject } from 'react'
import { HostsPage } from '@/pages/other/HostsPage'
import { ModelsPage } from '@/pages/other/ModelsPage'
import { ProxiesPage } from '@/pages/other/ProxiesPage'
import { AIPage } from '@/pages/other/AIPage'
import { GroupsPage } from '@/pages/other/GroupsPage'
import { LogsPage } from '@/pages/other/LogsPage'
import { PhonesPage } from '@/pages/phones/PhonesPage'
import { useWorkspace } from '@/data/store'
import { PhoneDrawer } from '@/pages/phones/PhoneDrawer'
import { windowPhoneId } from '@/pages/phones/phoneWindow'
import { UpdateButton } from '@/pages/other/UpdateButton'
import { SettingsPage } from '@/pages/other/SettingsPage'
import { usePersisted } from '@/data/persist'

/** 页面登记表：侧边栏和标题都从这里读（同 Prism 的 registry）。 */
const PAGES: { key: string; label: string; icon: ReactNode; render: () => ReactNode }[] = [
  { key: 'phones', label: '云机', icon: <MobileOutlined />, render: () => <PhonesPage /> },
  { key: 'groups', label: '分组', icon: <TeamOutlined />, render: () => <GroupsPage /> },
  { key: 'hosts', label: '主机', icon: <DesktopOutlined />, render: () => <HostsPage /> },
  { key: 'models', label: '机型', icon: <ProfileOutlined />, render: () => <ModelsPage /> },
  { key: 'proxies', label: '代理', icon: <ApiOutlined />, render: () => <ProxiesPage /> },
  // AI 接入（2026-12-04 用户要求放侧边栏「代理」下面）
  { key: 'api', label: 'API', icon: <RobotOutlined />, render: () => <AIPage /> },
  // 日志（2026-12-11 用户要求：单独一页、分类，排查问题用）
  { key: 'logs', label: '日志', icon: <FileTextOutlined />, render: () => <LogsPage /> }
]

/**
 * 单台手机的独立窗口：只有这台的画面和操作按钮（没有侧边栏）。
 * 客户端把它开成「无边框系统窗口」（照魔云腾，能拖出客户端、拖到别的显示器），
 * 无边框窗口没有系统标题栏，所以自带一条可拖动的标题条（-webkit-app-region: drag）+ 关闭按钮。
 */
function PhoneWindow({ id }: { id: string }) {
  const ws = useWorkspace()
  const phone = ws.phones.find((p) => p.id === id)
  useEffect(() => { if (phone) document.title = phone.name }, [phone?.name])
  const inner = ws.mode === 'loading' ? <Spin className="pp-login" />
    : ws.mode === 'login' ? <div className="pp-login"><b>请先在主页面登录</b></div>
      : !phone ? <div className="pp-login"><b>找不到这台手机（可能已经删除）</b></div>
        : <PhoneDrawer phone={phone} bare onClose={() => window.close()} />
  return (
    <div className="pp-oswin">
      <div className="pp-oswin-bar">
        <span className="pp-oswin-title">{phone?.name ?? '手机'}</span>
        <button className="pp-oswin-x" aria-label="关闭" onClick={() => window.close()}><CloseOutlined /></button>
      </div>
      <div className="pp-oswin-body">{inner}</div>
    </div>
  )
}

export function App() {
  const popupId = windowPhoneId()
  if (popupId) return <PhoneWindow id={popupId} />
  return <MainApp />
}

/**
 * 收起 / 删掉东西时页面不许跳（2026-12-11 用户：在页面底部把「细分权限」收起来，整页往下挪，刚点的那行跑到下面去了）。
 * 页面在底部时内容一变短，浏览器只能把滚动位置往回拉（clamp），看起来就是跳。这里在全局兜底：
 * 发现滚动位置被拉回了，就在页面最下面垫一块空白、把位置放回原处（在画面刷新之前做完，看不到跳）；
 * 往上滚时空白跟着收回，换页面时清掉。展开时的跳动另由 CSS overflow-anchor: none 管。
 */
function useNoScrollJump(contentRef: RefObject<HTMLDivElement | null>, spacerRef: RefObject<HTMLDivElement | null>, page: string) {
  const extraRef = useRef(0)
  const lastRef = useRef(0)
  useEffect(() => {
    const sc = contentRef.current
    const spacer = spacerRef.current
    if (!sc || !spacer) return
    const setExtra = (v: number) => { extraRef.current = Math.max(0, Math.round(v)); spacer.style.height = `${extraRef.current}px` }
    const onScroll = () => {
      if (extraRef.current) {
        // 垫的空白现在露出来多少：往上滚了，露出的少了，就把看不见的那部分收回去
        const shown = sc.scrollTop + sc.clientHeight - (sc.scrollHeight - extraRef.current)
        if (shown < extraRef.current) setExtra(shown)
      }
      lastRef.current = sc.scrollTop
    }
    const ro = new ResizeObserver(() => {
      if (sc.scrollTop < lastRef.current - 1) {
        setExtra(extraRef.current + (lastRef.current - sc.scrollTop))
        sc.scrollTop = lastRef.current
      } else lastRef.current = sc.scrollTop
    })
    const watch = () => { ro.disconnect(); for (const el of Array.from(sc.children)) if (el !== spacer) ro.observe(el) }
    const mo = new MutationObserver(watch)
    watch()
    mo.observe(sc, { childList: true })
    sc.addEventListener('scroll', onScroll, { passive: true })
    return () => { ro.disconnect(); mo.disconnect(); sc.removeEventListener('scroll', onScroll) }
  }, [contentRef, spacerRef])
  // 换页面：空白清掉
  useEffect(() => {
    extraRef.current = 0
    if (spacerRef.current) spacerRef.current.style.height = '0px'
    lastRef.current = contentRef.current?.scrollTop ?? 0
  }, [page, contentRef, spacerRef])
}

function MainApp() {
  // 停在哪个页面也记住（关了重开回到上次那页）
  const [page, setPage] = usePersisted('pp.page', location.hash.slice(1) || 'phones')
  const ws = useWorkspace()
  const current = PAGES.find((p) => p.key === page) ?? PAGES[0]
  const go = (key: string) => { setPage(key); history.replaceState(null, '', `#${key}`) }
  useEffect(() => {
    const onHash = () => setPage(location.hash.slice(1) || 'phones')
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  const contentRef = useRef<HTMLDivElement>(null)
  const spacerRef = useRef<HTMLDivElement>(null)
  useNoScrollJump(contentRef, spacerRef, page)

  return (
    <div className="pp-shell">
      <aside className="pp-rail">
        <div className="pp-rail-brand"><MobileOutlined /></div>
        <nav className="pp-rail-nav">
          {PAGES.map((p) => (
            <button key={p.key} className={`pp-rail-item ${page !== 'settings' && p.key === current.key ? 'on' : ''}`} onClick={() => go(p.key)}>
              <span className="pp-rail-ico">{p.icon}</span>
              <span className="pp-rail-label">{p.label}</span>
            </button>
          ))}
        </nav>
        <div className="pp-rail-foot">
          <UpdateButton />
          <button className={`pp-rail-item ${page === 'settings' ? 'on' : ''}`} onClick={() => go('settings')}>
            <span className="pp-rail-ico"><SettingOutlined /></span>
            <span className="pp-rail-label">设置</span>
          </button>
        </div>
      </aside>
      <main className="pp-main">
        <div className="pp-content pp-content-flush" ref={contentRef}>
          {ws.mode === 'loading' && <Spin className="pp-login" />}
          {ws.mode === 'login' && (
            <div className="pp-login">
              <b>这台机器设置了访问口令</b>
              <Input.Password placeholder="填写管家程序的 PP_TOKEN" onPressEnter={(e) => void ws.login(e.currentTarget.value)} />
              <span className="pp-muted pp-small">按回车登录；口令保存在这个浏览器里</span>
            </div>
          )}
          {(ws.mode === 'live' || ws.mode === 'demo') && (page === 'settings' ? <SettingsPage /> : current.render())}
          <div ref={spacerRef} className="pp-scroll-spacer" aria-hidden />
        </div>
      </main>
    </div>
  )
}
