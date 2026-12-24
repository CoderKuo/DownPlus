import { describe, expect, it } from 'vitest'
import { formatSpeedLimit, parseSpeedLimit, speedDraft } from './speed'

describe('单任务与全局限速', () => {
  it('按二进制单位换算，0 与上下边界均为合法值', () => {
    expect(parseSpeedLimit({ amount: ' 0 ', unit: 'MiB/s' })).toBe(0)
    expect(parseSpeedLimit({ amount: '1', unit: 'KiB/s' })).toBe(1024)
    expect(parseSpeedLimit({ amount: '.5', unit: 'MiB/s' })).toBe(524288)
    expect(parseSpeedLimit({ amount: '1.5', unit: 'MiB/s' })).toBe(1572864)
    expect(parseSpeedLimit({ amount: '10240', unit: 'MiB/s' })).toBe(10737418240)
    expect(parseSpeedLimit({ amount: '10485760', unit: 'KiB/s' })).toBe(10737418240)
    expect(formatSpeedLimit(0)).toBe('不限速')
    expect(formatSpeedLimit(524288)).toBe('512 KiB/s')
    expect(formatSpeedLimit(1572864)).toBe('1.5 MiB/s')
  })
  it('任意有效字节值可精确回填，包含超过 32 位的数', () => {
    for (const value of [0, 1024, 1025, 1234567, 4294967296, 10737418239, 10737418240]) {
      expect(parseSpeedLimit(speedDraft(value))).toBe(value)
    }
  })
  it('拒绝非数字、空值、越界和不足整字节，不做隐式截断或解除限速', () => {
    for (const amount of ['', ' ', '-1', '+1', '1x', '0x20', '1e3', 'NaN', 'Infinity', '.', '0.5', '1.1',
      '10485761', '1.0000000000000000001', '0'.repeat(200)]) {
      expect(parseSpeedLimit({ amount, unit: 'KiB/s' })).toBeNull()
    }
    expect(parseSpeedLimit({ amount: '0.00048828125', unit: 'MiB/s' })).toBeNull()
    expect(parseSpeedLimit({ amount: '10240.00000095367431640625', unit: 'MiB/s' })).toBeNull()
  })
})
