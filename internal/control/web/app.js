// @ts-check
import { Client, RequestError } from './client.js'
/** @typedef {import('./client.js').Task} Task */
/** @typedef {import('./client.js').Action} Action */

/** @param {string} selector */
function $(selector) {
  const node = document.querySelector(selector)
  if (!(node instanceof HTMLElement)) throw new Error('Missing element')
  return node
}
/** @param {string} id */
const field = id => /** @type {HTMLInputElement} */ ($(id))
/** @param {string} id */
const dialog = id => /** @type {HTMLDialogElement} */ ($(id))
/** @param {string} id @param {string} value */
function text(id, value) { $(id).textContent = value }
/** @param {string} name */
function icon(name) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
  const use = document.createElementNS(svg.namespaceURI, 'use')
  use.setAttribute('href', `#${name}`)
  svg.setAttribute('aria-hidden', 'true')
  svg.append(use)
  return svg
}
/** @param {string} label @param {string} [symbol] */
function button(label, symbol) {
  const b = document.createElement('button')
  b.type = 'button'
  if (symbol) { b.append(icon(symbol)); b.title = label; b.setAttribute('aria-label',label) }
  else b.textContent = label
  return b
}
/** @type {Record<string,string>} */
const status = {
  queued:'等待中', connecting:'连接中', downloading:'下载中', verifying:'校验中', pausing:'暂停中', failed:'下载失败',
  needs_action:'待处理', completed:'已完成', paused:'已暂停', retry_wait:'等待重试', scheduled:'已计划', cancelled:'已取消',
}
/** @type {Record<string,string>} */
const filters = { list:'全部任务', download:'正在下载', wait:'等待下载', pause:'已暂停', done:'已完成', issue:'下载异常', close:'已取消' }
/** @type {Record<string,string>} */
const captions = { pause:'暂停', resume:'继续', retry:'重试', remove:'移除记录', cancel:'取消下载', recheck:'重新校验',
  connections:'调整连接数', priority:'设置优先级', policy:'续传策略', 'update-url':'更新地址并继续', limit:'任务限速', 'global-limit':'全局限速' }
/** @type {Record<string,string>} */
const issues = { auth:'链接不可用或需授权', network:'网络连接异常', io:'请检查服务端磁盘和目录权限', digest:'校验失败',
  certificate:'TLS 证书无效', conflict:'源文件已变更', range:'服务器返回的范围无效', missing:'临时文件丢失', uncertain:'无法确认远程版本' }
/** @param {Task} t */
function group(t) {
  switch (t.status) {
    case 'queued': case 'scheduled': case 'retry_wait': return 'wait'
    case 'paused': case 'pausing': return 'pause'
    case 'completed': return 'done'
    case 'failed': case 'needs_action': return 'issue'
    case 'cancelled': return 'close'
    default: return 'download'
  }
}
/** @param {Task} t */
function primary(t) {
  if (t.status === 'pausing') return ''
  switch (group(t)) {
    case 'done': return ''
    case 'pause': case 'close': return 'resume'
    case 'issue': return 'retry'
    default: return 'pause'
  }
}
/** @param {number} n */
function size(n) {
  if (n < 0) return '未知'
  const unit = Math.min(4, Math.floor(Math.log2(Math.max(1, n))/10))
  return `${(n / 1024**unit).toFixed(unit ? 1 : 0)} ${['B','KiB','MiB','GiB','TiB'][unit]}`
}
/** @param {number} n */
const rate = n => size(n) + '/s'
/** @param {Task} t */
function eta(t) {
  if (!t.speed || t.total <= t.downloaded) return '—'
  const sec = Math.ceil((t.total - t.downloaded) / t.speed)
  return sec < 60 ? sec+'s' : sec < 3600 ? Math.ceil(sec/60)+'m' : (sec/3600).toFixed(1)+'h'
}

/** @type {Map<string,Task>} */
const tasks = new Map()
/** @type {Set<string>} */
const selected = new Set()
/** @type {Client | undefined} */
let client
/** @type {AbortController | undefined} */
let stream
let reconnect = 0, toastTimer = 0, connected = false, busy = false
let filter = 'list', page = 0, current = '', globalLimit = 0, totalSpeed = 0
const perPage = 32
const history = Array.from({length:40}, () => 0)
text('#origin', location.host)
text('#endpoint', location.host)
if (matchMedia('(prefers-color-scheme: dark)').matches) document.documentElement.dataset.theme = 'dark'

