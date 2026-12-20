import { App } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { api } from '@/data/api'

/**
 * 在线升级管家：全软件只有这一份（2026-12-12 统一，以前「设置」页和左栏「升级」按钮各写了一套）。
 * 下发升级 → 管家会重启 → 每 3 秒问一次版本，等新版本起来就刷新页面；最多等 5 分钟
 * （升级失败会自动换回旧版，版本号永远等不到新的，不能一直转圈）。
 */
export function useAgentUpgrade() {
  const { message } = App.useApp()
  const [upgrading, setUpgrading] = useState(false)
  const poll = useRef<number | undefined>(undefined)
  useEffect(() => () => window.clearInterval(poll.current), []) // 离开页面就停止轮询

  const start = () => {
    setUpgrading(true)
    return api.startUpdate().then((r) => {
      message.success(`开始升级：${r.from || '当前'} → ${r.to}`)
      const deadline = Date.now() + 5 * 60_000
      window.clearInterval(poll.current)
      poll.current = window.setInterval(() => {
        if (Date.now() > deadline) {
          window.clearInterval(poll.current); setUpgrading(false)
          message.warning('5 分钟还没等到新版本，可能升级失败已自动换回旧版；点「重新检查」或刷新页面看当前版本')
          return
        }
        void api.updateStatus().then((s) => {
          if (!s.upgrading && s.current === r.from && s.current !== r.to) {
            window.clearInterval(poll.current)
            setUpgrading(false)
            message.error('升级未完成，仍在运行原版本，请检查管家升级日志')
            return
          }
          if (s.current && s.current === r.to) { window.clearInterval(poll.current); message.success('升级完成，正在刷新…'); setTimeout(() => window.location.reload(), 1200) }
        }).catch(() => { /* 管家重启中，连不上是正常的 */ })
      }, 3000)
    }).catch((e: Error) => { message.error(e.message); setUpgrading(false) })
  }
  /** 打开页面时发现管家已经在升级（别处点的），就显示成升级中。 */
  const markUpgrading = () => setUpgrading(true)
  return { upgrading, start, markUpgrading }
}
