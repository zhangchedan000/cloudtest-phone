import type { Phone } from '@/data/types'

/**
 * 每台手机单独弹出一个浏览器窗口（2026-11-15 用户要求：像竞品那样，开一台弹一个窗口，可以同时操作好几台，主页面照常用）。
 * 同一台手机再点一次：已经开着的窗口会被带到前面，不会重复开。
 * 浏览器拦了弹窗返回 false，调用方改在页面里打开并提示。
 */
/**
 * 打开一台手机的画面（统一入口）：
 * - 桌面客户端里：开成「无边框独立系统窗口」（照魔云腾，能拖出客户端、拖到别的显示器）。
 * - 普通浏览器里（出不了页面）：退回弹出窗口。
 * 返回 false 表示浏览器拦了弹窗（客户端路径永远 true）。
 */
export function openPhoneView(phone: Pick<Phone, 'id' | 'name'>): boolean {
  const pp = (window as unknown as { pp?: { openPhone?: (id: string, title: string) => void } }).pp
  if (pp?.openPhone) { pp.openPhone(phone.id, phone.name); return true }
  return openPhoneWindow(phone)
}

export function openPhoneWindow(phone: Pick<Phone, 'id'>): boolean {
  const w = Math.min(480, screen.availWidth)
  const h = Math.min(960, screen.availHeight - 40)
  const win = window.open(`${location.pathname}#window=${phone.id}`, `pp-phone-${phone.id}`, `popup,width=${w},height=${h}`)
  if (!win) return false
  win.focus()
  return true
}

/** 当前页面是不是某台手机的弹出窗口（#window=<id>）。 */
export function windowPhoneId(hash = location.hash): string | undefined {
  const m = /^#window=([\w-]+)$/.exec(hash)
  return m?.[1]
}
