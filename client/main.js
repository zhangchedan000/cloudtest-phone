// 云测机桌面客户端（Electron 外壳，2026-11-27 用户要求做成客户端）。
//
// 它是个干净的桌面程序，加载板子上管家的管理界面（管家自带网页，端口 8443/HTTPS）。
// 相比浏览器，客户端把烦人的东西都内部处理好：
//   - 自动信任板子的自签证书（不弹「不安全」/ 证书警告）；
//   - 板子走 https:8443 本就是安全来源，实时画面视频解码(WebCodecs)直接能用，不用再加命令行标记
//     （不会弹「不受支持的命令行标记」警告条）；
//   - 没有地址栏书签栏，就是一个管理程序；
//   - 点 X 缩小到系统托盘（后台继续跑），托盘里才真退出（2026-11-27 用户要求）；
//   - 自己检查更新、下载新安装包、静默装好重启（不用每次手动下，2026-11-27 用户要求）。
// 界面本身是管家网页那套（照魔云腾改版的，改网页端客户端自动跟着变）。
//
// 服务器管理：第一次打开让用户「添加服务器」（把板子加进来，可加多块），连上就用；地址存在本地。

const { app, BrowserWindow, Menu, Tray, nativeImage, dialog, shell, ipcMain, net, session, screen } = require('electron')
const fs = require('fs')
const path = require('path')
const crypto = require('crypto')
const { spawn } = require('child_process')

const CONFIG = path.join(app.getPath('userData'), 'config.json')
const ICON = path.join(__dirname, 'icon.png')

// 自更新：从固定标签 client-latest 的 release 资产取版本号和安装包（和管家在线升级一个套路）。
const REPO = 'zhangchedan000/cloudtest-phone'
const REL_BASE = `https://github.com/${REPO}/releases/download/client-latest`
const VER_URL = `${REL_BASE}/client.version`
const SETUP_URL = `${REL_BASE}/yuncs-client-setup-1.0.0.exe`
const SETUP_SHA_URL = `${REL_BASE}/yuncs-client-setup.exe.sha256` // CI 打包时算好一起发；下载完核对，对不上不装
const RELEASE_PAGE = `https://github.com/${REPO}/releases/tag/client-latest`

// 本机构建号（CI 打包时写进 buildinfo.json；开发态没有就是 dev，dev 不自动检查更新）。
function currentBuild() {
  try { return String(JSON.parse(fs.readFileSync(path.join(__dirname, 'buildinfo.json'), 'utf8')).build || 'dev') } catch { return 'dev' }
}

function loadConfig() {
  try {
    const c = JSON.parse(fs.readFileSync(CONFIG, 'utf8'))
    if (!Array.isArray(c.servers)) c.servers = []
    return c
  } catch { return { servers: [], current: '' } }
}
function saveConfig(c) {
  try { fs.mkdirSync(path.dirname(CONFIG), { recursive: true }); fs.writeFileSync(CONFIG, JSON.stringify(c, null, 2)) } catch { /* ignore */ }
}

