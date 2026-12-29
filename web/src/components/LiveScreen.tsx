import { LoadingOutlined } from '@ant-design/icons'
import { useEffect, useRef, useState, type MouseEvent, type PointerEvent } from 'react'
import { LiveTouch } from './liveTouch'
import { apiUrl, authHeaders, screenshot, type InputRequest } from '@/data/api'
import { useWorkspace } from '@/data/store'
import { playStream, videoSupported } from './h264'

type VideoState = 'off' | 'connecting' | 'playing' | 'failed'

/** 画质档位：分辨率（相对手机原分辨率）+ 码率。网慢选流畅，局域网可以选高清。 */
export const QUALITIES = {
  smooth: { label: '流畅', scale: 1 / 3, bitRate: 800_000 },
  normal: { label: '标准', scale: 1 / 2, bitRate: 2_000_000 },
  hd: { label: '高清', scale: 1, bitRate: 6_000_000 }
} as const
export type Quality = keyof typeof QUALITIES
const QUALITY_KEY = 'pp-stream-quality'
function savedQuality(): Quality {
  try { const q = localStorage.getItem(QUALITY_KEY); if (q && q in QUALITIES) return q as Quality } catch { /* 无痕模式等 */ }
  return 'normal'
}

// 实时拖拽（dobox 那样鼠标跟手，踩坑 #186）：右键按下在手机里按下真手指、鼠标移动实时跟手、松开抬手。
// 实机验证（手机-3）：忠实流 + 按下后先按住 DRAG_HOLD_MS（手指停在图标上触发长按拾取）再开始跟手，
// 能把 App 从抽屉拎到桌面。按住期间不送移动，手指就停在起点，和真手机「长按拎起再拖」一个道理。
const LIVE_DRAG = true

type Size = { w: number; h: number }
// 每台手机截图拿到的真实分辨率（这次打开页面期间记着）：再打开同一台时不用等截图就知道，点击坐标、视频尺寸马上能用。
const knownDevice = new Map<string, Size>()
/** 视频尺寸的「预估」：截图还没回来时先用它开视频（只影响视频清晰度，不影响点击坐标）。先用记下的真实值，再用机型分辨率。 */
function sizeHint(id: string, values: Record<string, unknown> | undefined): Size | undefined {
  const known = knownDevice.get(id)
  if (known) return known
  const r = values?.resolution as { w?: unknown; h?: unknown } | undefined
  const w = Number(r?.w), h = Number(r?.h)
  return w > 0 && h > 0 ? { w, h } : undefined
}
/** 两个尺寸是不是基本一样（不管横竖）：一样就不为了它重连视频。 */
function sameSize(a: Size, b: Size): boolean {
  const la = Math.max(a.w, a.h), sa = Math.min(a.w, a.h), lb = Math.max(b.w, b.h), sb = Math.min(b.w, b.h)
  return Math.abs(sa / la - sb / lb) < 0.01 && Math.abs(la - lb) / lb < 0.05
}
const DRAG_HOLD_MS = 480 // 按住多久算拎起（实测 0.5s 稳；小于桌面长按阈值拎不起来）

/**
 * 运行中设备的实时画面。
 * - 大屏：视频流（H.264 + 浏览器 WebCodecs 解码），浏览器不支持或连不上时退回定时截屏（1 秒一张）。
 * - 卡片小图：定时截屏（5 秒一张）。
 * 在画面上点一下 = 点击，按住拖动 = 滑动。坐标按手机的真实分辨率换算，画面缩放多少都点得准。
 */
