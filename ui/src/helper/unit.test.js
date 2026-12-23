import { describe, it, expect } from 'vitest'
import { formatBytes } from '@/helper/unit'

describe('formatBytes', () => {
  it('returns 0 Bytes for zero', () => {
    expect(formatBytes(0)).toBe('0 Bytes')
  })

  it('formats bytes correctly', () => {
    expect(formatBytes(1)).toBe('1 Bytes')
    expect(formatBytes(1024)).toBe('1 KB')
    expect(formatBytes(1048576)).toBe('1 MB')
    expect(formatBytes(1073741824)).toBe('1 GB')
  })

  it('handles decimal precision', () => {
    expect(formatBytes(1536, 2)).toBe('1.5 KB')
    expect(formatBytes(1536, 0)).toBe('2 KB')
  })

  it('formats bandwidth on the decimal bit ladder', () => {
    // Input is bytes per second; the display is bits per second on a
    // decimal ladder (1 Kbps = 1000 bits/s).
    expect(formatBytes(125, 2, true)).toBe('1 Kbps') // 1000 bits/s
    expect(formatBytes(125000, 2, true)).toBe('1 Mbps') // 1 000 000 bits/s
    expect(formatBytes(1000, 2, true)).toBe('8 Kbps') // 8000 bits/s
    expect(formatBytes(125000000, 2, true)).toBe('1 Gbps') // 1 000 000 000 bits/s
  })

  it('does not pick a bandwidth unit a tier behind the magnitude', () => {
    // Regression guard: the tier index used to be computed from the
    // byte count with a base of 1024 while the divisor used 1000, so a
    // round 1 Gbps was printed as "1000 Mbps".
    expect(formatBytes(125000000, 2, true)).not.toBe('1000 Mbps')
    expect(formatBytes(1250000, 2, true)).toBe('10 Mbps') // 10 000 000 bits/s
    expect(formatBytes(1250, 2, true)).toBe('10 Kbps') // 10 000 bits/s
    expect(formatBytes(1250, 2, true)).not.toMatch(/Bps$/)
  })

  it('handles negative decimals by treating as 0', () => {
    expect(formatBytes(1536, -1)).toBe('2 KB')
  })

  it('reports a zero rate as 0 Bps, not 0 Bytes', () => {
    // Regression guard: the zero early-return ran before the
    // bandwidth branch, so a 0 B/s rate was rendered with the unit of
    // a byte count.
    expect(formatBytes(0, 2, true)).toBe('0 Bps')
  })

  it('reports a negative or non-finite rate as 0 Bps', () => {
    // A counter that resets produces a negative delta; the old code
    // produced "NaN undefined" for it.
    expect(formatBytes(-1, 2, true)).toBe('0 Bps')
    expect(formatBytes(Number.NaN, 2, true)).toBe('0 Bps')
    expect(formatBytes(Number.POSITIVE_INFINITY, 2, true)).toBe('0 Bps')
    expect(formatBytes(-1, 2, true)).not.toContain('undefined')
    expect(formatBytes(Number.NaN, 2)).not.toContain('undefined')
  })

  it('formats a numeric string like the number it holds', () => {
    // Regression guard: the SSE handlers hand the raw payload over as a
    // string ("17930504"), and the traffic counters are stored as
    // strings too. Number.isFinite() is false for those, so every such
    // value collapsed to "0 Bytes" and the traffic graph showed
    // nothing.
    expect(formatBytes('1048576')).toBe('1 MB')
    expect(formatBytes('125000', 2, true)).toBe('1 Mbps')
    expect(formatBytes('17930504')).toBe('17.1 MB')
    expect(formatBytes('0')).toBe('0 Bytes')
    expect(formatBytes('0', 2, true)).toBe('0 Bps')
  })

  it('does not render a fractional value as "undefined"', () => {
    // Regression guard: the unit index was only clamped at the top, so
    // a value below the first ladder step produced a negative index and
    // the unit came out as the literal string "undefined".
    expect(formatBytes('0.5')).toBe('0.5 Bytes')
    expect(formatBytes(0.5, 2, true)).toBe('4 Bps') // 0.5 B/s = 4 bits/s
    expect(formatBytes('0.5')).not.toContain('undefined')
    expect(formatBytes(0.5, 2, true)).not.toContain('undefined')
  })

  it('reports an unusable value as 0 Bytes', () => {
    expect(formatBytes('abc')).toBe('0 Bytes')
    expect(formatBytes(undefined)).toBe('0 Bytes')
    expect(formatBytes(null)).toBe('0 Bytes')
    expect(formatBytes('abc')).not.toContain('undefined')
    expect(formatBytes('abc', 2, true)).toBe('0 Bps')
  })
})
