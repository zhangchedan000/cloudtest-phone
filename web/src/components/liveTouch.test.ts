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
  it('停住再松手：松手那一刻补一个原地的点，不带惯性', async () => {
    const log: InputRequest[] = []
    const t0 = performance.now()
    const t = new LiveTouch(async (r) => { log.push(r) }, { x: 0, y: 0 }, t0)
    t.move({ x: 100, y: 0 }, performance.now()); await sleep(80)
    const at = performance.now(); t.end({ x: 100, y: 0 }, at); await t.done
    expect(log[log.length - 1]).toMatchObject({ kind: 'touchup', points: [[Math.round(at - t0), 100, 0]] })
  })
  it('快速一甩：按下还没回来就松手，点也全带上', async () => {
    const log: InputRequest[] = []
    const t = new LiveTouch(async (r) => { await sleep(30); log.push(r) }, { x: 0, y: 1000 }, performance.now())
    t.move({ x: 0, y: 700 }, performance.now()); t.end({ x: 0, y: 300 }, performance.now())
    expect(await t.done).toBe(true)
    expect(log.map((r) => r.kind)).toEqual(['touchdown', 'touchup'])
    expect(log[1].points?.map((p) => p[2])).toEqual([700, 300])
  })
  it('右键：先按住半秒不动，再跟手', async () => {
    const log: { r: InputRequest; at: number }[] = []
    const t0 = performance.now()
    const t = new LiveTouch(async (r) => { log.push({ r, at: performance.now() - t0 }) }, { x: 10, y: 10 }, t0, 150)
    await sleep(30); t.move({ x: 40, y: 10 }, performance.now())
    await sleep(80); expect(log.map((l) => l.r.kind)).toEqual(['touchdown'])
    await sleep(80); t.move({ x: 90, y: 10 }, performance.now()); await sleep(40)
    t.end(undefined, performance.now()); expect(await t.done).toBe(true)
    const first = log.find((l) => l.r.kind === 'touchmove')!
    expect(first.at).toBeGreaterThanOrEqual(149)
    expect(first.r.points?.[0].slice(1)).toEqual([40, 10])
    expect(log[log.length - 1].r.kind).toBe('touchup')
  })
  it('右键点一下 = 长按，够久才松；快甩也先拎起来', async () => {
    const log: { r: InputRequest; at: number }[] = []
    const t0 = performance.now()
    const t = new LiveTouch(async (r) => { log.push({ r, at: performance.now() - t0 }) }, { x: 10, y: 10 }, t0, 150)
    t.end(undefined, performance.now()); await t.done
    expect(log.map((l) => l.r.kind)).toEqual(['touchdown', 'touchup'])
    expect(log[1].at).toBeGreaterThanOrEqual(619)
    log.length = 0
    const t1 = performance.now()
    const f = new LiveTouch(async (r) => { log.push({ r, at: performance.now() - t1 }) }, { x: 10, y: 10 }, t1, 150)
    f.move({ x: 200, y: 10 }, performance.now()); f.end({ x: 300, y: 10 }, performance.now()); await f.done
    expect(log.map((l) => l.r.kind)).toEqual(['touchdown', 'touchmove', 'touchup'])
    expect(log[1].at).toBeGreaterThanOrEqual(149)
    expect(log[1].r.points?.at(-1)?.slice(1)).toEqual([300, 10])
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
