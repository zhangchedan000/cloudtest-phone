import { describe, expect, it } from 'vitest'
import { clampFontPx, DEFAULT_PX, MAX_PX, MIN_PX, parseSavedFontPx } from './fontScale'

describe('字号', () => {
  it('没存过用默认 14.5', () => { expect(parseSavedFontPx(null)).toBe(DEFAULT_PX) })
  it('认上一版的小 / 标准 / 大', () => {
    expect(parseSavedFontPx('small')).toBe(13)
    expect(parseSavedFontPx('normal')).toBe(14.5)
    expect(parseSavedFontPx('large')).toBe(16)
  })
  it('数字夹到范围内、对齐 0.5', () => {
    expect(parseSavedFontPx('15.3')).toBe(15.5)
    expect(clampFontPx(100)).toBe(MAX_PX)
    expect(clampFontPx(3)).toBe(MIN_PX)
    expect(parseSavedFontPx('乱写')).toBe(DEFAULT_PX)
  })
})
