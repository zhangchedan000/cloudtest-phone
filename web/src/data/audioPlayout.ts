// AudioContext 的时间单位为秒。每个投屏窗口独立排队，Opus 和 PCM 共用。
const LEAD = 0.12 // 预留约 6 帧 Opus，覆盖短暂的网络和界面线程抖动
const RESUME = 0.008 // 短暂断粮后只留几个渲染周期，后续成批到达的帧会补回缓冲
const MAX_LAG = 0.4

export function createAudioPlayout(ctx: AudioContext, output: AudioNode) {
  const queued: { source: AudioBufferSourceNode; start: number; end: number }[] = []
  let next: number | undefined

  function discardFrom(index: number) {
    for (const { source } of queued.splice(index)) {
      source.stop()
      source.disconnect()
    }
  }

  function play(buffer: AudioBuffer) {
    if (ctx.state !== 'running') return
    const now = ctx.currentTime
    while (queued.length && queued[0].end <= now) queued.shift()
    if (next === undefined || now - next > MAX_LAG) {
      next = now + LEAD
    } else if (next < now) {
      next = now + RESUME
    } else if (next - now > MAX_LAG) {
      // 在完整帧的边界切掉积压的旧声音。已排进 Web Audio 的节点必须显式取消，
      // 否则仅移动 next 会让两段声音在同一时间播放。
      const cut = queued.findIndex(frame => frame.start >= now + LEAD)
      if (cut >= 0) {
        next = queued[cut].start
        discardFrom(cut)
      }
    }
    const source = ctx.createBufferSource()
    source.buffer = buffer
    source.connect(output)
    source.start(next)
    queued.push({ source, start: next, end: next + buffer.duration })
    next += buffer.duration
  }

  return { play, stop: () => discardFrom(0) }
}
