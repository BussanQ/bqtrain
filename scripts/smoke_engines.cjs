const assert = require('node:assert/strict')
const path = require('node:path')

module.exports = async function verifyEngines(page, state, requests, errors) {
  page.setDefaultTimeout(5500)
  const shot = async (name) => {
    await page.locator('.toasts .toast button').evaluateAll((els) => els.forEach((el) => el.click()))
    if (process.env.BQ_ENGINE_SHOTS)
      await page.screenshot({
        animations: 'disabled',
        path: path.join(process.env.BQ_ENGINE_SHOTS, name + '.png'),
      })
  }
  const button = (name) => page.getByRole('button', { name, exact: true })
  const choice = page.getByLabel('默认推理引擎', { exact: true })
  const folder = page.getByPlaceholder('自动查找 llama-server')
  const fixture = process.env.BQ_ENGINE_BIN
  const change = async (field, value, url, method = 'PUT') => {
    const response = page.waitForResponse((r) => r.url().endsWith(url) && r.request().method() === method)
    await field.selectOption(value)
    assert.ok((await response).ok())
  }
  const waitChoice = async (value) => {
    await choice.waitFor()
    await page.waitForFunction(
      (value) => document.querySelector('[aria-label="默认推理引擎"]')?.value === value,
      value
    )
    assert.equal(await choice.count(), 1)
  }
  const openModels = async () => {
    await page.locator('button[title="模型库"]').click()
    await button('推理引擎').click()
  }
  const runtime = () => page.locator('button.connection').click()
  const dimensions = async () => {
    const overflow = await page.locator('.overview').evaluate((el) => el.scrollWidth - el.clientWidth)
    assert.ok(overflow < 3, 'engine overflow ' + overflow)
  }
  await page.route(state.base + '/api/settings/llama-cpp-path', async (route) => {
    const response = await route.fetch()
    if (response.ok() && route.request().method() === 'PUT') {
      await page.evaluate(
        async (path) => {
          window.fixtureState.config.llamaDir = path
        },
        (await response.json()).path
      )
    }
    await route.fulfill({ response })
  })
  await page.evaluate(async (dir) => {
    window.fixtureState = structuredClone(await window.go.main.App.State())
    window.go.main.App.State = async () => structuredClone(window.fixtureState)
    window.go.main.App.Pick = async () => dir
    window.runtime = {
      ClipboardSetText: async (text) => {
        window.clip = text
        return true
      },
    }
    window.calls = []
  }, fixture)
  await openModels()
  await waitChoice('auto')
  await page.getByRole('heading', { name: '更多推理引擎' }).waitFor()
  await button('查看其他平台的引擎').click()
  await page.getByText('SGLang', { exact: true }).first().waitFor()
  await page.getByText('FastFlowLM · AMD NPU', { exact: true }).first().waitFor()
  await button('隐藏其他平台').click()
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
  for (const url of ['llama/update', 'inference/load', 'hub/download']) assert.ok(!requests.has('/api/' + url))
  await page.locator('button[title="设置"]').click()
  await button('推理与资源').click()
  await page.waitForFunction(
    (p) => document.querySelector('input[placeholder="/绝对路径/venv/bin/python"]')?.value === p,
    path.join(fixture, 'python')
  )
  assert.equal(await page.getByLabel('独立 Splash CLI').inputValue(), path.join(fixture, 'splash'))
  assert.equal(await page.getByLabel(/空闲卸载（秒/).inputValue(), '90')
  await page.getByLabel('独立 Splash CLI').fill('')
  await button('保存本机设置').click()
  await page.getByText(/Splash 已禁用/).waitFor()
  await openModels()
  await page.getByText('已禁用', { exact: true }).waitFor()
  await button('配置路径').click()
  await page.getByLabel('独立 Splash CLI').fill(path.join(fixture, 'splash'))
  await button('保存 Splash 配置').click()
  await page.getByText('不兼容', { exact: true }).waitFor()
  await change(choice, 'mlx-lm', '/settings/default-engine')
  await page.getByLabel('同时保留多个模型').selectOption('fit')
  const memory = page.waitForResponse((r) => r.url().endsWith('/multi-model') && r.request().method() === 'PUT')
  await button('保存策略').click()
  assert.ok((await memory).ok())
  await runtime()
  await waitChoice('mlx-lm')
  await page.waitForFunction(() => document.querySelector('.management form select')?.value === 'fit')
  const port = page.locator('input[list="py-list"]').first()
  await port.fill('21234')
  await button('路径与更新').click()
  await button('选择目录').click()
  assert.equal(await folder.inputValue(), fixture)
  await button('保存路径').click()
  await page.getByText(/指定目录受保护/).waitFor()
  await page
    .getByText(/GGUF · metal b9012/)
    .first()
    .waitFor()
  assert.equal(await port.inputValue(), '21234')
  await change(choice, 'splash', '/settings/default-engine')
  await page.emulateMedia({ colorScheme: 'dark' })
  await page.setViewportSize({ width: 730, height: 900 })
  await page.locator('.management').evaluate((el) => el.scrollIntoView())
  await dimensions()
  await shot('runtime-path-dark')
  await button('收起管理').click()
  await page.locator('.management').evaluate((el) => el.scrollIntoView())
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
  await page.route(state.base + '/api/llama/update', (r) => {
    installing = true
    return r.fulfill({ json: { started: true, job: { state: 'running', message: 'fixture installing' } } })
  })
  await page.route(state.base + '/api/llama/update-status**', (r) =>
    r.fulfill({
      json: {
        supported: true,
        installed_tag: installing ? 'b9999' : '',
        directory: fixture,
        source: 'private',
        job: { state: 'complete', message: 'fixture installed' },
      },
    })
  )
  await button('安装独立引擎').click()
  await page.getByText('fixture installing').waitFor()
  await page.getByText('fixture installed').waitFor()
  // All release endpoints below are fixtures. No binary is installed.
  const backendURL = state.base + '/api/llama/backend**'
  let chosen
  await page.route(backendURL, (route) => {
    if (route.request().method() === 'POST') {
      chosen = route.request().postDataJSON()
      return route.fulfill({
        json: {
          started: true,
          job: { id: 'fixture-id', state: 'running', bytes_done: 1000, bytes_total: 5000, progress: 0.2 },
        },
      })
    }
    return route.fulfill({
      json: {
        channel: 'ggml-org',
        version: 'b12345',
        backend_request: 'auto',
        backend: 'metal',
        selection_applied: false,
        supported: true,
        options: [
          {
            backend: 'vulkan',
            download_size_bytes: 1000,
            files: ['fixture.zip'],
            available: true,
            applies_to_host: true,
          },
        ],
      },
    })
  })
  await button('检查后端与更新').click()
  await page.locator('select[aria-label="llama.cpp 后端"] option[value=vulkan]').waitFor({ state: 'attached' })
  await button('切换后端').click()
  await button('取消引擎下载').waitFor()
  assert.deepEqual(chosen, {
    backend: 'vulkan',
    version: 'b12345',
    confirmed: true,
  })
  let cancelled = false
  await page.route(state.base + '/api/llama/update/cancel', (route) => {
    assert.equal(route.request().postDataJSON().id, 'fixture-id')
    cancelled = true
    return route.fulfill({ json: { cancelled: true } })
  })
  await button('取消引擎下载').click()
  await button('取消引擎下载').waitFor({ state: 'hidden' })
  assert.ok(cancelled)
  await page.unroute(backendURL)
  await button('收起管理').click()
  await page.locator('.management').evaluate((el) => el.scrollIntoView())
  await shot('runtime-light')
  await openModels()
  await waitChoice('llama.cpp')
  await page.getByText(/b9999/).first().waitFor()
  await change(choice, 'mlx-lm', '/settings/default-engine')
  await page.reload()
  await openModels()
  await waitChoice('mlx-lm')
  await button('本地模型').click()
  const hardware = state.base + '/api/train/parallel/capabilities'
  await page.route(hardware, (route) =>
    route.fulfill({
      json: {
        gpus: [
          { index: 0, name: 'fixtureA', total_gb: 8 },
          { index: 1, name: 'fixtureB', total_gb: 16 },
        ],
      },
    })
  )
  await page
    .locator('.entry')
    .filter({ hasText: /Demo/ })
    .filter({ hasNotText: /Demo-Text/ })
    .first()
    .locator('button.title')
    .click()
  await button('加载设置').click()
  const launcher = page.getByRole('dialog').last()
  await launcher.getByLabel('推理引擎').selectOption('llama.cpp')
  await launcher.getByText('设备、内存与缓存', { exact: true }).click()
  await launcher.getByText('选择 GPU 和调整顺序', { exact: true }).click()
  await launcher.getByLabel(/fixtureA/).check()
  await launcher.getByLabel(/fixtureB/).check()
  const weight = launcher.getByLabel('设备分配权重 1')
  await weight.fill('3')
  await weight.blur()
  await launcher.getByText('75.0%', { exact: true }).waitFor()
  await launcher.getByLabel('上移设备 1').click()
  assert.equal(await launcher.getByLabel('GPU 编号', { exact: true }).inputValue(), '1, 0')
  assert.equal(await launcher.getByLabel('GPU 分配比例', { exact: true }).inputValue(), '3, 1')
  await launcher.getByRole('button', { name: '重置分配比例' }).click()
  assert.equal(await launcher.getByLabel('GPU 分配比例', { exact: true }).inputValue(), '')
  await page.keyboard.press('Escape')
  await launcher.getByLabel('推理引擎').waitFor({ state: 'hidden' })
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').last().waitFor({ state: 'hidden' })
  await page.unroute(hardware)
  const row = page.locator('.entry').filter({ hasText: 'Demo-Text' })
  await row.locator('button.title').click()
  await button('加载设置').click()
  const dialog = page.getByRole('dialog').last()
  const picker = dialog.getByLabel('推理引擎')
  await picker.waitFor()
  assert.equal(await picker.inputValue(), 'auto')
  await dialog.getByText('Apple Silicon · MLX', { exact: true }).click()
  const capability = page.waitForResponse((r) => r.url().endsWith('/api/inference/mlx-features'))
  await dialog.getByRole('button', { name: '检查 MLX 加速条件' }).click()
  const report = await (await capability).json()
  assert.equal(report.mlx_int8_prefill.available, true)
  assert.equal(report.mlx_expert_offload.available, false)
  await dialog.getByText('INT8 · 可用').waitFor()
  await dialog.getByLabel('提示预填充').selectOption('int8')
  await dialog.getByLabel('保留模型声明的精度').check()
  await dialog.getByLabel('MoE 按需读取比例').fill('off')
  await dialog.getByLabel(/上下文长度/).fill('512')
  await dialog.getByLabel('空闲卸载（秒，0 为关闭）', { exact: true }).fill('54')
  const portable = dialog.locator('details.transfer')
  await portable.locator('summary').click()
  await portable.getByText('生成设置链接', { exact: true }).click()
  const link = await portable.getByLabel('运行设置链接').inputValue()
  assert.ok(link.startsWith('bqtrain://model-settings/v1#'))
  assert.ok(!JSON.stringify(JSON.parse(Buffer.from(link.split('#')[1], 'base64url'))).includes('Demo-Text'))
  await dialog.getByLabel(/上下文长度/).fill('1024')
  await portable.getByLabel('待导入的模型设置').fill(link)
  await portable.getByText('预览导入设置', { exact: true }).click()
  await portable.getByText('应用到当前表单', { exact: true }).waitFor()
  assert.equal(await dialog.getByLabel(/上下文长度/).inputValue(), '1024')
  await portable.getByText('应用到当前表单', { exact: true }).click()
  assert.equal(await dialog.getByLabel(/上下文长度/).inputValue(), '512')
  assert.equal(await dialog.getByLabel('空闲卸载（秒，0 为关闭）', { exact: true }).inputValue(), '54')
  assert.equal(await dialog.getByLabel('保留模型声明的精度').isChecked(), true)
  assert.equal(await dialog.getByLabel('提示预填充').inputValue(), 'int8')
  assert.equal(await dialog.getByLabel('MoE 按需读取比例').inputValue(), 'off')
  await button('另存设置').click()
  await dialog.getByLabel('运行设置名称').fill('临时试验')
  await dialog.getByLabel('始终使用此设置').check()
  await dialog.getByRole('button', { name: '保存设置', exact: true }).click()
  await button('取消固定').waitFor()
  await dialog.getByTitle('重命名此设置 (F2)').click()
  await dialog.getByLabel('运行设置名称').fill('开发试验')
  await button('确认重命名').click()
  await dialog.getByRole('option', { name: /开发试验/ }).waitFor({ state: 'attached' })
  await dialog.getByTitle('删除此设置 (Del)').click()
  await dialog.getByRole('option', { name: /开发试验/ }).waitFor({ state: 'detached' })
  await dialog.getByLabel(/上下文长度/).fill('512')
  // Deleting the pinned profile resets its form to the model defaults.
  await dialog.getByLabel('提示预填充').selectOption('int8')
  await dialog.getByLabel('保留模型声明的精度').check()
  await dialog.getByLabel('MoE 按需读取比例').fill('off')
  const saved = page.waitForRequest((r) => r.url().endsWith('/overrides') && r.method() === 'PUT')
  await button('保存偏好').click()
  const flags = (await saved).postDataJSON()
  assert.equal(flags.engine, 'auto')
  assert.equal(flags.mlx_preserve_dtype, true)
  assert.equal(flags.mlx_expert_offload, 'off')
  assert.equal(flags.mlx_int8_prefill, true)
  await page.getByText('已保存此模型的启动偏好。').waitFor()
  await shot('follow-global')
  for (const value of ['splash', 'auto']) {
    await picker.selectOption(value)
    const put = page.waitForRequest((r) => r.url().endsWith('/overrides') && r.method() === 'PUT')
    await button('保存偏好').click()
    assert.equal((await put).postDataJSON().engine, value)
    await page.waitForFunction(() => !document.querySelector('dialog[open] fieldset:disabled'))
  }
  const load = page.waitForResponse((r) => r.url().endsWith('/inference/load'))
  await dialog.getByRole('button', { name: '加载', exact: true }).click()
  assert.equal((await (await load).json()).engine, 'mlx-lm')
  await page.locator('.running').filter({ hasText: 'Demo-Text' }).getByText('对话').click()
  const unload = page.locator('button[title="卸载模型"]')
  const quick = page.locator('button[title="立即加载模型"]')
  await unload.click()
  const quickLoad = page.waitForResponse((r) => r.url().endsWith('/inference/load'))
  await quick.click()
  assert.equal((await (await quickLoad).json()).engine, 'mlx-lm')
  await page.getByLabel('消息内容', { exact: true }).fill('history fixture')
  await page.getByLabel('发送', { exact: true }).click()
  await page.getByText('fixture reply', { exact: true }).first().waitFor()
  await unload.click()
  await quick.waitFor()
  const retry = page.waitForResponse((r) => r.url().endsWith('/inference/load'))
  await page.getByLabel('重新生成', { exact: true }).last().click()
  assert.equal((await (await retry).json()).engine, 'mlx-lm')
  await unload.waitFor()
  await unload.click()
  await quick.waitFor()
  await runtime()
  await waitChoice('mlx-lm')
  assert.deepEqual(errors, [])
  console.log('Native engine settings, install, paths, Python draft, defaults and model loads passed')
}
