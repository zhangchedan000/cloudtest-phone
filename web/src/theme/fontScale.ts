import { useSyncExternalStore } from 'react'

/**
 * 界面字号（2026-12-06 用户要求）：
 * - 整体字稍微大一点：默认 14.5px（以前是 13px）；
 * - 不跟窗口大小联动（用户试过后说窗口变大字不用变）；
 * - 设置页给一个滑块，拖动自由调（12～18px，0.5 一档），边拖边生效，记在这台电脑上。
 *
 * 字号写进 CSS 变量 --pp-fs（相对旧的 13px 基准的倍数，styles.css 里的字号都乘它），
 * antd 组件的字号由 ThemeProvider 按同一个数算。手机画面的尺寸不跟着变（它不是按字号排的）。
 */

/** 以前全站的基准字号（styles.css 里的 px 都是按它写的）。 */
export const BASE_PX = 13
export const DEFAULT_PX = 14.5
export const MIN_PX = 12
export const MAX_PX = 18
export const STEP_PX = 0.5

const KEY = 'pp.fontSize'

/** 夹到范围内、对齐到 0.5 一档。 */
export function clampFontPx(v: number): number {
  if (!Number.isFinite(v)) return DEFAULT_PX
  return Math.min(MAX_PX, Math.max(MIN_PX, Math.round(v / STEP_PX) * STEP_PX))
}

/** 读存的字号；也认上一版存的「小 / 标准 / 大」。 */
export function parseSavedFontPx(raw: string | null): number {
  if (raw === null) return DEFAULT_PX
  const old: Record<string, number> = { small: 13, normal: DEFAULT_PX, large: 16, auto: DEFAULT_PX }
  if (raw in old) return old[raw]
  return clampFontPx(Number(raw))
}

function readSaved(): number {
  try { return parseSavedFontPx(localStorage.getItem(KEY)) } catch { return DEFAULT_PX }
}

let px = readSaved()
const listeners = new Set<() => void>()

function apply(): void {
  document.documentElement.style.setProperty('--pp-fs', String(px / BASE_PX))
}

/** 启动时调一次：写 CSS 变量。 */
export function initFontScale(): void {
  apply()
}

let saveTimer: number | undefined
/** 改字号：马上生效；存盘稍微缓一下（拖滑块时不用每一档都写）。 */
export function setFontPx(next: number): void {
  const v = clampFontPx(next)
  if (v === px) return
  px = v
  apply()
  for (const l of listeners) l()
  window.clearTimeout(saveTimer)
  saveTimer = window.setTimeout(() => { try { localStorage.setItem(KEY, String(px)) } catch { /* 记不住就只管这次 */ } }, 300)
}

const subscribe = (l: () => void) => { listeners.add(l); return () => { listeners.delete(l) } }

/** 当前基准字号（px）。 */
export function useFontPx(): number {
  return useSyncExternalStore(subscribe, () => px)
}
