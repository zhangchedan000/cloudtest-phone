import { CloseOutlined } from '@ant-design/icons'
import { useRef, useState, type PointerEvent, type ReactNode } from 'react'

/**
 * 网页内的「浮窗」：手机投屏开在同一个页面里，可拖动、可缩放，点一下就置顶（zIndex 全由前端管，
 * 100% 管用，不像单独的浏览器弹窗会被 Windows 挡住抢不到最前，踩坑 #182）。每台一个，可同时开好几个。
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
  const [box, setBox] = useState(() => {
    // 默认尺寸按竖屏手机的比例来（宽 ≈ 画面高×0.46 + 右侧功能栏），尽量少留黑边
    const h = Math.min(820, Math.max(460, window.innerHeight - 80))
    const w = Math.round((h - 80) * 0.46 + 48)
    return {
      x: clamp(70 + index * 34, 8, Math.max(8, window.innerWidth - w - 8)),
      y: clamp(64 + index * 34, 8, Math.max(8, window.innerHeight - 120)),
      w, h,
    }
  })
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
      setBox({ ...d.box, x: clamp(d.box.x + dx, -d.box.w + 80, window.innerWidth - 80), y: clamp(d.box.y + dy, 0, window.innerHeight - 40) })
    } else {
      setBox({ ...d.box, w: Math.max(260, d.box.w + dx), h: Math.max(360, d.box.h + dy) })
    }
  }
  const end = (e: PointerEvent) => {
    drag.current = null
    try { (e.currentTarget as Element).releasePointerCapture(e.pointerId) } catch { /* 忽略 */ }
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