// 规整地址：补 https://、默认端口 8443。
function normalizeServer(raw) {
  let s = String(raw || '').trim()
  if (!s) return ''
  if (!/^https?:\/\//i.test(s)) s = 'https://' + s
  try {
    const u = new URL(s)
    if (!u.port && u.protocol === 'https:') u.port = '8443'
    return u.origin
  } catch { return '' }
}

// 板子的自签证书只对「用户自己加过的服务器」放行（见 trustServerCerts），不再全局忽略证书错误：
// 全局忽略时连 GitHub（检查更新、下载安装包）也不校验证书，同一个网络里的人能换掉安装包。
// 板子走 https:8443 本就是「安全来源」，视频解码(WebCodecs)直接能用，不用再加命令行标记——
// 以前给每个服务器硬塞一条 http://IP:8099 当安全来源，会弹「不受支持的命令行标记」警告，已去掉
// （2026-11-28 用户要求）。只有用户真用 http 地址的服务器才加这个标记（那是他自己的选择）。
function applySecurity(servers) {
  const origins = servers.map((sv) => String(sv && sv.url || '')).filter((u) => /^http:\/\//i.test(u))
  if (origins.length) app.commandLine.appendSwitch('unsafely-treat-insecure-origin-as-secure', origins.join(','))
}

let win
let tray
let currentServer = ''
let quitting = false

function buildMenu() {
  Menu.setApplicationMenu(Menu.buildFromTemplate([
    {
      label: '云测机',
      submenu: [
        { label: '服务器管理 / 添加板子', click: () => { showWindow(); openSetup() } },
        { label: '刷新', accelerator: 'CmdOrCtrl+R', click: () => win && win.reload() },
        { label: '检查更新', click: () => checkUpdate({ manual: true }) },
        { type: 'separator' },
        { label: '退出', click: () => reallyQuit() }
      ]
    },
    {
      label: '视图',
      submenu: [
        { label: '放大', role: 'zoomIn' },
        { label: '缩小', role: 'zoomOut' },
        { label: '实际大小', role: 'resetZoom' },
        { label: '全屏', role: 'togglefullscreen' },
        { type: 'separator' },
        { label: '开发者工具', accelerator: 'F12', click: () => win && win.webContents.toggleDevTools() }
      ]
    }
  ]))
}

// 系统托盘：点 X 缩到这里，后台继续跑；托盘菜单里才真退出。
function createTray() {
  if (tray) return
  try {
    const img = nativeImage.createFromPath(ICON)
    tray = new Tray(img.isEmpty() ? nativeImage.createEmpty() : img)
    tray.setToolTip('云测机')
    tray.setContextMenu(Menu.buildFromTemplate([
      { label: '显示主界面', click: () => showWindow() },
      { label: '检查更新', click: () => checkUpdate({ manual: true }) },
      { type: 'separator' },
      { label: '退出', click: () => reallyQuit() }
    ]))
    tray.on('double-click', () => showWindow())
    tray.on('click', () => showWindow())
  } catch { /* 托盘建不出来就算了，不影响主程序 */ }
}

function showWindow() {
  if (!win || win.isDestroyed()) { createWindow(); return }
  if (win.isMinimized()) win.restore()
  win.show()
  win.focus()
}

function reallyQuit() {
  quitting = true
  app.quit()
}

// ---- 更新前后保持原样（2026-12-04 用户要求：更新之前什么状态，装完回到什么状态）----
// 自动更新退出前把现场记进 resume.json：主窗口是显示着 / 最小化 / 缩在托盘、正在看的页面、开着的手机窗口（位置大小）。
// 新版本启动时读到（15 分钟内的）就照原样恢复，然后删掉这个文件。正常启动不受影响。
const RESUME = path.join(app.getPath('userData'), 'resume.json')

function saveResumeState() {
  try {
    const st = { at: Date.now(), phones: [] }
    if (win && !win.isDestroyed()) {
      st.mainState = !win.isVisible() ? 'tray' : win.isMinimized() ? 'minimized' : 'shown'
      const u = win.webContents.getURL()
      if (isCurrentServer(u)) st.mainUrl = u
    }
    for (const [id, w] of phoneWindows) {
      if (!w || w.isDestroyed()) continue
      st.phones.push({ id, title: w.getTitle(), bounds: w.getBounds(), minimized: w.isMinimized() })
    }
    fs.writeFileSync(RESUME, JSON.stringify(st))
  } catch { /* 记不下来就按普通启动，不影响更新 */ }
}

// takeResumeState 读出并删掉更新前记下的现场；没有或太旧（超过 15 分钟）返回 null。
function takeResumeState() {
  try {
    const st = JSON.parse(fs.readFileSync(RESUME, 'utf8'))
    fs.unlinkSync(RESUME)
    if (!st || Date.now() - Number(st.at || 0) > 15 * 60 * 1000) return null
    return st
  } catch { return null }
}

let resumeState = null

function createWindow() {
  const c = loadConfig()
  const b = c.bounds || {}
  const resume = resumeState
  resumeState = null
  win = new BrowserWindow({
    show: !(resume && resume.mainState === 'tray'), // 更新前缩在托盘的，装完也只在托盘
    width: b.width || 1360, height: b.height || 860,
    x: typeof b.x === 'number' ? b.x : undefined, y: typeof b.y === 'number' ? b.y : undefined,
    minWidth: 980, minHeight: 620,
    title: '云测机', backgroundColor: '#f5f6f8', autoHideMenuBar: true, icon: ICON,
    webPreferences: { preload: path.join(__dirname, 'preload.js'), spellcheck: false }
  })
  if (b.maximized) win.maximize()
  win.webContents.setWindowOpenHandler(({ url }) => {
    if (isCurrentServer(url) || url === 'about:blank') return { action: 'allow' }
    openOutside(url)
    return { action: 'deny' }
  })
  // 记住窗口大小和位置：改动时存起来，下次打开照上次的（2026-11-27 用户要求）
  const saveBounds = () => {
    if (!win || win.isDestroyed()) return
    const cfg = loadConfig()
    cfg.bounds = win.isMaximized() ? { ...(cfg.bounds || {}), maximized: true } : { ...win.getBounds(), maximized: false }
    saveConfig(cfg)
  }
  let t
  const debounced = () => { clearTimeout(t); t = setTimeout(saveBounds, 500) }
  win.on('resize', debounced)
  win.on('move', debounced)
  win.on('maximize', saveBounds)
  win.on('unmaximize', saveBounds)
  // 关闭行为：点 X 默认缩到托盘（后台继续跑）；设置里选「退出」才真关。
  win.on('close', (e) => {
    saveBounds()
    if (!quitting && loadConfig().closeBehavior !== 'quit') {
      e.preventDefault()
      win.hide()
      if (!win._trayNoticeShown) {
        win._trayNoticeShown = true
        if (tray && process.platform === 'win32') {
          try { tray.displayBalloon({ title: '云测机还在后台运行', content: '点托盘图标可重新打开；要彻底退出，右键托盘→退出。' }) } catch { /* 忽略 */ }
        }
      }
    }
  })
  // 板子连不上（关机 / 断网 / 地址变了）：别留一个白窗口，回到「服务器管理」页，用户能重连或换一台
  win.webContents.on('did-fail-load', (_e, code, _desc, url, isMainFrame) => {
    if (!isMainFrame || code === -3) return // -3 = 被新的加载打断，不算失败
    if (/^https?:/i.test(String(url)) && win && !win.isDestroyed()) {
      win.loadFile(path.join(__dirname, 'setup.html'), { query: { failed: String(url) } }).catch(() => {})
    }
  })
  showStartup(resume)
  if (resume) {
    if (resume.mainState === 'minimized') win.minimize()
    // 手机窗口要等主界面连上板子（currentServer 有了）再开
    for (const ph of resume.phones || []) {
      if (!ph || !ph.id) continue
      openPhoneWindow(String(ph.id), ph.title)
      const w = phoneWindows.get(String(ph.id))
      if (w && !w.isDestroyed()) {
        if (ph.bounds) { try { w.setBounds(ph.bounds) } catch { /* 显示器变了就用默认位置 */ } }
        if (ph.minimized) w.minimize()
      }
    }
  }
}

// ---- 每台手机一个「无边框独立系统窗口」（照魔云腾：能拖出主窗口、拖到别的显示器）----
// 无边框 = 没有系统标题栏，长得跟网页内浮窗一样干净；但它是真·系统窗口，位置不受主窗口限制。
// 网页端那条可拖动标题条（-webkit-app-region: drag）负责搬动它。大小记在 config.phoneBounds，下次沿用。
const phoneWindows = new Map() // id -> BrowserWindow
function openPhoneWindow(id, title) {
  if (!currentServer) return
  const exist = phoneWindows.get(id)
  if (exist && !exist.isDestroyed()) { if (exist.isMinimized()) exist.restore(); exist.show(); exist.focus(); return }
  const cfg = loadConfig()
  const pb = cfg.phoneBounds || {}
  const w = new BrowserWindow({
    width: pb.width || 388, height: pb.height || 860,
    x: typeof pb.x === 'number' ? pb.x : undefined, y: typeof pb.y === 'number' ? pb.y : undefined,
    minWidth: 240, minHeight: 360,
    frame: false, backgroundColor: '#000', title: String(title || '手机'), icon: ICON,
    autoHideMenuBar: true,
    webPreferences: { preload: path.join(__dirname, 'preload.js'), spellcheck: false }
  })
  // 窗口里再开窗口（比如「截图」开原图）：本服务器的放行，其它交给系统浏览器
  w.webContents.setWindowOpenHandler(({ url }) => {
    if (isCurrentServer(url) || url === 'about:blank') return { action: 'allow' }
    openOutside(url); return { action: 'deny' }
  })
  // 记住手机窗口大小/位置（所有手机窗口共用一套，下次打开照上次）
  const save = () => { if (!w || w.isDestroyed()) return; const c = loadConfig(); c.phoneBounds = w.getBounds(); saveConfig(c) }
  let t
  const debounced = () => { clearTimeout(t); t = setTimeout(save, 500) }
  w.on('resize', debounced)
  w.on('move', debounced)
  w.on('closed', () => phoneWindows.delete(id))
  w.loadURL(`${currentServer}#window=${id}`)
  phoneWindows.set(id, w)
}
ipcMain.on('pp-open-phone', (_e, { id, title } = {}) => { if (id) openPhoneWindow(String(id), title) })

// 管理页工具栏「单台投屏大小」滑块（2026-12-07）：按屏幕可用高度的百分比定手机窗口高度，宽度按手机窗口现在的长宽比算；
// 开着的手机窗口一起变（左上角不动，超出屏幕往回挪），并记进 phoneBounds，下次打开照这个。
const PHONE_RATIO = 388 / 860
function phoneRatio(pb) { return pb && pb.width > 0 && pb.height > 0 ? pb.width / pb.height : PHONE_RATIO }
ipcMain.handle('pp-get-phone-size', () => {
  const pb = loadConfig().phoneBounds || {}
  const wa = screen.getPrimaryDisplay().workAreaSize
  return Math.round(((pb.height || 860) / wa.height) * 100)
})
ipcMain.on('pp-set-phone-size', (_e, pct) => {
  const p = Math.max(30, Math.min(100, Number(pct) || 0))
  const c = loadConfig()
  const ratio = phoneRatio(c.phoneBounds)
  const fit = (area, x, y) => {
    const height = Math.max(360, Math.round(area.height * p / 100))
    const width = Math.max(240, Math.round(height * ratio))
    const nx = typeof x === 'number' ? Math.min(Math.max(x, area.x), area.x + area.width - width) : undefined
    const ny = typeof y === 'number' ? Math.min(Math.max(y, area.y), area.y + area.height - height) : undefined
    return { x: nx, y: ny, width, height }
  }
  const prim = fit(screen.getPrimaryDisplay().workArea, c.phoneBounds?.x, c.phoneBounds?.y)
  c.phoneBounds = { ...(c.phoneBounds || {}), width: prim.width, height: prim.height }
  saveConfig(c)
  for (const w of phoneWindows.values()) {
    if (!w || w.isDestroyed()) continue
    const b = w.getBounds()
    const area = screen.getDisplayMatching(b).workArea
    const n = fit(area, b.x, b.y)
    try { w.setBounds({ x: n.x ?? b.x, y: n.y ?? b.y, width: n.width, height: n.height }) } catch { /* 忽略 */ }
  }
})

// 开机自启动（Windows / macOS）：按设置开关
function applyAutoStart() {
  try { app.setLoginItemSettings({ openAtLogin: !!loadConfig().autoStart }) } catch { /* 忽略 */ }
}

// 启动时：有「当前服务器」就直接连；否则打开服务器管理页让用户添加/选择。
function showStartup(resume) {
  const c = loadConfig()
  const cur = c.servers.find((s) => s.id === c.current)
  if (cur) {
    currentServer = cur.url
    // 更新前正在看的页面（同一块板子）：直接打开那一页；否则打开首页（不先开首页再跳，免得第一次加载被打断）
    if (resume && resume.mainUrl && isCurrentServer(resume.mainUrl)) win.loadURL(resume.mainUrl).catch(() => {})
    else loadServer(cur)
  } else openSetup()
}

function loadServer(sv) {
  currentServer = sv.url
  if (!win || win.isDestroyed()) return
  win.loadURL(sv.url).catch(() => {}) // 失败由 did-fail-load 处理
}

function openSetup() {
  if (!win || win.isDestroyed()) { createWindow(); return }
  win.loadFile(path.join(__dirname, 'setup.html')).catch(() => {})
}

// ---- 自动更新（仿管家在线升级：比对构建号 → 下载安装包 → 静默装 → 重启）----
let updating = false

// 取文本（版本号、校验码）：先用 electron net（走系统代理，自动跟随 GitHub 的重定向），
// 失败再用 Node 自己的 https 直连取一次（2026-12-04 遇到过检查更新偶发 HTTP 400，过一会儿又好了）。
async function fetchText(url) {
  try {
    return await fetchTextViaNet(url)
  } catch (e1) {
    try { return await fetchTextViaNode(url, 5) } catch (e2) { throw new Error(`${e1.message}；直连：${e2.message}`) }
  }
}

function fetchTextViaNet(url) {
  return new Promise((resolve, reject) => {
    const req = net.request({ url, redirect: 'follow' })
    const timer = setTimeout(() => { req.abort(); reject(new Error('超时')) }, 30000)
    req.on('response', (res) => {
      if (res.statusCode >= 400) { clearTimeout(timer); reject(new Error('HTTP ' + res.statusCode)); return }
      let buf = ''
      res.on('data', (c) => { buf += c.toString() })
      res.on('end', () => { clearTimeout(timer); resolve(buf.trim()) })
      res.on('error', (e) => { clearTimeout(timer); reject(e) })
    })
    req.on('error', (e) => { clearTimeout(timer); reject(e) })
    req.end()
  })
}

function fetchTextViaNode(url, hops) {
  return new Promise((resolve, reject) => {
    const req = require('https').get(url, { headers: { 'User-Agent': 'yuncs-client' } }, (res) => {
      if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
        res.resume()
        if (hops <= 0) { reject(new Error('跳转太多')); return }
        fetchTextViaNode(new URL(res.headers.location, url).toString(), hops - 1).then(resolve, reject)
        return
      }
      if (res.statusCode >= 400) { res.resume(); reject(new Error('HTTP ' + res.statusCode)); return }
      let buf = ''
      res.on('data', (c) => { buf += c.toString() })
      res.on('end', () => resolve(buf.trim()))
      res.on('error', reject)
    })
    req.setTimeout(30000, () => req.destroy(new Error('超时')))
    req.on('error', reject)
  })
}

// 下载文件到本地，onProgress(0~1)，**断点续传**（2026-12-04 用户：网慢时下到 72MB 断了又从头下）：
// 半截文件 dest.part 留着，下一次带 Range 从断开的地方接着下；服务器不支持续传（回 200）就从头写。
// tag（新版本号）记在 dest.part.tag 里：上次没下完的如果是别的版本，扔掉重下，不会新旧拼在一起（拼错了最后的校验码也会拦住）。
// 每次先走 Chromium 网络栈（系统代理），连着失败就换 Node 自己的 https 直连（曾经遇到下安装包 HTTP 400，换一条路能绕开）。
// 有进展的失败不算数，连续 4 次一点没下到才放弃；最多 20 次。
async function downloadFile(url, dest, onProgress, tag) {
  const part = dest + '.part'
  const tagFile = part + '.tag'
  let oldTag = ''
  try { oldTag = fs.readFileSync(tagFile, 'utf8').trim() } catch { /* ignore */ }
  // 不知道版本号（tag 为空）时不接上次的半截：可能是别的版本的
  if (!tag || oldTag !== String(tag)) { try { fs.unlinkSync(part) } catch { /* ignore */ } }
  fs.writeFileSync(tagFile, String(tag || ''))
  const errs = []
  let stuck = 0
  for (let i = 0; i < 20 && stuck < 4; i++) {
    const before = partSize(part)
    const viaNode = stuck % 2 === 1 // 没进展就换一条路
    try {
      if (viaNode) await downloadViaNode(url, part, onProgress, 5)
      else await downloadViaNet(url, part, onProgress)
      fs.renameSync(part, dest)
      try { fs.unlinkSync(tagFile) } catch { /* ignore */ }
      return
    } catch (e) {
      const after = partSize(part)
      errs.push(`第 ${i + 1} 次（${viaNode ? '直连' : '系统网络'}，已有 ${(after / 1048576).toFixed(1)}MB）：${e.message}`)
      stuck = after > before ? 0 : stuck + 1
      await new Promise((r) => setTimeout(r, Math.min(10000, 2000 * (stuck + 1))))
    }
  }
  throw new Error('下载没成功（已下的部分留着，再点一次会接着下）：\n' + errs.slice(-4).join('\n'))
}

function partSize(file) {
  try { return fs.statSync(file).size } catch { return 0 }
}

// 把响应写进文件。have = 发请求前已有的字节数：206 接着写，200 说明服务器从头给，清空重写。
// 下了一半断掉算失败，但已写的留着（下一次接着下）。
function saveResponse(res, dest, have, onProgress, host, resolve, reject) {
  const code = res.statusCode
  const len = Number(res.headers['content-length'] || 0)
  let base = 0
  let total = len
  if (code === 206 && have > 0) {
    // Content-Range: bytes 1000-81741178/81741179，核对起点对得上才接着写
    const m = /bytes\s+(\d+)-\d+\/(\d+)/.exec(String(res.headers['content-range'] || ''))
    if (!m || Number(m[1]) !== have) { res.resume(); reject(new Error(`${host}：续传位置对不上`)); try { fs.unlinkSync(dest) } catch { /* ignore */ } return () => {} }
    base = have
    total = Number(m[2])
  }
  let got = 0
  const out = fs.createWriteStream(dest, { flags: base ? 'a' : 'w' })
  let failed = false
  const fail = (e) => { if (failed) return; failed = true; out.end(() => reject(e)) }
  out.on('error', fail)
  res.on('data', (c) => { got += c.length; out.write(c); if (total && onProgress) onProgress((base + got) / total) })
  res.on('error', (e) => fail(new Error(`${host}：${e.message}`)))
  res.on('aborted', () => fail(new Error(`${host}：连接断了`)))
  res.on('end', () => {
    if (failed) return
    out.end(() => {
      if (total && base + got !== total) reject(new Error(`${host}：只下了 ${base + got}/${total} 字节`))
      else resolve()
    })
  })
  // 给超时用：不再往文件里写、把文件关上（不然下一次重试接着写时，这条卡住的连接要是又来了数据会写乱）
  return (e) => { res.removeAllListeners('data'); fail(e) }
}

function downloadViaNet(url, dest, onProgress) {
  return new Promise((resolve, reject) => {
    let host = new URL(url).host
    const have = partSize(dest)
    const req = net.request({ url, redirect: 'follow' })
    if (have > 0) req.setHeader('Range', `bytes=${have}-`)
    // 60 秒没有任何新数据就放弃这一次（网络卡住时不然会一直等）；已下的留着
    let timer
    let cancel = null
    const kick = () => {
      clearTimeout(timer)
      timer = setTimeout(() => {
        const e = new Error(`${host}：60 秒没有数据，超时`)
        req.abort()
        if (cancel) cancel(e) // 等文件关好再报失败，下一次重试才接着写
        else reject(e)
      }, 60000)
    }
    const done = (fn) => (v) => { clearTimeout(timer); fn(v) }
    kick()
    req.on('redirect', (_code, _method, to) => { kick(); try { host = new URL(to).host } catch { /* ignore */ } })
    req.on('response', (res) => {
      kick()
      if (res.statusCode === 416) { clearTimeout(timer); res.resume(); try { fs.unlinkSync(dest) } catch { /* ignore */ } reject(new Error(`${host}：续传位置不对，从头下`)); return }
      if (res.statusCode >= 400) { clearTimeout(timer); reject(new Error(`HTTP ${res.statusCode}（${host}）`)); return }
      res.on('data', kick)
      cancel = saveResponse(res, dest, have, onProgress, host, done(resolve), done(reject))
    })
    req.on('error', done((e) => reject(new Error(`${host}：${e.message}`))))
    req.end()
  })
}

function downloadViaNode(url, dest, onProgress, hops) {
  return new Promise((resolve, reject) => {
    const host = new URL(url).host
    const have = partSize(dest)
    const headers = { 'User-Agent': 'yuncs-client' }
    if (have > 0) headers.Range = `bytes=${have}-`
    const req = require('https').get(url, { headers }, (res) => {
      if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
        res.resume()
        if (hops <= 0) { reject(new Error(`${host}：跳转太多`)); return }
        downloadViaNode(new URL(res.headers.location, url).toString(), dest, onProgress, hops - 1).then(resolve, reject)
        return
      }
      if (res.statusCode === 416) { res.resume(); try { fs.unlinkSync(dest) } catch { /* ignore */ } reject(new Error(`${host}：续传位置不对，从头下`)); return }
      if (res.statusCode >= 400) { res.resume(); reject(new Error(`HTTP ${res.statusCode}（${host}，直连）`)); return }
      saveResponse(res, dest, have, onProgress, host, resolve, reject)
    })
    req.setTimeout(60000, () => req.destroy(new Error('60 秒没有数据，超时')))
    req.on('error', (e) => reject(new Error(`${host}（直连）：${e.message}`)))
  })
}

