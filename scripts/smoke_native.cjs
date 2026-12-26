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
    if (['modelscope', 'snapshot', 'model-studio', 'providers', 'media-provider', 'runtime', 'agent', 'splash', 'engines', 'workspace'].includes(process.argv[2]))
      await page.route('**/*', (route) => {
        const url = route.request().url()
        if (url.startsWith(state.base + '/') || url.startsWith('http://localhost:34115/')) return route.continue()
        errors.push('unexpected external request')
        return route.abort()
      })
    if (process.argv[2] === 'workspace') return await require('./smoke_workspace.cjs')(page, state, requests, errors)
    await page.goto('http://localhost:34115/')
    await page.locator('button.choose').waitFor()
    if (process.argv[2] === 'engines') return await require('./smoke_engines.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'agent') {
      const button = name => page.getByRole('button', { name, exact: true })
      const text = value => page.getByText(value, { exact: true }).first()
      const more = () => page.locator('button[title="更多工具"]').click()
      await more()
      await text('连接器').click()
      await page.locator('summary').filter({ hasText: 'SearXNG' }).click()
      await page.getByPlaceholder('http://127.0.0.1:8080/search').fill(process.env.BQ_TEST_ENDPOINT + '/search')
      await page.getByLabel('启用联网搜索').check()
      await button('保存搜索设置').click()
      await text('搜索设置已保存').waitFor()
      await button('添加服务器').click()
      await page.getByLabel('连接器名称').fill('fixture')
      await page.getByLabel('服务器地址').fill(process.env.BQ_TEST_ENDPOINT + '/mcp')
      await button('保存连接').click()
      await button('刷新工具').click()
      await text('fixture_read').waitFor()
      await button('保存权限').click()
      await more()
      await text('知识库').click()
      await button('新建知识库').first().click()
      await page.getByPlaceholder('例如 产品手册').fill('fixture book')
      await button('保存').click()
      const pickFile = page.waitForEvent('filechooser')
      await button('添加文档').click()
      await (await pickFile).setFiles({ name: 'sample.txt', mimeType: 'text/plain', buffer: Buffer.from('星云灯塔坐标在南岸') })
      await text('sample.txt').waitFor()
      await button('检索测试').click()
      await page.getByPlaceholder('输入检索问题或关键词').fill('星云灯塔')
      await page.locator('.kb form select').selectOption('dense')
      await button('检索').click()
      await text('星云灯塔坐标在南岸').waitFor()
      await button('开始对话').click()
      await page.locator('button.choose').click()
      await page.locator('button.model[title="agent-test"]').click()
      const send = async value => {
        await page.getByLabel('消息内容', { exact: true }).fill(value)
        await page.getByLabel('发送', { exact: true }).click()
        await button('允许一次').waitFor()
      }
      await send('fixture search')
      await button('允许一次').click()
      await page.locator('details.pending').filter({ hasText: 'search_knowledge_base' }).getByText('允许一次').click()
      await text('search-complete').waitFor()
      await send('fixture denied')
      await button('拒绝').click()
      await text('request-denied').waitFor()
      await send('fixture cancel')
      await page.getByLabel('停止生成', { exact: true }).click()
      await page.getByLabel('发送', { exact: true }).waitFor()
      await page.reload()
      await page.getByLabel('历史对话', { exact: true }).click()
      await page.getByRole('dialog').getByText('fixture search', { exact: true }).first().click()
      await text('search-complete').waitFor()
      await text('request-denied').waitFor()
      assert.equal(await button('允许一次').count(), 0)
      assert.equal(await page.locator('.citations summary').filter({ hasText: 'sample.txt' }).count(), 1)
      assert.equal(await page.locator('.citations summary').filter({ hasText: 'Fixture source' }).count(), 1)
      await page.locator('button[title="定时任务"]').click()
      await button('新建任务').first().click()
      await page.getByPlaceholder('例如 每周实验报告').fill('offline search task')
      await page.getByPlaceholder('描述要完成的任务').fill('fixture background')
      await page.getByLabel('频率').selectOption('hourly')
      await page.locator('#schedule-edit select').filter({ hasText: '使用已加载模型' }).selectOption({ label: 'agent-test fixture' })
      await text('工具、权限与执行限制').click()
      await page.getByLabel(/使用本机工具/).check()
      await page.getByLabel('联网搜索', { exact: true }).check()
      await page.getByLabel(/明确允许此任务/).check()
      await page.getByLabel('启用任务').uncheck()
      await button('保存任务').click()
      await text('offline search task').waitFor()
      await button('立即运行').click()
      await button('运行记录').click()
      await text('成功').waitFor()
      assert.ok(requests.has('/api/inference/tool-confirm'))
      assert.deepEqual(errors, [])
      console.log('Native connectors, search, dense knowledge import, external tools, allow, deny, cancel, history and scheduled search passed')
      return
    }
    if (process.argv[2] === 'media-provider') {
      const button = name => page.getByRole('button', { name, exact: true })
      const source = page.getByLabel('服务来源', { exact: true })
      const images = page.getByLabel('生图模型', { exact: true })
      await page.locator('button.nav-btn[title="多媒体"]').click()
      await source.selectOption({ label: 'magpie' })
      await images.selectOption('demo/draw')
      assert.deepEqual(await images.locator('option').allTextContents(), ['demo/paint', 'demo/draw', '手动输入模型 ID'])
      await page.getByPlaceholder('描述主体、构图、光线与风格').fill('fixture')
      await button('生成图片').click()
      await page.locator('img.render').waitFor()
      await button('视频').click()
      await source.selectOption({ label: 'magpie' })
      await page.getByLabel('视频模型', { exact: true }).selectOption('demo/movie')
      await page.locator('.media > details > summary').click()
      await page.locator('.media > details').getByText('配置模型提供商').click()
      const edit = page.locator('.settings .panel button[title="编辑"]')
      await edit.click()
      await button('读取模型').click()
      await button('生图模型 · 2').click()
      await page.getByText('demo/paint', { exact: true }).click()
      await page.locator('#provider-form textarea').first().fill('custom/artist')
      await page.locator('button[form=provider-form]').click()
      await page.locator('.settings').getByText('生成图片', { exact: true }).waitFor()
      await edit.click()
      assert.equal(await page.locator('#provider-form select').first().inputValue(), 'responses')
      assert.ok(await page.getByLabel('chat', { exact: true }).isChecked())
      await button('生图模型 · 3').click()
      assert.ok(!(await page.getByLabel('demo/paint').isChecked()))
      assert.ok(await page.getByLabel('demo/draw').isChecked())
      await page.getByRole('dialog').getByRole('button', { name: '取消', exact: true }).click()
      await page.locator('.settings').getByText('生成图片', { exact: true }).click()
      await images.selectOption('custom/artist')
      assert.deepEqual(await images.locator('option').allTextContents(), ['demo/draw', 'custom/artist', '手动输入模型 ID'])
      assert.deepEqual(errors, [])
      console.log('Legacy provider discovery, media dropdowns, image request, saved selections and Responses passed')
      return
    }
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
    if (process.argv[2] === 'splash') {
      const button = name => page.getByRole('button', { name, exact: true })
      const settings = async () => {
        await page.locator('button[title="设置"]').click()
        await button('推理与资源').click()
        await page.locator('button:enabled').filter({ hasText: '保存本机设置' }).waitFor()
      }
      const target = path.basename(process.env.BQ_SPLASH_TARGET)
      await settings()
      await page.getByText(/^Splash 1[.]/).waitFor()
      await page.getByText(/自动发现 .*local\/bin\/splash/).waitFor()
      await page.getByLabel(/独立 Splash CLI/).fill(process.env.BQ_SPLASH_TARGET + '/missing/splash')
      await button('保存本机设置').click()
      await page.getByText(/未找到可执行的 Splash CLI/).waitFor()
      await page.getByLabel(/独立 Splash CLI/).fill('')
      await button('保存本机设置').click()
      await page.getByText(/Splash 已禁用/).waitFor()
      await page.getByLabel(/独立 Splash CLI/).fill(process.env.BQ_SPLASH_CLI)
      await button('保存本机设置').click()
      await button('检测 Splash 环境').click()
      await page.getByText(/^Splash 1[.]/).waitFor()
      await page.getByLabel('自动发现 Splash').check()
      await button('保存本机设置').click()
      await page.getByText(/自动发现 .*local\/bin\/splash/).waitFor()
      await page.locator('button[title="模型库"]').click()
      await page.locator('.entry').filter({ hasText: target }).locator('button.title').click()
      await button('加载设置').click()
      const dialog = page.getByRole('dialog').last()
      const standalone = dialog.getByText('使用独立 Splash 加载文本模型')
      if (await standalone.isVisible()) await standalone.click()
      await dialog.getByLabel('推理引擎').selectOption('splash')
      const draft = dialog.getByLabel(/DFlash2 草稿目录/)
      await dialog.getByText(/自动下载 incoai/).waitFor()
      await draft.fill(process.env.BQ_SPLASH_DRAFT)
      await dialog.getByText(/已找到本地 DFlash2/).waitFor()
      await draft.fill('')
      await dialog.getByText(/自动下载 incoai/).waitFor()
      await dialog.getByLabel(/上下文长度/).fill('4096')
      await dialog.getByLabel('并行请求数').fill('1')
      await dialog.getByText('保存偏好', { exact: true }).click()
      await page.getByText('已保存此模型的启动偏好。').waitFor()
      await dialog.getByText('检查模型与内存', { exact: true }).click()
      await dialog.getByText(/预检通过/).waitFor()
      const leaveModels = () => page.locator('button[title="对话"]').evaluate(el => el.click())
      async function reopen() {
        await page.locator('button[title="模型库"]').click()
        await page.locator('.entry').filter({ hasText: target }).locator('button.title').click()
        await button('加载设置').click()
        await dialog.getByText(/自动下载 incoai/).waitFor()
      }
      // Return an old approval only after a new launcher is active.
      await page.evaluate(() => {
        window.go.main.App.Confirm = () => new Promise(resolve => { window.delayedApproval = resolve })
      })
      await dialog.getByRole('button', { name: '加载', exact: true }).click()
      await page.waitForFunction(() => !!window.delayedApproval)
      await leaveModels()
      await reopen()
      await page.evaluate(() => {
        window.go.main.App.Confirm = async () => true
        window.delayedApproval(true)
      })
      assert.ok(!requests.has('/api/inference/load'))
      const interrupted = page.waitForResponse(r => r.url().endsWith('/inference/load'))
      await dialog.getByRole('button', { name: '加载', exact: true }).click()
      await dialog.getByText(/下载依赖项.*incoai/).waitFor()
      await dialog.getByText('取消加载').click()
      assert.equal((await interrupted).status(), 400)
      assert.equal(errors.pop(), '400 /api/inference/load')
      // Trigger a route change despite the modal, like an app navigation shortcut.
      const leaving = page.waitForRequest(r => r.url().endsWith('/inference/load'))
      await dialog.getByRole('button', { name: '加载', exact: true }).click()
      await dialog.getByText(/下载依赖项.*incoai/).waitFor()
      const revoke = page.waitForResponse(r => r.url().endsWith('/inference/unload'))
      await leaveModels()
      const cancelled = await revoke
      const original = (await leaving).postDataJSON()
      assert.ok(original.load_request_id)
      assert.equal(cancelled.request().postDataJSON().cancel_load_request_id, original.load_request_id)
      assert.equal(cancelled.request().postDataJSON().model_path, original.model_path)
      // Aborting fetch can cancel the request before its explicit revocation arrives.
      if (cancelled.status() === 400) {
        assert.match(await cancelled.text(), /没有匹配的加载任务/)
        assert.equal(errors.pop(), '400 /api/inference/unload')
      } else assert.ok(cancelled.ok())
      await reopen()
      console.log('KeepAlive ignored a late approval, revoked the matching load and returned without automatic continuation')
      const loaded = page.waitForResponse(r => r.url().endsWith('/inference/load'), { timeout: 180000 })
      await dialog.getByRole('button', { name: '加载', exact: true }).click()
      assert.equal((await (await loaded).json()).engine, 'splash')
      await page.locator('button[title="对话"]').click()
      await page.locator('button.choose').click()
      await page.getByRole('dialog').locator('button.model').filter({ hasText: target }).click()
      await page.getByLabel('消息内容', { exact: true }).fill('apple')
      await button('发送').click()
      const cancel = page.waitForResponse(r => r.url().endsWith('/cancel'))
      await button('停止生成').click()
      assert.ok((await cancel).ok())
      await button('重新生成').last().click()
      await page.locator('main.chat').getByText(/128 tokens .*tok.s/).first().waitFor({ timeout: 40000 })
      await page.reload()
      await button('历史对话').click()
      await page.getByRole('dialog').getByText(/apple/).first().click()
      await page.locator('main.chat').getByText(/128 tokens .*tok.s/).first().waitFor()
      await settings()
      await page.locator('.resident').filter({ hasText: 'splash' }).getByText('卸载').click()
      await page.getByText(/在模型库加载 GGUF 或 MLX/).waitFor()
      assert.deepEqual(errors, [])
      await page.reload()
      await page.locator('button[title="对话"]').click()
      await page.locator('button.choose').click()
      await page.getByRole('dialog').locator('button.model').filter({ hasText: target }).click()
      await page.getByText(/已找到本地 DFlash2/).waitFor()
      const cached = page.waitForResponse(r => r.url().endsWith('/inference/load'), { timeout: 120000 })
      await page.getByTitle('立即加载模型').click()
      assert.equal((await (await cached).json()).engine, 'splash')
      await page.getByTitle('卸载模型').click()
      await page.getByTitle('立即加载模型').waitFor()
      assert.deepEqual(errors, [])
      console.log('Splash discovery, override, loopback resume, load, generation, cancel, retry, history and offline cache reload passed')
      return
    }
    if (process.argv[2] === 'runtime') {
      const button = name => page.getByRole('button', { name, exact: true })
      const entry = page.locator('.entry').filter({ hasText: 'MLX-Test' })
      await entry.locator('button.title').click()
      await button('加载设置').click()
      const dialog = page.getByRole('dialog').last()
      await dialog.getByText(/独立 mlx-lm 仅支持文本/).waitFor()
      await dialog.getByText('检查模型与内存', { exact: true }).click()
      await dialog.getByText(/原生上下文 2,048/).waitFor()
      await dialog.getByText(/KV /).first().waitFor()
      await dialog.getByRole('button', { name: '加载', exact: true }).click()
      await page.getByText(/MLX-Test 已加载/).waitFor()
      await page.locator('button[title="对话"]').click()
      await page.locator('button.choose').filter({ hasText: 'MLX-Test' }).click()
      await page.getByRole('dialog').locator('button.model').filter({ hasText: 'MLX-Test' }).click()
      await page.getByLabel('消息内容', { exact: true }).fill('apple')
      await page.getByLabel('发送', { exact: true }).click()
      await page.locator('main.chat').getByText(/8 tokens/).waitFor()
      await page.locator('button[title="设置"]').click()
      await button('推理与资源').click()
      await page.locator('.resident').filter({ hasText: 'mlx-lm' }).waitFor()
      await page.getByLabel(/空闲卸载（秒/).fill('60')
      await button('保存本机设置').click()
      await page.getByText('已保存本机推理设置').waitFor()
      await button('检测 MLX 环境').click()
      await page.getByText(/^mlx-lm [0-9]/).waitFor()
      await button('开启本机 API').click()
      await page.getByLabel('Base URL').waitFor()
      assert.match(await page.getByLabel('Base URL').inputValue(), /^http:\/\/127\.0\.0\.1:\d+\/v1$/)
      assert.ok((await page.locator('input[type=password]').inputValue()).startsWith('bq-'))
      await button('已保存，隐藏密钥').click()
      assert.equal(await page.locator('input[type=password]').count(), 0)
      await button('关闭并撤销密钥').click()
      await button('开启本机 API').waitFor()
      await page.locator('.resident button').click()
      await page.getByText(/在模型库加载 GGUF 或 MLX/).waitFor()
      assert.deepEqual(errors, [])
      console.log('MLX model settings, memory, load, process, idle policy, probe, API grant/revoke and unload passed')
      return
    }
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
      await page.unroute(state.base + '/api/inference/load')
      await require('./smoke_studio_backends.cjs')(page, state, errors)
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
