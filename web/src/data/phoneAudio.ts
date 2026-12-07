import { useEffect, useSyncExternalStore } from 'react'
import { apiUrl, authHeaders } from './api'

/**
 * 手机的声音在电脑上放（2026-12-07 用户要求）。
 *
 * 管家 GET /api/phones/{id}/audio 发来的是手机正在播放的声音（格式见 tools/audio/Audio.java）：
 *   头：「PPA1」+ 1 字节编码（1 = Opus，2 = PCM s16le）+ 4 字节采样率 + 1 字节声道数
 *   每包：4 字节长度 + 8 字节时间戳（微秒）+ 数据
 * Opus 用浏览器自带的 WebCodecs AudioDecoder 解（Chrome / Edge / 客户端都有），PCM 直接换算。
 * 解出来的一段段声音按顺序排到 AudioContext 的时间线上播；排得太靠后（网络卡了一下又一下子来一堆）就丢掉重排，
 * 声音最多比画面晚零点几秒。
 *
 * 只在打开投屏窗口时拉（PhoneDrawer 的 view 模式），关窗口就停；「声音」开关记在这台电脑上（pp.audioOn，默认开）。
 */

const KEY = 'pp.audioOn'
const LEAD = 0.08 // 开始 / 重排时，在当前时间之后多少秒开始放（抗网络抖动）
const MAX_LAG = 0.5 // 排队超过这么多秒就丢掉重排（别越攒越晚）

let audioOn = (() => { try { return localStorage.getItem(KEY) !== '0' } catch { return true } })()
const listeners = new Set<() => void>()

export function setAudioOn(on: boolean): void {
  audioOn = on
  try { localStorage.setItem(KEY, on ? '1' : '0') } catch { /* 记不住就只管这次 */ }
  for (const l of listeners) l()
}

export function useAudioOn(): boolean {
  return useSyncExternalStore((l) => { listeners.add(l); return () => { listeners.delete(l) } }, () => audioOn)
}

/** 浏览器支不支持解 Opus（不支持也能放：管家会按要求退回 PCM——目前只用 Opus，不支持就不放）。 */
export const canPlayPhoneAudio = typeof window !== 'undefined' && typeof AudioContext !== 'undefined' && typeof (window as unknown as { AudioDecoder?: unknown }).AudioDecoder !== 'undefined'

let sharedCtx: AudioContext | null = null
function audioContext(): AudioContext {
  if (!sharedCtx) {
    sharedCtx = new AudioContext({ latencyHint: 'interactive', sampleRate: 48000 })
    // 浏览器不让没点过页面就出声：第一次点 / 按键时恢复
    const resume = () => { if (sharedCtx?.state === 'suspended') void sharedCtx.resume() }
    window.addEventListener('pointerdown', resume, true)
    window.addEventListener('keydown', resume, true)
  }
  if (sharedCtx.state === 'suspended') void sharedCtx.resume().catch(() => {})
  return sharedCtx
}

