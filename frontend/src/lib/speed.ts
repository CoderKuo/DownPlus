const KiB = 1024
const MiB = 1024 * KiB
const units = { 'KiB/s': KiB, 'MiB/s': MiB }
export type SpeedUnit = keyof typeof units
export type SpeedDraft = { amount: string; unit: SpeedUnit }

export function speedDraft(bytesPerSecond = 0): SpeedDraft {
  // 非整 KiB 的服务端值用 KiB/s 编辑，最多 10 位小数即可无损回填。
  const unit = !bytesPerSecond || (bytesPerSecond >= MiB && bytesPerSecond % KiB === 0) ? 'MiB/s' : 'KiB/s'
  const amount = (bytesPerSecond / units[unit]).toFixed(10).replace(/\.?0+$/, '')
  return { amount, unit }
}

export function formatSpeedLimit(bytesPerSecond = 0) {
  if (!bytesPerSecond) return '不限速'
  const { amount, unit } = speedDraft(bytesPerSecond)
  return `${amount} ${unit}`
}

// 精确检查换算后的整字节值，不四舍五入或将无效输入当作解除限速。
export function parseSpeedLimit({ amount, unit }: SpeedDraft): number | null {
  const value = amount.trim()
  if (value.length > 48 || !/^(?:\d+(?:\.\d*)?|\.\d+)$/.test(value)) return null
  const [integer, fraction = ''] = value.split('.')
  const numerator = BigInt(`${integer}${fraction}`) * BigInt(units[unit])
  const denominator = 10n ** BigInt(fraction.length)
  if (numerator % denominator !== 0n) return null
  const bytes = Number(numerator / denominator)
  return bytes === 0 || (bytes >= KiB && bytes <= 10 * 1024 * MiB) ? bytes : null
}

export const speedError = '限速应为 0（不限速）或 1 KiB/s 至 10 GiB/s，换算后须为整数个字节/秒。'
