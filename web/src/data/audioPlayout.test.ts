import { describe, expect, it } from 'vitest'
import { createAudioPlayout } from './audioPlayout'

function stream() {
  const frames: { at: number; stopped: boolean }[] = []
  const ctx = {
    currentTime: 0,
    state: 'running',
    createBufferSource() {
      const frame = { at: 0, stopped: false }
      frames.push(frame)
      return {
        start(at: number) { frame.at = at },
        stop() { frame.stopped = true },
        connect() {},
        disconnect() {}
      }
    }
  }
  const player = createAudioPlayout(ctx as unknown as AudioContext, {} as AudioNode)
  function push(time: number, count = 1) {
    ctx.currentTime = time
    for (let i = 0; i < count; i++) player.play({ duration: 0.02 } as AudioBuffer)
  }
  return { ctx, frames, push, stop: player.stop }
}

describe('投屏音频排队', () => {
  it('每 120 毫秒到一批时连续播放，不丢帧', () => {
    const { push, frames } = stream()
    push(0)
    for (let i = 1; i <= 50; i++) push(i * 0.12, 6)
    expect(frames).toHaveLength(301)
    for (const [i, frame] of frames.entries()) {
      expect(frame.at).toBeCloseTo(0.12 + i * 0.02)
      expect(frame.stopped).toBe(false)
    }
  })

  it('小幅迟到时尽快续播，长时间静音之后重新预缓冲', () => {
    const { push, frames } = stream()
    push(0)
    push(0.15, 4)
    expect(frames[1].at).toBeCloseTo(0.158, 5)
    expect(frames[4].at).toBeCloseTo(0.218, 5)
    push(2)
    expect(frames[5].at).toBeCloseTo(2.12)
  })

  it('积压时保留正在播的帧并取消过期队列，旧节点不会和新声音重叠', () => {
    const { push, frames, stop } = stream()
    push(0, 8)
    push(0.13, 45)
    expect(frames[0].stopped).toBe(false)
    const active = frames.filter(f => !f.stopped)
    expect(active.length).toBeLessThan(frames.length)
    expect(active.at(-1)).toBe(frames.at(-1))
    expect(active.at(-1)!.at - 0.13).toBeLessThanOrEqual(0.4)
    active.forEach((frame, i) => expect(frame.at).toBeCloseTo(0.12 + 0.02 * i))
    stop()
    expect(frames.every(f => f.stopped)).toBe(true)
  })
})
