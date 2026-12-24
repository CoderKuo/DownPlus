import { describe, expect, it } from 'vitest'
import { localDate, localMinute, monthGrid, nextMinute, shiftDate, validDate, validDateTime, validTime } from './local-time'

describe('本地日历和时分输入', () => {
  it('支持每一分钟，拒绝残缺输入和溢出', () => {
    for (const time of ['00:00', '04:07', '12:53', '23:59']) expect(validTime(time)).toBe(true)
    for (const time of ['', '7:00', '24:00', '00:60', '23:1', '12:30:00', ' 01:23']) expect(validTime(time)).toBe(false)
  })

  it('保持本地日历日、分钟和跨午夜的最早开始时间', () => {
    const end = new Date(2039, 11, 31, 23, 59, 51)
    expect(localDate(end)).toBe('2039-12-31')
    expect(localMinute(end)).toBe('2039-12-31T23:59')
    expect(nextMinute(end.getTime())).toBe('2040-01-01T00:00')
    expect(nextMinute(new Date(2040, 0, 1, 0, 0).getTime())).toBe('2040-01-01T00:01')
    expect(new Date(localMinute(end)).getTime()).toBe(end.getTime() - 51000)
  })

  it('拒绝自动进位的日期、UTC、无时间和不规范的日期时间', () => {
    expect(validDate('2000-02-29')).toBe(true)
    expect(validDateTime('2040-02-29T08:09')).toBe(true)
    for (const date of ['', '0000-01-01', '2100-02-29', '2027-04-31', '2028-13-01', '2028-2-03']) {
      expect(validDate(date)).toBe(false)
      expect(validDateTime(`${date}T08:09`)).toBe(false)
    }
    for (const time of ['', '2028-02-29', '2028-02-29T08:00Z', '2028-02-29 08:00', '2028-02-29T24:00']) {
      expect(validDateTime(time)).toBe(false)
    }
  })

  it('月末移动不跳月，日移动可跨年并限定在四位年份内', () => {
    expect(shiftDate('2028-01-31', 0, 1)).toBe('2028-02-29')
    expect(shiftDate('2100-03-31', 0, -1)).toBe('2100-02-28')
    expect(shiftDate('2028-01-01', -1)).toBe('2027-12-31')
    expect(shiftDate('0001-01-01', -7)).toBe('0001-01-01')
    expect(shiftDate('9999-12-31', 0, 1)).toBe('9999-12-31')
  })

  it('固定六周，跟随语言切换周首且不重复日期', () => {
    const monday = monthGrid('2024-02-29', 1)
    expect(new Set(monday).size).toBe(42)
    expect(monday[0]).toBe('2024-01-29')
    expect(monday[31]).toBe('2024-02-29')
    expect(monday.at(-1)).toBe('2024-03-10')
    expect(monthGrid('2024-02-01', 0)[0]).toBe('2024-01-28')
    expect(monthGrid('9999-12-31', 1).at(-1)).toBe('')
  })
})
