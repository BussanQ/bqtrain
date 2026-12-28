// Exercise the Go-only pages through Vue, in an empty, offline workspace.
const assert = require('node:assert/strict')
module.exports = async function verifyDesktop(page, state, requests, errors) {
  const nav = (title) => page.locator('nav .nav-btn[title="' + title + '"]')
  const pane = page.locator('.pane')
  const button = (name) => pane.getByRole('button', { name, exact: true }).first()
  const wait = (endpoint) =>
    page.waitForResponse(
      (r) => r.request().method() === 'POST' && r.url().startsWith(state.base + '/api/' + endpoint) && r.ok()
    )
  try {
    await page.evaluate(() => {
      const app = window.go.main.App
      const current = {
        port: 0,
        login: false,
        closeToTray: true,
        menuBar: true,
        hideDock: false,
        rendering: 'auto',
      }
      window.desktopFixture = { active: current, saved: current, trayAvailable: true, boundPort: 33222 }
      window.homeChoice = {
        active: '/fixture/first',
        next: '/fixture/first',
        default: '/fixture/first',
        managed: false,
        warning: '',
        loginItem: true,
      }
      app.WorkspaceLocation = async () => window.homeChoice
      app.ChooseWorkspaceLocation = async (reset) => {
        window.homeChoice.next = reset ? window.homeChoice.default : '/fixture/second'
        return { ...window.homeChoice }
      }
      app.DesktopSettings = async () => window.desktopFixture
      app.SaveDesktopSettings = async (value) => {
        window.desktopFixture.saved = { ...value }
        window.desktopFixture.restart = true
        return window.desktopFixture
      }
    })
    await page.locator('button[title="设置"]').first().click()
    const updates = pane.locator('.update-reminders')
    const endpoint = state.base + '/api/settings/engine-reminders'
    const report = {
      audio: 'off',
      llama: 'off',
      llama_updates: { 'llama.cpp': 'b9999' },
      audio_updates: { 'audio.cpp': 'v2' },
      llama_details: { 'llama.cpp': { installed_tag: 'b8888', source: 'ggml-org', notes: 'Test notes' } },
      skipped: {},
      hidden: {},
    }
    let accepted
    await page.route(endpoint, async (route) => {
      const body = route.request().postDataJSON() || {}
      if (body.action === 'skip') report.skipped = body.versions
      if (body.action === 'hide') report.hidden = body.versions
      if (body.action === 'undo') report.skipped = report.hidden = {}
      if (body.action === 'apply') {
        accepted = body
        report.job = { id: 'none', state: 'completed', engine: 'runtime-updates', log: [] }
        report.llama_updates = report.audio_updates = {}
        return route.fulfill({ json: { id: 'none', state: 'running', engine: 'runtime-updates' } })
      }
      return route.fulfill({ json: { ...report, pending: { ...report.llama_updates, ...report.audio_updates } } })
    })
    const updateAction = (name) => updates.getByRole('button', { name, exact: true }).first().click()
    await updateAction('立即检查更新')
    await updates.locator('summary').filter({ hasText: '查看更新内容' }).click()
    await updates.getByText('Test notes').waitFor()
    await updateAction('跳过此版本')
    await updates.getByText('已跳过此版本').waitFor()
    await updateAction('撤销')
    await updateAction('稍后提醒')
    await updates.getByText('本次启动已隐藏').waitFor()
    await updateAction('撤销')
    await updates.getByRole('button', { name: /全部更新.*2/ }).click()
    await updates.getByText('所选更新已完成').waitFor()
    assert.deepEqual(accepted, {
      action: 'apply',
      versions: { 'llama.cpp': 'b9999', 'audio.cpp': 'v2' },
      confirmed: true,
    })
    await page.unroute(endpoint)
    const compute = pane.locator('.compute-startup')
    const hardware = compute.getByLabel('硬件检测', { exact: true })
    const media = compute.getByLabel('图像和视频模型', { exact: true })
    const quant = compute.getByLabel('图像量化预检查', { exact: true })
    await quant.check()
    assert.ok((await hardware.isChecked()) && (await hardware.isDisabled()))
    assert.ok((await media.isChecked()) && (await media.isDisabled()))
    await quant.uncheck()
    assert.ok(!(await hardware.isChecked()) && !(await media.isChecked()))
    const location = pane.locator('.workspace-choice')
    await location.getByRole('button', { name: '更换工作区位置', exact: true }).click()
    await location.getByText('/fixture/second', { exact: true }).waitFor()
    await location.getByText(/现有登录启动项/).waitFor()
    await location.getByRole('button', { name: '恢复默认位置', exact: true }).click()
    await location.locator('.pending-location').waitFor({ state: 'hidden' })
    assert.equal(await location.locator('code').innerText(), '/fixture/first')
    const startup = pane.locator('.startup-options')
    await startup.getByLabel('桌面服务端口').fill('31000')
    await startup.getByLabel('登录系统时在后台启动 BQTrain').check()
    if (state.platform === 'darwin') {
      await startup.getByLabel('隐藏窗口时同时隐藏 Dock 图标').check()
      await startup.getByLabel('显示菜单栏图标').uncheck()
      assert.equal(await startup.getByLabel('隐藏窗口时同时隐藏 Dock 图标').isChecked(), false)
    }
    await button('保存桌面偏好').click()
    await startup.getByText(/下次启动桌面应用/).waitFor()
    const opts = await page.evaluate(() => window.desktopFixture.saved)
    assert.equal(opts.port, 31000)
    assert.equal(opts.login, true)
    assert.equal(opts.hideDock, false)
    await require('./smoke_monitor.cjs')(page, state)
    const settings = page.locator('nav.options')
    for (const tab of [
      '对话与记忆',
      '网络与工具',
      '嵌入模型',
      '语音与听写',
      '账户与权限',
      '诊断与日志',
      '推理与资源',
      'API 密钥',
    ]) {
      await settings.getByRole('button', { name: tab, exact: true }).click()
      await settings
        .locator('button.chosen')
        .getByText(tab, { exact: true })
        .or(settings.locator('button.chosen').filter({ hasText: tab }))
        .first()
        .waitFor()
      if (tab === '网络与工具') {
        const toggle = pane.getByLabel('通过 API 提供已选择的本机图像和视频模型')
        await toggle.check()
        await pane.getByLabel('根据 API 请求切换已下载的图像和视频模型').check()
        const mediaIdle = pane.getByLabel('图像和视频空闲卸载秒数')
        await mediaIdle.fill('59')
        assert.ok(await button('保存访问策略').isDisabled())
        await mediaIdle.fill('60')
        assert.ok(await button('保存访问策略').isEnabled())
        await toggle.uncheck()
        await mediaIdle.waitFor({ state: 'hidden' })
        const kv = pane.getByLabel('卸载后保留聊天上下文')
        await kv.check()
        await pane.getByText(/下次加载 llama.cpp 模型时生效/).waitFor()
        await kv.uncheck()
        const form = pane.locator('.model-registration')
        const model = form.locator('datalist option').first()
        await model.waitFor({ state: 'attached' })
        await form.locator('input[list]').fill(await model.getAttribute('value'))
        await form.getByLabel('API 别名').fill('model-alpha')
        await form.getByLabel('上下文长度').fill('3072')
        await form.getByLabel('KV 缓存类型').selectOption('q8_0')
        await form.getByLabel('推测解码').selectOption('ngram')
        await button('保存按需配置').click()
        await pane.getByText(/model-alpha ·/).waitFor()
        await button('编辑配置').click()
        assert.equal(await form.getByLabel('上下文长度').inputValue(), '3072')
        assert.equal(await form.getByLabel('推测解码').inputValue(), 'ngram')
      }
      if (tab === '诊断与日志') {
        const logs = page.locator('.log-viewer')
        const source = logs.getByLabel('日志来源')
        await logs.locator('pre').filter({ hasText: '本机 Go 工作区就绪' }).waitFor()
        await logs.getByLabel('刷新模式').selectOption('manual')
        await logs.getByPlaceholder('筛选日志').fill('missing-line-fixture')
        await logs.getByText('没有匹配的日志行', { exact: true }).waitFor()
        await logs.getByPlaceholder('筛选日志').clear()
        await source.selectOption('training')
        await logs.getByText('暂无日志', { exact: true }).waitFor()
        await source.selectOption('service')
        await logs.locator('pre').filter({ hasText: '本机 Go 工作区就绪' }).waitFor()
        await logs.getByLabel('自动换行').uncheck()
        assert.equal(await logs.locator('pre').evaluate((el) => getComputedStyle(el).whiteSpace), 'pre')
        const zip = await page.evaluate(
          async (base) =>
            Array.from(
              new Uint8Array(await (await fetch(base + '/api/access/diagnostics.zip')).arrayBuffer()).slice(0, 4)
            ),
          state.base
        )
        assert.deepEqual(zip, [80, 75, 3, 4])
      }
    }
    await settings.getByRole('button', { name: '编程助手', exact: true }).click()
    const cli = pane.locator('.clients')
    await cli.locator('button').filter({ hasText: 'Codex CLI' }).click()
    assert.equal(await cli.locator('button').count(), 10)
    await button('按需启动').click()
    await page.getByPlaceholder('绝对路径或组织名/仓库名').fill('/tmp/model with spaces')
    await page.getByPlaceholder('可选，如 Q4_K_M').fill('Q4_K_M')
    await page.getByLabel('仅打印配置', { exact: false }).check()
    await page.getByLabel('保留主助手的模型', { exact: false }).check()
    await page.getByLabel('终端', { exact: true }).selectOption('powershell')
    const command = pane.locator('pre.code').filter({ hasText: '--as-subagent' }).first()
    await command.waitFor()
    const line = await command.innerText()
    assert.ok(
      line.includes("'/tmp/model with spaces'") &&
        line.includes('--gguf-variant Q4_K_M') &&
        line.includes('--serve') &&
        line.includes('--no-launch')
    )
    await cli.locator('button').filter({ hasText: 'Mistral Vibe' }).click()
    await button('其他服务').click()
    await page.getByPlaceholder('https://train.example.org/v1').fill('https://example.invalid/v1')
    await pane
      .locator('pre.code')
      .filter({ hasText: 'start vibe --server https://example.invalid/v1' })
      .first()
      .waitFor()
    assert.equal(await page.getByLabel('保留主助手的模型', { exact: false }).count(), 0)
    await settings.getByRole('button', { name: '账户与权限', exact: true }).click()
    await button('添加成员').click()
    await page.getByPlaceholder('例如 本机协作者').fill('Test member')
    const created = wait('auth/accounts')
    await page.locator('button[form="member-editor"]').click()
    const member = await (await created).json()
    await page.getByText('Test member', { exact: true }).first().waitFor()
    await settings.getByRole('button', { name: 'API 密钥', exact: true }).click()
    await button('创建密钥').click()
    await page.locator('#key-create select').first().selectOption(member.id)
    await page.getByPlaceholder('例如 本机编辑器').fill('local fixture')
    const issued = wait('auth/api-keys')
    await page.locator('button[form="key-create"]').click()
    assert.ok((await (await issued).json()).key)
    await page.getByRole('button', { name: '完成', exact: true }).click()
    await page.getByText('local fixture', { exact: true }).first().waitFor()
    await page.getByText('Test member', { exact: true }).first().waitFor()
    const revoked = page.waitForResponse(
      (r) => r.request().method() === 'DELETE' && r.url().includes('/api/auth/api-keys/') && r.ok()
    )
    await page.getByTitle('撤销密钥').first().click()
    await revoked
    await settings.getByRole('button', { name: '账户与权限', exact: true }).click()
    await button('停用').click()
    await button('启用').waitFor()
    const deleted = page.waitForResponse(
      (r) => r.request().method() === 'DELETE' && r.url().endsWith('/api/auth/accounts/' + member.id) && r.ok()
    )
    await button('删除').click()
    await deleted
    for (const title of ['提示词库', '助手', '角色', '连接器', '技能', '翻译', '知识库', 'API 监控']) {
      await nav('更多工具').click()
      await page.locator('.panel.tool').filter({ hasText: title }).first().click()
      await page.locator('.topbar > b').filter({ hasText: title }).first().waitFor()
      await pane.locator('h1').first().waitFor()
      await page.waitForTimeout(100)
      if (title === '技能') {
        await button('新建技能').click()
        const form = page.locator('#skill-form')
        await form.locator('input').fill('desktop-demo')
        await form.locator('textarea').first().fill('Desktop fixture')
        await form.locator('textarea').last().fill('Desktop instruction')
        const saved = wait('skills')
        await page.locator('button[form="skill-form"]').click()
        await saved
        const doc = pane
          .locator('.between')
          .filter({ has: page.getByText('desktop-demo', { exact: true }) })
          .last()
        await doc.getByText('工作区', { exact: true }).waitFor()
        const checked = doc.getByRole('checkbox')
        await checked.click()
        await page.waitForFunction(() =>
          [...document.querySelectorAll('.between button.skill')].some(
            (b) => b.innerText.includes('desktop-demo') && !b.closest('.between').querySelector('input').checked
          )
        )
        assert.ok(!(await checked.isChecked()))
      }
    }
    await nav('训练').click()
    await page.getByText('当前服务没有可用的训练环境').first().waitFor()
    const history = page.waitForResponse(
      (r) => r.request().method() === 'GET' && r.url().includes('/api/train/runs') && r.ok()
    )
    await button('训练记录').click()
    await page.locator('.topbar > b').filter({ hasText: '训练记录' }).waitFor()
    await history
    for (const endpoint of [
      'auth/api-keys',
      'train/runs',
      'skills',
      'inference/monitor',
      'characters',
      'prompts/entries',
    ])
      assert.ok(requests.has('/api/' + endpoint), endpoint)
    await page.locator('button[title="设置"]').first().click()
    await settings.getByRole('button', { name: '桌面偏好', exact: true }).click()
    await page.evaluate(() => {
      localStorage.setItem('bq-translate-model', 'reset')
      localStorage.setItem('bqtrain.training.presets.1', '[]')
      localStorage.setItem('web.other.bq-prefs', 'preserve')
    })
    await Promise.all([page.waitForNavigation({ waitUntil: 'domcontentloaded' }), button('重置本地偏好').click()])
    await page.locator('button[title="设置"]').first().waitFor()
    const preserved = await page.evaluate(() =>
      ['bq-translate-model', 'bqtrain.training.presets.1', 'web.other.bq-prefs'].map((k) =>
        localStorage.getItem(k)
      )
    )
    assert.deepEqual(preserved, [null, '[]', 'preserve'])
    assert.deepEqual(errors, [])
    console.log('Offline settings, inference keys, eight tool pages, training setup and history passed')
  } catch (e) {
    console.error((await pane.innerText()).slice(-800), errors, [...requests].slice(-16))
    throw e
  }
}
