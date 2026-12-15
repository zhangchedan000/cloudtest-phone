// Run against a local Vite preview. Only synthetic phones, frames and API responses.
const assert = require('node:assert/strict')
const { chromium } = require('playwright')
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const base = process.env.BASE || 'http://127.0.0.1:4173/'
const theme = { style: 'orbit', color: '#FF8847', count: 14 }
const phone = {
  id: 'unit01', name: 'Test', hostId: 'test', androidVersion: 14, modelId: 'poco-x4-gt',
  proxyId: 'direct-dev', status: 'running', fields: {}, issues: [], createdAt: '2026-01-01T00:00:00Z',
  powerAnimation: { label: 'Test One', boot: theme, shutdown: { ...theme, style: 'wave' } }
}
const host = { id: 'test', name: 'Test', gpuFamily: 'Mali-G610', devHost: true, maxRunning: 3, androidVersions: [14] }
async function main() {
  const browser = await chromium.launch({ executablePath: process.env.CHROME })
  try {
    const context = await browser.newContext({ viewport: { width: 420, height: 800 } })
    const calls = [], errors = []
    let delayFrame = false
    const frames = ['iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC', 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNg+M8AAAICAQB7CYF4AAAAAElFTkSuQmCC'].map((b) => Buffer.from(b, 'base64'))
    const archive = Buffer.concat([Buffer.from('padding'), ...frames])
    const asset = '1'.repeat(64)
    const devices = [phone]
    await context.route('**/api/**', async (route) => {
      const path = new URL(route.request().url()).pathname.slice(5)
      const ok = (json) => route.fulfill({ json })
      if (path === 'phones') return ok(devices)
      if (path === 'host') return ok(host)
      if (path.includes('/power/')) {
        if (!path.endsWith(asset)) return route.fulfill({ status: 404 })
        if (route.request().url().endsWith('?index')) {
          const images = frames.map((frame, i) => ({ offset: 7 + i * frames[0].length, size: frame.length, x: 0, y: 0, width: 1080, height: 2400 }))
          return ok({ width: 1080, height: 2400, fps: 6, parts: [{ repeat: 0, pause: 0, background: '#000000', frames: images }] })
        }
        return route.fulfill({ body: archive, contentType: 'application/zip' })
      }
      if (path.endsWith('/screen')) {
        if (delayFrame) await wait(1200)
        return route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="360" height="720"><rect width="100%" height="100%" fill="#248"/></svg>' })
      }
      if (route.request().method() !== 'POST') return ok([])
      const action = path.split('/').pop()
      const device = devices.find((d) => d.id === path.split('/')[1])
      calls.push(action)
      if (action === 'restart') {
        device.powerPhase = 'restart-stop'
        await wait(850)
        device.status = 'stopped'
        device.powerPhase = 'restart-start'
        await wait(1300)
        delayFrame = true
        device.status = 'running'
      } else if (action === 'stop') {
        device.powerPhase = 'stopping'
        await wait(700)
        device.status = 'stopped'
      } else if (action === 'start') {
        await wait(500)
        return route.fulfill({ status: 409, json: { error: 'test failure' } })
      }
      delete device.powerPhase
      return ok({ ok: true })
    })
    const page = await context.newPage()
    page.on('pageerror', (e) => errors.push(e.message))
    page.setDefaultTimeout(8000)
    await page.goto(base + '#window=unit01')
    const menu = async (text) => {
      await page.locator('.pp-side-tool').last().hover()
      await page.locator('.ant-dropdown-menu-item').filter({ hasText: text }).first().click()
    }
    const overlay = page.locator('.pp-power')
    await page.waitForSelector('.pp-live-img')
    assert.equal(await overlay.count(), 0)
    await page.evaluate(() => {
      window.flashes = []
      new MutationObserver(() => {
        if (document.querySelector('.pp-phone-off')?.textContent.includes('已关机')) window.flashes.push('off')
      }).observe(document.body, { childList: true, subtree: true })
    })
    await menu('重启')
    await page.waitForSelector('[data-phase="restart-stop"] line', {state: 'attached'})
    await page.waitForSelector('[data-phase="restart-start"] circle')
    await page.waitForSelector('.pp-live')
    assert.equal(await overlay.isVisible(), true)
    assert.equal(await overlay.locator('strong').textContent(), 'Test One')
    await page.waitForSelector('.pp-live-img')
    await overlay.waitFor({ state: 'detached' })
    assert.deepEqual(await page.evaluate(() => window.flashes), [])
    await menu('关机')
    await page.waitForSelector('[data-phase="stopping"]')
    await page.getByText('已关机', { exact: true }).waitFor()
    await overlay.waitFor({ state: 'detached' })
    await menu('开机')
    await page.waitForSelector('[data-phase="starting"]')
    await overlay.waitFor({ state: 'detached' })
    await page.getByText('已关机', { exact: true }).waitFor()
    assert.deepEqual(calls, ['restart', 'stop', 'start'])
    // Batch stop in the grid must reach both cards and the already open window.
    delayFrame = false
    phone.status = 'running'
    const other = { ...theme, style: 'bloom', color: '#72A3FF' }
    devices.push({ ...phone, name: 'Other', id: 'unit02', powerAnimation: { label: 'Test Two', boot: other, shutdown: other } })
    const grid = await context.newPage()
    grid.on('pageerror', (e) => errors.push(e.message))
    grid.setDefaultTimeout(8000)
    await grid.setViewportSize({ width: 1440, height: 900 })
    await grid.goto(base + '#phones')
    await grid.waitForSelector('.pp-pcard')
    for (const card of await grid.locator('.pp-pcard').all()) { await card.hover(); await card.locator('.pp-pcard-check').click() }
    await grid.locator('.pp-selbar button').filter({ hasText: /关\s*机/ }).click()
    await grid.locator('.ant-modal-confirm .ant-btn-primary').click()
    await grid.waitForFunction(() => document.querySelectorAll('.pp-pcard [data-phase="stopping"]').length === 2)
    assert.deepEqual((await grid.locator('.pp-power strong').allTextContents()).sort(), ['Test One', 'Test Two'])
    await page.waitForSelector('[data-phase="stopping"]')
    await grid.locator('.pp-power').first().waitFor({ state: 'detached' })
    assert.deepEqual(calls.slice(3), ['stop', 'stop'])
    await grid.close()
    phone.status = 'starting'
    phone.powerAnimation.boot = { ...theme, asset }
    await page.reload()
    for (const channel of [0, 1]) {
      await page.waitForFunction((c) => {
        const canvas = document.querySelector('.pp-power canvas')
        return canvas?.getContext('2d').getImageData(canvas.width / 2, canvas.height / 2, 1, 1).data[c] === 255
      }, channel)
    }
    assert.equal(await overlay.locator('.pp-power-body').count(), 0)
    phone.powerAnimation.boot.asset = '2'.repeat(64)
    await page.reload()
    await page.waitForSelector('.pp-power-body')
    assert.deepEqual(errors, [])
    console.log('Power transitions, frame handoff, batch stop, imported frames and missing-file fallback passed')
  } finally {
    await browser.close()
  }
}
main().catch((error) => { console.error(error); process.exitCode = 1 })
