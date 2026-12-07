import { CloseOutlined } from '@ant-design/icons'
import { useEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react'

/**
 * 网页内的「浮窗」：手机投屏开在同一个页面里，可拖动、可缩放，点一下就置顶（zIndex 全由前端管，
 * 100% 管用，不像单独的浏览器弹窗会被别的程序挡住抢不到最前，踩坑 #182）。每台一个，可同时开好几个。
 *
 * 尺寸规矩（踩坑 #182，血泪教训，别再改成「加载后测量再变大小」那套——会出现「先长方形、再突然跳成竖屏」）：
 * - 打开即终态，宽度当场按固定的竖手机比例算出来，不测量、不跳、不留黑。
 * - 用户拖角改过大小，把高度记进 localStorage，下次打开沿用。
 * - 缩放时宽度永远跟着高度按同一比例走，怎么拉都是竖手机形状、不出黑边。
 */
const clamp = (v: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, v))
// 竖手机画面宽/高 ≈ 0.46；窗口比画面区多出来的边框：右侧功能栏 ≈ 44，标题栏+底部导航栏 ≈ 74。
// 用固定值当场算宽，开窗即准、零跳动（残余黑边只有几像素，肉眼看不出）。
const RATIO = 0.46, EXTRA_W = 44, EXTRA_H = 74
const widthForHeight = (h: number) => Math.round((h - EXTRA_H) * RATIO + EXTRA_W)

const H_KEY = 'pp-float-h' // 记住用户喜欢的窗口高度（宽度按比例自动算，换台手机也是竖手机形状）
const H_EVENT = 'pp-float-h' // 工具栏「单台投屏大小」滑块改了：开着的浮窗一起变
function savedHeight(): number {
  try { const v = Number(localStorage.getItem(H_KEY)); if (v >= 360 && v <= 2000) return v } catch { /* 无痕模式等 */ }
  return clamp(window.innerHeight - 90, 440, 860)
}

/** 单台投屏（浮窗）高度占窗口高度的百分比，给工具栏滑块用。 */
export const FLOAT_PCT_MIN = 40
export const FLOAT_PCT_MAX = 100
export function floatPct(): number {
  return clamp(Math.round((savedHeight() / (window.innerHeight - 8)) * 100), FLOAT_PCT_MIN, FLOAT_PCT_MAX)
}
/** 按百分比设单台投屏大小：记住，并让开着的浮窗马上跟着变。 */
export function setFloatPct(pct: number): void {
  const h = clamp(Math.round(((window.innerHeight - 8) * pct) / 100), 360, 2000)
  try { localStorage.setItem(H_KEY, String(h)) } catch { /* 忽略 */ }
  window.dispatchEvent(new CustomEvent(H_EVENT, { detail: h }))
}

export function FloatWindow({ title, index, z, onFocus, onClose, children }: {
  title: ReactNode
  index: number // 第几个打开的（用来错开初始位置，不叠在一起）
  z: number
  onFocus: () => void
  onClose: () => void
  children: ReactNode
}) {
  const [box, setBox] = useState(() => {
    const h = savedHeight()
    const w = widthForHeight(h)
    return {
      x: clamp(70 + index * 34, 8, Math.max(8, window.innerWidth - w - 8)),
      y: clamp(60 + index * 34, 8, Math.max(8, window.innerHeight - 120)),
      w, h,
    }
  })
  // 工具栏滑块改大小：开着的浮窗一起变（左上角不动，超出屏幕就往回挪）
  useEffect(() => {
    const on = (e: Event) => {
      const h = clamp((e as CustomEvent<number>).detail, 360, window.innerHeight - 8)
      const w = widthForHeight(h)
      setBox((b) => ({ x: clamp(b.x, 8, Math.max(8, window.innerWidth - w - 8)), y: clamp(b.y, 0, Math.max(0, window.innerHeight - h)), w, h }))
    }
    window.addEventListener(H_EVENT, on)
    return () => window.removeEventListener(H_EVENT, on)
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
      // 缩放：宽度永远跟着高度按同一比例走，始终是竖手机形状、不出黑边。
      // 横向拖得多就按横向反推高度，否则按纵向，手感跟手。
      const hByW = (d.box.w + dx - EXTRA_W) / RATIO + EXTRA_H
      const hByH = d.box.h + dy
      const h = clamp(Math.round(Math.abs(dx) > Math.abs(dy) ? hByW : hByH), 360, window.innerHeight - 8)
      setBox({ ...d.box, w: widthForHeight(h), h })
    }
  }
  const end = (e: PointerEvent) => {
    const wasResize = drag.current?.mode === 'resize'
    drag.current = null
    try { (e.currentTarget as Element).releasePointerCapture(e.pointerId) } catch { /* 忽略 */ }
    if (wasResize) { try { localStorage.setItem(H_KEY, String(box.h)) } catch { /* 忽略 */ } } // 记住这个大小
  }
  return (
    <div className="pp-float" style={{ left: box.x, top: box.y, width: box.w, height: box.h, zIndex: z }} onPointerDown={onFocus}>
      <div className="pp-float-bar" onPointerDown={begin('move')} onPointerMove={move} onPointerUp={end} onPointerCancel={end}>
        <span className="pp-float-title">{title}</span>
        <button className="pp-float-x" aria-label="关闭" onPointerDown={(e) => e.stopPropagation()} onClick={onClose}><CloseOutlined /></button>
      </div>
      <div className="pp-float-body">{children}</div>
      <div className="pp-float-resize" onPointerDown={begin('resize')} onPointerMove={move} onPointerUp={end} onPointerCancel={end} />
    </div>
  )
}