function sha256File(file) {
  return new Promise((resolve, reject) => {
    const h = crypto.createHash('sha256')
    fs.createReadStream(file).on('data', (d) => h.update(d)).on('error', reject).on('end', () => resolve(h.digest('hex')))
  })
}

// installUpdate 下载新安装包并静默安装（装完自动重开）。失败抛错；onProgress(0~1) 报下载进度。
async function installUpdate(onProgress) {
  if (updating) throw new Error('更新正在进行中…')
  updating = true
  const dest = path.join(app.getPath('temp'), 'yuncs-client-setup.exe')
  try {
    if (win && !win.isDestroyed()) win.setProgressBar(0)
    let tag = ''
    try { tag = await fetchText(VER_URL) } catch { /* 取不到版本号就不跨次续传（tag 为空） */ }
    await downloadFile(SETUP_URL, dest, (p) => {
      if (win && !win.isDestroyed()) win.setProgressBar(p)
      if (onProgress) onProgress(p)
    }, tag)
    if (win && !win.isDestroyed()) win.setProgressBar(-1)
    if (!fs.existsSync(dest) || fs.statSync(dest).size < 1024 * 1024) throw new Error('下载的安装包不完整')
    // 核对校验码（CI 打包时算好的）：防下坏、防半路被换；对不上一律不装
    const want = String(await fetchText(SETUP_SHA_URL)).trim().toLowerCase().split(/\s+/)[0]
    if (!/^[0-9a-f]{64}$/.test(want)) throw new Error('取不到安装包校验码，先不装（稍后再试）')
    const got = await sha256File(dest)
    if (got !== want) { try { fs.unlinkSync(dest) } catch { /* ignore */ } throw new Error('安装包校验码对不上（可能下坏了，或正赶上新版本在上传），稍后再试') }
    // 静默安装（NSIS /S）；先启动安装器再退出本程序，免得文件被占用。
    // --updated：按原来的安装位置覆盖装；--force-run：装完自动把客户端打开（只有 /S 的话装完不会打开，用户反馈过）。
    saveResumeState() // 记下现场，新版本启动后照原样恢复
    // 等安装器真的跑起来再退出：被杀毒 / SmartScreen 拦下打不开时，报错留在原程序里，不能直接退掉
    await new Promise((resolve, reject) => {
      const child = spawn(dest, ['/S', '--updated', '--force-run'], { detached: true, stdio: 'ignore' })
      child.once('error', (e) => { try { fs.unlinkSync(RESUME) } catch { /* ignore */ } reject(new Error(`安装程序打不开（可能被杀毒软件拦了）：${e.message}`)) })
      child.once('spawn', () => { child.unref(); resolve() })
    })
    setTimeout(() => reallyQuit(), 800)
  } catch (e) {
    updating = false
    if (win && !win.isDestroyed()) win.setProgressBar(-1)
    throw e
  }
}

