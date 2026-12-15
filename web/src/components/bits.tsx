import { CheckCircleFilled } from '@ant-design/icons'
import { Badge, Tooltip } from 'antd'
import type { ReactNode } from 'react'
import type { Issue } from '@/data/consistency'
import type { PhoneStatus, PowerPhase, Proxy } from '@/data/types'

/** 手机状态 → 文字 + 颜色类别。只用 5 种颜色：绿正常 / 黄进行中 / 红出错 / 灰停止 / 品牌蓝（待机、休眠这类「随时能叫醒」的状态）。 */
type Tone = 'ok' | 'warn' | 'bad' | 'idle' | 'brand'
const TONE_COLOR: Record<Tone, string> = { ok: 'var(--fb-success-dot)', warn: 'var(--fb-warning-strong)', bad: 'var(--fb-danger)', idle: 'var(--fb-idle)', brand: 'var(--fb-accent)' }
type DisplayStatus = PhoneStatus | PowerPhase
const STATUS: Record<DisplayStatus, { text: string; tone: Tone; hint?: string }> = {
  running: { text: '运行中', tone: 'ok' },
  stopping: { text: '关机中', tone: 'warn' },
  'restart-stop': { text: '重启中', tone: 'warn' },
  'restart-start': { text: '重启中', tone: 'warn' },
  stopped: { text: '已关机', tone: 'idle' },
  starting: { text: '开机中', tone: 'warn' },
  suspended: { text: '待机', tone: 'brand', hint: '待机：点一下秒开' },
  hibernated: { text: '休眠', tone: 'brand', hint: '休眠：唤醒约 45 秒' },
  error: { text: '异常', tone: 'bad' }
}

/** 小圆点 + 文字（表格、树这类紧凑位置用）。 */
export function StatusDot({ status }: { status: DisplayStatus }) {
  const s = STATUS[status]
  const el = <span className="pp-status"><i style={{ background: TONE_COLOR[s.tone] }} />{s.text}</span>
  return s.hint ? <Tooltip title={s.hint}>{el}</Tooltip> : el
}

/** 只有一个彩色圆点（画面卡片顶上用，省地方给名字）；鼠标放上去显示状态文字和 extra。 */
export function StatusPip({ status, extra }: { status: DisplayStatus; extra?: string }) {
  const s = STATUS[status]
  return (
    <Tooltip title={[s.hint ?? s.text, extra].filter(Boolean).join(' · ')}>
      <i className={`pp-pip pp-pip-${s.tone}`} style={{ background: TONE_COLOR[s.tone] }} aria-label={s.text} />
    </Tooltip>
  )
}

/** 状态标签（卡片、页头这类显眼位置用）：圆点 + 浅底。全站状态只用这一种样式。 */
export function StatusTag({ status, text, tone }: { status?: DisplayStatus; text?: string; tone?: Tone }) {
  const s = status ? STATUS[status] : undefined
  const t = tone ?? s?.tone ?? 'idle'
  const el = <span className={`pp-stag pp-stag-${t}`}><i />{text ?? s?.text}</span>
  return s?.hint ? <Tooltip title={s.hint}>{el}</Tooltip> : el
}

/** 每个页面顶上的同一个页头：标题 + 一句说明 + 右边的操作按钮（主按钮最多一个）。 */
export function PageHeader({ title, sub, actions }: { title: ReactNode; sub?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="pp-pagehead">
      <div className="pp-pagehead-text">
        <h1 className="pp-pagehead-title">{title}</h1>
        {sub && <p className="pp-pagehead-sub">{sub}</p>}
      </div>
      {actions && <div className="pp-pagehead-actions">{actions}</div>}
    </div>
  )
}

const FLAG: Record<string, string> = { US: '🇺🇸', GB: '🇬🇧', SG: '🇸🇬', CA: '🇨🇦', DE: '🇩🇪', JP: '🇯🇵', HK: '🇭🇰', CN: '🇨🇳' }

export function ProxyCell({ proxy }: { proxy?: Proxy }) {
  if (!proxy) return <span className="pp-danger-text">未分配代理</span>
  const check = proxy.check
  if (!check) return <span className="pp-muted">{proxy.name} · 未检测</span>
  if (!check.ok) return <Tooltip title={check.error}><span className="pp-danger-text">{proxy.name} · 不通</span></Tooltip>
  // 直连（仅开发）等没有城市 / 地区的，显示代理名，免得只剩一个逗号
  const place = [check.city, check.region].filter(Boolean).join('，') || proxy.name
  return (
    <Tooltip title={[proxy.name, check.exitIp, check.timezone, check.latencyMs != null ? `${check.latencyMs}ms` : ''].filter(Boolean).join('｜')}>
      <span>{FLAG[check.country ?? ''] ?? '🌐'} {place}</span>
    </Tooltip>
  )
}

export function IssueBadge({ issues }: { issues: Issue[] }) {
  const errors = issues.filter((i) => i.level === 'error').length
  const warnings = issues.filter((i) => i.level === 'warning').length
  if (!errors && !warnings) return <span className="pp-check-ok"><CheckCircleFilled />正常</span>
  return (
    <Tooltip title={issues.filter((i) => i.level !== 'info').map((i) => i.message).join('\n')}>
      <span className="pp-issues">
        {errors > 0 && <Badge color="var(--fb-danger)" text={`${errors} 个错误`} />}
        {warnings > 0 && <Badge color="var(--fb-warning-strong)" text={`${warnings} 个提醒`} />}
      </span>
    </Tooltip>
  )
}
