import { describe, expect, it, vi } from 'vitest'
import type { InputRequest } from '../data/api'
import { LiveTouch } from './liveTouch'

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

describe('左键实时跟手', () => {
  it('拖的过程中就发出去，按顺序、一次一个，最后松手', async () => {
    const log: InputRequest[] = []
    let flying = 0, most = 0
    const send = vi.fn(async (r: InputRequest) => { most = Math.max(most, ++flying); await sleep(5); log.push(r); flying-- })
    const t0 = performance.now()
    const t = new LiveTouch(send, { x: 100, y: 500 }, t0)
    for (let i = 1; i <= 20; i++) { t.move({ x: 100 + i * 10, y: 500 }, performance.now()); await sleep(8) }
    expect(log.filter((r) => r.kind === 'touchmove').length).toBeGreaterThan(3) // 还没松手就已经在动
    t.end({ x: 320, y: 500 }, performance.now())
    expect(await t.done).toBe(true)
    expect(most).toBe(1)
    expect(log[0]).toMatchObject({ kind: 'touchdown', x: 100, y: 500 })
    expect(log[log.length - 1].kind).toBe('touchup')
    const pts = log.flatMap((r) => r.points ?? [])
    expect(pts.length).toBe(21) // 一个点都不丢
    expect(pts.map((p) => p[0])).toEqual([...pts.map((p) => p[0])].sort((a, b) => a - b))
    expect(pts[pts.length - 1].slice(1)).toEqual([320, 500])
  })
  it('快速一甩：按下还没回来就松手，点也全带上', async () => {
    const log: InputRequest[] = []
    const t = new LiveTouch(async (r) => { await sleep(30); log.push(r) }, { x: 0, y: 1000 }, performance.now())
    t.move({ x: 0, y: 700 }, performance.now()); t.end({ x: 0, y: 300 }, performance.now())
    expect(await t.done).toBe(true)
    expect(log.map((r) => r.kind)).toEqual(['touchdown', 'touchup'])
    expect(log[1].points?.map((p) => p[2])).toEqual([700, 300])
  })
  it('按不下去返回 false（改用老办法）；取消会发取消', async () => {
    const bad = new LiveTouch(async () => { throw new Error('x') }, { x: 0, y: 0 }, 0)
    bad.end(undefined, 0)
    expect(await bad.done).toBe(false)
    const log: string[] = []
    const c = new LiveTouch(async (r) => { log.push(r.kind) }, { x: 0, y: 0 }, performance.now())
    c.cancel()
    expect(await c.done).toBe(true)
    expect(log).toEqual(['touchdown', 'touchcancel'])
  })
})
