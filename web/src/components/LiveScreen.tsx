import { LoadingOutlined } from '@ant-design/icons'
import { useEffect, useRef, useState, type PointerEvent } from 'react'
import { api, apiUrl, authHeaders, screenshot, type InputRequest } from '@/data/api'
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

/**
 * 运行中设备的实时画面。
 * - 大屏：视频流（H.264 + 浏览器 WebCodecs 解码），浏览器不支持或连不上时退回定时截屏（1 秒一张）。
 * - 卡片小图：定时截屏（5 秒一张）。
 * 在画面上点一下 = 点击，按住拖动 = 滑动。坐标按手机的真实分辨率换算，画面缩放多少都点得准。
 */
export function LiveScreen({ id, size }: { id: string; size: 'thumb' | 'large' }) {
  const ws = useWorkspace()
  const [tick, setTick] = useState(0)
  const [loaded, setLoaded] = useState(false)
  const [failed, setFailed] = useState(false)
  const [device, setDevice] = useState<{ w: number; h: number }>()
  const [video, setVideo] = useState<VideoState>(size === 'large' && videoSupported() ? 'connecting' : 'off')
  const [videoError, setVideoError] = useState('')
  // 同一台手机的画面在别的窗口也开着：两边会互相顶掉，这边退回截图，不再反复抢
  const [videoBusy, setVideoBusy] = useState(false)
  const [quality, setQuality] = useState<Quality>(savedQuality)
  // 视频连上了不等于画面出来了：第一帧解出来之前继续显示截图，免得一打开是黑屏
  const [gotFrame, setGotFrame] = useState(false)
  const down = useRef<{ x: number; y: number; landscape: boolean; at: number; moveAt: number; streaming: boolean; lastX: number; lastY: number } | null>(null)
  // 实时拖动的发送器：同一时刻只有一个请求在飞；按下/抬起必达并保序，中间的移动只留最新（合并），网慢也不会堆积
  const inputQ = useRef<{ busy: boolean; move: InputRequest | null; acts: InputRequest[] }>({ busy: false, move: null, acts: [] })
  // 这台手机里的小助手支不支持「实时跟手拖动」：undefined=还没探测好（先按老的滑动来），true=支持，false=旧小助手（手机没重启过），退回老滑动
  const streamable = useRef<boolean | undefined>(undefined)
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
    if (video === 'playing' && gotFrame) return
    const abort = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    void screenshot(id, tick, size === 'large' ? 540 : 270, abort.signal)
      .then(({ url, device: d }) => {
        if (shotRef.current) URL.revokeObjectURL(shotRef.current)
        shotRef.current = url
        setShot(url)
        setLoaded(true)
        setFailed(false)
        if (d) setDevice((prev) => prev ?? d)
      })
      .catch(() => { if (!abort.signal.aborted) setFailed(true) })
      .finally(() => { if (!abort.signal.aborted) timer = setTimeout(() => setTick((t) => t + 1), size === 'large' ? 1000 : 5000) })
    return () => { abort.abort(); if (timer) clearTimeout(timer) }
  }, [id, tick, size, video, gotFrame])
  useEffect(() => () => { if (shotRef.current) URL.revokeObjectURL(shotRef.current) }, [])

  // 视频流：先靠一张截图知道手机分辨率，再按画质档位要视频；180 秒到时间自动重连，换档位立即重连。
  useEffect(() => {
    if (!wantVideo || !device || !canvas.current) return
    const abort = new AbortController()
    const el = canvas.current
    const q = QUALITIES[quality]
    const w = Math.round(device.w * q.scale)
    const h = Math.round(device.h * q.scale)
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
  }, [id, device, wantVideo, quality])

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
      void ws.input(id, {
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
  // 探测这台手机里的小助手支不支持「实时跟手拖动」：发一个空的 touchup（没按下时什么都不做）。
  // 成功=新小助手，用实时拖动；报错=旧小助手（手机还没重启过），退回老的「松手一次性滑」，功能不受影响。
  useEffect(() => {
    if (!interactive || !device) return
    let alive = true
    streamable.current = undefined
    api.input(id, { kind: 'touchup' })
      .then(() => { if (alive) streamable.current = true })
      .catch(() => { if (alive) streamable.current = false })
    return () => { alive = false }
  }, [interactive, device, id])

  // 实时拖动：手指动过门槛就「按下 → 跟手移动 → 抬手」，画面跟着鼠标走，而且手指一直在动，绝不会被安卓
  // 当成「原地长按」弹出壁纸/小组件菜单（踩坑 #181）。点击仍是原子 tap；旧小助手则退回老的松手滑动。
  // 发送器：同一刻只有一个请求在飞，按下/抬起必达保序，中间移动只留最新一条（合并），网慢也不堆积。
  const DRAG_START = 30 // 设备像素：动了这么多才算「拖动」。≥30 保证第一步就跨过安卓触摸门槛（各机型 slop ~16~28px），绝不误判长按；<30 当点击
  const drainInput = () => {
    const q = inputQ.current
    if (q.busy) return
    let next: InputRequest | null = null
    if (q.acts.length) next = q.acts.shift() ?? null
    else if (q.move) { next = q.move; q.move = null }
    if (!next) return
    q.busy = true
    void api.input(id, next).catch(() => {}).finally(() => { q.busy = false; drainInput() })
  }
  const act = (req: InputRequest) => { inputQ.current.acts.push(req); drainInput() }       // 必达、保序
  const queueMove = (req: InputRequest) => { inputQ.current.move = req; drainInput() }      // 只留最新
  const pointer = interactive ? {
    // 按下就「捕获」这根指针：之后即使拖出画面外，移动和松手也还归这里，拖动跟手不丢
    onPointerDown: (event: PointerEvent<HTMLElement>) => {
      const p = toDevice(event.currentTarget, event.clientX, event.clientY)
      if (!p) return
      down.current = { x: p.x, y: p.y, landscape: p.landscape, at: Date.now(), moveAt: 0, streaming: false, lastX: p.x, lastY: p.y }
      try { event.currentTarget.setPointerCapture(event.pointerId) } catch { /* 忽略 */ }
    },
    onPointerMove: (event: PointerEvent<HTMLElement>) => {
      const d = down.current
      if (!d) return
      const p = toDevice(event.currentTarget, event.clientX, event.clientY)
      if (!p) return
      d.lastX = p.x; d.lastY = p.y
      if (!d.moveAt && Math.hypot(p.x - d.x, p.y - d.y) >= DRAG_START) d.moveAt = Date.now() // 开始拖的时刻（两种模式都用）
      if (streamable.current !== true) return // 旧小助手/还没探测好：拖的过程不发，松手时再按老办法滑
      if (!d.streaming) {
        if (!d.moveAt) return
        d.streaming = true
        // 从起点按下，并在同一条命令里立刻迈到当前点（已 ≥30px）：按下+第一步服务端一口气做完，
        // 不受网络延迟影响，手指绝不会停在起点被当成长按。
        act({ kind: 'touchdown', x: d.x, y: d.y, x2: p.x, y2: p.y, landscape: d.landscape })
      } else {
        queueMove({ kind: 'touchmove', x: p.x, y: p.y, landscape: p.landscape }) // 跟手移动
      }
    },
    onPointerUp: (event: PointerEvent<HTMLElement>) => {
      const d = down.current
      down.current = null
      try { event.currentTarget.releasePointerCapture(event.pointerId) } catch { /* 忽略 */ }
      if (!d) return
      const end = toDevice(event.currentTarget, event.clientX, event.clientY) ?? { x: d.lastX, y: d.lastY, landscape: d.landscape }
      if (d.streaming) {
        // 实时拖动：先精确移到松手点，再抬手
        inputQ.current.move = null
        act({ kind: 'touchmove', x: end.x, y: end.y, landscape: end.landscape })
        act({ kind: 'touchup', landscape: end.landscape })
      } else {
        // 没走实时拖动（旧小助手，或没动够）：按老办法——点击发 tap、拖动发一次 swipe
        const moved = Math.hypot(end.x - d.x, end.y - d.y)
        if (moved < 30) {
          void ws.input(id, { kind: 'tap', x: d.x, y: d.y, landscape: d.landscape })
        } else {
          const dragMs = Math.min(600, Math.max(60, Date.now() - (d.moveAt || d.at)))
          void ws.input(id, { kind: 'swipe', x: d.x, y: d.y, x2: end.x, y2: end.y, durationMs: dragMs, landscape: d.landscape })
        }
      }
      setTick((t) => t + 1)
    },
    // 浏览器把这次手势收走了（切后台、被判成页面滚动等）：别让手指卡在按下状态，补一个抬手
    onPointerCancel: (event: PointerEvent<HTMLElement>) => {
      const d = down.current
      down.current = null
      try { event.currentTarget.releasePointerCapture(event.pointerId) } catch { /* 忽略 */ }
      if (d?.streaming) { inputQ.current.move = null; act({ kind: 'touchup', landscape: d.landscape }) }
    }
  } : {}

  const showVideo = video === 'playing' && gotFrame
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
          onLoad={(e) => { const el = e.currentTarget; if (el.naturalWidth) { setDevice((d) => d ?? { w: el.naturalWidth, h: el.naturalHeight }); if (!showVideo) setLandscape(el.naturalWidth > el.naturalHeight) } }}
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
