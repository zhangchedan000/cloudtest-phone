import { useEffect, useSyncExternalStore } from 'react'
import { apiUrl, authHeaders } from './api'

/**
 * 电脑麦克风说话进手机（2026-12-07 用户要求，声音转发第 2 步）。
 *
 * 点投屏窗口侧栏的「麦克风」后：录电脑麦克风（浏览器自带回声消除 / 降噪），换成 PCM s16le、48 kHz、单声道，
 * 每 0.1 秒 POST 一段给管家 /api/phones/{id}/mic；管家塞进手机里正在录音的 App（录音机、语音输入、通话……），
 * 见 agent/internal/phones/mic.go。同一时间只给一台手机开；关窗口、换手机、点关就停（DELETE）。
 * 不记住开关：每次要用时自己点开（免得一打开窗口就在录电脑的声音）。
 * 浏览器只在 https / 本机 / 客户端里给麦克风。
 */

const RATE = 48000
const CHUNK = RATE / 10 // 0.1 秒一段
const MAX_QUEUE = 10 // 网络卡住时最多攒 1 秒，再多就丢旧的（别越说越晚）

type State = { id?: string; error?: string; starting?: boolean }
let state: State = {}
const listeners = new Set<() => void>()
function emit(next: State) { state = next; for (const l of listeners) l() }

export function useMicState(): State {
  return useSyncExternalStore((l) => { listeners.add(l); return () => { listeners.delete(l) } }, () => state)
}

export const canUseMic = typeof navigator !== 'undefined' && !!navigator.mediaDevices?.getUserMedia && typeof AudioWorkletNode !== 'undefined'

// 采集线程：每 128 个采样（2.7 毫秒）把单声道数据交给主线程
const WORKLET = `registerProcessor('pp-mic', class extends AudioWorkletProcessor {
  process(inputs) { const ch = inputs[0] && inputs[0][0]; if (ch) this.port.postMessage(ch.slice(0)); return true }
})`

let stopCurrent: (() => void) | null = null

function micError(e: unknown): string {
  const name = (e as { name?: string })?.name
  if (name === 'NotAllowedError' || name === 'SecurityError') return '没有麦克风权限（请在浏览器 / 系统设置里允许）'
  if (name === 'NotFoundError' || name === 'OverconstrainedError') return '这台电脑没找到麦克风'
  if (name === 'NotReadableError') return '麦克风被别的程序占着'
  return `麦克风打不开：${e instanceof Error ? e.message : String(e)}`
}

/** 给这台手机开麦克风（会先停掉别的手机的）。 */
export async function startMic(id: string): Promise<void> {
  stopMic()
  if (!canUseMic) { emit({ error: '这里用不了麦克风（请用客户端，或 https 地址的 Chrome / Edge）' }); return }
  emit({ id, starting: true })
  let stream: MediaStream
  try {
    stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true } })
  } catch (e) {
    emit({ error: micError(e) })
    return
  }
  if (state.id !== id) { stream.getTracks().forEach((t) => t.stop()); return } // 等权限时被关了
  const ctx = new AudioContext({ sampleRate: RATE, latencyHint: 'interactive' })
  let stopped = false
  const path = `/phones/${id}/mic`
  const queue: ArrayBuffer[] = []
  let sending = false
  let fails = 0
  const send = async () => {
    if (sending) return
    sending = true
    while (queue.length && !stopped) {
      const body = queue.shift()!
      try {
        const res = await fetch(apiUrl(path), { method: 'POST', headers: { ...authHeaders(path), 'Content-Type': 'application/octet-stream' }, body })
        if (!res.ok) throw new Error(await res.text().catch(() => `HTTP ${res.status}`))
        fails = 0
        if (state.error && state.id === id) emit({ id })
      } catch (e) {
        if (++fails >= 3 && !stopped) emit({ id, error: `送不进手机：${e instanceof Error ? e.message : String(e)}` })
        await new Promise((r) => setTimeout(r, 300))
      }
    }
    sending = false
  }
  const stop = () => {
    if (stopped) return
    stopped = true
    stream.getTracks().forEach((t) => t.stop())
    void ctx.close().catch(() => {})
    void fetch(apiUrl(path), { method: 'DELETE', headers: authHeaders(path) }).catch(() => {})
  }
  stopCurrent = stop
  try {
    const url = URL.createObjectURL(new Blob([WORKLET], { type: 'application/javascript' }))
    await ctx.audioWorklet.addModule(url)
    URL.revokeObjectURL(url)
    const src = ctx.createMediaStreamSource(stream)
    const node = new AudioWorkletNode(ctx, 'pp-mic', { numberOfInputs: 1, numberOfOutputs: 0, channelCount: 1, channelCountMode: 'explicit' })
    let buf = new Int16Array(CHUNK)
    let n = 0
    node.port.onmessage = (ev: MessageEvent<Float32Array>) => {
      for (const v of ev.data) {
        const x = Math.max(-1, Math.min(1, v))
        buf[n++] = x < 0 ? x * 0x8000 : x * 0x7fff
        if (n === CHUNK) {
          queue.push(buf.buffer)
          if (queue.length > MAX_QUEUE) queue.shift()
          buf = new Int16Array(CHUNK)
          n = 0
          void send()
        }
      }
    }
    src.connect(node)
    if (ctx.state === 'suspended') await ctx.resume()
  } catch (e) {
    stop()
    emit({ error: micError(e) })
    return
  }
  if (state.id === id) emit({ id })
}

export function stopMic(): void {
  if (stopCurrent) { stopCurrent(); stopCurrent = null }
  if (state.id || state.error) emit({})
}

/** 投屏窗口关掉 / 换了手机就停麦克风。 */
export function useMicAutoStop(id: string | undefined): void {
  useEffect(() => () => { if (state.id && state.id === id) stopMic() }, [id])
}