/** @param {string} message */
function tell(message) {
  const n = $('#notice')
  const modals = document.querySelectorAll('dialog[open]')
  ;(modals[modals.length - 1] || document.body).append(n)
  n.textContent = message
  n.hidden = false
  clearTimeout(toastTimer)
  toastTimer = window.setTimeout(() => { n.hidden = true }, 3500)
}
/** @param {string} [reason] */
function logout(reason = '') {
  clearTimeout(reconnect)
  stream?.abort()
  client = undefined
  connected = false
  current = ''
  history.fill(0)
  selected.clear()
  tasks.clear()
  rows.clear()
  $('#detail-actions').replaceChildren()
  delete $('#detail-actions').dataset.key
  for (const modal of document.querySelectorAll('dialog')) modal.close()
  for (const form of document.forms) form.reset()
  $('#notice').hidden = true
  $('#rows').replaceChildren()
  $('#detail-list').replaceChildren()
  text('#detail-name','')
  field('#search-box').value = ''
  $('#gate').hidden = false
  $('#console').hidden = true
  field('#connect').disabled = false
  text('#login-error',reason)
  field('#token').focus()
}

function watch() {
  clearTimeout(reconnect)
  stream?.abort()
  if (!client || document.hidden) return
  stream = new AbortController()
  const {signal} = stream
  const lastStream = stream
  const timeout = window.setTimeout(() => lastStream.abort('timeout'), 12000)
  client.watch(signal, state => {
    if (signal.aborted) return
    clearTimeout(timeout)
    if (state.snapshot) tasks.clear()
    for (const t of state.tasks) {
      const prev = tasks.get(t.id)
      if (!prev || prev.revision <= t.revision) tasks.set(t.id,t)
    }
    for (const id of state.removed || []) tasks.delete(id)
    for (const id of selected) if (!tasks.has(id)) selected.delete(id)
    globalLimit = state.globalSpeedLimit
    connected = true
    $('#gate').hidden = true
    $('#console').hidden = false
    $('#console').classList.remove('offline')
    text('#connection','实时同步')
    render()
  }).catch(err => {
    if (stream !== lastStream || (signal.aborted && signal.reason !== 'timeout')) return
    if (!connected || err instanceof RequestError && err.status === 401) {
      logout(err instanceof RequestError ? err.message : '连接失败，请检查服务地址。')
    } else {
      $('#console').classList.add('offline')
      text('#connection','正在重连')
      reconnect = window.setTimeout(watch, 2500)
    }
  }).finally(() => clearTimeout(timeout))
}
$('#login').onsubmit = e => {
  e.preventDefault()
  client = new Client(field('#token').value)
  field('#token').value = ''
  text('#login-error','')
  field('#connect').disabled = true
  filter = 'list'
  page = 0
  watch()
}
$('#logout').onclick = () => logout()
document.addEventListener('visibilitychange',watch)
window.addEventListener('pagehide', () => logout())
$('#mode').onclick = () => {
  const style = document.documentElement.dataset
  style.theme = style.theme === 'dark' ? 'light' : 'dark'
}
$('#density').onclick = () => $('#console').classList.toggle('compact')
$('#search-box').oninput = $('#sort').onchange = () => { page = 0; selected.clear(); render() }
$('#prev').onclick = () => { page--; selected.clear(); render() }
$('#next').onclick = () => { page++; selected.clear(); render() }

for (const [key, label] of Object.entries(filters)) {
  const b = button(label,key)
  b.id = 'filter-' + key
  b.append(label,document.createElement('small'))
  b.onclick = () => { filter = key; page = 0; selected.clear(); render() }
  $('nav').append(b)
}

