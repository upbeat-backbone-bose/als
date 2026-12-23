export const formatBytes = (bytes, decimals = 2, bandwidth = false) => {
  let k = 1024
  const dm = decimals < 0 ? 0 : decimals
  const sizes = ['Bytes', 'KB', 'MB', 'GB', 'TB', 'PB', 'EB', 'ZB', 'YB']
  const bandwidthSizes = ['Bps', 'Kbps', 'Mbps', 'Gbps', 'Tbps', 'Pbs', 'Ebps', 'Zbps', 'Ybps']

  // The value may arrive as a numeric string: the SSE handlers hand the
  // raw payload over ("17930504") and the traffic counters are stored as
  // strings too. Number.isFinite() is false for those, so the value has
  // to be coerced before it is checked -- otherwise every string
  // collapses to "0 Bytes" and the traffic graph shows nothing.
  // Number(null) and Number('') are 0, Number(undefined) and
  // Number('abc') are NaN: both render as the "no value" fallback.
  const value = Number(bytes)

  if (bandwidth) {
    // Bandwidth is bits per second on a decimal ladder (1 Kbps = 1000
    // bits/s). The magnitude must be the one of the *bits*, and the
    // unit index the one of the decimal ladder -- picking the index
    // from the byte count with a base of 1024 left the unit a tier
    // behind (1 Gbps printed as "1000 Mbps").
    //
    // A rate of zero is "0 Bps", not "0 Bytes"; a negative or
    // non-finite rate (an interface counter that reset) has no unit
    // to scale, so it is reported as zero instead of "NaN undefined".
    if (!Number.isFinite(value) || value <= 0) return '0 Bps'
    const bits = value * 8
    // The index is clamped at both ends: a value below the first step
    // would produce a negative index and render the unit as "undefined".
    const i = Math.min(
      Math.max(Math.floor(Math.log(bits) / Math.log(1000)), 0),
      bandwidthSizes.length - 1
    )
    return parseFloat((bits / Math.pow(1000, i)).toFixed(dm)) + ' ' + bandwidthSizes[i]
  }

  if (!Number.isFinite(value) || value <= 0) return '0 Bytes'
  const i = Math.min(Math.max(Math.floor(Math.log(value) / Math.log(k)), 0), sizes.length - 1)
  return parseFloat((value / Math.pow(k, i)).toFixed(dm)) + ' ' + sizes[i]
}
