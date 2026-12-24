// @ts-check
/**
 * @typedef {{id:string, name:string, status:string, revision:number, createdAt:number,
 *  downloaded:number, speed:number, total:number, speedLimit:number, policy:string,
 *  priority:number, maxConnections:number, connections:number, startAt:number,
 *  sha256?:string, sha512?:string, issue?:string}} Task
 * @typedef {{snapshot:boolean, sequence:number, globalSpeedLimit:number, tasks:Task[], removed?:string[]}} State
 * @typedef {{action:string,id?:string,speedLimit?:number,maxConnections?:number,priority?:number,url?:string,policy?:string}} Action
 */

/** @type {Record<number,string>} */
const messages = {
  400: '参数无效，请核对后重试。', 401: '管理令牌无效，请重新连接。',
  403: '服务拒绝了此来源或操作。', 404: '任务已不存在。',
  409: '操作未完成。请检查任务状态、重复链接或存储空间。',
  413: '输入过长，请分批提交。', 422: '请检查公网直链、文件名、限速及校验值。',
  429: '请求过于频繁，请稍后再试。',
}

export class RequestError extends Error {
  /** @param {number} status */
  constructor(status) {
    super(messages[status] || '连接中断，请检查守护进程。')
    this.status = status
  }
}

export class Client {
  /** @param {string} token */
  constructor(token) { this.token = token }

  /** @param {string} path @param {AbortSignal} signal @param {object} [body] */
  async request(path, signal, body) {
    const response = await fetch(path, {
      signal, method: body ? 'POST' : 'GET', credentials: 'omit', cache: 'no-store',
      mode: 'same-origin', redirect: 'error', referrerPolicy: 'no-referrer',
      headers: { Authorization: `Bearer ${this.token}`, 'Content-Type': 'application/json' },
      body: body && JSON.stringify(body),
    })
    if (!response.ok) throw new RequestError(response.status)
    return response
  }

  /** @param {Action} action */
  action(action) { return this.request('/api/actions', AbortSignal.timeout(15000), action) }

  /** @param {object[]} tasks */
  create(tasks) { return this.request('/api/tasks', AbortSignal.timeout(15000), { tasks }) }

  /** @param {AbortSignal} signal @param {(state:State)=>void} onState */
  async watch(signal, onState) {
    const response = await this.request('/api/events', signal)
    if (!response.body) throw new RequestError(0)
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
    let buffer = '', sequence = -1, watchdog = 0
    try {
      for (;;) {
        // Recover from a silent connection loss after two missed heartbeats.
        watchdog = window.setTimeout(() => { void reader.cancel().catch(() => {}) }, 35000)
        const part = await reader.read()
        clearTimeout(watchdog)
        if (part.done) throw new RequestError(0)
        buffer += part.value
        const lines = buffer.split('\n')
        buffer = lines.pop() ?? ''
        for (const line of lines) {
          if (!line) continue // heartbeat
          /** @type {State} */
          const state = JSON.parse(line)
          if (!state.snapshot && state.sequence <= sequence) continue
          // Reconnect for a fresh snapshot on any missing sequence.
          if (!state.snapshot && (sequence === -1 || state.sequence !== sequence + 1)) throw new RequestError(0)
          sequence = state.sequence
          onState(state)
        }
      }
    } finally {
      clearTimeout(watchdog)
      await reader.cancel().catch(() => {})
    }
  }
}