/** @param {Task} t */
function taskRow(t) {
  const el = document.createElement('div')
  el.className = 'row grid'
  el.dataset.id = t.id
  const select = document.createElement('input')
  select.type = 'checkbox'
  select.setAttribute('aria-label','选择 ' + t.name)
  select.onchange = () => {
    if (select.checked) selected.add(t.id); else selected.delete(t.id)
    render()
  }
  const title = button(t.name, 'file')
  title.className = 'name'
  const name = document.createElement('b'), description = document.createElement('small'), file = document.createElement('span')
  name.textContent = t.name
  file.append(name,description)
  title.append(file)
  title.onclick = () => { current = t.id; detail(); dialog('#details').showModal() }
  const state = document.createElement('span'), fill = document.createElement('div'), value = document.createElement('span')
  state.className = 'status'
  fill.className = 'progress'
  const bar = document.createElement('progress')
  bar.max = 100
  bar.setAttribute('aria-label', '下载进度')
  fill.append(value,bar)
  const speed = document.createElement('span'), remaining = document.createElement('span')
  speed.className = 'rate'
  remaining.className = 'eta'
  const quick = document.createElement('div'), more = button('详情与操作','more')
  quick.className = 'quick'
  more.onclick = title.onclick
  quick.append(more)
  el.append(select,title,state,fill,speed,remaining,quick)
  /** @param {Task} next */
  function update(next) {
    el.dataset.group = group(next)
    select.checked = selected.has(next.id)
    state.textContent = status[next.status] ?? next.status
    description.textContent = next.status === 'completed' ? size(next.total) : size(next.downloaded)+' / '+size(next.total)
    const percent = next.status === 'completed' ? 100 : next.total > 0 ? Math.min(99.9,100*next.downloaded/next.total) : 0
    bar.value = percent
    value.textContent = next.total < 0 ? '—' : percent.toFixed(percent > 0 && percent < 100 ? 1 : 0)+'%'
    speed.textContent = next.speed ? rate(next.speed) : '—'
    remaining.textContent = eta(next)
    const action = primary(next)
    if (action !== quick.dataset.action) {
      quick.dataset.action = action
      quick.replaceChildren(more)
      if (action) {
        const b = button(captions[action] ?? action,action)
        b.onclick = () => execute([{action,id:t.id}])
        quick.prepend(b)
      }
    }
  }
  return { el, update }
}
/** @type {Map<string, ReturnType<typeof taskRow>>} */
const rows = new Map()
function render() {
  const all = [...tasks.values()]
  /** @type {Record<string,number>} */
  const counts = { list:all.length }
  totalSpeed = 0
  for (const t of all) {
    const key = group(t)
    counts[key] = (counts[key] || 0) + 1
    totalSpeed += t.speed
  }
  for (const key of Object.keys(filters)) {
    text(`#filter-${key} small`,String(counts[key] || 0))
    $('#filter-'+key).setAttribute('aria-current',String(key === filter))
  }
  const search = field('#search-box').value.trim().toLowerCase()
  const list = all.filter(t => (filter === 'list' || group(t) === filter) && (!search || (t.name+' '+t.id).toLowerCase().includes(search)))
  const sort = field('#sort').value
  list.sort((a,b) => (sort === 'name' ? a.name.localeCompare(b.name) : sort === 'speed' ? b.speed-a.speed : sort === 'total' ? b.total-a.total : b.createdAt-a.createdAt) || a.id.localeCompare(b.id))
  const pages = Math.max(1,Math.ceil(list.length/perPage))
  page = Math.max(0, Math.min(pages-1,page))
  const shown = list.slice(page*perPage,(page+1)*perPage)
  const ids = new Set(shown.map(t=>t.id))
  for (const id of selected) if (!ids.has(id)) selected.delete(id)
  const container = $('#rows')
  for (const [id,row] of rows) if (!ids.has(id)) { row.el.remove(); rows.delete(id) }
  shown.forEach((t,index) => {
    const row = rows.get(t.id) || taskRow(t)
    rows.set(t.id,row)
    row.update(t)
    const at = container.children.item(index)
    if (at !== row.el) container.insertBefore(row.el,at)
  })
  text('#title', filters[filter] || '')
  text('#count', selected.size ? `${selected.size} / ${list.length}` : String(list.length))
  text('#speed',rate(totalSpeed)); text('#mobile-speed',rate(totalSpeed))
  text('#activity',`${counts.download || 0} 项活动任务`)
  text('#cap',globalLimit ? `限速 ${rate(globalLimit)}` : '全局不限速')
  $('#bulk').hidden = !selected.size
  $('#pager').hidden = pages === 1
  text('#pages', `${page+1} / ${pages}`)
  field('#prev').disabled = page === 0
  field('#next').disabled = page >= pages-1
  $('#empty').hidden = list.length > 0
  text('#empty h2',all.length ? '没有匹配的任务' : '还没有任务')
  text('#empty p',all.length ? '试试其他状态或搜索词。' : '新建任务后，可在这里查看下载进度。')
  const check = field('#check-all')
  check.disabled = !shown.length
  check.checked = selected.size > 0 && selected.size === shown.length
  check.indeterminate = selected.size > 0 && selected.size < shown.length
  check.onchange = () => { selected.clear(); if (check.checked) for (const id of ids) selected.add(id); render() }
  if (dialog('#details').open) detail()
}
setInterval(() => {
  if (document.hidden || !connected) return
  history.shift(); history.push(totalSpeed)
  const max = Math.max(...history,1)
  document.querySelector('#curve')?.setAttribute('points', history.map((n,i)=>`${i*160/39},${37-35*n/max}`).join(' '))
},1000)

