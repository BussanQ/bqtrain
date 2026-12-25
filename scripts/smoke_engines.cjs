const assert = require('node:assert/strict')
const path = require('node:path')

module.exports = async function verifyEngines(page, state, requests, errors) {
  page.setDefaultTimeout(5500)
  const shot = async name => {
    await page.locator('.toasts .toast button').evaluateAll(els => els.forEach(el => el.click()))
    if (process.env.BQ_ENGINE_SHOTS)
      await page.screenshot({ animations: 'disabled', path: path.join(process.env.BQ_ENGINE_SHOTS, name + '.png') })
  }
  const button = name => page.getByRole('button', { name, exact: true })
  const choice = page.getByLabel('默认推理引擎', { exact: true })
  const folder = page.getByPlaceholder('自动查找 llama-server')
  const fixture = process.env.BQ_ENGINE_BIN
  const change = async (field, value, url, method = 'PUT') => {
    const response = page.waitForResponse(r => r.url().endsWith(url) && r.request().method() === method)
    await field.selectOption(value)
    assert.ok((await response).ok())
  }
  const waitChoice = async value => {
    await choice.waitFor()
    await page.waitForFunction(value => document.querySelector('[aria-label="默认推理引擎"]')?.value === value, value)
    assert.equal(await choice.count(), 1)
  }
  const openModels = async () => {
    await page.locator('button[title="模型库"]').click()
    await button('推理引擎').click()
  }
  const runtime = () => page.locator('button.connection').click()
  const dimensions = async () => {
    const overflow = await page.locator('.overview').evaluate(el => el.scrollWidth - el.clientWidth)
    assert.ok(overflow < 3, 'engine overflow ' + overflow)
  }
  await page.route(state.base + '/api/settings/llama-cpp-path', async route => {
    const response = await route.fetch()
    if (response.ok() && route.request().method() === 'PUT') {
      await page.evaluate(async path => {
        window.fixtureState.config.llamaDir = path
      }, (await response.json()).path)
    }
    await route.fulfill({ response })
  })
  await page.evaluate(async dir => {
    window.fixtureState = structuredClone(await window.go.main.App.State())
    window.go.main.App.State = async () => structuredClone(window.fixtureState)
    window.go.main.App.Pick = async () => dir
    window.runtime = { ClipboardSetText: async text => { window.clip = text; return true } }
    window.calls = []
    window.go.main.App.StartStudio = async () => window.calls.push('start')
  }, fixture)
  await openModels()
  await waitChoice('auto')
  await page.getByText('已禁用', { exact: true }).waitFor()
  await button('安装独立引擎').waitFor()
  await dimensions()
  await shot('models-light')
  await button('安装引导').click()
  await shot('splash-guide')
  await button('复制命令').click()
  assert.equal(await page.evaluate(() => window.clip), 'brew install incoai/tap/splash')
  await button('重新检测').click()
  await button('配置路径').click()
  await page.getByLabel('独立 Splash CLI').fill(path.join(fixture, 'splash'))
  await button('保存 Splash 配置').click()
  await page.getByText('不兼容', { exact: true }).waitFor()
  await button('安装引导').click()
  await button('配置 Python').click()
  await page.getByLabel('独立 MLX Python').fill(path.join(fixture, 'python'))
  await button('保存 MLX 配置').click()
  await page.getByText('待检测', { exact: true }).waitFor()
  await button('检测 MLX').click()
  await page.getByText(/mlx-lm 0.42/).waitFor()
  assert.deepEqual(await page.evaluate(() => window.calls), [])
  for (const url of ['llama/update','inference/load','hub/download']) assert.ok(!requests.has('/api/' + url))
  await page.locator('button[title="设置"]').click()
  await button('推理与资源').click()
  await page.waitForFunction(p => document.querySelector('input[placeholder="/绝对路径/venv/bin/python"]')?.value === p, path.join(fixture, 'python'))
  assert.equal(await page.getByLabel('独立 Splash CLI').inputValue(), path.join(fixture, 'splash'))
  assert.equal(await page.getByLabel(/空闲卸载（秒/).inputValue(), '90')
  await page.getByLabel('独立 Splash CLI').fill('')
  await button('保存本机设置').click()
  await page.getByText(/Splash 已禁用/).waitFor()
  await openModels()
  await page.getByText('已禁用', { exact:true }).waitFor()
  await button('配置路径').click()
  await page.getByLabel('独立 Splash CLI').fill(path.join(fixture, 'splash'))
  await button('保存 Splash 配置').click()
  await page.getByText('不兼容', { exact: true }).waitFor()
  await change(choice, 'mlx-lm', '/settings/default-engine')
  await page.getByLabel('同时保留多个模型').selectOption('fit')
  const memory = page.waitForResponse(r => r.url().endsWith('/multi-model') && r.request().method() === 'PUT')
  await button('保存策略').click()
  assert.ok((await memory).ok())
  await runtime()
  await waitChoice('mlx-lm')
  await page.waitForFunction(() => document.querySelector('.management form select')?.value === 'fit')
  const port = page.locator('input[max="65535"]').first()
  await port.fill('21234')
  await button('路径与更新').click()
  await button('选择目录').click()
  assert.equal(await folder.inputValue(), fixture)
  await button('保存路径').click()
  await page.getByText(/指定目录受保护/).waitFor()
  await page.getByText(/GGUF · metal b9012/).first().waitFor()
  assert.equal(await port.inputValue(), '21234')
  await change(choice, 'splash', '/settings/default-engine')
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.setViewportSize({ width: 730, height: 900 })
  await page.locator('.management').evaluate(el => el.scrollIntoView())
  await dimensions()
  await shot('runtime-path-dark')
  await button('收起管理').click()
  await page.locator('.management').evaluate(el => el.scrollIntoView())
  await shot('runtime-dark')
  await openModels()
  await waitChoice('splash')
  await dimensions()
  await shot('models-dark')
  await button('路径与更新').click()
  assert.equal(await folder.inputValue(), fixture)
  await button('清空').click()
  await button('保存路径').click()
  await button('安装独立引擎').waitFor()
  await change(choice, 'llama.cpp', '/settings/default-engine')
  await runtime()
  await waitChoice('llama.cpp')
  assert.equal(await port.inputValue(), '21234')
  await button('路径与更新').click()
  assert.equal(await folder.inputValue(), '')
  await page.setViewportSize({ width: 1370, height: 888 })
  await page.emulateMedia({ colorScheme: 'light' })
  // Simulate the install job and its next status. Never call the real installer.
  let installing = false
  await page.route(state.base + '/api/llama/update', r => {
    installing = true
    return r.fulfill({ json: { started: true, job: { state: 'running', message: 'fixture installing' } } })
  })
  await page.route(state.base + '/api/llama/update-status**', r => r.fulfill({ json: {
    supported: true, installed_tag: installing ? 'b9999' : '', directory: fixture, source: 'private',
    job: { state: 'complete', message: 'fixture installed' },
  } }))
  await button('安装独立引擎').click()
  await page.getByText('fixture installing').waitFor()
  await page.getByText('fixture installed').waitFor()
  await button('收起管理').click()
  await page.locator('.management').evaluate(el => el.scrollIntoView())
  await shot('runtime-light')
  await openModels()
  await waitChoice('llama.cpp')
  await page.getByText(/b9999/).first().waitFor()
  await change(choice, 'mlx-lm', '/settings/default-engine')
  await page.reload()
  await openModels()
  await waitChoice('mlx-lm')
  await button('本地模型').click()
  const row = page.locator('.entry').filter({ hasText: 'Demo-Text' })
  await row.locator('button.title').click()
  await button('加载设置').click()
  const dialog = page.getByRole('dialog').last()
  const picker = dialog.getByLabel('推理引擎')
  await picker.waitFor()
  assert.equal(await picker.inputValue(), 'auto')
  await dialog.getByLabel(/上下文长度/).fill('512')
  const saved = page.waitForRequest(r => r.url().endsWith('/overrides') && r.method() === 'PUT')
  await button('保存偏好').click()
  assert.equal((await saved).postDataJSON().engine, 'auto')
  await page.getByText('已保存此模型的启动偏好。').waitFor()
  await shot('follow-global')
  for (const value of ['splash', 'auto']) {
    await picker.selectOption(value)
    const put = page.waitForRequest(r => r.url().endsWith('/overrides') && r.method() === 'PUT')
    await button('保存偏好').click()
    assert.equal((await put).postDataJSON().engine, value)
    await page.waitForFunction(() => !document.querySelector('dialog[open] fieldset:disabled'))
  }
  const load = page.waitForResponse(r => r.url().endsWith('/inference/load'))
  await dialog.getByRole('button', { name: '加载', exact: true }).click()
  assert.equal((await (await load).json()).engine, 'mlx-lm')
  await page.locator('.running').filter({ hasText: 'Demo-Text' }).getByText('对话').click()
  const unload = page.locator('button[title="卸载模型"]')
  const quick = page.locator('button[title="立即加载模型"]')
  await unload.click()
  const quickLoad = page.waitForResponse(r => r.url().endsWith('/inference/load'))
  await quick.click()
  assert.equal((await (await quickLoad).json()).engine, 'mlx-lm')
  await page.getByLabel('消息内容', { exact: true }).fill('history fixture')
  await page.getByLabel('发送', { exact: true }).click()
  await page.getByText('fixture reply', { exact: true }).first().waitFor()
  await unload.click()
  await quick.waitFor()
  const retry = page.waitForResponse(r => r.url().endsWith('/inference/load'))
  await page.getByLabel('重新生成', { exact: true }).last().click()
  assert.equal((await (await retry).json()).engine, 'mlx-lm')
  await unload.waitFor()
  await unload.click()
  await quick.waitFor()
  await runtime()
  await waitChoice('mlx-lm')
  await page.route(state.base + '/api/train/**', route => route.fulfill({ json: { phase: 'idle' } }))
  await page.route(state.base + '/api/engines', route => route.fulfill({ json: [] }))
  await page.evaluate(async () => {
    const app = window.go.main.App
    const state = window.fixtureState = structuredClone(await app.State())
    app.State = async () => structuredClone(window.fixtureState)
    state.python = 'fixture'
    window.calls = []
    app.StartStudio = async () => { window.calls.push('start'); state.pid = 42; state.managedLogin = true }
    app.StopStudio = async () => { window.calls.push('stop'); state.pid = 0; state.managedLogin = false }
  })
  await button('启动 Studio').click()
  await page.getByText('Studio 专属引擎', { exact: true }).waitFor()
  await button('停止 Studio').click()
  await waitChoice('mlx-lm')
  assert.deepEqual(await page.evaluate(() => window.calls), ['start','stop'])
  const privateRequests = []
  await page.route(/\/api\/settings\/(default-engine|native-runtime|llama-cpp-path)/, route => {
    privateRequests.push(route.request().url())
    return route.abort()
  })
  for (const role of ['member','remote','locked']) {
    await page.evaluate(async role => {
      const state = window.fixtureState
      state.pid = role === 'member' ? 52 : 0
      state.ownerLocked = role === 'locked'
      state.studioLogin = role === 'locked'
      state.config.remote = role === 'remote' ? 'http://127.0.0.1' : ''
    }, role)
    if (role === 'locked') await page.getByText(/请先完成属主登录/).waitFor()
    else {
      if (role === 'remote') await page.getByText('远程 Studio · 运行中', { exact: true }).waitFor()
      await page.getByText(/当前仅管理所连接的 Studio 服务/).waitFor()
    }
    assert.equal(await choice.count(), 0)
    assert.equal(await button('配置 Python').count(), 0)
    assert.equal(await folder.count(), 0)
    assert.equal(await button('安装独立引擎').count(), 0)
  }
  assert.deepEqual(privateRequests, [])
  assert.deepEqual(errors, [])
  console.log('Engine settings, dark/light narrow/wide, isolated install, path sync, preserved port, global inheritance and MLX library/quick/retry loads, Studio control and member/remote/locked isolation passed')
}
