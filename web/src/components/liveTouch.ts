// 左键、右键共用的实时跟手（踩坑 #284）：按着拖的时候，手机里的手指一直按着、跟着鼠标走，画面当场就动。
// 以前左键要等松手才把整段滑动一次发过去，拖滑块、拖进度条时画面不动，没法看着拖。
//
// 一次只发一个请求、按顺序来（并发发会乱序）；发送途中新来的点攒到下一次一起发，每个点带「离按下多少毫秒」，
// 手机按这个真实时间盖戳，网络慢一点也不影响松手后的惯性。
//
// 右键 = 长按拎起再拖：按下后先原地按住 hold 毫秒（这段时间不送移动，图标才拎得起来），之后和左键一样跟手。
import type { InputRequest } from '../data/api'

export type LivePoint = [number, number, number]
type Send = (req: InputRequest) => Promise<unknown>
type Pos = { x: number; y: number }

const MIN_GAP = 15 // 两次发送至少隔这么久（约 60 次/秒，再快画面也看不出来）
const KEEP_ALIVE = 6000 // 按着不动时报个平安，免得手机那头以为断线自动松手（那边 20 秒）
const MAX_POINTS = 300
const LONG_PRESS = 620 // 右键点一下 = 长按：至少按这么久再松（安卓长按 0.5 秒）

export class LiveTouch {
  private pts: LivePoint[] = []
  private last: Pos
  private ended = false
  private cancelled = false
  private held = false // 按住那半秒里鼠标已经动过
  private wake?: () => void
  /** 结束后的结果：true = 手机收到了；false = 没连上，调用方改用老办法（松手一次滑） */
  readonly done: Promise<boolean>
  private readonly send: Send
  private readonly t0: number
  private readonly hold: number

  constructor(send: Send, start: Pos & { landscape?: boolean }, t0: number, hold = 0) {
    this.hold = hold
    this.send = send
    this.t0 = t0
    this.last = { x: start.x, y: start.y }
    this.done = this.run(start)
  }

  move(p: Pos, at: number) {
    if (this.ended) return
    this.last = { x: p.x, y: p.y }
    if (at - this.t0 < this.hold) { this.held = true; return }
    this.push(p, at)
  }

  private push(p: Pos, at: number) {
    const point: LivePoint = [Math.max(0, Math.round(at - this.t0)), p.x, p.y]
    if (this.pts.length >= MAX_POINTS) this.pts[this.pts.length - 1] = point
    else this.pts.push(point)
    this.kick()
  }

  end(p: Pos | undefined, at: number) {
    if (p && (p.x !== this.last.x || p.y !== this.last.y)) this.move(p, at)
    this.ended = true
    this.kick()
  }

  cancel() {
    this.cancelled = true
    this.ended = true
    this.kick()
  }

  private kick() { const w = this.wake; this.wake = undefined; w?.() }
  private wait(ms: number) {
    return new Promise<void>((resolve) => {
      const timer = setTimeout(() => { this.wake = undefined; resolve() }, ms)
      this.wake = () => { clearTimeout(timer); resolve() }
    })
  }

  private async run(start: Pos & { landscape?: boolean }): Promise<boolean> {
    const base = { landscape: start.landscape }
    try { await this.send({ kind: 'touchdown', x: start.x, y: start.y, ...base }) } catch { return false }
    try {
      if (this.hold) {
        for (;;) {
          const until = this.t0 + (this.ended && !this.held ? LONG_PRESS : this.hold)
          const left = until - performance.now()
          if (this.cancelled || left <= 0) break
          await this.wait(left)
        }
        if (this.held && !this.cancelled) {
          this.push(this.last, performance.now())
          if (this.ended) { // 半秒没到就甩出去松手：拎起来、移到终点、停一下再放
            await this.send({ kind: 'touchmove', points: this.pts.splice(0), ...base })
            await new Promise((r) => setTimeout(r, 120))
          }
        }
      }
      for (;;) {
        if (this.cancelled) { await this.send({ kind: 'touchcancel', ...base }); return true }
        if (this.ended) { await this.send({ kind: 'touchup', points: this.pts.splice(0), ...base }); return true }
        if (!this.pts.length) await this.wait(KEEP_ALIVE)
        if (this.ended) continue
        const points = this.pts.splice(0)
        if (!points.length) points.push([Math.max(0, Math.round(performance.now() - this.t0)), this.last.x, this.last.y])
        const sent = performance.now()
        await this.send({ kind: 'touchmove', points, ...base })
        const rest = MIN_GAP - (performance.now() - sent)
        if (rest > 0 && !this.ended) await new Promise((r) => setTimeout(r, rest))
      }
    } catch {
      // 半路断了：手机那头会自己松手。已经动过一部分，不再补一次滑动，免得滑两遍
      return true
    }
  }
}