export function LiveScreen({ id, size, onReady }: { id: string; size: 'thumb' | 'large'; onReady?: () => void }) {
  const ws = useWorkspace()
  // 滚轮监听只在 size/device/id 变时重绑：用 ref 拿最新的 ws（群控跟随列表等会变），不然发给的是旧名单
  const wsRef = useRef(ws)
  wsRef.current = ws
  const [tick, setTick] = useState(0)
  const [loaded, setLoaded] = useState(false)
  const [failed, setFailed] = useState(false)
  // 手机真实分辨率（点击坐标按它算）：只认截图给的真实值；这次打开页面期间截过图的手机直接用记下的值
  const [device, setDevice] = useState<Size | undefined>(() => knownDevice.get(id))
  const [video, setVideo] = useState<VideoState>(size === 'large' && videoSupported() ? 'connecting' : 'off')
  const [videoError, setVideoError] = useState('')
  // 同一台手机的画面在别的窗口也开着：两边会互相顶掉，这边退回截图，不再反复抢
  const [videoBusy, setVideoBusy] = useState(false)
  const [quality, setQuality] = useState<Quality>(savedQuality)
  // 视频连上了不等于画面出来了：第一帧解出来之前继续显示截图，免得一打开是黑屏
  const [gotFrame, setGotFrame] = useState(false)
  const down = useRef<{ x: number; y: number; landscape: boolean; at: number; moveAt: number; right: boolean } | null>(null)
  // 右键实时拖拽会话（dobox 那样鼠标跟手，踩坑 #186）：按下开 dragstart，移动实时发 dragmove，松开 dragend。
  // mode: pending=还在开；stream=小助手支持、走实时流；fallback=老小助手不支持、松手时退回一次性 draganddrop。
  // 左键正在进行的实时跟手（liveTouch.ts，踩坑 #284）
  const live = useRef<LiveTouch | undefined>(undefined)
  const dragSess = useRef<{ mode: 'pending' | 'stream' | 'fallback'; start: Promise<unknown>; sx: number; sy: number; moved: boolean; lastSent: number; downAt: number } | null>(null)
  const canvas = useRef<HTMLCanvasElement>(null)
  const rootRef = useRef<HTMLDivElement>(null)
  const imgRef = useRef<HTMLImageElement>(null)
  // 鼠标滚轮滚动：累积滚动量、节流成一次滑动手势发给手机（见下方 useEffect）
  const wheelAcc = useRef(0)
  const wheelTimer = useRef<number | undefined>(undefined)
  const lastWheel = useRef<{ el: HTMLElement; clientX: number; clientY: number } | null>(null)
  const wantVideo = video === 'connecting' || video === 'playing'

  // 截屏：视频画面出来以后不再截；否则大屏 1 秒、小图 5 秒一张，上一张取回来才请求下一张。
  // 要的是缩小的 JPEG（大屏 540 宽、小图 270 宽），比原图 PNG 小十倍左右，国内直连也能很快出来；
  // 手机真实分辨率从响应头拿（点击坐标、视频尺寸都按它算）。
  const [shot, setShot] = useState<string>()
  const shotRef = useRef<string | undefined>(undefined)
  useEffect(() => {
    // 视频出来以后不再截图；但真实分辨率还没拿到时这张截图不能停（点击坐标要靠它，视频现在不等截图、可能先出来）
    if (video === 'playing' && gotFrame && device) return
    const abort = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    void screenshot(id, tick, size === 'large' ? 540 : 270, abort.signal)
      .then(({ url, device: d }) => {
        if (shotRef.current) URL.revokeObjectURL(shotRef.current)
        shotRef.current = url
        setShot(url)
        setLoaded(true)
        setFailed(false)
        if (d) { knownDevice.set(id, d); setDevice((prev) => prev ?? d) }
      })
      .catch(() => { if (!abort.signal.aborted) setFailed(true) })
      .finally(() => { if (!abort.signal.aborted) timer = setTimeout(() => setTick((t) => t + 1), size === 'large' ? 1000 : 5000) })
    return () => { abort.abort(); if (timer) clearTimeout(timer) }
  }, [id, tick, size, video, gotFrame, device])
  useEffect(() => () => { if (shotRef.current) URL.revokeObjectURL(shotRef.current) }, [])

  // 视频尺寸：以前要等第一张截图回来（知道分辨率）才开视频，白等 0.3~1 秒；现在先按预估尺寸（上次记下的真实值 / 机型分辨率）
  // 和截图同时开。截图回来发现预估差得多（手机改过分辨率）才按真实值重开一次。
  const phone = ws.phones.find((p) => p.id === id)
  const hint = sizeHint(id, phone ? ws.modelOf(phone)?.values : undefined)
  const [streamDims, setStreamDims] = useState<{ id: string; size: Size }>()
  useEffect(() => {
    const want = device ?? hint
    if (!want) return
    setStreamDims((prev) => {
      if (!prev || prev.id !== id) return { id, size: want }
      if (!device || sameSize(prev.size, device)) return prev
      return { id, size: device }
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, device, hint?.w, hint?.h])
  const dims = streamDims && streamDims.id === id ? streamDims.size : undefined

  // 视频流：按画质档位要视频；180 秒到时间自动重连，换档位立即重连。
  useEffect(() => {
    if (!wantVideo || !dims || !canvas.current) return
    const abort = new AbortController()
    const el = canvas.current
    const q = QUALITIES[quality]
    const w = Math.round(dims.w * q.scale)
    const h = Math.round(dims.h * q.scale)
    setVideoBusy(false)
    void (async () => {
      let short = 0 // 连续几次「刚连上就断」
      while (!abort.signal.aborted) {
        try {
          setVideo('playing')
          // 手机可能在别的服务器上：地址和口令按手机所在的服务器
          const path = `/phones/${id}/stream?w=${w}&h=${h}&br=${q.bitRate}`
          const began = Date.now()
          await playStream(apiUrl(path), authHeaders(path), el, abort.signal, () => { setGotFrame(true); setLandscape(el.width > el.height) })
          if (abort.signal.aborted) return
          // 正常结束（180 秒到时、转屏）马上重连；刚连上就断多半是别的窗口也在看这台、把这边顶掉了：
          // 退避重连，连续 4 次就停，改用截图（以前立刻重连，两个窗口互相踢个不停、白耗 CPU）
          if (Date.now() - began >= 2000) {
            short = 0
            continue
          }
          short++
          if (short >= 4) {
            setVideoBusy(true)
            setVideo('failed')
            return
          }
          await new Promise((r) => setTimeout(r, Math.min(1000 * 2 ** short, 8000)))
        } catch (error) {
          if (abort.signal.aborted) return
          setVideoError((error as Error).message)
          setVideo('failed')
          return
        }
      }
    })()
    return () => abort.abort()
  }, [id, dims, wantVideo, quality])

  // 画面实际是横的还是竖的（转屏以后视频 / 截图是横的，见管家 rotate.go）
  const [landscape, setLandscape] = useState(false)
  const frameSize = (el: HTMLElement) => el instanceof HTMLCanvasElement ? { w: el.width, h: el.height } : el instanceof HTMLImageElement ? { w: el.naturalWidth, h: el.naturalHeight } : { w: 0, h: 0 }
  const toDevice = (el: HTMLElement | null, clientX: number, clientY: number) => {
    if (!device || !el) return undefined
    // 画面横竖和手机分辨率不一致时按转过来的宽高算
    const f = frameSize(el)
    const land = f.w > 0 && f.h > 0 && f.w > f.h
    const dw = land === (device.w > device.h) ? device.w : device.h
    const dh = land === (device.w > device.h) ? device.h : device.w
    // object-fit: contain 会留黑边：按画面实际占的区域算
    const r = el.getBoundingClientRect()
    let left = r.left, top = r.top, width = r.width, height = r.height
    if (f.w > 0 && f.h > 0) {
      const scale = Math.min(r.width / f.w, r.height / f.h)
      width = f.w * scale; height = f.h * scale
      left += (r.width - width) / 2; top += (r.height - height) / 2
    }
    const clamp = (v: number, max: number) => Math.min(max, Math.max(0, Math.round(v)))
    return {
      x: clamp(((clientX - left) / width) * dw, dw),
      y: clamp(((clientY - top) / height) * dh, dh),
      landscape: land, dh
    }
  }

  // 鼠标滚轮 → 手机里真实滑动手势（跟键盘打字一个道理：PC 上滚，手机里真实执行）。
  // React 的 onWheel 是被动监听、preventDefault 无效，所以用原生非被动监听。累积滚动量、70ms 批量发一次滑动。
  useEffect(() => {
    const root = rootRef.current
    if (!root || size !== 'large' || !device) return
    const activeMedia = () => [canvas.current, imgRef.current].find((x) => x && frameSize(x).w > 0) as HTMLElement | undefined
    const flush = () => {
      wheelTimer.current = undefined
      const acc = wheelAcc.current; wheelAcc.current = 0
      const lw = lastWheel.current
      if (!acc || !lw) return
      const p = toDevice(lw.el, lw.clientX, lw.clientY)
      if (!p) return
      const dh = p.dh
      // acc 已归一化成「像素」量。映射成设备上的滑动距离：温和些、别一次冲 3/4 屏（冲过头=跳）。
      const dist = Math.min(dh * 0.5, Math.max(dh * 0.06, Math.abs(acc) * dh / 800))
      const fingerUp = acc > 0           // 滚轮下滚=想看下面内容=手指向上滑
      const midY = dh / 2, half = dist / 2
      const cy = (v: number) => Math.min(dh, Math.max(0, Math.round(v)))
      // 时长跟距离走（约 2.3 像素/ms）：让它更像「拖动」而不是「甩动」，减少安卓惯性滚动冲过头。
      const durationMs = Math.min(450, Math.max(140, Math.round(dist / 2.3)))
      void wsRef.current.input(id, {
        kind: 'swipe', x: p.x, y: cy(fingerUp ? midY + half : midY - half),
        x2: p.x, y2: cy(fingerUp ? midY - half : midY + half), durationMs, landscape: p.landscape
      }).then(() => setTick((t) => t + 1)).catch(() => {})
    }
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      const el = activeMedia()
      if (!el) return
      // 不同鼠标/触控板/系统的 deltaY 单位不一样（0=像素 1=行 2=页），统一成像素，映射才一致（修「不准」）。
      const unit = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 800 : 1
      wheelAcc.current += e.deltaY * unit
      lastWheel.current = { el, clientX: e.clientX, clientY: e.clientY }
      if (!wheelTimer.current) wheelTimer.current = window.setTimeout(flush, 70)
    }
    root.addEventListener('wheel', onWheel, { passive: false })
    return () => { root.removeEventListener('wheel', onWheel); if (wheelTimer.current) { clearTimeout(wheelTimer.current); wheelTimer.current = undefined } }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [size, device, id])

  const interactive = size === 'large'
  // 打开手机窗口就先把手机里的滑动工具起好，第一下拖动 / 滚轮不用等一两秒；关窗口时松开没松的手指
  useEffect(() => {
    if (!interactive || !device) return
    void wsRef.current.input(id, { kind: 'touchwarm', x: 0, y: 0 }).catch(() => {})
    return () => { live.current?.cancel(); live.current = undefined }
  }, [interactive, device, id])
  // 鼠标分工：
  //   左键 点一下=点击；左键 拖动=滑动，手机里的手指实时跟着鼠标走（走框架注入、不是真触摸屏，桌面不会误弹菜单，踩坑 #181 / #284）。
  //   右键 点一下=长按（开长按菜单 / 图标快捷方式 / 选中文字）。
  //   右键 拖动=「按住再拖」= 拎起图标拖走（把 App 从抽屉拖到桌面、挪图标，走安卓 input draganddrop，踩坑 #184）。
  const pointer = interactive ? {
    // 按下就「捕获」这根指针：之后即使拖出画面外，移动和松手也还归这里，拖动跟手不丢
    onPointerDown: (event: PointerEvent<HTMLElement>) => {
      if (event.button !== 0 && event.button !== 2) return // 只处理左键和右键
      const p = toDevice(event.currentTarget, event.clientX, event.clientY)
      if (!p) return
      down.current = { x: p.x, y: p.y, landscape: p.landscape, at: Date.now(), moveAt: 0, right: event.button === 2 }
      try { event.currentTarget.setPointerCapture(event.pointerId) } catch { /* 忽略 */ }
      if (event.button === 2 && LIVE_DRAG) {
        // 右键：当场在手机里按下一个真手指，开实时拖拽会话（跟手）
        const sess = { mode: 'pending' as 'pending' | 'stream' | 'fallback', sx: p.x, sy: p.y, moved: false, lastSent: 0, downAt: Date.now(), start: Promise.resolve() as Promise<unknown> }
        sess.start = ws.input(id, { kind: 'dragstart', x: p.x, y: p.y, landscape: p.landscape })
          .then(() => { if (dragSess.current === sess && sess.mode === 'pending') sess.mode = 'stream' })
          .catch(() => { if (dragSess.current === sess) sess.mode = 'fallback' }) // 老小助手不支持：松手时走一次性兜底
        dragSess.current = sess
      }
    },
    // 挡掉浏览器自己的右键菜单
    onContextMenu: (event: MouseEvent<HTMLElement>) => { event.preventDefault() },
    onPointerMove: (event: PointerEvent<HTMLElement>) => {
      const d = down.current
      if (!d) return
      const p = toDevice(event.currentTarget, event.clientX, event.clientY)
      if (!p) return
      // 记录「真正开始拖」的时刻（左键滑动时长用；按住不动那段不算）
      if (!d.moveAt && Math.hypot(p.x - d.x, p.y - d.y) >= 8) d.moveAt = Date.now()
      // 右键拖拽：实时把鼠标位置发给手机，节流 ~25ms
      if (!d.right) {
        const at = performance.now()
        if (live.current) live.current.move(p, at)
        else if (Math.hypot(p.x - d.x, p.y - d.y) >= 24) { // 够 24px 才算拖，不然还是点击
          const t = new LiveTouch((req) => wsRef.current.input(id, req), d, at - Math.min(60, Math.max(8, Date.now() - d.moveAt)))
          t.move(p, at)
          live.current = t
        }
        return
      }
      const sess = dragSess.current
      if (d.right && sess) {
        if (Math.hypot(p.x - sess.sx, p.y - sess.sy) >= 8) sess.moved = true
        const now = Date.now()
        // 先按住 DRAG_HOLD_MS（手指停在起点、不送移动）把图标拎起来，之后再实时跟手，节流 ~25ms
        if (sess.mode === 'stream' && now - sess.downAt >= DRAG_HOLD_MS && now - sess.lastSent >= 25) {
          sess.lastSent = now
          void ws.input(id, { kind: 'dragmove', x: p.x, y: p.y, landscape: p.landscape }).catch(() => {})
        }
      }
    },
    onPointerUp: (event: PointerEvent<HTMLElement>) => {
      const start = down.current
      const end = toDevice(event.currentTarget, event.clientX, event.clientY)
      down.current = null
      try { event.currentTarget.releasePointerCapture(event.pointerId) } catch { /* 忽略 */ }
      if (!start) return
      if (start.right) {
        const sess = dragSess.current
        dragSess.current = null
        const ex = end ? end.x : start.x, ey = end ? end.y : start.y
        const moved = Math.hypot(ex - start.x, ey - start.y)
        // 一次性拖拽（稳的那条，踩坑 #184）：点一下=长按（0.6s 原地 swipe），拖=拎起拖走（1.8s draganddrop）
        const oneShot = () => {
          const req: InputRequest = moved < 24
            ? { kind: 'swipe', x: start.x, y: start.y, x2: start.x, y2: start.y, durationMs: 600, landscape: start.landscape }
            : { kind: 'drag', x: start.x, y: start.y, x2: ex, y2: ey, durationMs: 1800, landscape: start.landscape }
          void ws.input(id, req).then(() => setTick((t) => t + 1)).catch(() => {})
        }
        if (!sess) { oneShot(); return } // 没开实时流（LIVE_DRAG 关）：走一次性
        // 等 dragstart 落定再收尾：支持实时流就 dragend；老小助手不支持就退回一次性
        void sess.start.finally(() => {
          if (sess.mode === 'fallback') oneShot()
          else void ws.input(id, { kind: 'dragend', x: ex, y: ey, landscape: start.landscape }).then(() => setTick((t) => t + 1)).catch(() => {})
        })
        return
      }
      // 左键：拖过就松手；没连上实时跟手的退回老办法（一次性滑动）。没划够 24px=点击
      const t = live.current
      live.current = undefined
      if (t) t.end(end, performance.now())
      if (!end) return
      const moved = Math.hypot(end.x - start.x, end.y - start.y)
      const dragMs = Math.min(600, Math.max(60, Date.now() - (start.moveAt || start.at)))
      if (t) {
        void t.done.then((ok) => (ok || moved < 24 ? undefined
          : ws.input(id, { kind: 'swipe', x: start.x, y: start.y, x2: end.x, y2: end.y, durationMs: dragMs, landscape: start.landscape })))
          .then(() => setTick((n) => n + 1)).catch(() => {})
        return
      }
      const req: InputRequest = moved < 24
        ? { kind: 'tap', x: start.x, y: start.y, landscape: start.landscape }
        : { kind: 'swipe', x: start.x, y: start.y, x2: end.x, y2: end.y, durationMs: dragMs, landscape: start.landscape }
      void ws.input(id, req).then(() => setTick((t) => t + 1))
    },
    onPointerCancel: (event: PointerEvent<HTMLElement>) => {
      down.current = null
      live.current?.cancel(); live.current = undefined
      try { event.currentTarget.releasePointerCapture(event.pointerId) } catch { /* 忽略 */ }
      const sess = dragSess.current
      if (sess) { dragSess.current = null; void sess.start.finally(() => { void ws.input(id, { kind: 'dragend', x: sess.sx, y: sess.sy }).catch(() => {}) }) }
    }
  } : {}

  const showVideo = video === 'playing' && gotFrame
  useEffect(() => { if (showVideo) onReady?.() }, [showVideo, onReady])
  return (
    <div className={`pp-live${landscape ? ' pp-live-landscape' : ''}`} ref={rootRef}>
      {!showVideo && shot && (
        <img
          ref={imgRef}
          className="pp-live-img"
          src={shot}
          alt=""
          draggable={false}
          style={{ visibility: loaded ? 'visible' : 'hidden', cursor: interactive ? 'pointer' : 'default' }}
          // 旧版管家程序不给真实分辨率的响应头，但那时返回的是原图，图片尺寸就是手机分辨率
          onLoad={(e) => { const el = e.currentTarget; if (el.naturalWidth) { onReady?.(); setDevice((d) => d ?? { w: el.naturalWidth, h: el.naturalHeight }); if (!showVideo) setLandscape(el.naturalWidth > el.naturalHeight) } }}
          {...pointer}
        />
      )}
      {wantVideo && <canvas ref={canvas} className="pp-live-img" style={{ display: showVideo ? undefined : 'none', cursor: 'pointer' }} {...pointer} />}
      {!loaded && !showVideo && <div className="pp-phone-off">{failed ? <span>画面还没出来（可能在开机）</span> : <><LoadingOutlined /><span>加载画面…</span></>}</div>}
      {showVideo && (
        <div className="pp-live-quality">
          {(Object.keys(QUALITIES) as Quality[]).map((k) => (
            <button key={k} type="button" className={k === quality ? 'on' : ''} onClick={() => { setQuality(k); try { localStorage.setItem(QUALITY_KEY, k) } catch { /* 忽略 */ } }}>
              {QUALITIES[k].label}
            </button>
          ))}
        </div>
      )}
      {video === 'failed' && size === 'large' && <div className="pp-live-note" title={videoError}>{videoBusy ? '这台手机的画面在别的窗口开着，这里改用截图' : '视频流不可用，已改用截图'}</div>}
    </div>
  )
}