// clientUpdateStatus 客户端当前版本 / 最新版本（给管理页「升级」弹窗用）。
async function clientUpdateStatus() {
  const current = currentBuild()
  try {
    const latest = await fetchText(VER_URL)
    return { current, latest, canUpdate: !!latest && latest !== current && current !== 'dev', updating }
  } catch (e) {
    return { current, canUpdate: false, updating, note: '连不上更新服务器：' + e.message }
  }
}

// checkUpdate 托盘 / 菜单里的「检查更新」和启动时的静默检查（原生对话框）。
async function checkUpdate({ manual } = {}) {
  if (updating) { if (manual) dialog.showMessageBox(win, { message: '更新正在进行中…' }); return }
  const cur = currentBuild()
  if (cur === 'dev' && !manual) return   // 开发态不自动打扰
  let latest
  try { latest = await fetchText(VER_URL) } catch (e) {
    if (manual) dialog.showMessageBox(win, { type: 'error', message: '检查更新失败', detail: '连不上更新服务器：' + e.message })
    return
  }
  if (!latest || latest === cur) {
    if (manual) dialog.showMessageBox(win, { type: 'info', message: '已是最新版本', detail: '当前版本：' + cur })
    return
  }
  const pick = dialog.showMessageBoxSync(win, {
    type: 'info', buttons: ['现在更新', '以后再说'], defaultId: 0, cancelId: 1,
    message: '发现新版客户端', detail: `有新版客户端可用（${latest}）。现在下载并安装吗？\n安装时会自动关闭本程序、装好后重开。`
  })
  if (pick !== 0) return
  try {
    await installUpdate()
  } catch (e) {
    const pick2 = dialog.showMessageBoxSync(win, {
      type: 'error', buttons: ['打开下载页', '取消'], defaultId: 0,
      message: '客户端自动更新失败', detail: e.message + '\n\n可以手动去下载页下载最新安装包。'
    })
    if (pick2 === 0) shell.openExternal(RELEASE_PAGE)
  }
}

