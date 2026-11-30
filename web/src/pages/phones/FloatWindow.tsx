import { CloseOutlined } from '@ant-design/icons'
import { useEffect, useRef, useState, type PointerEvent, type ReactNode } from 'react'

/**
 * 网页内的「浮窗」：手机投屏开在同一个页面里，可拖动、可缩放，点一下就置顶（zIndex 全由前端管，
 * 100% 管用，不像单独的浏览器弹窗会被 Windows 挡住抢不到最前，踩坑 #182）。每台一个，可同时开好几个。
 * 「自适应」：开窗后、以及每次缩放结束，自动量画面四周的黑边（object-fit:contain 留下的空白），
 * 把窗口缩到正好贴住画面——不管画面是竖是横都对，绝不留黑边。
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
    // 初始按竖屏手机大概比例，画面一加载好就自动吸附去黑边
    const h = clamp(window.innerHeight - 80, 460, 820)
    const w = Math.round((h - 80) * 0.46 + 48)
    return {
      x: clamp(70 + index * 34, 8, Math.max(8, window.innerWidth - w - 8)),
      y: clamp(64 + index * 34, 8, Math.max(8, window.innerHeight - 120)),
      w, h,
    }
  })

  // 量画面区（.pp-phone-wrap）里 object-fit:contain 留下的黑边：左右共多少、上下共多少
  const blackEdges = (): { bw: number; bh: number } | null => {
    const root = rootRef.current
    if (!root) return null
    const wrap = root.querySelector<HTMLElement>('.pp-phone-wrap')
    const media = root.querySelector<HTMLImageElement | HTMLCanvasElement>('.pp-phone-screen img, .pp-phone-screen canvas')
    if (!wrap || !media) return null
    const iw = media instanceof HTMLImageElement ? media.naturalWidth : media.width
    const ih = media instanceof HTMLImageElement ? media.naturalHeight : media.height
    const w = wrap.clientWidth, h = wrap.clientHeight
    if (!iw || !ih || !w || !h) return null
    const scale = Math.min(w / iw, h / ih)
    return { bw: w - iw * scale, bh: h - ih * scale }
  }
  // 吸附：哪边有黑就把窗口往那个方向缩，缩到正好贴住画面。返回是否已经贴紧（无黑边）。
  const snap = (): boolean => {
    const e = blackEdges()
    if (!e) return false
    if (e.bw > 3) { setBox((b) => ({ ...b, w: Math.max(240, Math.round(b.w - e.bw)) })); return false }
    if (e.bh > 3) { setBox((b) => ({ ...b, h: Math.max(320, Math.round(b.h - e.bh)) })); return false }
    return true
  }
  // 开窗后反复吸附，直到画面加载好并贴紧
  useEffect(() => {
    let tries = 0
    const t = setInterval(() => { if (snap() || ++tries > 60) clearInterval(t) }, 150)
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
      setBox({ ...d.box, x: clamp(d.box.x + dx, -d.box.w + 80, window.innerWidth - 80), y: clamp(d.box.y + dy, 0, window.innerHeight - 40) })
    } else {
      // 缩放时自由拉（跟手），松手后再吸附去黑边
      setBox({ ...d.box, w: clamp(d.box.w + dx, 240, window.innerWidth - 8), h: clamp(d.box.h + dy, 360, window.innerHeight - 8) })
    }
  }
  const end = (e: PointerEvent) => {
    const wasResize = drag.current?.mode === 'resize'
    drag.current = null
    try { (e.currentTarget as Element).releasePointerCapture(e.pointerId) } catch { /* 忽略 */ }
    if (wasResize) { // 缩放结束：吸附去黑边
      let n = 0
      const t = setInterval(() => { if (snap() || ++n > 12) clearInterval(t) }, 80)
    }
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
