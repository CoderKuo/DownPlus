export const two = (n: number) => String(n).padStart(2, '0')

export function localDate(date: Date) {
  return `${String(date.getFullYear()).padStart(4, '0')}-${two(date.getMonth() + 1)}-${two(date.getDate())}`
}

export function localMinute(date: Date) {
  return `${localDate(date)}T${two(date.getHours())}:${two(date.getMinutes())}`
}

export const nextMinute = (now = Date.now()) => localMinute(new Date(now + 60000))
export const validTime = (value: string) => /^(?:[01]\d|2[0-3]):[0-5]\d$/.test(value)

// Date-only strings parse as UTC. Use local noon for calendar arithmetic,
// and round-trip local timestamps to reject rollover and gaps at DST changes.
export function validDate(value: string) {
  return /^\d{4}-\d\d-\d\d$/.test(value) && !value.startsWith('0000') && localDate(new Date(`${value}T12:00`)) === value
}

export function validDateTime(value: string) {
  return value.length === 16 && value[10] === 'T' && validDate(value.slice(0, 10)) &&
    validTime(value.slice(11)) && localMinute(new Date(value)) === value
}

export function shiftDate(day: string, days: number, months = 0) {
  const date = new Date(`${day}T12:00`)
  if (months) {
    const original = date.getDate()
    date.setMonth(date.getMonth() + months, 1)
    const end = new Date(date)
    end.setMonth(end.getMonth() + 1, 0)
    date.setDate(Math.min(original, end.getDate()))
  }
  date.setDate(date.getDate() + days)
  if (date.getFullYear() < 1) return '0001-01-01'
  if (date.getFullYear() > 9999) return '9999-12-31'
  return localDate(date)
}

export function monthGrid(day: string, weekStart: number) {
  const start = `${day.slice(0, 7)}-01`
  const date = new Date(`${start}T12:00`)
  const offset = (date.getDay() - weekStart + 7) % 7
  return Array.from({ length: 42 }, (_, i) => {
    const cell = new Date(date)
    cell.setDate(1 + i - offset)
    return cell.getFullYear() < 1 || cell.getFullYear() > 9999 ? '' : localDate(cell)
  })
}
