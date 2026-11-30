import { CloseOutlined } from '@ant-design/icons'
import { useEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react'

/**
 * 网页内的「浮窗」：手机投屏开在同一个页面里，可拖动、可缩放，点一下就置顶（zIndex 全由前端管，
 * 100% 管用，不像单独的浏览器弹窗会被 Windows 挡住抢不到最前，踩坑 #182）。每台一个，可同时开好几个。
 * 「自适应」：窗口自动贴着手机画面的比例——量出画面真实宽高比 + 窗口里的固定边（标题栏/导航栏/右侧功能栏），
 * 开窗和缩放时让画面正好铺满、绝不留黑边。
 */
const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v))

export function FloatWindow({ title, index, z, onFocus, onClose, children }: {
  title: ReactNode
  index: number // 第几个打开的（用来错开初始位置，不叠在一起）
  z: number
  onFocus: () => void
  onClose: () => void
  children: ReactNode
}) {
  const rootRef = useRef<HTMLDivElement>(null)
  const [box, setBox] = useState(() => {
    // 初始先按竖屏手机的大概比例（画面高×0.46 + 右侧功能栏），画面一加载好就自动吸附到真实比例
    const h = clamp(window.innerHeight - 80, 460, 820)
    const w = Math.round((h - 80) * 0.46 + 48)
    return {
      x: clamp(70 + index * 34, 8, Math.max(8, window.innerWidth - w - 8)),
      y: clamp(64 + index * 34, 8, Math.max(8, window.innerHeight - 120)),
      w, h,
    }
  })

  // 量：手机画面真实宽高比 pa，以及窗口里「非画面」的固定边——横向 extraW（右侧功能栏）、竖向 extraH（标题栏+导航栏）
  const measure = (): { pa: number; extraW: number; extraH: number } | null => {
    const root = rootRef.current
    if (!root) return null
    const wrap = root.querySelector<HTMLElement>('.pp-phone-wrap')
    const media = root.querySelector<HTMLImageElement | HTMLCanvasElement>('.pp-phone-screen img, .pp-phone-screen canvas')
    if (!wrap || !media) return null
    const iw = media instanceof HTMLImageElement ? media.naturalWidth : media.width
    const ih = media instanceof HTMLImageElement ? media.naturalHeight : media.height
    if (!iw || !ih) return null
    const rr = root.getBoundingClientRect()
    const wr = wrap.getBoundingClientRect()
    return { pa: iw / ih, extraW: Math.max(0, rr.width - wr.width), extraH: Math.max(0, rr.height - wr.height) }
  }
  // 自适应：给定想要的高度，算出窗口该有的宽度（让画面正好铺满）
  const widthFor = (h: number, m: { pa: number; extraW: number; extraH: number }) => Math.round((h - m.extraH) * m.pa + m.extraW)

  // 画面加载好后吸附一次到真实比例（去掉初始估算的黑边）
  useEffect(() => {
    let tries = 0
    const t = setInterval(() => {
      const m = measure()
      if (!m) { if (++tries > 40) clearInterval(t); return }
      clearInterval(t)
      setBox((b) => {
        const w = clamp(widthFor(b.h, m), 240, window.innerWidth - 8)
        return Math.abs(w - b.w) > 2 ? { ...b, w } : b
      })
    }, 250)
    return () => clearInterval(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const drag = useRef<{ mode: 'move' | 'resize'; sx: number; sy: number; box: typeof box; m: ReturnType<typeof measure> } | null>(null)
  const begin = (mode: 'move' | 'resize') => (e: PointerEvent) => {
    e.preventDefault()
    onFocus()
    drag.current = { mode, sx: e.clientX, sy: e.clientY, box, m: mode === 'resize' ? measure() : null }
    try { (e.currentTarget as Element).setPointerCapture(e.pointerId) } catch { /* 忽略 */ }
  }
  const move = (e: PointerEvent) => {
    const d = drag.current
    if (!d) return
    const dx = e.clientX - d.sx, dy = e.clientY - d.sy
    if (d.mode === 'move') {
      setBox({ ...d.box, x: clamp(d.box.x + dx, -d.box.w + 80, window.innerWidth - 80), y: clamp(d.box.y + dy, 0, window.innerHeight - 40) })
    } else {
      // 缩放：高度跟着拖，宽度按手机比例自动算（锁住比例、不留黑）。量不到比例时退回自由缩放。
      const h = clamp(d.box.h + dy, 360, window.innerHeight - 8)
      const w = d.m ? clamp(widthFor(h, d.m), 240, window.innerWidth - 8) : Math.max(260, d.box.w + dx)
      setBox({ ...d.box, w, h })
    }
  }
  const end = (e: PointerEvent) => {
    drag.current = null
    try { (e.currentTarget as Element).releasePointerCapture(e.pointerId) } catch { /* 忽略 */ }
  }
  return (
    <div ref={rootRef} className="pp-float" style={{ left: box.x, top: box.y, width: box.w, height: box.h, zIndex: z }} onPointerDown={onFocus}>
      <div className="pp-float-bar" onPointerDown={begin('move')} onPointerMove={move} onPointerUp={end} onPointerCancel={end}>
        <span className="pp-float-title">{title}</span>
        <button className="pp-float-x" aria-label="关闭" onPointerDown={(e) => e.stopPropagation()} onClick={onClose}><CloseOutlined /></button>
      </div>
      <div className="pp-float-body">{children}</div>
      <div className="pp-float-resize" onPointerDown={begin('resize')} onPointerMove={move} onPointerUp={end} onPointerCancel={end} />
    </div>
  )
}
