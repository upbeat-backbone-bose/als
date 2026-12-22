export const formatBytes = (bytes, decimals = 2, bandwidth = false) => {
  if (bytes === 0) return '0 Bytes'

  let k = 1024
  const dm = decimals < 0 ? 0 : decimals
  const sizes = ['Bytes', 'KB', 'MB', 'GB', 'TB', 'PB', 'EB', 'ZB', 'YB']
  const bandwidthSizes = ['Bps', 'Kbps', 'Mbps', 'Gbps', 'Tbps', 'Pbs', 'Ebps', 'Zbps', 'Ybps']

  if (bandwidth) {
    // Bandwidth is bits per second on a decimal ladder (1 Kbps = 1000
    // bits/s). The magnitude must be the one of the *bits*, and the
    // unit index the one of the decimal ladder -- picking the index
    // from the byte count with a base of 1024 left the unit a tier
    // behind (1 Gbps printed as "1000 Mbps").
    const bits = bytes * 8
    const i = Math.min(
      Math.floor(Math.log(bits) / Math.log(1000)),
      bandwidthSizes.length - 1
    )
    return parseFloat((bits / Math.pow(1000, i)).toFixed(dm)) + ' ' + bandwidthSizes[i]
  }

  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return parseFloat((bytes / Math.pow(k, i)).toFixed(dm)) + ' ' + sizes[i]
}