function detail() {
  const t = tasks.get(current)
  if (!t) { dialog('#details').close(); return }
  text('#detail-name',t.name)
  const data = $('#detail-list')
  data.replaceChildren()
  const fields = {
    '任务 ID':t.id, '状态':status[t.status], '创建时间':new Date(t.createdAt).toLocaleString(),
    '计划开始': t.startAt ? new Date(t.startAt).toLocaleString() : '',
    '传输':size(t.downloaded)+' / '+size(t.total), '即时速度':rate(t.speed),
    '任务限速':t.speedLimit ? rate(t.speedLimit) : '不限速', '连接':`${t.connections} / ${t.maxConnections || '自动'}`,
    '续传策略':t.policy === 'smart' ? '智能' : t.policy === 'strict' ? '严格' : '宽松',
    '优先级':t.priority === 1 ? '高' : t.priority === -1 ? '低' : '普通',
    'SHA-256':t.sha256,'SHA-512':t.sha512,'提示':t.issue ? issues[t.issue] || '下载异常，请检查链接并重试。' : '',
  }
  for (const [key,value] of Object.entries(fields)) if (value) {
    const dt = document.createElement('dt'), dd = document.createElement('dd')
    dt.textContent = key; dd.textContent = value; data.append(dt,dd)
  }
  const main = primary(t)
  const actions = [main]
  if (t.status !== 'completed') actions.push('limit','priority')
  if (t.status !== 'completed' && t.status !== 'pausing') actions.push('connections')
  if (main === 'pause') actions.push('cancel')
  if (main === 'resume' || main === 'retry') actions.push('policy','recheck','update-url')
  if (main !== 'pause' && t.status !== 'pausing') actions.push('remove')
  const buttons = $('#detail-actions')
  if (buttons.dataset.key === t.id + actions.join()) return
  buttons.dataset.key = t.id + actions.join()
  buttons.replaceChildren()
  for (const action of actions) if (action) {
    const b = button(captions[action] ?? action)
    if (action === 'remove') b.className = 'danger'
    b.onclick = () => {
      if (action === main || action === 'recheck') execute([{action,id:t.id}])
      else edit(action,[t.id])
    }
    buttons.append(b)
  }
}