// ---- 服务器管理的通道（setup.html 通过 preload 调）----
// 只认客户端自带的 setup.html（本地 file:// 页面）。板子的网页也能拿到 window.pp：万一板子页面被人塞了脚本，
// 不能让它偷偷加一台「服务器」（加了就信任那个域名的任何证书，可借此冒充 GitHub 换掉安装包）。
function fromSetupPage(e) {
  try {
    const u = new URL((e.senderFrame && e.senderFrame.url) || '')
    return u.protocol === 'file:' && decodeURIComponent(u.pathname).replace(/\\/g, '/').endsWith('/setup.html')
  } catch { return false }
}
ipcMain.handle('pp-get-servers', (e) => {
  if (!fromSetupPage(e)) return { servers: [], current: '' }
  const c = loadConfig()
  return { servers: c.servers, current: c.current }
})
ipcMain.handle('pp-add-server', (e, { name, url } = {}) => {
  if (!fromSetupPage(e)) return { error: '只能在「服务器管理」页添加' }
  const u = normalizeServer(url)
  if (!u) return { error: '地址不对，填板子的 IP，例如 192.168.68.194' }
  const c = loadConfig()
  if (c.servers.some((s) => s.url === u)) return { error: '这台已经加过了' }
  const sv = { id: crypto.randomUUID(), name: String(name || '').trim() || u.replace(/^https?:\/\//, ''), url: u }
  c.servers.push(sv)
  saveConfig(c)
  return { servers: c.servers, current: c.current }
})
ipcMain.handle('pp-delete-server', (e, id) => {
  if (!fromSetupPage(e)) return { error: '只能在「服务器管理」页删除' }
  const c = loadConfig()
  c.servers = c.servers.filter((s) => s.id !== id)
  if (c.current === id) c.current = ''
  saveConfig(c)
  return { servers: c.servers, current: c.current }
})
ipcMain.on('pp-connect', (e, id) => {
  if (!fromSetupPage(e)) return
  const c = loadConfig()
  const sv = c.servers.find((s) => s.id === id)
  if (!sv) return
  c.current = id
  saveConfig(c)
  loadServer(sv)
})

// ---- 设置页用的通道：关闭行为 / 开机自启动 / 客户端更新（preload 暴露成 window.pp.*）----
ipcMain.handle('pp-get-prefs', () => {
  const c = loadConfig()
  return { closeBehavior: c.closeBehavior === 'quit' ? 'quit' : 'minimize', autoStart: !!c.autoStart, clientBuild: currentBuild() }
})
ipcMain.on('pp-set-pref', (_e, key, value) => {
  const c = loadConfig()
  if (key === 'closeBehavior') c.closeBehavior = value === 'quit' ? 'quit' : 'minimize'
  if (key === 'autoStart') c.autoStart = !!value
  saveConfig(c)
  if (key === 'autoStart') applyAutoStart()
})
ipcMain.on('pp-check-update', () => checkUpdate({ manual: true }))
// 管理页「升级」弹窗里的「电脑客户端」那一块
ipcMain.handle('pp-client-update-status', () => clientUpdateStatus())
ipcMain.handle('pp-client-update', async (e) => {
  try {
    await installUpdate((p) => { if (!e.sender.isDestroyed()) e.sender.send('pp-client-update-progress', p) })
    return { ok: true }
  } catch (err) {
    return { ok: false, error: err.message }
  }
})
ipcMain.on('pp-open-release-page', () => shell.openExternal(RELEASE_PAGE))

// 用户自己加过的服务器（板子）的主机名。
function serverHosts() {
  const hosts = new Set()
  for (const sv of loadConfig().servers || []) {
    try { hosts.add(new URL(sv.url).hostname.replace(/^\[|\]$/g, '')) } catch { /* ignore */ }
  }
  return hosts
}
function isServerHost(host) { return serverHosts().has(String(host || '').replace(/^\[|\]$/g, '')) }

// 自签证书：只信任用户自己加过的服务器；其它网站照常校验（证书不对就拒绝）。
function trustServerCerts() {
  session.defaultSession.setCertificateVerifyProc((req, callback) => {
    if (req.verificationResult === 'net::OK') return callback(0)
    if (isServerHost(req.hostname)) return callback(0)
    callback(-3) // 按 Chromium 自己的校验结果
  })
}
app.on('certificate-error', (event, _wc, url, _err, _cert, callback) => {
  let host = ''
  try { host = new URL(url).hostname } catch { /* ignore */ }
  if (isServerHost(host)) { event.preventDefault(); callback(true) } else callback(false)
})

// 是不是当前服务器的页面（按 origin 比，不用前缀：https://1.2.3.4:8443.evil.com 前缀也对得上）。
function isCurrentServer(url) {
  try { return !!currentServer && new URL(url).origin === new URL(currentServer).origin } catch { return false }
}
// 交给系统浏览器打开：只放 http/https（file:、ms-xxx: 这类协议在 Windows 上可能直接执行程序）。
function openOutside(url) {
  try { if (/^https?:$/.test(new URL(url).protocol)) shell.openExternal(url) } catch { /* ignore */ }
}

applySecurity(loadConfig().servers)

// 所有窗口（含页面里 window.open 出来的）：只能在「已添加的板子 / 客户端自带页 / 空白页、blob」之间跳，
// 其它地址交给系统浏览器；子窗口再开窗口同样处理。
app.on('web-contents-created', (_ev, wc) => {
  const okNav = (url) => {
    try {
      const u = new URL(url)
      if (u.protocol === 'file:' || u.protocol === 'blob:' || url === 'about:blank') return true
      return (u.protocol === 'https:' || u.protocol === 'http:') && isServerHost(u.hostname)
    } catch { return false }
  }
  wc.on('will-navigate', (e, url) => { if (!okNav(url)) { e.preventDefault(); openOutside(url) } })
  wc.on('did-create-window', (child) => {
    child.webContents.setWindowOpenHandler(({ url }) => {
      if (isCurrentServer(url) || url === 'about:blank') return { action: 'allow' }
      openOutside(url); return { action: 'deny' }
    })
  })
})

app.on('before-quit', () => { quitting = true })

// 单实例：再开一个就把已开的窗口拉到前台，不开第二个。
if (!app.requestSingleInstanceLock()) {
  app.quit()
} else {
  app.on('second-instance', () => showWindow())
  app.whenReady().then(() => {
    resumeState = takeResumeState()
    trustServerCerts()
    buildMenu()
    createTray()
    applyAutoStart()
    createWindow()
    setTimeout(() => checkUpdate({}), 4000)   // 启动几秒后静默查一次更新
    app.on('activate', () => { if (BrowserWindow.getAllWindows().length === 0) createWindow(); else showWindow() })
  })
}

// 缩到托盘后窗口是「隐藏」不是「关闭」，所以这里只有真退出时才会触发；保险起见非 mac 直接退。
app.on('window-all-closed', () => { if (process.platform !== 'darwin') app.quit() })
