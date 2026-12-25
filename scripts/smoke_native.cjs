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
// Isolate provider traffic. The test never contacts a provider or starts Python.
async function verifyChooser(page) {
  const provider = {
    id: 'demo', display_name: 'Demo Provider', provider_type: 'openai', api_type: 'chat_completions',
    models: ['demo-model'], is_enabled: true,
  }
  const providers = state.base + '/api/providers/'
  const syncs = []
  await page.route(providers, route => route.fulfill({ json: [provider] }))
  await page.route(providers + 'models', route => {
    syncs.push(route.request().postDataJSON().provider_id)
    return route.fulfill({ json: [{ id: 'synced-model' }] })
  })
  const runs = []
  const generate = state.base + '/api/inference/chat-runs'
  await page.route(generate, route => {
    runs.push(route.request().postDataJSON().requestPayload)
    return route.fulfill({ json: { _deferred_error: { status_code: 400, detail: 'legacy streaming path' } } })
  })
  const completions = state.base + '/api/inference/chat/completions'
  await page.route(completions, route => route.fulfill({
    contentType: 'text/event-stream',
    body: 'data: {"choices":[{"delta":{"content":"fixture-answer"},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n',
  }))
  await page.reload()
  await page.locator('button.choose').waitFor()
  await page.evaluate(async () => {
    const app = window.go.main.App
    const state = await app.State()
    window.prompts = []
    window.starts = 0
    app.Confirm = async message => { window.prompts.push(message); return window.approve }
    app.StartStudio = async () => {
      window.starts++
      if (window.fail) throw new Error('provider launch failed')
      state.pid = 42
      state.managedLogin = true
    }
  })
  const choose = page.locator('button.choose')
  const dialog = page.getByRole('dialog')
  const sync = dialog.getByText('同步模型', { exact: true })
  const send = page.getByLabel('发送', { exact: true })
  const draft = page.getByLabel('消息内容', { exact: true })
  await choose.click()
  await dialog.getByText('连接服务', { exact: true }).waitFor()
  await dialog.getByText('Demo.gguf', { exact: true }).first().waitFor()
  assert.equal(await dialog.getByText(/启动 Studio/).count(), 0)
  await dialog.getByLabel('筛选来源').selectOption('demo')
  await dialog.getByPlaceholder('搜索模型或量化版本').fill('demo')
  await dialog.getByLabel('刷新列表').click()
  await dialog.locator('button.model[title="demo-model"]').waitFor()
  assert.deepEqual(await page.evaluate(() => window.prompts), [])
  await sync.click()
  await dialog.getByPlaceholder('搜索模型或量化版本').fill('')
  await dialog.locator('button.model[title="synced-model"]').waitFor()
  await dialog.locator('button.model[title="demo-model"]').click()
  await draft.fill('provider draft')
  await send.click()
  await page.getByText('fixture-answer', { exact: true }).waitFor()
  assert.deepEqual(syncs, ['demo'])
  assert.equal(runs.length, 1)
  assert.equal(runs[0].provider_id, 'demo')
  assert.equal(runs[0].external_model, 'demo-model')
  assert.equal(await page.evaluate(() => window.starts), 0)
  assert.deepEqual(await page.evaluate(() => window.prompts), [])
  for (const path of [providers, providers + 'models', generate, completions]) await page.unroute(path)
}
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
  if (process.argv[2] === 'model-studio') state.python = 'fixture'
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
    if (['modelscope', 'snapshot', 'model-studio', 'providers'].includes(process.argv[2]))
      await page.route('**/*', (route) => {
        const url = route.request().url()
        if (url.startsWith(state.base + '/') || url.startsWith('http://localhost:34115/')) return route.continue()
        errors.push('unexpected external request')
        return route.abort()
      })
    await page.goto('http://localhost:34115/')
    await page.locator('button.choose').waitFor()
    if (process.argv[2] === 'providers') {
      const dialog = page.getByRole('dialog')
      const choose = page.locator('button.choose')
      const send = async (text) => {
        await page.getByLabel('消息内容', { exact: true }).fill(text)
        await page.getByLabel('发送', { exact: true }).click()
      }
      await choose.click()
      await dialog.getByText('连接服务', { exact: true }).click()
      await page.getByRole('button', { name: '自定义兼容接口', exact: true }).click()
      await page.locator('#provider-form input[type=url]').fill(process.env.BQ_TEST_ENDPOINT)
      await page.getByText('读取模型', { exact: true }).click()
      await page.getByText('demo-model', { exact: true }).click()
      await page.locator('#provider-form textarea').first().fill('other')
      await page.getByText('测试连接', { exact: true }).click()
      await page.getByText('连接成功', { exact: true }).waitFor()
      await page.locator('button[form=provider-form]').click()
      await page.locator('.settings .panel').getByRole('button', { name: '对话', exact: true }).click()
      await choose.filter({ hasText: 'demo-model' }).waitFor()
      await choose.click()
      await dialog.getByText('同步模型', { exact: true }).click()
      await dialog.locator('button.model[title="demo-model"]').click()
      await send('first fixture')
      await page.getByText('demo-model-answer', { exact: true }).first().waitFor()
      await page.getByLabel('重新生成', { exact: true }).click()
      await page.getByLabel('上一个分支', { exact: true }).waitFor()
      await page.getByLabel('发送', { exact: true }).waitFor()
      await page.reload()
      await page.getByLabel('历史对话', { exact: true }).click()
      await dialog.getByText('first fixture', { exact: true }).first().click()
      await page.getByText('demo-model-answer', { exact: true }).first().waitFor()
      await send('retry fixture')
      await page.getByText(/HTTP 429/).waitFor()
      await page.getByLabel('重新生成', { exact: true }).last().click()
      await page.getByText('demo-model-answer', { exact: true }).nth(1).waitFor()
      await send('cancel fixture')
      await page.getByText('partial fixture', { exact: true }).waitFor()
      await page.getByLabel('停止生成', { exact: true }).click()
      await page.getByText('已停止生成', { exact: true }).waitFor()
      await page.getByLabel('双模型对比', { exact: true }).click()
      await dialog.locator('button.model[title="other"]').click()
      await send('comparison')
      for (const model of ['demo-model', 'other'])
        await page.getByText(model + '-answer', { exact: true }).first().waitFor()
      assert.deepEqual(errors, [])
      console.log('Go provider settings, test, sync, manual model, chat, regenerate, reload, manual retry, cancel and comparison passed')
      return
    }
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
    if (process.argv[2] === 'model-studio') {
      const dialog = page.getByRole('dialog')
      const start = dialog.getByRole('button', { name: '启动 Studio', exact: true })
      const entry = name => page.locator('.entry').filter({ hasText: name })
      const close = () => dialog.getByRole('button', { name: '关闭', exact: true }).click()
      const calls = () => page.evaluate(() => window.calls)
      await entry('Demo-Checkpoint').waitFor()
      assert.equal(await page.locator('.page-head').getByText(/Studio/).count(), 0)
      await page.evaluate(async () => {
        const app = window.go.main.App
        const state = await app.State()
        window.calls = []
        app.Confirm = async (_, title) => { window.calls.push(title); return window.allow }
        app.StartStudio = async () => {
          window.calls.push('start')
          if (window.fail) throw new Error('fixture launch failure')
          state.pid = 42
          state.managedLogin = true
        }
      })
      await entry('Demo.gguf').locator('button.title').click()
      await dialog.getByText('加载设置', { exact: true }).click()
      await dialog.getByText('恢复默认', { exact: true }).waitFor()
      assert.equal(await start.count(), 0)
      await close()
      await close()
      const checkpoint = entry('Demo-Checkpoint')
      await checkpoint.locator('button.title').click()
      await dialog.getByText('加载设置', { exact: true }).click()
      await start.waitFor()
      await close()
      await close()
      await checkpoint.getByText('对话', { exact: true }).click()
      const load = page.locator('button[title="立即加载模型"]')
      await load.waitFor()
      assert.deepEqual(await calls(), [])
      const draft = page.getByLabel('消息内容', { exact: true })
      await draft.fill('keep my draft')
      await page.getByLabel('发送', { exact: true }).click()
      await page.waitForFunction(() => window.calls.length === 1)
      await load.waitFor()
      assert.deepEqual(await calls(), ['启动 Studio？'])
      assert.equal(await draft.inputValue(), 'keep my draft')
      assert(!requests.has('/api/inference/load'))
      assert(!requests.has('/api/inference/chat-runs'))
      await page.evaluate(() => { window.allow = window.fail = true })
      await load.click()
      await page.getByText('fixture launch failure', { exact: true }).waitFor()
      await load.waitFor()
      assert(!requests.has('/api/inference/load'))
      await page.evaluate(() => { window.fail = false })
      const loads = []
      await page.route(state.base + '/api/inference/load', route => {
        loads.push(route.request().postDataJSON().model_path)
        return route.fulfill({ json: { status: 'loaded' } })
      })
      await load.click()
      await page.getByText('已加载 Demo-Checkpoint', { exact: true }).waitFor()
      assert.deepEqual(await calls(), ['启动 Studio？', '启动 Studio？', 'start', '启动 Studio？', 'start'])
      assert.equal(loads.length, 1)
      assert(loads[0].endsWith('/Demo-Checkpoint'))
      await verifyChooser(page)
      assert.equal(loads.length, 1)
      assert.deepEqual(errors, [])
      console.log('Chooser, provider sync and send, model library, GGUF settings, Studio prompt, draft on cancel and confirmed single load passed')
      return
    }
    if (process.argv[2] === 'snapshot') {
      await page.getByText('在线目录', { exact: true }).click()
      await page.locator('button.repo[title="Qwen/Qwen3.5-0.8B"]').click()
      const dialog = page.getByRole('dialog')
      await dialog.getByRole('button', { name: /^下载/ }).click()
      await dialog.getByText(/(ModelScope|Hugging Face) · 7 个文件/).waitFor()
      assert.doesNotMatch(await dialog.innerText(), /大小待确认|此功能需要 Studio/)
      assert.equal(await dialog.locator('option[value=xet]').evaluate(option => option.disabled), true)
      const started = page.waitForRequest(r => r.url() === state.base + '/api/hub/download')
      const partial = page.waitForResponse(async r => r.url().includes('/api/hub/download-progress?') && (await r.json()).downloaded_bytes >= 65536)
      await dialog.getByRole('button', { name: '开始下载' }).click()
      const input = (await started).postDataJSON()
      assert.equal(input.repo_id, 'Qwen/Qwen3.5-0.8B')
      assert.equal(input.transport_mode, 'auto')
      assert.ok(!input.gguf_variant && input.revision && input.hub_source)
      await partial
      await page.getByRole('button', { name: '取消', exact: true }).click()
      await page.getByText('已取消', { exact: true }).waitFor()
      const retry = page.waitForRequest(r => r.url() === state.base + '/api/hub/download')
      await page.getByRole('button', { name: '重新下载' }).click()
      assert.deepEqual((await retry).postDataJSON(), input)
      assert.ok(requests.has('/api/hub/download/cancel'))
      await page.getByText('已完成', { exact: true }).waitFor()
      await page.getByText('本地模型', { exact: true }).click()
      await page.locator('.entry button.title').filter({ hasText: 'Qwen3.5-0.8B' }).waitFor()
      for (const endpoint of ['transport-status', 'models-folder', 'download', 'download-status', 'download-progress', 'cached-models'])
        assert.ok(requests.has('/api/hub/' + endpoint), endpoint)
      assert.deepEqual(errors, [])
      console.log(input.hub_source + ': Vue → gateway → snapshot → cancel → resume → completed → local Qwen entry passed')
      return
    }
    if (process.argv[2] === 'modelscope') {
      const catalog = '/api/hub/modelscope/api/models'
      await page.getByText('在线目录', { exact: true }).click()
      await page.locator('button.repo[title="Demo/Result-GGUF"]').waitFor()
      const search = page.getByLabel('搜索模型', { exact: true })
      const failed = page.locator('.error-box')
      await search.fill('fail')
      await failed.filter({ hasText: 'ModelScope 返回 HTTP 429' }).waitFor()
      assert.doesNotMatch(await failed.innerText(), /fixture-secret|无法连接/)
      await search.fill('offline')
      await failed.filter({ hasText: '无法连接 ModelScope' }).waitFor()
      // Replay the stopped legacy gateway and an untrusted remote response.
      await page.route('**/api/hub/modelscope/api/models?*', async (route) => {
        const query = new URL(route.request().url()).searchParams.get('search')
        if (query === 'stopped')
          return route.fulfill({ status: 503, body: '此功能需要 Studio，请先在运行环境启动 Studio\n' })
        if (query === 'private')
          return route.fulfill({ json: { _deferred_error: { status_code: 403, detail: '<html>fixture-secret</html>' } } })
        return route.continue()
      })
      await search.fill('stopped')
      await failed.filter({ hasText: '此功能需要 Studio，请先在运行环境启动 Studio' }).waitFor()
      assert.doesNotMatch(await failed.innerText(), /网络|无法连接/)
      await search.fill('private')
      await failed.filter({ hasText: 'HTTP 403' }).waitFor()
      assert.doesNotMatch(await failed.innerText(), /fixture-secret|html/)
      await search.fill('fixture')
      await page.locator('button.repo[title="Demo/First"]').waitFor()
      const more = page.getByRole('button', { name: '加载更多' })
      await more.click()
      await page.locator('button.repo[title="Demo/Result-GGUF"]').click()
      assert.equal(await more.count(), 0)
      await page.getByText('仓库文件（2）', { exact: true }).click()
      await page.locator('.file-list').getByText('sub/tiny-Q4_K_M.gguf').waitFor()
      await page.getByText('Q4_K_M', { exact: true }).waitFor()
      for (const endpoint of [catalog, catalog + '/Demo/Result-GGUF', '/api/hub/gguf-variants'])
        assert.ok(requests.has(endpoint), endpoint)
      await page.keyboard.press('Escape')
      const switched = await page.evaluate(async (base) => {
        const res = await fetch(base + '/api/settings/hub/source', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ source: 'huggingface' }),
        })
        return res.ok
      }, state.base)
      assert.ok(switched)
      await page.getByLabel('刷新目录').click()
      await page.locator('button.repo[title="HF/Mirror"]').click()
      await page.getByText('仓库文件（1）', { exact: true }).waitFor()
      assert.ok(requests.has('/api/hub/proxy/native/api/models/HF/Mirror'))
      assert.deepEqual(errors, ['502 ' + catalog, '502 ' + catalog, '503 ' + catalog])
      console.log('Vue → Go → simulated ModelScope: errors, search, paging, detail, GGUF and HF mirror switch passed')
      return
    }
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
