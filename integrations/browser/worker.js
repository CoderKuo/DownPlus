// No background browsing, downloads/history permissions, cookies, or persistent storage.
// Inspect the active document only on an explicit resource-menu gesture.
const menu = 'send-link'
const resourcesMenu = 'page-resources'
const pending = new Map()
const armed = new Set()

chrome.runtime.onInstalled.addListener(() => {
  chrome.contextMenus.create({
    id: menu, title: '使用 DownPlus 下载此链接…', contexts: ['link'],
    targetUrlPatterns: ['http://*/*','https://*/*'],
  })
  chrome.contextMenus.create({
    id: resourcesMenu, title: '使用 DownPlus 筛选本页下载链接…', contexts: ['page', 'action'],
    documentUrlPatterns: ['http://*/*','https://*/*'],
  })
})

function validLink(raw) {
  if (typeof raw !== 'string' || raw.length > 16384) return ''
  try {
    const u = new URL(raw)
    if (!['http:', 'https:'].includes(u.protocol) || u.username || u.password) return ''
    u.hash = ''
    return u.href
  } catch { return '' }
}

async function showPopup(page, payload, width, height) {
  if (pending.size >= 8) return
  // Bind the one-use handle to its recipient. Never put links in tab history.
  const id = crypto.randomUUID()
  const url = chrome.runtime.getURL(page+'#'+id)
  pending.set(id, {url, payload, expires:Date.now()+15000})
  setTimeout(() => pending.delete(id), 15000)
  try {
    await chrome.windows.create({url, type:'popup', width, height})
  } catch { pending.delete(id) }
}

function showConfirmation(raw) {
  const url = validLink(raw)
  if (url) return showPopup('confirm.html', url, 480, 485)
}

chrome.runtime.onMessage.addListener((id, sender, reply) => {
  if (sender.id !== chrome.runtime.id || typeof id !== 'string') return
  const entry = pending.get(id)
  if (!entry || sender.url !== entry.url) return
  pending.delete(id)
  reply(entry.expires > Date.now() ? entry.payload : null)
})

