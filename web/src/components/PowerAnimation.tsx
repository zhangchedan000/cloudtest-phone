import { memo, useCallback, useEffect, useState } from 'react'
import type { PhoneStatus, PowerAnimation as Animation, PowerPhase, PowerTheme } from '@/data/types'
import { PowerFrames } from './PowerFrames'
import type { ScreenSize } from '@/data/groupControl'
import './power.css'

const fallback: PowerTheme = { style: 'orbit', color: '#73baff', count: 12 }
const captions = { starting: '正在开机', stopping: '正在关机', 'restart-stop': '正在重启', 'restart-start': '正在重启' }

// Same 216-unit artwork and 1.5 s period as the Android PNG sequence. SVG
// interpolation runs without a per-frame React render or a video connection.
function Mark({ theme, off }: { theme: PowerTheme; off: boolean }) {
  const { style, color } = theme
  const count = Math.max(10, Math.min(16, theme.count))
  const motion = (attributeName: string, values: string, delay: number) =>
    <animate attributeName={attributeName} values={values} begin={`-${delay}s`} dur="1.5s" repeatCount="indefinite" />
  const curve = (low: number, high: number) => Array.from({ length: 25 }, (_, i) =>
    (low + (high - low) * (0.5 + 0.5 * Math.cos(Math.PI * i / 12)) ** 2).toFixed(2)).join(';')
  const glow = curve(.38, 1)
  const radius = curve(4, 11)
  const length = curve(6, style === 'wave' ? 56 : 28)
  const top = curve(-6, style === 'wave' ? -56 : -28)
  return <svg viewBox="0 0 216 216" aria-hidden="true">
    <g transform={`translate(108 108) scale(${off ? .74 : 1})`} fill={color}>
      {Array.from({ length: count }, (_, i) => {
        const delay = 1.5 * (off ? i / count : 1 - i / count)
        const pos = style === 'wave' ? `translate(${(i / (count - 1) - .5) * 164} 0)` : `rotate(${360 * i / count}) translate(0 ${style === 'orbit' ? -65 : -57})`
        return <g key={i} transform={pos} opacity={.4 + .6 * (i / count)}>
          {motion('opacity', glow, delay)}
          {style === 'orbit'
            ? <circle r={7}>{motion('r', radius, delay)}</circle>
            : <line stroke={color} strokeLinecap="round" strokeWidth={style === 'wave' ? 124 / count : 12} y1={-12} y2={12}>
              {motion('y1', top, delay)}{motion('y2', length, delay)}
            </line>}
        </g>
      })}
    </g>
  </svg>
}

export const PowerAnimation = memo(function PowerAnimation({ id, screen, animation, label, phase, leaving }: {
  id?: string; screen?: ScreenSize
  animation?: Animation; label?: string; phase: PowerPhase; leaving?: boolean
}) {
  const off = phase === 'stopping' || phase === 'restart-stop'
  const theme = (off ? animation?.shutdown : animation?.boot) ?? fallback
  const generated = <div className="pp-power-body" key={off ? 'off' : 'on'}>
      <div className="pp-power-mark" style={{ color: theme.color }}><Mark theme={theme} off={off} /></div>
      <strong>{animation?.label || label || 'Android'}</strong>
      <span>{captions[phase]}</span>
    </div>
  return <div role="status" aria-label={captions[phase]} className={`pp-power${off ? ' pp-power-down' : ''}${leaving ? ' pp-power-leave' : ''}`} data-phase={phase}>
    {theme.asset && id && screen
      ? <PowerFrames key={`${id}-${theme.asset}-${off}`} id={id} asset={theme.asset} screen={screen}>{generated}</PowerFrames>
      : generated}
  </div>
})

// Mount the real stream *under* the animation. Only its first decoded image
// may reveal it. A missing frame must eventually expose LiveScreen's own error.
export function usePowerTransition(status: PhoneStatus, operation: PowerPhase | undefined, live: boolean) {
  const phase = operation ?? (status === 'starting' ? 'starting' : undefined)
  const [previous, setPrevious] = useState(phase)
  const [ready, setReady] = useState(false)
  const [slow, setSlow] = useState(false)
  const [faded, setFaded] = useState(false)
  const dimming = phase === 'restart-stop' || phase === 'stopping'
  useEffect(() => {
    if (!dimming) { setFaded(false); return }
    const timer = setTimeout(() => setFaded(true), 250)
    return () => clearTimeout(timer)
  }, [dimming])
  const onReady = useCallback(() => setReady(true), [])
  useEffect(() => {
    if (!phase) return
    setReady(false)
    setPrevious(phase)
    setSlow(false)
    const timer = setTimeout(() => setSlow(true), 120_000)
    return () => clearTimeout(timer)
  }, [phase])
  const handoff = !phase && previous && status === 'running' && previous !== 'stopping'
  const waiting = handoff && live && !ready
  useEffect(() => {
    if (phase || !previous) return
    const timer = setTimeout(() => setPrevious(undefined), waiting ? 12_000 : 320)
    return () => clearTimeout(timer)
  }, [phase, previous, waiting])
  return {
    phase, onReady, slow: !!phase && slow,
    keepFrame: dimming && !faded,
    visible: (status === 'error' && !phase) || slow ? undefined : phase ?? (handoff ? 'starting' : previous),
    leaving: !phase && !waiting
  }
}
