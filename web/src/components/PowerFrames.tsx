import { useEffect, useRef, useState, type ReactNode } from 'react'
import { apiUrl, authHeaders } from '@/data/api'
import type { ScreenSize } from '@/data/groupControl'

interface Frame { offset: number; size: number; x: number; y: number; width: number; height: number }
interface Part { repeat: number; pause: number; background: string; frames: Frame[] }
interface Index { width: number; height: number; fps: number; parts: Part[] }

function waitForFrame(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    const timer = setTimeout(done, ms)
    function done() {
      clearTimeout(timer)
      signal.removeEventListener('abort', done)
      resolve()
    }
    signal.addEventListener('abort', done, { once: true })
  })
}

// Android 动画使用 ZIP Store。按管家校验的偏移读取原始图片，第一帧到达即可显示。
// 同时只解码一帧，避免把整套全分辨率图片放进显存。
async function play(canvas: HTMLCanvasElement, path: string, screen: ScreenSize, signal: AbortSignal, ready: () => void) {
  const get = async (suffix: string) => {
    const res = await fetch(apiUrl(path + suffix), { headers: authHeaders(path), signal })
    if (!res.ok) throw new Error('动画资源不可用')
    return res
  }
  const [index, zip] = await Promise.all([get('?index').then((r) => r.json() as Promise<Index>), get('')])
  const reader = zip.body?.getReader()
  const ctx = canvas.getContext('2d')
  if (!reader || !ctx || index.fps < 1 || index.fps > 120) throw new Error('动画无法播放')
  const ratio = Math.min(1, canvas.clientWidth * devicePixelRatio / screen.w, canvas.clientHeight * devicePixelRatio / screen.h)
  canvas.width = Math.max(1, Math.round(screen.w * ratio))
  canvas.height = Math.max(1, Math.round(screen.h * ratio))
  const scale = ratio * Math.min(1, screen.w / index.width, screen.h / index.height)
  const left = (canvas.width - index.width * scale) / 2
  const top = (canvas.height - index.height * scale) / 2
  const period = 1000 / index.fps
  let bytes = new Blob()
  let next = 0
  const still = matchMedia('(prefers-reduced-motion: reduce)').matches
  for (const part of index.parts) {
    if (!part.frames.length) throw new Error('空动画')
    for (let loop = 0; !part.repeat || loop < part.repeat; loop++) {
      for (const f of part.frames) {
        signal.throwIfAborted()
        const end = f.offset + f.size
        while (bytes.size < end) {
          const { value, done } = await reader.read()
          if (done || bytes.size + value.length > 64 * 1024 * 1024) throw new Error('动画文件异常')
          bytes = new Blob([bytes, value])
        }
        const image = await createImageBitmap(bytes.slice(f.offset, end))
        try {
          signal.throwIfAborted()
          ctx.fillStyle = part.background
          ctx.fillRect(0, 0, canvas.width, canvas.height)
          ctx.drawImage(image, left + f.x * scale, top + f.y * scale, f.width * scale, f.height * scale)
        } finally { image.close() }
        if (!next) ready()
        if (still) return
        const now = performance.now()
        next = next < now - period ? now + period : next + period
        await waitForFrame(next - now, signal)
      }
      signal.throwIfAborted()
      if (part.pause) await waitForFrame(period * part.pause, signal)
    }
  }
}

export function PowerFrames({ id, asset, screen, children }: {
  id: string; asset: string; screen: ScreenSize; children: ReactNode
}) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    const ctrl = new AbortController()
    const timer = setTimeout(() => { ctrl.abort(); setFailed(true) }, 3500)
    const path = `/phones/${encodeURIComponent(id)}/power/${asset}`
    void play(canvas.current!, path, { w: screen.w, h: screen.h }, ctrl.signal, () => clearTimeout(timer))
      .catch(() => { if (!ctrl.signal.aborted) setFailed(true) })
      .finally(() => { clearTimeout(timer); ctrl.abort() })
    return () => { clearTimeout(timer); ctrl.abort() }
  }, [id, asset, screen.w, screen.h])
  return failed ? children : <canvas ref={canvas} style={{ width: '100%', height: '100%', position: 'absolute', inset: 0 }} />
}