// Serialized by executeScript: inspect only rendered anchors in the main document.
// Return a bounded snapshot, not page text, a source URL or a list of media requests.
function collectResources() {
  if (window !== top || document.visibilityState !== 'visible' || !['http:', 'https:'].includes(location.protocol)) return null
  const extensions = new Set(('zip 7z rar tar gz tgz bz2 xz zst iso dmg exe msi msix apk deb rpm pkg appimage bin '+
    'pdf doc docx xls xlsx ppt pptx odt ods epub mobi txt csv json xml md '+
    'mp3 wav flac ogg m4a aac mp4 mkv webm mov avi jpg jpeg png gif webp avif svg bmp tif tiff psd').split(' '))
  const extension = name => /\.([a-z0-9]{1,10})$/i.exec(name)?.[1].toLowerCase() || ''
  const privatePath = /(?:^|[/_.-])(?:auth|authorization|bearer|token|session(?:id)?|jsessionid|phpsessid|sid|sig|sign|signature|signed|key|apikey|credential|password|hmac|jwt)(?:$|[/_.-])/i
  function declaredSize(a) {
    const raw = a.dataset.sizeBytes ?? a.dataset.fileSize ?? a.dataset.filesize ?? a.dataset.size
    if (!raw || raw.length > 32) return null
    const match = /^(\d+(?:\.\d+)?)\s*([kmgt]i?b|b)?$/i.exec(raw.trim())
    if (!match) return null
    const unit = (match[2] || 'B').toLowerCase()
    const bytes = Number(match[1]) * (unit.includes('i') ? 1024 : 1000) ** 'bkmgt'.indexOf(unit[0])
    return Number.isSafeInteger(bytes) ? bytes : null
  }
  const links = new Map()
  let limited = false
  let inspected = 0
  for (const a of document.links) {
    if (++inspected > 2000 || links.size >= 100) { limited = true; break }
    if (!(a instanceof HTMLAnchorElement) || a.closest('[hidden],[inert],[aria-hidden="true" i]') ||
        !a.checkVisibility({checkOpacity:true, checkVisibilityCSS:true})) continue
    const rect = a.getBoundingClientRect()
    if (!rect.width || !rect.height || !/^[^\s#?]/.test(a.getAttribute('href').trimStart())) continue
    // Omit every query rather than guessing which parameters are safe, and skip
    // such links entirely rather than silently changing the requested resource.
    if (!['http:', 'https:'].includes(a.protocol) || a.username || a.password || a.search || a.port === '0') continue
    const host = a.hostname.replace(/\.$/, '')
    if (!/^[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z][a-z0-9-]*$/.test(host) ||
        /\.(?:localhost|local|internal|home\.arpa|lan|localdomain)$/.test(host)) continue
    const url = a.origin + a.pathname // no fragment, userinfo or query
    if (url.length > 2048 || /%2f/i.test(a.pathname)) continue
    let path
    try { path = decodeURIComponent(a.pathname) } catch { continue }
    if (/[\p{Cc}\p{Cf}\\%?#;@=&:]/u.test(path) || privatePath.test(path) || /[a-z0-9]{32}/i.test(path)) continue
    const name = path.slice(path.lastIndexOf('/')+1)
    const ext = extension(name)
    if (!name || name.startsWith('.') || ['m3u8','mpd','m3u','downplus'].includes(ext) ||
        !a.hasAttribute('download') && !extensions.has(ext)) continue
    if (links.has(url)) continue
    const type = ext || extension(a.download)
    links.set(url, {url, type:extensions.has(type) ? type.toUpperCase() : '其他', size:declaredSize(a)})
  }
  return {items:[...links.values()], limited}
}

async function handleMenuClick(info, tab) {
  if (info.menuItemId === menu) return showConfirmation(info.linkUrl)
  if (info.menuItemId !== resourcesMenu || !tab?.active || tab.incognito || tab.id === undefined || info.frameId) return
  let snapshot
  try {
    const [frame] = await chrome.scripting.executeScript({target:{tabId:tab.id, frameIds:[0]}, func:collectResources})
    snapshot = frame?.result
  } catch { /* The browser can deny access to protected pages. */ }
  return showPopup('resources.html', snapshot || {unavailable:true}, 690, 700)
}
chrome.contextMenus.onClicked.addListener(handleMenuClick)

// Runs in the isolated extension world of the active tab only after a user gesture.
// Ignore synthetic, modified, non-link and non-HTTP clicks. Never read page content.
function chooseNext() {
  return new Promise(resolve => {
    const finish = result => {
      clearTimeout(timer)
      window.removeEventListener('click', click, true)
      window.removeEventListener('keydown', key, true)
      resolve(result)
    }
    function click(event) {
      if (!event.isTrusted || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return
      const link = event.composedPath().find(el => el instanceof HTMLAnchorElement)
      if (!link || !['http:', 'https:'].includes(link.protocol) || link.username || link.password || !event.cancelable) return
      event.preventDefault()
      event.stopImmediatePropagation()
      finish(link.href)
    }
    function key(event) { if (event.key === 'Escape') finish('') }
    const timer = setTimeout(() => finish(''),20000)
    window.addEventListener('click', click, true)
    window.addEventListener('keydown', key, true)
  })
}

chrome.action.onClicked.addListener(async tab => {
  const tabId = tab.id
  if (tabId === undefined || armed.has(tabId)) return
  armed.add(tabId)
  try {
    await chrome.action.setBadgeText({tabId,text:'选取'})
    const [result] = await chrome.scripting.executeScript({target:{tabId},func:chooseNext})
    if (result?.result) await showConfirmation(result.result)
  } catch { /* Chrome-protected pages and closed tabs cannot be armed. */ }
  finally {
    armed.delete(tabId)
    await chrome.action.setBadgeText({tabId,text:''}).catch(()=>{})
  }
})
