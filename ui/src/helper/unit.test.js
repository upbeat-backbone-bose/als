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
})
