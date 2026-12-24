// Invoked by TestNativeBrowser with a disposable workspace and a tiny model.
// Tools mode uses an isolated Studio with a simulated executor and OpenAI model.
const { chromium } = require(process.env.BQ_NATIVE_PLAYWRIGHT)
const assert = require('node:assert/strict')
const fs = require('node:fs')
const http = require('node:http')
const path = require('node:path')
const state = JSON.parse(fs.readFileSync(0, 'utf8'))
const dist = path.resolve(process.env.BQ_SERVICE_UI || 'frontend/dist')
const server = http.createServer((req, res) => {
  const file = path.join(dist, req.url === '/' ? 'index.html' : req.url)
  if (!file.startsWith(dist + path.sep) || !fs.existsSync(file) || !fs.statSync(file).isFile()) {
    res.writeHead(404)
    return res.end()
  }
  const mime = { '.js': 'application/javascript', '.css': 'text/css', '.svg': 'image/svg+xml' }
  res.writeHead(200, { 'Content-Type': mime[path.extname(file)] || 'text/html' })
  fs.createReadStream(file).pipe(res)
})
async function verify() {
  await new Promise((resolve, reject) => server.once('error', reject).listen(34115, '127.0.0.1', resolve))
  const browser = await chromium.launch({ executablePath: process.env.BQ_NATIVE_CHROMIUM || undefined })
  const page = await browser.newPage({ viewport: { width: 1370, height: 888 } })
  page.setDefaultTimeout(15000)
  const errors = []
  const requests = new Set()
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('response', (res) => {
    if (!res.url().startsWith(state.base)) return
    const endpoint = res.url().slice(state.base.length).split('?')[0]
    requests.add(endpoint)
    if (!res.ok()) errors.push(res.status() + ' ' + endpoint)
  })
  await page.addInitScript((state) => {
    const noop = async () => {}
    window.go = {
      main: {
        App: {
          State: async () => state,
          Logs: async () => [],
          SetMenuBar: noop,
          Confirm: async () => true,
          NavigationReady: noop,
          NotificationCount: noop,
        },
      },
    }
  }, state)
  try {
    await page.goto('http://localhost:34115/')
    await page.locator('button.choose').waitFor()
    if (process.argv[2] === 'login') {
      assert.ok(state.studioLogin && state.passwordRequired)
      await page.locator('button.choose').filter({ hasText: 'BQ-Tiny' }).waitFor()
      await page.locator('[aria-label="消息内容"]').fill('apple')
      await page.locator('[aria-label="发送"]').click()
      await page.locator('main.chat').getByText(/8 tokens/).waitFor()
      await page.locator('button[title="系统监控"]').last().click()
      await page.getByText('llama-server', { exact: true }).waitFor()
      assert.ok(requests.has('/api/inference/chat-runs'))
      assert.ok(requests.has('/api/system/live'))
      assert.deepEqual(errors, [])
      console.log('Pending Studio password reset → native Vue chat → 8 tokens → live monitor passed')
      return
    }
    if (process.argv[2] === 'tools') {
      const send = async (text) => {
        await page.locator('[aria-label="消息内容"]').fill(text)
        await page.locator('[aria-label="发送"]').click()
      }
      await page.locator('button.choose').filter({ hasText: 'BQ-Tiny' }).waitFor()
      await send('First fixture')
      const allow = page.getByRole('button', { name: '允许一次' })
      await allow.waitFor({ timeout: 35000 })
      await allow.click()
      await page.getByText('verified-final-42', { exact: true }).first().waitFor()
      await page.locator('[aria-label="发送"]').waitFor()
      await send('Cancel fixture')
      await allow.waitFor()
      await page.locator('[aria-label="停止生成"]').click()
      await page.locator('[aria-label="发送"]').waitFor()
      await send('Deny fixture')
      await page.getByRole('button', { name: '拒绝', exact: true }).click()
      await page.getByText('rejected-result', { exact: true }).first().waitFor()
      await page.locator('[aria-label="发送"]').waitFor()
      await page.reload()
      await page.getByText('First fixture', { exact: true }).first().click()
      await page.getByText('verified-final-42', { exact: true }).first().waitFor()
      await page.getByText('rejected-result', { exact: true }).first().waitFor()
      assert.ok(requests.has('/api/inference/tool-confirm'))
      assert.ok([...requests].some((p) => p.endsWith('/cancel')))
      assert.deepEqual(errors, [])
      console.log('Vue → Go → Studio approval → simulated tool → second completion → cancel → deny → reload passed')
      return
    }
    await page.locator('button[title="模型库"]').click()
    // Delay only GitHub status in the UI. Backend and settings hit the real gateway.
    let release
    const slow = new Promise((resolve) => (release = resolve))
    const checks = []
    await page.route('**/api/llama/update-status*', async (route) => {
      const force = new URL(route.request().url()).searchParams.get('force_refresh')
      checks.push(force)
      await slow
      await route.fulfill({
        json: { latest_tag: force ? 'b200' : 'b100', supported: true, job: { state: 'idle' } },
      })
    })
    await page.getByText('推理引擎', { exact: true }).click()
    await page.getByLabel('llama.cpp 后端').selectOption('cpu')
    assert.ok(requests.has('/api/llama/backend'))
    release()
    await page.getByText('最新版本 b100').waitFor()
    await page.getByRole('button', { name: '检查后端与更新' }).click()
    await page.getByText('最新版本 b200').waitFor()
    assert.deepEqual(checks, [null, 'true'])
    await page.getByText('在线目录', { exact: true }).click()
    await page.locator('button.repo').filter({ hasText: 'BQ-Tiny' }).first().click()
    await page.getByRole('dialog').getByRole('button', { name: /^下载/ }).click()
    await page.getByRole('button', { name: '开始下载' }).click()
    await page.getByText('已完成', { exact: true }).waitFor()
    await page.getByText('本地模型', { exact: true }).click()
    await page.locator('.entry button.title').filter({ hasText: 'BQ-Tiny' }).first().click()
    await page.getByRole('button', { name: '开始对话' }).click()
    await page.locator('button.choose').filter({ hasText: 'BQ-Tiny' }).waitFor()
    await page.locator('[aria-label="消息内容"]').fill('apple')
    await page.locator('[aria-label="发送"]').click()
    await page
      .locator('main.chat')
      .getByText(/8 tokens/)
      .waitFor({ timeout: 45000 })
    await page.locator('button[title="系统监控"]').last().click()
    await page.getByText('llama-server', { exact: true }).waitFor()
    for (const endpoint of [
      'hub/proxy/native/api/models',
      'hub/gguf-variants',
      'hub/download',
      'inference/load',
      'inference/chat-runs',
      'system/live',
    ]) {
      assert.ok(requests.has('/api/' + endpoint), endpoint)
    }
    assert.deepEqual(errors, [])
    console.log('Vue → Go → mock Hub → llama-server → 8 tokens → process monitor passed')
  } catch (e) {
    console.error((await page.locator('body').innerText()).slice(-1200))
    throw e
  } finally {
    await browser.close()
  }
}
verify()
  .catch((e) => {
    console.error(e)
    process.exitCode = 1
  })
  .finally(() => server.close())
