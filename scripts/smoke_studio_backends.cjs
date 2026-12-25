const assert = require('node:assert/strict')

// The isolated Go gateway owns the catalog, saved preferences, routing and
// offline refusals. Only the desktop bridge and Studio responses are faked.
module.exports = async function verifyStudioBackends(page, state, errors) {
  page.setDefaultTimeout(5500)
  const url = path => state.base + '/api/' + path
  const catalog = await (await page.request.get(url('inference/models'))).json()
  const model = catalog.data.find(item => item.id.endsWith('/Demo-Checkpoint')).id
  const preference = async engine => {
    const response = await page.request.put(url('settings/openai-auto-switch/overrides'), {
      data: { model_id: model, engine },
    })
    assert.ok(response.ok(), await response.text())
  }
  const calls = () => page.evaluate(() => window.calls)
  const start = ['启动 Studio？', 'start']
  const loads = []
  await page.route(url('train/**'), route => route.fulfill({ json: { phase: 'idle' } }))
  await page.route(url('inference/load'), async route => {
    const body = route.request().postDataJSON()
    const running = await page.evaluate(() => !!window.studio.pid)
    loads.push([body.expected_engine, body.use_saved_settings, running])
    if (!running) return route.continue()
    return route.fulfill({ json: { status: 'loaded' } })
  })
  await page.route(url('inference/chat-runs'), route => route.fulfill({
    json: { _deferred_error: { status_code: 400, detail: 'legacy streaming path' } },
  }))
  let replies = 0
  await page.route(url('inference/chat/completions'), route => route.fulfill({
    contentType: 'text/event-stream',
    body: 'data: {"choices":[{"delta":{"content":"answer-' + (++replies) + '"},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n',
  }))
  const choose = page.locator('button.choose')
  const draft = page.getByLabel('消息内容', { exact: true })
  const quick = page.locator('button[title="立即加载模型"]')
  async function cold(compatibility) {
    await page.reload()
    await choose.waitFor()
    loads.length = 0
    await page.evaluate(async compatibility => {
      const app = window.go.main.App
      window.studio = await app.State()
      window.studio.config.studioInference = compatibility
      app.State = async () => structuredClone(window.studio)
      window.calls = []
      app.Confirm = async (_, title) => { window.calls.push(title); return true }
      app.StartStudio = async () => {
        window.calls.push('start')
        if (window.pause) await new Promise(resolve => { window.finish = resolve })
        window.studio.pid = 42
        window.studio.managedLogin = true
      }
    }, compatibility)
  }
  async function manual(id) {
    await choose.click()
    await page.getByText('手动指定', { exact: true }).click()
    await page.getByPlaceholder('组织/仓库名 或 /path/to/model.gguf').fill(id)
    await page.getByText('选择此模型', { exact: true }).click()
  }

  await preference('transformers')
  await cold(true)
  await choose.click()
  await page.locator('button.model[title$="/Demo-Checkpoint"]').click()
  await draft.fill('studio preferences')
  await page.getByLabel('发送', { exact: true }).click()
  await page.getByText('answer-1', { exact: true }).waitFor()
  assert.deepEqual(await calls(), start)
  assert.deepEqual(loads, [['transformers', true, true]])
  assert.equal(await draft.inputValue(), '')

  // Reopen a persisted conversation after Studio has stopped and the
  // preference has changed. Never infer the engine from the historical turn.
  await preference('vllm')
  await cold(false)
  await page.getByLabel('历史对话', { exact: true }).click()
  await page.locator('button.conversation[title="studio preferences"]').click()
  await page.getByLabel('重新生成', { exact: true }).last().click()
  await page.getByText('answer-2', { exact: true }).waitFor()
  assert.deepEqual(await calls(), start)
  assert.deepEqual(loads, [['vllm', true, true]])

  await preference('sglang')
  await cold(true)
  await manual(model)
  await quick.click()
  await page.getByText('已加载 Demo-Checkpoint', { exact: true }).waitFor()
  assert.deepEqual(await calls(), start)
  assert.deepEqual(loads, [['sglang', true, false], ['sglang', true, true]])
  assert.deepEqual(errors.splice(0), ['503 /api/inference/load'])
  console.log('Confirmed transformers send in compatibility mode, vllm history retry and sglang manual 503 recovery')

  // The generic 503 for a missing path does not authorize a launch.
  await cold(false)
  await manual(model + '-missing')
  await quick.click()
  await page.getByText(/HTTP 503/).waitFor()
  assert.deepEqual(await calls(), [])
  assert.deepEqual(loads, [['studio', true, false]])
  assert.deepEqual(errors.splice(0), ['503 /api/inference/load'])

  // Cancel before the confirmation returns. A late approval must not
  // launch Studio or consume the draft.
  await cold(true)
  await choose.click()
  await page.locator('button.model[title$="/Demo-Checkpoint"]').click()
  await page.evaluate(() => {
    window.go.main.App.Confirm = (_, title) => new Promise(resolve => {
      window.calls.push(title)
      window.approve = () => resolve(true)
    })
  })
  await draft.fill('not approved')
  await page.getByLabel('发送', { exact: true }).click()
  await page.waitForFunction(() => !!window.approve)
  await page.locator('.load.row button').click()
  await page.evaluate(() => window.approve())
  await quick.waitFor()
  assert.equal(await draft.inputValue(), 'not approved')
  assert.deepEqual(await calls(), ['启动 Studio？'])
  assert.deepEqual(loads, [])

  for (const leave of [false, true]) {
    await cold(true)
    await manual(model)
    await draft.fill('keep this draft')
    await page.evaluate(() => { window.pause = true })
    await page.getByLabel('发送', { exact: true }).click()
    await page.waitForFunction(() => !!window.finish)
    if (leave) await page.locator('button[title="模型库"]').click()
    else await page.locator('.load.row button').click()
    await page.evaluate(() => window.finish())
    await page.waitForFunction(() => window.studio.pid === 42)
    if (leave) await page.locator('button[title="对话"]').click()
    await quick.waitFor()
    assert.equal(await draft.inputValue(), 'keep this draft')
    assert.deepEqual(await calls(), start)
    assert.deepEqual(loads, [['sglang', true, false]])
    assert.deepEqual(errors.splice(0), ['503 /api/inference/load'])
  }
  assert.equal(replies, 2)
  console.log('Generic 503, cancellation and navigation during Studio start preserved draft without retry')

  // Even a misleading refusal must never start Studio for native choices.
  await cold(false)
  await page.route(url('inference/splash-preview'), route => route.fulfill({ json: { draft_path: 'fixture' } }))
  await page.route(url('inference/load'), route => {
    loads.push(route.request().postDataJSON().expected_engine)
    return route.fulfill({ status: 503, json: { code: 'model_requires_studio', detail: 'fixture refusal' } })
  })
  for (const engine of ['llama_cpp', 'llama-server', 'mlx', 'splash']) {
    await preference(engine)
    await manual(model)
    const response = page.waitForResponse(r => r.url() === url('inference/load'))
    await quick.click()
    await response
    await quick.waitFor()
    assert.deepEqual(await calls(), [])
    assert.deepEqual(errors.splice(0), ['503 /api/inference/load'])
  }
  assert.deepEqual(loads, ['llama.cpp', 'llama.cpp', 'mlx-lm', 'splash'])
  console.log('No Studio prompt for llama.cpp and MLX aliases or Splash')
}
