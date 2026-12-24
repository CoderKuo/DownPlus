import { submitLink } from './browser-api.js'

const token = document.querySelector('#token')
const result = document.querySelector('#result')
const send = document.querySelector('#send')
const cancel = document.querySelector('#cancel')
let url = ''

cancel.onclick = () => window.close()
window.onkeydown = event => { if (event.key === 'Escape') window.close() }
window.onpagehide = () => { token.value = ''; url = '' }

chrome.runtime.sendMessage(location.hash.slice(1)).then(link => {
  const target = new URL(link)
  if (!['http:', 'https:'].includes(target.protocol) || target.username || target.password) throw new Error()
  url = target.href
  document.querySelector('#host').textContent = target.origin
  send.disabled = false
}).catch(() => { result.textContent = '链接已失效，请重新选择。' })

document.querySelector('form').onsubmit = async event => {
  event.preventDefault()
  if (!url || send.disabled) return
  send.disabled = true
  const bearer = token.value
  token.value = ''
  result.textContent = '正在发送…'
  try {
    const status = await submitLink(url, bearer)
    if (status === 201) {
      url = ''
      token.disabled = true
      result.textContent = '已提交到 DownPlus。'
      cancel.textContent = '关闭'
    } else {
      result.textContent = status === 401 ? '请检查专用令牌及浏览器接管配置。' : '服务未接受此链接，请检查公网下载地址。'
      send.disabled = false
    }
  } catch {
    result.textContent = '未收到服务确认，请检查本机任务列表后再试。'
    send.disabled = false
  }
}