/** @param {unknown} err */
function failure(err) {
  if (err instanceof RequestError && err.status === 401) logout(err.message)
  else tell(err instanceof RequestError ? err.message : '服务连接异常，请检查任务状态。')
}
/** @param {Action[]} list */
async function execute(list) {
  if (!client || busy || !list.length) return
  const api = client
  busy = true
  let count = 0
  try {
    for (const action of list) {
      if (api !== client) return
      await api.action(action)
      count++
    }
    if (api !== client) return
    selected.clear()
    dialog('#edit').close()
    if (list.some(x=>x.action==='remove')) dialog('#details').close()
    tell(count > 1 ? `已处理 ${count} 项` : '操作成功')
    render()
  } catch (err) {
    if (api !== client) return
    if (count) tell(`已处理 ${count} 项，后续操作停止。请核对剩余任务状态。`)
    else failure(err)
  } finally { busy = false }
}
for (const b of document.querySelectorAll('button[data-bulk]')) {
  b.addEventListener('click', () => {
    const action = b.getAttribute('data-bulk') || ''
    const ids = [...selected].filter(id => {
      const t = tasks.get(id)
      return t && (action === 'remove' ? primary(t) !== 'pause' && t.status !== 'pausing' : primary(t) === action)
    })
    if (!ids.length) return tell('选中的任务不适用此操作。')
    if (action === 'remove') edit(action,ids)
    else execute(ids.map(id=>({id,action})))
  })
}
for (const b of document.querySelectorAll('button[data-close]')) b.addEventListener('click',()=>b.closest('dialog')?.close())
for (const d of document.querySelectorAll('dialog')) d.addEventListener('close',()=>d.querySelector('form')?.reset())
$('#global').onclick = () => edit('global-limit',[''])
/** @param {string} action @param {string[]} ids */
function edit(action, ids) {
  const task = tasks.get(ids[0] ?? '')
  const limit = action === 'limit' || action === 'global-limit'
  text('#edit-heading',captions[action] || '')
  text('#explain',action === 'remove' ? `确认移除 ${ids.length} 条记录？保留已下载的文件及临时数据。` : action === 'cancel' ? '停止下载并保留已有进度。' : task?.name || '对所有正在下载和新建的任务生效。')
  $('#speed-field').hidden = !limit
  field('#limit').required = limit
  field('#limit').value = limit ? String(Math.ceil((task?.speedLimit ?? globalLimit)/1024)) : ''
  $('#connections-field').hidden = action !== 'connections'
  field('#change-connections').required = action === 'connections'
  field('#change-connections').value = action === 'connections' ? String(task?.maxConnections ?? 0) : ''
  $('#url-field').hidden = action !== 'update-url'
  field('#url').required = action === 'update-url'
  $('#policy-field').hidden = action !== 'policy'
  field('#policy').value = task?.policy ?? 'smart'
  $('#priority-field').hidden = action !== 'priority'
  field('#priority').value = String(task?.priority ?? 0)
  text('#confirm',action === 'remove' ? '确认移除' : '确定')
  $('#edit form').onsubmit = event => {
    event.preventDefault()
    execute(ids.map(id=>({action,id,
      speedLimit:limit ? Number(field('#limit').value)*1024 : undefined,
      maxConnections:action === 'connections' ? Number(field('#change-connections').value) : undefined,
      priority:action === 'priority' ? Number(field('#priority').value) : undefined,
      policy:action === 'policy' ? field('#policy').value : undefined,
      url:action === 'update-url' ? field('#url').value.trim() : undefined,
    })))
  }
  dialog('#edit').showModal()
}
$('#new').onclick = () => { text('#create-now','开始下载'); dialog('#create').showModal() }
$('#start').oninput = () => text('#create-now',field('#start').value ? '按计划下载' : '开始下载')
$('#create form').onsubmit = async e => {
  e.preventDefault()
  if (!client || busy) return
  const urls = field('#links').value.split(/\r?\n/).map(s=>s.trim()).filter(Boolean)
  if (!urls.length || urls.length > 100) return tell('每批请输入 1 到 100 个链接。')
  const name = field('#filename').value.trim(), expectedSHA256 = field('#sha256').value, expectedSHA512 = field('#sha512').value
  if (urls.length > 1 && (name || expectedSHA256 || expectedSHA512)) return tell('批量任务请留空文件名和校验值。')
  const startPaused = e.submitter?.getAttribute('value') === 'paused'
  const startAt = field('#start').value ? new Date(field('#start').value).getTime() : 0
  if (startAt && (startAt <= Date.now() || startPaused)) return tell('计划时间需晚于当前时间，请选择按计划下载。')
  const batch = urls.map(url=>({url,name,expectedSHA256,expectedSHA512,startAt,startPaused,
    speedLimit:Number(field('#create-speed').value)*1024, maxConnections:Number(field('#connections').value),
    priority:Number(field('#create-priority').value), policy:field('#create-policy').value,
  }))
  const api = client
  busy = true
  try {
    await api.create(batch)
    if (api !== client) return
    dialog('#create').close()
    field('#search-box').value = ''; filter = 'list'; page = 0; selected.clear()
    render()
    tell(`已添加 ${urls.length} 项任务`)
  } catch (err) { if (api === client) failure(err) }
  finally { busy = false }
}
