import { formatSpeedLimit } from '@/lib/speed'
import { dayLabels, days, type Schedule, type View } from './model'

const minute = (value: string) => Number(value.slice(0, 2)) * 60 + Number(value.slice(3))

// Display on the weekday the bandwidth is used, even when the window started
// the previous night. Each lane is drawn bottom-up so the first rule wins.
function spans(schedule: Schedule, day: number) {
  if (!schedule.enabled) return []
  const start = minute(schedule.start), end = minute(schedule.end)
  const result: [number, number][] = []
  if (start > end && end && schedule.weekdays.includes((day + 6) % 7)) result.push([0, end])
  if (schedule.weekdays.includes(day)) result.push([start, start < end ? end : 1440])
  return result
}

export function ScheduleChart({ view }: { view: View }) {
  const { config: { schedules }, active, regularLimit } = view
  const labels = dayLabels()
  return <figure className="automation-week">
    <figcaption>
      <div>当前全局限速 <strong>{formatSpeedLimit(schedules[active]?.speedLimit ?? regularLimit)}</strong></div>
      <span>常规限速：{formatSpeedLimit(regularLimit)}</span>
    </figcaption>
    <div className="automation-graph" aria-hidden="true">
      <div className="automation-hours"><span>00</span><span>06</span><span>12</span><span>18</span><span>24</span></div>
      {days.map(day => <div key={day} className="automation-day">
        <span>{labels[day]}</span>
        <div>{schedules.map((s, i) => spans(s, day).map(([start, end]) =>
          <i key={`${i}-${start}`} data-active={active === i} title={`${s.start} – ${s.end} · ${formatSpeedLimit(s.speedLimit)}`}
            style={{ left: `${start / 14.4}%`, width: `${(end - start) / 14.4}%`, zIndex: schedules.length - i }} />))}</div>
      </div>)}
    </div>
  </figure>
}
