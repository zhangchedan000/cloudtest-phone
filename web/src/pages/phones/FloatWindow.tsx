import { CloseOutlined } from '@ant-design/icons'
import { useEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react'

/**
 * 网页内的「浮窗」：手机投屏开在同一个页面里，可拖动、可缩放，点一下就置顶（zIndex 全由前端管，
 * 100% 管用，不像单独的浏览器弹窗会被别的程序挡住抢不到最前，踩坑 #182）。每台一个，可同时开好几个。
 *
 * 尺寸规矩（踩坑 #182，别再改成会自己缩的那种）：
 * - 窗口宽度永远按「画面真实宽高比」算出来，所以绝不留黑边——不管画面是竖是横。
 * - 打开就是竖手机那么大；用户拖角改过大小，记在 localStorage，下次打开就用记住的高度。
 * - 缩放时锁住比例（宽度跟着高度走），怎么拉都不出黑边。
 */
const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v))
const H_KEY = 'pp-float-h' // 记住用户喜欢的窗口高度（宽度按画面比例自动算，换台手机也不留黑）
function savedH(): number {
  try { const v = Number(localStorage.getItem(H_KEY)); if (v >= 360 && v <= 2000) return v } catch { /* 无痕模式等 */ }
  return clamp(window.innerHeight - 90, 440, 860)
}

export function FloatWindow({ title, index, z, onFocus, onClose, children }: {
  title: ReactNode
  index: number // 第几个打开的（用来错开初始位置，不叠在一起）
  z: number
  onFocus: () => void
  onClose: () => void
  children: ReactNode
}) {
  const rootRef = useRef<HTMLDivElement>(null)
  const aspect = useRef(0.47)      // 画面 宽/高（竖手机约 0.46，转横屏后会变大）
  const extra = useRef({ w: 46, h: 82 }) // 窗口比「画面区」多出来的边框：右侧功能栏 + 标题栏 + 底部导航栏
  // 按当前比例，给定高度算出不留黑边的宽度
  const widthFor = (h: number) => Math.round((h - extra.current.h) * aspect.current + extra.current.w)
  const [box, setBox] = useState(() => {
    const h = savedH()
    const w = widthFor(h)
    return {
      x: clamp(70 + index * 34, 8, Math.max(8, window.innerWidth - w - 8)),
      y: clamp(60 + index * 34, 8, Math.max(8, window.innerHeight - 120)),
      w, h,
    }
  })

  // 量一次：画面真实宽高比 + 窗口多出的边框尺寸，然后把宽度定准（只定宽，不动高，省得跳）
  const measure = (): boolean => {
    const root = rootRef.current
    if (!root) return false
    const wrap = root.querySelector<HTMLElement>('.pp-phone-wrap')
    const media = root.querySelector<HTMLImageElement | HTMLCanvasElement>('.pp-phone-screen img, .pp-phone-screen canvas')
    if (!wrap || !media) return false
    const iw = media instanceof HTMLImageElement ? media.naturalWidth : media.width
    const ih = media instanceof HTMLImageElement ? media.naturalHeight : media.height
    const ew = root.clientWidth - wrap.clientWidth
    const eh = root.clientHeight - wrap.clientHeight
    if (ew > 0 && eh > 0) extra.current = { w: ew, h: eh }
    if (!iw || !ih) return false // 画面还没加载好，比例先不算，继续等
    aspect.current = iw / ih
    setBox((b) => ({ ...b, w: widthFor(b.h) }))
    return true
  }
  // 开窗后等画面加载好，按真实比例把宽度定准。画面加载好之前一直等；加载好后再复核两次（转屏等）就收工，不反复折腾。
  useEffect(() => {
    let ticks = 0, okTimes = 0
    const t = setInterval(() => {
      if (measure()) okTimes++
      if (okTimes >= 3 || ++ticks > 40) clearInterval(t)
    }, 150)
    return () => clearInterval(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const drag = useRef<{ mode: 'move' | 'resize'; sx: number; sy: number; box: typeof box } | null>(null)
  const begin = (mode: 'move' | 'resize') => (e: PointerEvent) => {
    e.preventDefault()
    onFocus()
    drag.current = { mode, sx: e.clientX, sy: e.clientY, box }
    try { (e.currentTarget as Element).setPointerCapture(e.pointerId) } catch { /* 忽略 */ }
  }
  const move = (e: PointerEvent) => {
    const d = drag.current
    if (!d) return
    const dx = e.clientX - d.sx, dy = e.clientY - d.sy
    if (d.mode === 'move') {
      // 可以拖出边缘一点，但留住标题栏方便拖回来
      setBox({ ...d.box, x: clamp(d.box.x + dx, -d.box.w + 90, window.innerWidth - 90), y: clamp(d.box.y + dy, 0, window.innerHeight - 36) })
    } else {
      // 缩放：锁住画面比例，宽度永远跟高度走，绝不出黑边。横向拖得多就按横向算高度，否则按纵向。
      const byW = (d.box.w + dx - extra.current.w) / aspect.current + extra.current.h
      const byH = d.box.h + dy
      const h = clamp(Math.round(Math.abs(dx) > Math.abs(dy) ? byW : byH), 360, window.innerHeight - 8)
      setBox({ ...d.box, w: widthFor(h), h })
    }
  }
  const end = (e: PointerEvent) => {
    const wasResize = drag.current?.mode === 'resize'
    drag.current = null
    try { (e.currentTarget as Element).releasePointerCapture(e.pointerId) } catch { /* 忽略 */ }
    if (wasResize) { try { localStorage.setItem(H_KEY, String(box.h)) } catch { /* 忽略 */ } } // 记住这个大小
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
