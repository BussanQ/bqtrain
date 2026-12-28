const assert = require('node:assert/strict')
module.exports = async function (page, state, requests, errors) {
  const pane = page.locator('.pane')
  const wizardButton = (name) => pane.getByRole('button', { name, exact: true }).first()
  await page.locator('nav .nav-btn[title="训练"]').click()
  const catalog = '**/api/train/catalog'
  const queries = []
  await page.route(catalog, (route) => {
    const body = route.request().postDataJSON()
    queries.push(body)
    const id = body.kind === 'models' ? 'sample/base' : 'sample/data'
    return route.fulfill({
      json: {
        rows: [{ id, memory: body.kind === 'models' ? { lora: 4, qlora: 1, full: 32, cpu: 8 } : null }],
        token_rejected: body.kind === 'datasets',
      },
    })
  })
  const query = page.getByLabel('搜索训练仓库')
  await pane.getByText('在线搜索基础模型', { exact: true }).click()
  await query.fill(state.home + '/synthetic-model')
  await wizardButton('搜索仓库').click()
  await pane.getByText(/请只输入 Hub 名称/).waitFor()
  assert.equal(queries.length, 0)
  await query.fill('https://huggingface.co/sample/base')
  await wizardButton('核对完整标识').click()
  await pane.getByText('sample/base', { exact: true }).first().click()
  assert.equal(queries[0].query, 'sample/base')
  assert.equal(await page.getByLabel('基础模型', { exact: true }).inputValue(), 'sample/base')
  await pane
    .getByText(/启动时按需下载/)
    .first()
    .waitFor()
  await pane
    .getByText(/QLoRA ≈ 1 GiB/)
    .first()
    .waitFor()
  const accessRoute = '**/api/train/verify-sources'
  const accessChecks = []
  await page.route(accessRoute, (route) => {
    accessChecks.push(route.request().postDataJSON())
    return route.fulfill({
      json: { model: { id: 'sample/base', revision: '1234567890abcdef', restricted: false } },
    })
  })
  await wizardButton('检查在线仓库访问权限').click()
  await page.getByTitle('1234567890abcdef').waitFor()
  assert.equal(accessChecks[0].model, 'sample/base')
  await page.route('**/api/models/config/short*', (route) =>
    route.fulfill({
      json: { repo_id: 'sample/short', model_type: 'fixture', config: { training: { batch_size: 1 } } },
    })
  )
  const model = page.getByLabel('基础模型', { exact: true })
  await model.fill('short')
  await page.getByTitle('1234567890abcdef').waitFor({ state: 'hidden' })
  await page.unroute(accessRoute)
  await wizardButton('读取推荐配置').click()
  await page.waitForFunction(
    () => document.querySelector('input[aria-label="基础模型"]')?.value === 'sample/short'
  )
  await page.getByPlaceholder('组织名/模型名，或选择本地模型').fill(state.home + '/synthetic-model')
  await wizardButton('下一步').click()
  await pane.getByText('在线搜索训练数据集', { exact: true }).click()
  await query.fill('demo dataset')
  await wizardButton('搜索仓库').click()
  await pane.getByText(/令牌未获接受/).waitFor()
  await pane.getByText('sample/data', { exact: true }).first().click()
  assert.equal(queries[1].kind, 'datasets')
  assert.equal(await page.getByLabel('数据集标识', { exact: true }).inputValue(), 'sample/data')
  await page.unroute(catalog)
  await page.route('**/api/hub/datasets/hub-options', (route) =>
    route.fulfill({
      json: {
        repo_id: 'sample/data',
        splits: [{ dataset: 'sample/data', config: 'demo', split: 'fit', total_rows: 100 }],
      },
    })
  )
  await page.getByLabel('数据集标识', { exact: true }).fill('data')
  await wizardButton('读取分片').click()
  await page.waitForFunction(
    () => document.querySelector('input[aria-label="数据集标识"]')?.value === 'sample/data'
  )
  assert.equal(await page.getByPlaceholder('train', { exact: true }).inputValue(), 'fit')
  await wizardButton('本地数据').click()
  const dataset = (name, rows) => ({
    name,
    mimeType: 'application/x-ndjson',
    buffer: Buffer.from('{"text":"dataset fixture"}\n'.repeat(rows)),
  })
  const training = pane.locator('.paths').first()
  await training.locator('summary').click()
  await training.getByLabel('CSV 分隔符').selectOption(';')
  await training
    .locator('input[type=file]')
    .setInputFiles([
      dataset('one.jsonl', 300),
      {
        name: 'two.csv',
        mimeType: 'text/csv',
        buffer: Buffer.from('text;category\n' + 'more;sample\n'.repeat(100)),
      },
    ])
  await training.getByTitle('从本次训练移除').nth(1).waitFor()
  await pane.getByLabel(/验证间隔（总步数比例）/).fill('0.1')
  const validation = pane.locator('.paths').nth(1)
  await validation.locator('summary').click()
  assert.equal(await validation.getByLabel('CSV 分隔符').inputValue(), ',')
  await validation.getByLabel('按 Pandas 列式 JSON 读取').check()
  const event = await page.evaluateHandle(() => {
    const data = new DataTransfer()
    data.items.add(
      new File([JSON.stringify({ text: { a: 'a', b: 'b' } })], 'eval.json', { type: 'application/json' })
    )
    return data
  })
  await validation.dispatchEvent('drop', { dataTransfer: event })
  await validation.locator('.file').filter({ hasText: 'eval.jsonl' }).waitFor()
  assert.equal(await training.locator('.file').count(), 2)
  assert.ok(!(await training.getByLabel('按 Pandas 列式 JSON 读取').isChecked()))
  const paths = await pane.locator('.paths .file .ft-rest').allTextContents()
  assert.equal(paths.length, 3)
  assert.ok(paths[1].endsWith('two.csv') && paths[2].endsWith('eval.jsonl'))
  const parsed = await page.evaluate(
    async ({ base, path }) => {
      const r = await fetch(base + '/api/hub/datasets/check-format', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ dataset_name: path }),
      })
      return r.json()
    },
    { base: state.base, path: paths[1] }
  )
  assert.deepEqual(parsed.columns, ['text', 'category'])
  await wizardButton('下一步').click()
  const guide = page.locator('.step-guide')
  await guide.getByText(/训练样本 400 行/).waitFor()
  const number = (k) => page.locator('input[name="' + k + '"]')
  await number('batch_size').fill('1')
  await number('gradient_accumulation_steps').fill('2')
  await guide.getByText(/每轮约 200 步/).waitFor()
  await guide.getByRole('button', { name: /采用建议步数 200/ }).click()
  assert.equal(await number('max_steps').inputValue(), '200')
  await wizardButton('按轮次').click()
  await number('num_epochs').fill('3')
  await guide.getByText(/预计总步数 600/).waitFor()
  await page.reload()
  let phase = 'loading_model'
  const live = '**/api/train/status'
  const progress = '**/api/train/progress?*'
  const detail = '**/api/train/runs/curve?summary_only=1'
  const stored = { id: 'curve', job_id: 'curve', model_name: 'demo', output_dir: '/fixture/fine-tune' }
  await page.route(live, (route) =>
    route.fulfill({
      json: {
        ...stored,
        is_training_running: phase !== 'completed',
        phase,
        message: 'Fixture',
        warnings: [],
        details: {
          step: phase === 'training' ? 75 : phase === 'completed' ? 150 : 0,
          total_steps: 150,
          output_dir: stored.output_dir,
          transfer:
            phase === 'loading_model'
              ? { bytes_done: 2048, bytes_total: 8192, bytes_per_second: 1024, eta_seconds: 6 }
              : undefined,
          steps_per_second: phase === 'training' ? 2.5 : undefined,
        },
      },
    })
  )
  const offload = '**/api/train/offload'
  await page.route(offload, (route) =>
    route.fulfill({
      json: {
        active: true,
        job_id: 'curve',
        optimizer: true,
        layers: 3,
        ranks: [0, 1].map((rank) => ({
          rank,
          step: 75,
          groups: [
            {
              total_layers: 9,
              prefetch_depth: 2,
              current: 1,
              pool_bytes: 2048,
              pinned_bytes: 1024,
              positions: [
                { index: 1, device: rank ? 3 : 0, state: 'copying' },
                { index: 5, device: 1, state: 'host' },
              ],
              window: { copy_ms: 12, copies: 4, compute_ms: 30, layers: 6, stall_ms: 10, copy_bytes: 1024 },
            },
          ],
        })),
      },
    })
  )
  await page.route(progress, (route) => route.fulfill({ contentType: 'text/event-stream', body: ': data\n\n' }))
  await page.route(detail, async (route) => {
    const res = await route.fetch()
    const body = await res.json()
    assert.equal(body.run.id, 'curve')
    assert.ok(!body.metrics && body.config)
    await route.fulfill({
      json: { ...body, run: { ...body.run, ...stored, artifacts_available: phase === 'completed' } },
    })
  })
  await page.locator('nav .nav-btn[title="训练"]').click()
  await pane.getByText(/当前文件.*预计剩余/).waitFor()
  await pane.getByText('本次训练配置', { exact: true }).click()
  await pane.locator('dd').filter({ hasText: 'demo' }).first().waitFor()
  phase = 'training'
  await pane.getByText('已完成一半以上的训练步数。').waitFor()
  await pane.getByText(/2.5 步\/秒/).waitFor()
  const report = pane.locator('.offload')
  await report.getByText('25%', { exact: true }).waitFor()
  await report.getByText('3 ms', { exact: true }).waitFor()
  await report.getByText('5 ms', { exact: true }).waitFor()
  await report.getByLabel('卸载进程与层组').selectOption('1-0')
  await report.getByText(/复制中 · GPU 3/).waitFor()
  await report.getByLabel('查看卸载层').press('ArrowRight')
  await report.getByText(/系统内存 · GPU 1/).waitFor()
  phase = 'completed'
  await wizardButton('对比基座').waitFor()
  await report.waitFor({ state: 'hidden' })
  await page.unroute(offload)
  await wizardButton('试用模型').waitFor()
  for (const pattern of [live, progress, detail]) await page.unroute(pattern)
  await page.reload()
  const open = async () => {
    await page.locator('nav .nav-btn[title="训练"]').click()
    await page.locator('.pane').getByRole('button', { name: '训练记录', exact: true }).first().click()
    const run = page.locator('.pane button').filter({ hasText: 'Metric fixture' }).first()
    await run.click()
    const panel = page.locator('.pane .trend')
    await panel.locator('canvas').waitFor()
    await panel.locator('summary').click()
    return panel
  }
  const panel = await open()
  const btn = (name) => panel.getByRole('button', { name, exact: true })
  await btn('100').click()
  await panel.getByLabel('显示平滑损失').check()
  await panel.getByLabel('显示平均线').check()
  await panel.getByLabel('损失轴', { exact: true }).selectOption({ index: 1 })
  await panel.getByLabel('损失轴 · 异常值').selectOption({ index: 2 })
  await panel.getByText(/对数轴跳过 1 个点/).waitFor()
  assert.equal(await panel.locator('.legend .ema').count(), 2)
  assert.equal(await panel.locator('.legend .mean').count(), 2)
  await page.evaluate(
    () =>
      (window.go.main.App.SaveText = async (name, data) => {
        window.csv = data
        return true
      })
  )
  await panel.getByTitle('导出原始指标 CSV').click()
  const csv = await page.evaluate(() => window.csv)
  assert.equal(csv.split('\r\n').length, 151)
  assert.match(csv, /\n100,100000,/)
  const saved = page.waitForResponse(
    (r) => r.url() === state.base + '/api/settings/training-charts' && r.request().method() === 'PUT' && r.ok()
  )
  await btn('保存图表设置').click()
  assert.equal((await (await saved).json()).loss.clip, 95)
  await btn('偏好奖励').click()
  await panel.locator('.legend').getByText('拒绝奖励', { exact: true }).waitFor()
  await page.reload()
  const reopened = await open()
  await reopened.getByText(/对数轴跳过 1 个点/).waitFor()
  assert.equal(await reopened.getByLabel('最近步数').inputValue(), '100')
  assert.equal(await reopened.getByLabel('显示平滑损失').isChecked(), true)
  await reopened.getByRole('button', { name: '恢复默认值', exact: true }).click()
  assert.equal(await reopened.locator('.legend .ema').count(), 0)
  await page.evaluate(() => {
    window.go.main.App.RequestNotices = async () => true
  })
  await page.locator('button[title="设置"]').first().click()
  await page.getByLabel('窗口在后台时通知我训练已完成或失败').check()
  await page.waitForFunction(
    () => JSON.parse(localStorage.getItem('workspace-display') || '{}').trainingNotifications === true
  )
  let send
  const gate = new Promise((resolve) => {
    send = resolve
  })
  await page.route('**/api/scheduled-tasks/runs?training_cursor=*', async (route) => {
    const response = await route.fetch()
    const current = await response.json()
    const after = new URL(route.request().url()).searchParams.get('training_cursor')
    if (after === 'latest')
      return route.fulfill({ response, json: { ...current, trainingCursor: 0, moreTraining: true } })
    await gate
    return route.fulfill({
      response,
      json: {
        ...current,
        trainingCursor: 1,
        training: after === '0' ? [{ job: 'curve', media: 0, status: 'completed', finishedAt: Date.now() }] : [],
      },
    })
  })
  await page.reload()
  await page.locator('.activity').waitFor()
  await page.evaluate(() => {
    window.fixtureNotices = []
    window.go.main.App.NotifyActivity = async (...args) => {
      window.fixtureNotices.push(args)
    }
    Object.defineProperty(document, 'hasFocus', { value: () => false })
  })
  send()
  await page.waitForFunction(() => window.fixtureNotices.length !== 0)
  assert.deepEqual(await page.evaluate(() => window.fixtureNotices), [['completed', 'zh-CN']])
  await page.locator('.activity button[title="任务通知"]').click()
  await page.locator('.activity .entries button').filter({ hasText: '模型训练' }).click()
  await page.locator('.pane .trend canvas').waitFor()
  assert.deepEqual(errors, [])
  console.log(
    'Synthetic training history, sparse evaluation, smoothing, clipping, logarithmic scale, rewards, CSV and persisted view verified'
  )
}