/** 拉一路声音并播放，直到 signal 结束。出错就抛出（调用方隔几秒重连）。 */
export async function playPhoneAudio(id: string, signal: AbortSignal): Promise<void> {
  const path = `/phones/${id}/audio`
  const res = await fetch(apiUrl(path), { headers: authHeaders(path), signal })
  if (!res.ok || !res.body) throw new Error(`声音连不上（HTTP ${res.status}）`)
  const reader = res.body.getReader()
  const ctx = audioContext()
  const gain = ctx.createGain()
  gain.connect(ctx.destination)
  let next = 0
  const play = (buf: AudioBuffer) => {
    const now = ctx.currentTime
    if (next < now || next - now > MAX_LAG) next = now + LEAD
    const src = ctx.createBufferSource()
    src.buffer = buf
    src.connect(gain)
    src.start(next)
    next += buf.duration
  }

  // 字节流 → 包
  let pending = new Uint8Array(0)
  const take = (n: number): Uint8Array | null => {
    if (pending.length < n) return null
    const out = pending.slice(0, n)
    pending = pending.slice(n)
    return out
  }
  const append = (chunk: Uint8Array) => {
    const merged = new Uint8Array(pending.length + chunk.length)
    merged.set(pending)
    merged.set(chunk, pending.length)
    pending = merged
  }
  let header: { codec: number; rate: number; channels: number } | null = null
  let decoder: AudioDecoder | null = null

  const onDecoded = (d: AudioData) => {
    try {
      const buf = ctx.createBuffer(d.numberOfChannels, d.numberOfFrames, d.sampleRate)
      for (let c = 0; c < d.numberOfChannels; c++) {
        const plane = new Float32Array(d.numberOfFrames)
        d.copyTo(plane, { planeIndex: c, format: 'f32-planar' })
        buf.copyToChannel(plane, c)
      }
      play(buf)
    } finally {
      d.close()
    }
  }
  const playPcm = (data: Uint8Array, rate: number, channels: number) => {
    const frames = Math.floor(data.length / 2 / channels)
    if (!frames) return
    const view = new DataView(data.buffer, data.byteOffset, data.byteLength)
    const buf = ctx.createBuffer(channels, frames, rate)
    for (let c = 0; c < channels; c++) {
      const ch = buf.getChannelData(c)
      for (let i = 0; i < frames; i++) ch[i] = view.getInt16((i * channels + c) * 2, true) / 32768
    }
    play(buf)
  }

  try {
    for (;;) {
      const { value, done } = await reader.read()
      if (done) throw new Error('声音断了')
      append(value)
      if (!header) {
        const h = take(10)
        if (!h) continue
        if (String.fromCharCode(h[0], h[1], h[2], h[3]) !== 'PPA1') throw new Error('声音格式不对')
        const dv = new DataView(h.buffer)
        header = { codec: h[4], rate: dv.getUint32(5), channels: h[9] }
        if (header.codec === 1) {
          decoder = new AudioDecoder({ output: onDecoded, error: () => { /* 坏包丢掉，接着放 */ } })
          decoder.configure({ codec: 'opus', sampleRate: header.rate, numberOfChannels: header.channels })
        }
      }
      for (;;) {
        if (pending.length < 12) break
        const dv = new DataView(pending.buffer, pending.byteOffset, 12)
        const len = dv.getUint32(0)
        if (pending.length < 12 + len) break
        const pts = Number(dv.getBigInt64(4))
        take(12)
        const data = take(len)!
        gain.gain.value = audioOn ? 1 : 0
        if (header.codec === 1 && decoder) {
          if (decoder.decodeQueueSize > 20) continue // 解不过来就丢，别越拖越晚
          decoder.decode(new EncodedAudioChunk({ type: 'key', timestamp: pts, data }))
        } else if (header.codec === 2) {
          playPcm(data, header.rate, header.channels)
        }
      }
    }
  } finally {
    try { decoder?.close() } catch { /* 已关 */ }
    gain.disconnect()
    void reader.cancel().catch(() => {})
  }
}

/** 打开投屏窗口时调：id 有值（手机在跑、接着管家）且声音开着就一直放，断了隔几秒重连；关窗口 / 关声音就停。 */
export function usePhoneAudio(id: string | undefined): void {
  const on = useAudioOn()
  useEffect(() => {
    if (!id || !on || !canPlayPhoneAudio) return
    const abort = new AbortController()
    let wait = 1000
    void (async () => {
      while (!abort.signal.aborted) {
        const started = Date.now()
        try { await playPhoneAudio(id, abort.signal) } catch { /* 断了：等一会儿重连 */ }
        if (abort.signal.aborted) break
        wait = Date.now() - started > 15_000 ? 1000 : Math.min(wait * 2, 15_000)
        await new Promise((r) => setTimeout(r, wait))
      }
    })()
    return () => abort.abort()
  }, [id, on])
}
