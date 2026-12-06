import { useSyncExternalStore } from 'react'

/**
 * 界面字号（2026-12-06 用户要求：整体字稍微大一点；不跟窗口大小联动——用户试过后说窗口变大字不用变）。
 *
 * 小 = 以前的 13px；标准（默认）= 14.5px；大 = 16px。
 * 字号写进 CSS 变量 --pp-fs（相对旧的 13px 基准的倍数，styles.css 里的字号都乘它），
 * antd 组件的字号由 ThemeProvider 按同一个数算。手机画面的尺寸不跟着变（它不是按字号排的）。
 */
export type FontPref = 'small' | 'normal' | 'large'

export const FONT_OPTIONS: { value: FontPref; label: string }[] = [
  { value: 'small', label: '小' },
  { value: 'normal', label: '标准' },
  { value: 'large', label: '大' }
]

/** 以前全站的基准字号（styles.css 里的 px 都是按它写的）。 */
export const BASE_PX = 13

const SIZES: Record<FontPref, number> = { small: 13, normal: 14.5, large: 16 }

const KEY = 'pp.fontSize'

export function fontPxFor(pref: FontPref): number {
  return SIZES[pref]
}

function readPref(): FontPref {
  try {
    const v = localStorage.getItem(KEY)
    if (v === 'small' || v === 'normal' || v === 'large') return v
  } catch { /* 没有存储：用默认 */ }
  return 'normal'
}

let pref: FontPref = readPref()
let px = fontPxFor(pref)
const listeners = new Set<() => void>()

function apply(): void {
  px = fontPxFor(pref)
  document.documentElement.style.setProperty('--pp-fs', String(px / BASE_PX))
}

/** 启动时调一次：写 CSS 变量。 */
export function initFontScale(): void {
  apply()
}

export function setFontPref(next: FontPref): void {
  pref = next
  try { localStorage.setItem(KEY, next) } catch { /* 记不住就只管这次 */ }
  apply()
  for (const l of listeners) l()
}

const subscribe = (l: () => void) => { listeners.add(l); return () => { listeners.delete(l) } }

/** 当前基准字号（px）。 */
export function useFontPx(): number {
  return useSyncExternalStore(subscribe, () => px)
}

/** 当前字号设置。 */
export function useFontPref(): FontPref {
  return useSyncExternalStore(subscribe, () => pref)
}
