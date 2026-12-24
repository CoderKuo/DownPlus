import type { FloatingSummary } from './compact'

const span = 60_000
export type RatePoint = Pick<FloatingSummary, 'speed' | 'upload'> & { at: number }

// Retain only measured rates. Use elapsed time, not array indices: throttled
// WebViews and retries can leave holes in the last minute of observations.
export function recordRate(history: RatePoint[], { speed, upload }: FloatingSummary, at: number) {
  const rate = (n: number) => Number.isFinite(n) && n > 0 ? n : 0
  const kept = history.filter(p => p.at >= at - span && p.at < at).slice(-60)
  return [...kept, { at, speed: rate(speed), upload: rate(upload) }]
}

export function SpeedCurve({ history }: { history: RatePoint[] }) {
  const last = history.at(-1)
  if (!last) return null
  const now = last.at
  const peak = history.reduce((max, sample) => Math.max(max, sample.speed, sample.upload), 1)
  const y = (value: number) => (36 - 32 * (value / peak)).toFixed(1)
  function trace(key: 'speed' | 'upload') {
    return history.map((sample, i) => {
      const x = 304 - (now - sample.at) / span * 300
      const previous = history[i - 1]
      const join = previous && sample.at - previous.at < 1900
      return `${join ? 'L' : 'M'}${x.toFixed(1)},${y(sample[key])}`
    }).join(' ')
  }
  return <svg className="floating-curve" viewBox="0 0 308 40" preserveAspectRatio="none" role="img"
    aria-label="下载和上传速度曲线（最近 60 秒）">
    <title>下载和上传速度曲线（最近 60 秒）</title>
    <path className="curve-grid" d="M4 4H304 M4 20H304 M4 36H304 M4 4V36 M79 4V36 M154 4V36 M229 4V36 M304 4V36" />
    <g className="curve-download">
      <path d={trace('speed')} />
      <circle cx="304" cy={y(last.speed)} r="2.8" />
    </g>
    <g className="curve-upload">
      <path d={trace('upload')} strokeDasharray="3 3" />
      <circle cx="304" cy={y(last.upload)} r="2" />
    </g>
  </svg>
}
