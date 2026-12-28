const assert = require('node:assert/strict')
module.exports = async function (page, state, requests, errors) {
  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true }).first()
  const dialog = page.getByRole('dialog')
  const step = (title) => button(title, dialog).click()
  page.setDefaultTimeout(7000)
  await button('首次设置', page.locator('.hero')).click()
  await dialog.getByLabel('显示名称', { exact: true }).fill('Example')
  await step('moon')
  await step('保存并继续')
  await step('深色')
  await step('海蓝')
  await step('保存并继续')
  await dialog.getByText('当前设备', { exact: true }).waitFor()
  await step('继续')
  await step('浏览工作台导览')
  const guide = page.locator('dialog.tour-dialog')
  await guide.locator('h2').filter({ hasText: '先选择模型' }).waitFor()
  await page.keyboard.press('ArrowRight')
  await guide.locator('h2').filter({ hasText: '进行一次对话' }).waitFor()
  await page.keyboard.press('ArrowLeft')
  await button('跳过导览', guide).click()
  await page.reload()
  await page.locator('.hero h1').filter({ hasText: 'Example' }).waitFor()
  assert.equal(await page.locator('.hero').getByText('首次设置').count(), 0)
  const saved = await page.evaluate(async (base) => {
    const state = await (await fetch(base + '/api/settings/appearance')).json()
    const profile = await (await fetch(base + '/api/settings/profile')).json()
    return [state.settings.theme, state.settings.accent, profile.picture]
  }, state.base)
  assert.deepEqual(saved, ['dark', 'ocean', 'moon'])
  await page.locator('button[title="设置"]').first().click()
  await button('关于与帮助', page.locator('nav.options')).click()
  const panel = page.locator('.about-workspace')
  await panel.getByText('0.4.0', { exact: true }).first().waitFor()
  const updates = panel.locator('.application-updates')
  const info = {
    desktop: true,
    version: '0.4.0',
    switchable: true,
    running: false,
    preferences: { interval: 'off', ignored: '', later: 0 },
  }
  await page.route('**/api/access/application', async (route) => {
    const req = route.request()
    if (req.method() === 'POST') {
      const body = req.postDataJSON()
      if (body.action === 'preferences') info.preferences.interval = body.interval
      if (body.action === 'skip') info.preferences.ignored = body.tag
      if (body.action === 'undo') info.preferences.ignored = ''
      if (body.action === 'check') {
        info.release = { tag: 'v1.0.0', newer: true, notes: 'Test notes' }
        info.package = { name: 'BQTrain-macOS-arm64.zip', tag: 'v1.0.0', size: 10000, sha256: '0'.repeat(64) }
      }
      if (body.action === 'install') {
        assert.equal(body.sha256, info.package.sha256)
        assert.equal(body.confirmed, true)
        assert.equal(body.tag, 'v1.0.0')
        if (info.phase === 'cancelled') {
          info.phase = 'ready'
          info.ready = { directory: '/fixture/updates', executable: '/fixture/updates/BQTrain', tag: body.tag }
        } else {
          info.phase = 'downloading'
          info.running = true
          info.total = 10000
          info.done = 3500
        }
      }
      if (body.action === 'cancel') {
        info.phase = 'cancelled'
        info.running = false
      }
    }
    return route.fulfill({ json: info })
  })
  await page.evaluate(() => {
    window.go.main.App.StartApplicationUpdate = async (tag) => {
      window.appliedTag = tag
    }
    window.go.main.App.OpenApplicationUpdate = async (tag) => {
      window.openedTag = tag
    }
  })
  await updates.getByLabel('定期检查应用更新').selectOption('weekly')
  await button('检查 BQTrain 更新', updates).click()
  await updates.getByText('发行说明', { exact: true }).click()
  await updates.getByText('Test notes').waitFor()
  assert.equal(info.preferences.interval, 'weekly')
  await page.locator('[title="BQTrain 有新版本"]').waitFor()
  await button('跳过此版本', updates).click()
  await page.locator('[title="BQTrain 有新版本"]').waitFor({ state: 'hidden' })
  await button('恢复此版本提醒', updates).click()
  await button('下载并安装新版', updates).click()
  assert.equal(await updates.locator('progress').getAttribute('value'), '3500')
  await button('取消应用更新', updates).click()
  await button('下载并安装新版', updates).click()
  await button('打开新版目录', updates).click()
  await button('退出并启动新版', updates).click()
  assert.deepEqual(await page.evaluate(() => [window.openedTag, window.appliedTag]), ['v1.0.0', 'v1.0.0'])
  await page.unroute('**/api/access/application')
  await button('离线使用指南', panel).click()
  await dialog.locator('article').getByText('训练和恢复', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await button('重新进行首次设置', panel).click()
  await dialog.getByLabel('显示名称', { exact: true }).waitFor()
  assert.equal(await dialog.getByLabel('显示名称', { exact: true }).inputValue(), 'Example')
  await step('跳过设置')
  await page.locator('.hero h1').filter({ hasText: 'Example' }).waitFor()
  await page.evaluate(async () => {
    const app = window.go.main.App
    const state = await app.State()
    state.trainingInstall = {
      existing: true,
      managed: true,
      broken: true,
      backend: 'cpu',
      repair: 'cpu',
      detected: 'cpu',
      free_bytes: 1024 ** 3,
    }
    state.canInstall = true
    app.Stop = async () => {
      window.mockStop = true
    }
    app.Install = async (action, cfg) => {
      window.mockInstall = { action, python: cfg.python, backend: cfg.trainingBackend }
    }
    app.ValidateConfig = async () => {}
  })
  await page.locator('button[title="设置"]').first().click()
  await button('关于与帮助', page.locator('nav.options')).click()
  await button('安装或修复训练环境', panel).click()
  const target = page.locator('.training-install')
  await target.getByText(/工作区可用空间不足/).waitFor()
  await target.getByText(/已配置的解释器缺失/).waitFor()
  await target.getByRole('button', { name: /修复安装.*CPU/ }).click()
  await page.waitForFunction(() => window.mockInstall && window.mockStop)
  assert.deepEqual(await page.evaluate(() => window.mockInstall), { action: 'repair', python: '', backend: 'cpu' })
  assert.deepEqual(errors, [])
  console.log('Profile, theme, first-run replay, keyboard tour and offline documentation verified')
}
