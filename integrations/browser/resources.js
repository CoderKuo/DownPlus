import { submitLink } from './browser-api.js'

const $ = id => document.getElementById(id)
const type = $('type')
const size = $('size')
const all = $('all')
const send = $('send')
const token = $('token')
const result = $('result')
const cancel = $('cancel')
const rows = []
let sending = false
let stop = false

function formatSize(bytes) {
  if (bytes === null) return '未知'
  const unit = Math.min(4, Math.floor(Math.log2(Math.max(bytes, 1)) / 10))
  return `${(bytes / 1024**unit).toFixed(unit ? 1 : 0)} ${['B','KiB','MiB','GiB','TiB'][unit]}`
}

function addRow(item) {
  const target = new URL(item.url)
  const row = $('item').content.firstElementChild.cloneNode(true)
  const box = row.querySelector('input')
  const badge = row.querySelector('em')
  const name = row.querySelector('strong')
  name.textContent = decodeURIComponent(target.pathname.split('/').pop())
  name.title = decodeURIComponent(target.pathname)
  row.querySelector('small').textContent = target.origin
  row.querySelector('b').textContent = item.type
  badge.textContent = formatSize(item.size)
  box.onchange = refresh
  $('links').append(row)
  rows.push({...item, row, box, badge, locked:false})
}

function sizeBand(bytes) {
  if (bytes === null) return 'unknown'
  if (bytes < 1024**2) return 'small'
  return bytes < 100 * 1024**2 ? 'medium' : 'large'
}

function selected() {
  return rows.filter(item => !item.row.hidden && !item.locked && item.box.checked)
}

function refresh() {
  const visible = rows.filter(item => !item.row.hidden)
  const available = visible.filter(item => !item.locked)
  const count = selected().length
  for (const item of rows) item.box.disabled = sending || item.locked
  all.disabled = sending || !available.length
  all.checked = count > 0 && count === available.length
  all.indeterminate = count > 0 && count < available.length
  $('count').textContent = `${visible.length} / ${rows.length} 项`
  $('selected').textContent = `已选 ${count} 项`
  $('empty').hidden = visible.length > 0
  type.disabled = size.disabled = sending || !rows.length
  token.disabled = sending || !rows.some(item => !item.locked)
  send.disabled = sending || !count
  cancel.disabled = sending && stop
  cancel.textContent = sending ? '停止后续' : token.disabled ? '关闭' : '取消'
}

function filter() {
  for (const item of rows) {
    item.row.hidden = type.value !== '' && type.value !== item.type || size.value !== 'all' && size.value !== sizeBand(item.size)
    // A filter must never leave an invisible link queued for confirmation.
    if (item.row.hidden) item.box.checked = false
  }
  refresh()
}

type.onchange = size.onchange = filter
all.onchange = () => {
  for (const item of rows) if (!item.row.hidden && !item.locked) item.box.checked = all.checked
  refresh()
}
cancel.onclick = () => {
  if (!sending) return window.close()
  stop = true
  cancel.disabled = true
  result.textContent = '正在停止，等待当前请求返回…'
}
window.onkeydown = event => { if (event.key === 'Escape') cancel.click() }
window.onpagehide = () => {
  stop = true
  token.value = ''
  rows.length = 0
  $('links').replaceChildren()
}

chrome.runtime.sendMessage(location.hash.slice(1)).then(snapshot => {
  if (snapshot?.unavailable) {
    $('empty').textContent = '无法读取此页面。请在当前普通网页中重试。'
  } else {
    if (!Array.isArray(snapshot?.items)) throw new Error()
    for (const item of snapshot.items) addRow(item)
    for (const value of [...new Set(rows.map(item => item.type))].sort()) type.add(new Option(value, value))
    $('limit').hidden = !snapshot.limited
    $('empty').textContent = rows.length ? '没有符合筛选条件的链接。' : '本页没有符合条件的公开下载链接。'
  }
}).catch(() => {
  $('empty').textContent = '列表已失效，请从扩展菜单重新选择。'
}).finally(refresh)

function mark(item, label, locked = false) {
  item.row.dataset.state = label === '已提交' ? 'done' : 'error'
  item.badge.textContent = label
  item.locked = locked
  if (locked) item.box.checked = false
}

document.querySelector('form').onsubmit = async event => {
  event.preventDefault()
  const batch = selected()
  if (sending || !batch.length || !token.validity.valid) return
  sending = true
  stop = false
  refresh()
  const bearer = token.value
  token.value = ''
  let accepted = 0, rejected = 0, uncertain = 0
  let note = ''
  // One request at a time. Never retry automatically: a lost reply can still
  // mean the daemon created a task. Let the user check before resubmitting.
  for (const [i, item] of batch.entries()) {
    if (i) await new Promise(resolve => setTimeout(resolve, 150))
    if (stop) { note = '已停止后续发送。'; break }
    result.textContent = `正在发送 ${i+1} / ${batch.length}…`
    let status
    try { status = await submitLink(item.url, bearer) } catch { status = 0 }
    if (status === 201) {
      accepted++
      mark(item, '已提交', true)
    } else if (status === 409 || status === 422) {
      rejected++
      mark(item, status === 409 ? '任务冲突' : '链接被拒')
    } else if (status === 401 || status === 403 || status === 429) {
      rejected++
      mark(item, '未接受')
      note = status === 429 ? '服务限流，请稍后再试。' : '请检查专用令牌及浏览器接管配置。'
      break
    } else {
      uncertain++
      mark(item, '待核对', true)
      note = '未收到服务确认，请先核对本机任务列表。'
      break
    }
  }
  const remaining = batch.length - accepted - rejected - uncertain
  result.textContent = `已提交 ${accepted} 项，失败 ${rejected} 项，待核对 ${uncertain} 项，未发送 ${remaining} 项。${note}`
  sending = false
  refresh()
}
