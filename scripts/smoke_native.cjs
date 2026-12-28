// Invoked by TestNativeBrowser with a disposable workspace and a tiny model.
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
  const browser = await chromium.launch({
    args: ['--disable-gpu'],
    executablePath: process.env.BQ_NATIVE_CHROMIUM || undefined,
  })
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
          SetLanguage: async (id) => {
            window.nativeLanguage = id
          },
          Confirm: async () => true,
          NavigationReady: noop,
          NotificationCount: noop,
        },
      },
    }
  }, state)
  try {
    if (
      [
        'modelscope',
        'snapshot',
        'desktop',
        'training',
        'charts',
        'setup',
        'media-training',
        'decision-training',
        'providers',
        'media-provider',
        'runtime',
        'agent',
        'splash',
        'engines',
        'workspace',
        'sidebar',
        'recipe-checks',
        'connectors',
        'provider-accounts',
        'transfer',
        'keys',
        'locale',
        'appearance',
        'conversation',
        'picker',
        'turn-access',
        'decision-form',
      ].includes(process.argv[2])
    )
      await page.route('**/*', (route) => {
        const url = route.request().url()
        if (url.startsWith(state.base + '/') || url.startsWith('http://localhost:34115/')) return route.continue()
        errors.push('unexpected external request')
        return route.abort()
      })
    if (process.argv[2] === 'workspace')
      return await require('./smoke_workspace.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'media-provider') {
      await page.addInitScript(require('./smoke_voice.cjs').mock)
    }
    await page.goto('http://localhost:34115/')
    await page.locator('button.choose').waitFor()
    if (process.argv[2] === 'decision-form')
      return await require('./smoke_decision_form.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'turn-access')
      return await require('./smoke_turn_access.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'setup') return await require('./smoke_setup.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'charts') return await require('./smoke_charts.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'desktop') return await require('./smoke_desktop.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'media-training')
      return await require('./smoke_media_training.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'decision-training')
      return await require('./smoke_decision_training.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'training') return await require('./smoke_training.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'appearance')
      return await require('./smoke_appearance.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'picker') return await require('./smoke_picker.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'locale') return await require('./smoke_locale.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'keys') return await require('./smoke_keys.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'transfer') return await require('./smoke_transfer.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'provider-accounts')
      return await require('./smoke_provider_accounts.cjs')(page, requests, errors)
    if (process.argv[2] === 'connectors') return await require('./smoke_connectors.cjs')(page, requests, errors)
    if (process.argv[2] === 'recipe-checks') return await require('./smoke_recipe.cjs')(page, requests, errors)
    if (process.argv[2] === 'sidebar') {
      const nav = (title) => page.locator('nav .nav-btn[title="' + title + '"]')
      const toggle = (id) => page.locator('nav [aria-controls="submenu-' + id + '"]')
      const current = () => page.locator('.topbar > b').innerText()
      const items = (id) => page.locator('#submenu-' + id + ' button').allTextContents()
      assert.deepEqual(await items('data'), ['数据配方'])
      assert.deepEqual(await items('train'), ['训练记录', '导出'])
      for (const id of ['data', 'train']) assert.equal(await toggle(id).getAttribute('aria-expanded'), 'false')
      for (const title of ['数据配方', '训练记录', '导出']) assert.ok(await nav(title).isHidden())
      await toggle('data').click()
      assert.equal(await current(), '对话')
      assert.ok(await nav('数据配方').isVisible())
      assert.ok(await nav('训练记录').isHidden())
      await page.reload()
      await page.locator('button.choose').waitFor()
      assert.ok(await nav('数据配方').isVisible())
      assert.ok(await nav('导出').isHidden())
      await toggle('data').click()
      await nav('数据集').click()
      assert.equal(await current(), '数据集')
      await page.getByTitle('搜索功能与对话').click()
      await page.getByPlaceholder('搜索功能、设置与对话').fill('数据配方')
      await page.keyboard.press('Enter')
      assert.equal(await current(), '数据配方')
      assert.ok(await nav('数据配方').isVisible())
      assert.ok(await nav('导出').isHidden())
      await toggle('data').click()
      assert.equal(await current(), '数据配方')
      assert.ok(await nav('数据集').evaluate((el) => el.classList.contains('active')))
      await nav('训练').click()
      assert.equal(await current(), '训练')
      await toggle('train').press('Enter')
      await nav('训练记录').click()
      await nav('导出').click()
      await toggle('train').click()
      await page.getByTitle('后退', { exact: true }).click()
      assert.equal(await current(), '训练记录')
      assert.ok(await nav('训练记录').isVisible())
      await page.getByTitle('收起导航栏').click()
      await toggle('data').click()
      await nav('数据配方').click()
      assert.equal(await current(), '数据配方')
      // A fresh workspace has no active recipe job.
      assert.deepEqual(
        errors.filter((x) => x !== '404 /api/data-recipe/jobs/current'),
        []
      )
      console.log('Independent submenus, persisted state, direct links, history and icon navigation passed')
      return
    }
    if (process.argv[2] === 'engines') return await require('./smoke_engines.cjs')(page, state, requests, errors)
    if (process.argv[2] === 'agent') {
      const button = (name) => page.getByRole('button', { name, exact: true })
      const text = (value) => page.getByText(value, { exact: true }).first()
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
      await (
        await pickFile
      ).setFiles({ name: 'sample.txt', mimeType: 'text/plain', buffer: Buffer.from('星云灯塔坐标在南岸') })
      await text('sample.txt').waitFor()
      await button('检索测试').click()
      await page.getByPlaceholder('输入检索问题或关键词').fill('星云灯塔')
      await page.locator('.kb form select').selectOption('dense')
      await button('检索').click()
      await text('星云灯塔坐标在南岸').waitFor()
      await button('开始对话').click()
      await page.locator('button.choose').click()
      await page.locator('button.model[title="agent-test"]').click()
      const controls = page.getByRole('dialog', { name: '推理参数' })
      const tools = async () => {
        await button('推理参数').click()
        await controls.getByRole('button', { name: '工具与检索', exact: true }).click()
      }
      await tools()
      await controls.getByLabel('允许模型使用工具').check()
      await controls.getByLabel(/联网搜索（需在连接器/).check()
      await controls.getByLabel(/读取公网网页/).check()
      await controls.getByLabel(/参数校验失败/).check()
      await controls.getByLabel('使用 MCP 连接器').check()
      await controls.getByLabel('MCP 工具定义').selectOption('defer')
      await controls.getByLabel('fixture', { exact: true }).check()
      assert.ok(await controls.getByLabel(/不限每条消息/).isChecked())
      await controls.getByLabel(/代码与文件工具/).check()
      await controls.getByLabel(/前台等待超时后/).check()
      await controls.getByLabel(/代码与文件工具/).uncheck()
      await button('应用').click()
      await page.getByTitle('上下文用量与压缩', { exact: true }).click()
      const context = page.getByRole('dialog', { name: '上下文用量与压缩' })
      await context.getByText(/延后加载的 MCP 工具/).click()
      await context.getByText(/fixture_read/).waitFor()
      await page.keyboard.press('Escape')
      const send = async (value) => {
        await page.getByLabel('消息内容', { exact: true }).fill(value)
        await page.getByLabel('发送', { exact: true }).click()
        await button('允许一次').waitFor()
      }
      await send('fixture search')
      await button('允许一次').click()
      await page
        .locator('details.pending')
        .filter({ hasText: 'search_knowledge_base' })
        .getByText('允许一次')
        .click()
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
      await page
        .locator('#schedule-edit select')
        .filter({ hasText: '使用已加载模型' })
        .selectOption({ label: 'agent-test fixture' })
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
      console.log(
        'Native connectors, search, dense knowledge import, external tools, allow, deny, cancel, history and scheduled search passed'
      )
      return
    }
    if (process.argv[2] === 'media-provider') {
      const button = (name) => page.getByRole('button', { name, exact: true })
      const source = page.getByLabel('服务来源', { exact: true })
      const images = page.getByLabel('生图模型', { exact: true })
      await page.locator('button.nav-btn[title="多媒体"]').click()
      await page.getByLabel('参数对照网格').check()
      await page.getByLabel('纵轴', { exact: true }).selectOption('guidance')
      await page.getByText('共 9 个组合', { exact: false }).waitFor()
      await page.getByLabel('参数对照网格').uncheck()
      await page.locator('summary').filter({ hasText: '生成预设' }).click()
      await page.getByLabel('预设名', { exact: true }).fill('saved picture')
      await page.getByLabel('采样步数').fill('13')
      await button('另存').click()
      await page.locator('summary').filter({ hasText: 'saved picture' }).waitFor()
      await page.getByLabel('采样步数').fill('25')
      await button('应用').click()
      assert.equal(await page.getByLabel('采样步数').inputValue(), '13')
      await page.getByTitle('移除预设').click()
      await page.locator('summary').filter({ hasText: 'saved picture' }).waitFor({ state: 'detached' })
      await source.selectOption({ label: 'magpie' })
      await images.selectOption('demo/draw')
      assert.deepEqual(await images.locator('option').allTextContents(), [
        'demo/paint',
        'demo/draw',
        '手动输入模型 ID',
      ])
      const prompt = page.getByPlaceholder('描述主体、构图、光线与风格')
      await prompt.fill('fixture')
      const png = await page.evaluate(() => {
        const c = document.createElement('canvas')
        c.width = 128
        c.height = 96
        const ctx = c.getContext('2d')
        ctx.fillStyle = 'red'
        ctx.fillRect(0, 0, 128, 96)
        return c.toDataURL().split(',')[1]
      })
      const [file] = await Promise.all([page.waitForEvent('filechooser'), button('添加原图').click()])
      await file.setFiles({ name: 'source.png', mimeType: 'image/png', buffer: Buffer.from(png, 'base64') })
      await button('选区与蒙版').click()
      const canvas = page.getByLabel('蒙版画布')
      const dialog = page.getByRole('dialog')
      await button('使用蒙版').waitFor()
      await canvas.scrollIntoViewIfNeeded()
      const box = await canvas.boundingBox()
      const pixel = () => canvas.evaluate((c) => c.getContext('2d').getImageData(64, 48, 1, 1).data[0])
      assert.equal(await pixel(), 0)
      await page.mouse.move(box.x + box.width * 0.25, box.y + box.height * 0.5)
      await page.mouse.down()
      await page.mouse.move(box.x + box.width * 0.75, box.y + box.height * 0.5, { steps: 5 })
      await page.mouse.up()
      assert.equal(await pixel(), 255)
      await dialog.getByTitle('反转蒙版').click()
      assert.equal(await pixel(), 0)
      await dialog.getByTitle('撤销笔画').click()
      await button('使用蒙版').waitFor()
      assert.equal(await pixel(), 255)
      await button('使用蒙版').click()
      await button('选区与蒙版').click()
      await button('使用蒙版').waitFor()
      assert.equal(await pixel(), 255)
      await dialog.getByRole('button', { name: '关闭', exact: true }).click()
      await button('增强提示词').click()
      await page.getByLabel('辅助模型').locator('option').first().waitFor({ state: 'attached' })
      await dialog.getByLabel('专用 FLUX.3 模型').uncheck()
      await page.getByLabel('增强模型').selectOption({ label: 'magpie · chat' })
      await button('生成预览').click()
      await dialog.getByLabel('增强结果').waitFor()
      assert.equal(await prompt.inputValue(), 'fixture')
      await button('使用增强结果').click()
      assert.equal(await prompt.inputValue(), 'enhanced preview fixture')
      await page.getByTitle('撤销增强').click()
      assert.equal(await prompt.inputValue(), 'fixture')
      await button('放大原图').click()
      await page.getByLabel('辅助模型').locator('option').first().waitFor({ state: 'attached' })
      await button('放大并保存').click()
      await dialog.waitFor({ state: 'hidden' })
      await page.waitForFunction(() => document.querySelector('img.render')?.naturalWidth === 256)
      const sources = page.getByText('参考素材 · 2', { exact: true })
      await sources.click()
      await page.locator('button.source').filter({ hasText: '蒙版' }).click()
      await page.locator('button.source').filter({ hasText: '原图' }).click()
      await button('生成图片').click()
      await page.waitForFunction(() => document.querySelector('img.render')?.naturalWidth === 32)
      await button('视频').click()
      const catalog = page.getByLabel('推荐模型', { exact: true })
      await catalog.selectOption('MiniMaxAI/MiniMax-H3')
      await page.getByLabel('H3 模型分区').selectOption('ref2va')
      await page.getByText('参考素材', { exact: true }).click()
      await button('参考视频').waitFor()
      assert.equal(await button('首帧').count(), 0)
      await page.getByLabel('H3 模型分区').selectOption('fl2va')
      await button('尾帧').waitFor()
      assert.equal(await button('参考视频').count(), 0)
      await catalog.selectOption('nvidia/Cosmos3-Nano')
      await button('续写视频').waitFor()
      await catalog.selectOption('Wan-AI/Wan2.2-T2V-A14B-Diffusers')
      await page.getByText('高级生成参数', { exact: true }).click()
      await page.getByLabel('低噪声阶段 CFG').fill('4.5')
      await page.getByText('高级生成参数', { exact: true }).click()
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
      assert.deepEqual(await images.locator('option').allTextContents(), [
        'demo/draw',
        'custom/artist',
        '手动输入模型 ID',
      ])
      await require('./smoke_voice.cjs').workspace(page)
      await require('./smoke_voice.cjs')(page)
      assert.deepEqual(errors, [])
      console.log(
        'Legacy provider discovery, media dropdowns, image request, saved selections and Responses passed'
      )
      return
    }
    if (['providers', 'conversation'].includes(process.argv[2])) {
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
      if (process.argv[2] === 'conversation')
        return await require('./smoke_conversation.cjs')(page, state, errors, send)
      await send('first fixture')
      await page.getByText('demo-model-answer', { exact: true }).first().waitFor()
      await page.getByLabel('重新生成', { exact: true }).click()
      await page.getByLabel('上一个分支', { exact: true }).waitFor()
      await page.getByLabel('发送', { exact: true }).waitFor()
      await page.reload()
      await page.getByLabel('历史对话', { exact: true }).click()
      await dialog.getByText('first fixture', { exact: true }).first().click()
      await page.getByText('demo-model-answer', { exact: true }).first().waitFor()
      await require('./smoke_panel.cjs')(page, state, requests)
      // Never query the test host's actual windows, permissions or pointer.
      let revoked = false
      const controlPath = '**/api/computer/**'
      await page.route(controlPath, async (route) => {
        const req = route.request()
        const action = new URL(req.url()).pathname.split('/').pop()
        const headers = {
          'access-control-allow-origin': 'http://localhost:34115',
          'access-control-allow-headers': '*',
          'access-control-allow-methods': 'GET, POST, DELETE',
        }
        if (req.method() === 'OPTIONS') return route.fulfill({ headers, status: 204 })
        let json = {}
        if (action === 'status')
          json = {
            tools: true,
            permissions: { available: true, screen: true, input: true },
            settings: { enabled: true, coordinates: 'auto', allowed: [], blocked: [] },
          }
        else if (action === 'windows')
          json = {
            windows: [
              {
                id: 11,
                pid: 14,
                name: 'Fixture Editor',
                title: 'fixture window',
                app: 'fixture.editor',
                width: 640,
                height: 400,
              },
            ],
          }
        else if (action === 'grant' && req.method() === 'POST') {
          const grant = req.postDataJSON()
          assert.equal(grant.input, false)
          assert.equal(grant.app, 'fixture.editor')
          assert.equal(grant.model, 'demo-model')
          assert.ok(grant.version && grant.thread && grant.provider)
          json = {
            token: 'single-use',
            name: 'Fixture Editor',
            input: false,
            thread: grant.thread,
            expiresAt: Date.now() + 60000,
          }
        } else if (action === 'grant' && req.method() === 'DELETE') {
          assert.equal(req.postDataJSON().token, 'single-use')
          revoked = true
        } else errors.push('unexpected computer action: ' + action)
        return route.fulfill({ headers, json })
      })
      await page.getByLabel('添加附件和工具', { exact: true }).click()
      await page.getByRole('button', { name: '电脑操作', exact: true }).click()
      await dialog.getByRole('button', { name: '列出可见窗口' }).click()
      await dialog.getByText('Fixture Editor', { exact: true }).click()
      await dialog.getByRole('button', { name: '授权此窗口' }).click()
      await page.getByTitle('撤销窗口授权').click()
      await page.getByTitle('撤销窗口授权').waitFor({ state: 'hidden' })
      await send('retry fixture')
      assert.ok(revoked)
      await page.unroute(controlPath)
      await page.getByText(/HTTP 429/).waitFor()
      await page.getByLabel('重新生成', { exact: true }).last().click()
      await page.getByText('demo-model-answer', { exact: true }).nth(1).waitFor()
      await send('cancel fixture')
      await page.getByText('partial fixture', { exact: true }).waitFor()
      const input = page.getByLabel('消息内容', { exact: true })
      const queue = page.getByLabel('待发队列', { exact: true })
      for (const msg of ['Queued one', 'Queued two']) {
        await input.fill(msg)
        await input.press('Enter')
        await queue.getByText(new RegExp(msg)).waitFor()
      }
      await queue.getByTitle('上移', { exact: true }).click()
      await queue.getByText(/1\. Queued two/).waitFor()
      await queue.getByTitle('编辑待发消息', { exact: true }).first().click()
      await queue.getByLabel('编辑待发消息', { exact: true }).fill('edited second')
      await queue.getByRole('button', { name: '保存', exact: true }).click()
      await queue.getByText(/edited second/).waitFor()
      await input.fill('do not overwrite my draft')
      await queue.getByRole('button', { name: '优先发送', exact: true }).first().click()
      await page.getByText('edited second', { exact: true }).waitFor()
      await page.getByText('demo-model-answer', { exact: true }).nth(2).waitFor()
      assert.equal(await input.inputValue(), 'do not overwrite my draft')
      await queue.getByRole('button', { name: '继续队列', exact: true }).click()
      await page.getByText('Queued one', { exact: true }).waitFor()
      await page.getByText('demo-model-answer', { exact: true }).nth(3).waitFor()
      await page.getByTitle('上下文用量与压缩', { exact: true }).click()
      await dialog.getByText('本机提取要点', { exact: true }).click()
      await page.getByText(/已压缩 .* 条消息/).waitFor()
      await page.keyboard.press('Escape')
      await page.getByText(/已压缩 .* 条消息/).click()
      await page.getByText('撤销压缩', { exact: true }).click()
      await page.getByText(/已压缩 .* 条消息/).waitFor({ state: 'hidden' })
      await send('cancel fixture')
      await page.getByText('partial fixture', { exact: true }).last().waitFor()
      await page.getByLabel('停止生成', { exact: true }).click()
      await page.getByText('已停止生成', { exact: true }).last().waitFor()
      await page.getByTitle('添加书签', { exact: true }).first().click()
      await page.getByTitle('取消书签', { exact: true }).first().waitFor()
      await page.getByLabel('对话资料', { exact: true }).click()
      await dialog.getByText('工作目录', { exact: true }).click()
      await dialog.getByRole('button', { name: '新建文本' }).click()
      const editor = page.getByRole('dialog', { name: '新建文本' })
      await editor.getByLabel('名称').fill('notes.md')
      await editor.getByLabel('对话工作文件内容').fill('workspace note')
      await editor.getByText('保存', { exact: true }).click()
      await dialog.getByText('notes.md', { exact: true }).click()
      const edit = page.getByRole('dialog', { name: '编辑文本' })
      assert.equal(await edit.getByLabel('对话工作文件内容').inputValue(), 'workspace note')
      await edit.getByText('取消', { exact: true }).click()
      await dialog.getByText('全部书签', { exact: true }).click()
      await dialog.getByText('取消书签', { exact: true }).or(dialog.getByTitle('取消书签')).first().waitFor()
      await dialog.getByRole('button', { name: '关闭', exact: true }).click()
      await page.getByTitle('回退到此消息', { exact: true }).nth(2).click()
      await dialog.getByText('确认回退', { exact: true }).click()
      await page.getByText('撤销回退', { exact: true }).click()
      await page.getByText('edited second', { exact: true }).waitFor()
      if (process.env.BQTRAIN_BROWSER_TEST === '1') {
        await send('preview fixture')
        await page.getByRole('button', { name: '预览作品', exact: true }).click()
        const side = page.locator('.browser-panel')
        assert.match(await side.getByLabel('预览源代码').inputValue(), /BQ preview/)
        await side.getByText('运行预览', { exact: true }).click()
        await side.locator('img').first().waitFor()
        await side.getByTitle('关闭面板').click()
        await page.getByLabel('打开浏览器', { exact: true }).click()
        await side.getByTitle('打开新标签页').click()
        await side.locator('img').first().waitFor()
        await side.getByTitle('浏览器设置').click()
        await side.getByText('关闭所有标签', { exact: true }).click()
        await side.getByTitle('关闭面板').click()
      }
      await input.fill('@dataset-re')
      await page.getByRole('option', { name: /@dataset-review/ }).click()
      assert.equal(await input.inputValue(), '@dataset-review ')
      await input.press('Enter')
      await page.getByText('skill-delivered', { exact: true }).waitFor()
      await input.fill('please rewrite this draft')
      await page.getByLabel('改写提示词', { exact: true }).click()
      await dialog.getByText('理清要求', { exact: true }).click()
      await dialog.getByText('放入输入框', { exact: true }).click()
      assert.equal(await input.inputValue(), 'draft-improved')
      await page.getByTitle('撤销改写').click()
      assert.equal(await input.inputValue(), 'please rewrite this draft')
      await input.fill('')
      await page.getByTitle('续写回复', { exact: true }).last().click()
      await dialog.getByRole('button', { name: '保存为新分支', exact: true }).click()
      await page.getByText('skill-delivered continued', { exact: true }).waitFor()
      await page.getByLabel('上一个分支', { exact: true }).last().click()
      await page.getByText('skill-delivered', { exact: true }).waitFor()
      await page.getByLabel('编辑回复', { exact: true }).last().click()
      await dialog.getByLabel('回复正文').fill('manual edit for testing')
      await dialog.getByText('保存为新分支', { exact: true }).click()
      await page.getByText('manual edit for testing', { exact: true }).waitFor()
      const temporary = page.getByLabel('临时对话', { exact: true })
      await temporary.click()
      await send('temporary unrecorded fixture')
      await page.getByText('demo-model-answer', { exact: true }).first().waitFor()
      await temporary.click()
      await page.getByLabel('双模型对比', { exact: true }).click()
      await dialog.locator('button.model[title="other"]').click()
      await send('comparison')
      for (const model of ['demo-model', 'other'])
        await page
          .getByText(model + '-answer', { exact: true })
          .first()
          .waitFor()
      assert.deepEqual(errors, [])
      await page.locator('nav button[title="更多工具"]').click()
      await page.locator('.panel.tool').filter({ hasText: '翻译' }).first().click()
      const trans = page.getByLabel('翻译模型', { exact: true })
      await trans.selectOption({ index: 1 })
      const translate = page.locator('.pane').getByRole('button', { name: '翻译', exact: true })
      await page.getByPlaceholder('输入或粘贴原文').fill('translate me')
      await translate.click()
      await page.waitForFunction(() => document.querySelector('textarea.out')?.value.endsWith('-answer'))
      const srt = '1\n00:00:00,000 --> 00:00:01,000\nBANANA\n\n2\n00:00:02,000 --> 00:00:03,500\nORANGE\n'
      await page
        .locator('.pair input[type=file]')
        .setInputFiles({ name: 'subs.srt', mimeType: 'text/plain', buffer: Buffer.from(srt) })
      await page.waitForFunction(() => document.querySelector('textarea.in')?.value.includes('BANANA'))
      await translate.click()
      await page.waitForFunction(() => document.querySelector('textarea.out')?.value.includes('橙子'))
      assert.equal(
        await page.locator('.pair textarea.out').inputValue(),
        srt.replace('BANANA', '香蕉').replace('ORANGE', '橙子')
      )
      await page.locator('nav button[title="更多工具"]').click()
      await page.locator('.panel.tool').filter({ hasText: '助手' }).first().click()
      await page.getByRole('button', { name: '起草助手', exact: true }).click()
      await dialog.getByPlaceholder('描述角色职责、预期输入和回答方式').fill('帮我处理读书笔记')
      await dialog.getByLabel('起草模型').selectOption({ index: 1 })
      await dialog.getByText('生成草稿', { exact: true }).click()
      await page.waitForFunction(() => [...document.querySelectorAll('input')].some((i) => i.value === '草稿助手'))
      await dialog.getByRole('button', { name: '保存助手', exact: true }).click()
      await page.getByText('草稿助手', { exact: true }).first().waitFor()
      assert.deepEqual(errors, [])
      console.log(
        'Go provider settings, test, sync, manual model, chat, regenerate, reload, manual retry, cancel and comparison passed'
      )
      return
    }
    if (process.argv[2] === 'splash') {
      const button = (name) => page.getByRole('button', { name, exact: true })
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
      const leaveModels = () => page.locator('button[title="对话"]').evaluate((el) => el.click())
      async function reopen() {
        await page.locator('button[title="模型库"]').click()
        await page.locator('.entry').filter({ hasText: target }).locator('button.title').click()
        await button('加载设置').click()
        await dialog.getByText(/自动下载 incoai/).waitFor()
      }
      // Return an old approval only after a new launcher is active.
      await page.evaluate(() => {
        window.go.main.App.Confirm = () =>
          new Promise((resolve) => {
            window.delayedApproval = resolve
          })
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
      const interrupted = page.waitForResponse((r) => r.url().endsWith('/inference/load'))
      await dialog.getByRole('button', { name: '加载', exact: true }).click()
      await dialog.getByText(/下载依赖项.*incoai/).waitFor()
      await dialog.getByText('取消加载').click()
      assert.equal((await interrupted).status(), 400)
      assert.equal(errors.pop(), '400 /api/inference/load')
      // Trigger a route change despite the modal, like an app navigation shortcut.
      const leaving = page.waitForRequest((r) => r.url().endsWith('/inference/load'))
      await dialog.getByRole('button', { name: '加载', exact: true }).click()
      await dialog.getByText(/下载依赖项.*incoai/).waitFor()
      const revoke = page.waitForResponse((r) => r.url().endsWith('/inference/unload'))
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
      console.log(
        'KeepAlive ignored a late approval, revoked the matching load and returned without automatic continuation'
      )
      const loaded = page.waitForResponse((r) => r.url().endsWith('/inference/load'), { timeout: 180000 })
      await dialog.getByRole('button', { name: '加载', exact: true }).click()
      assert.equal((await (await loaded).json()).engine, 'splash')
      await page.locator('button[title="对话"]').click()
      await page.locator('button.choose').click()
      await page.getByRole('dialog').locator('button.model').filter({ hasText: target }).click()
      await page.getByLabel('消息内容', { exact: true }).fill('apple')
      await button('发送').click()
      const cancel = page.waitForResponse((r) => r.url().endsWith('/cancel'))
      await button('停止生成').click()
      assert.ok((await cancel).ok())
      await button('重新生成').last().click()
      await page
        .locator('main.chat')
        .getByText(/128 tokens .*tok.s/)
        .first()
        .waitFor({ timeout: 40000 })
      await page.reload()
      await button('历史对话').click()
      await page.getByRole('dialog').getByText(/apple/).first().click()
      await page
        .locator('main.chat')
        .getByText(/128 tokens .*tok.s/)
        .first()
        .waitFor()
      await settings()
      await page.locator('.resident').filter({ hasText: 'splash' }).getByText('卸载').click()
      await page.getByText(/在模型库加载本机模型/).waitFor()
      assert.deepEqual(errors, [])
      await page.reload()
      await page.locator('button[title="对话"]').click()
      await page.locator('button.choose').click()
      await page.getByRole('dialog').locator('button.model').filter({ hasText: target }).click()
      await page.getByText(/已找到本地 DFlash2/).waitFor()
      const cached = page.waitForResponse((r) => r.url().endsWith('/inference/load'), { timeout: 120000 })
      await page.getByTitle('立即加载模型').click()
      assert.equal((await (await cached).json()).engine, 'splash')
      await page.getByTitle('卸载模型').click()
      await page.getByTitle('立即加载模型').waitFor()
      assert.deepEqual(errors, [])
      console.log(
        'Splash discovery, override, loopback resume, load, generation, cancel, retry, history and offline cache reload passed'
      )
      return
    }
    if (['runtime', 'snapshot', 'modelscope', undefined].includes(process.argv[2]))
      await page.locator('button[title="模型库"]').click()
    if (process.argv[2] === 'runtime') {
      const button = (name) => page.getByRole('button', { name, exact: true })
      const entry = page.locator('.entry').filter({ hasText: 'MLX-Test' })
      await entry.locator('button.title').click()
      await button('加载设置').click()
      const dialog = page.getByRole('dialog').last()
      await dialog.getByText(/mlx-lm 使用本机文本模型/).waitFor()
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
      await page
        .locator('main.chat')
        .getByText(/8 tokens/)
        .waitFor()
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
      await button('关闭本机 API').click()
      await button('开启本机 API').waitFor()
      await page.locator('.resident button').filter({ hasText: '卸载' }).click()
      await page.getByText(/在模型库加载本机模型/).waitFor()
      assert.deepEqual(errors, [])
      console.log(
        'MLX model settings, memory, load, process, idle policy, probe, API grant/revoke and unload passed'
      )
      return
    }
    if (process.argv[2] === 'snapshot') {
      await page.getByText('在线目录', { exact: true }).click()
      await page.locator('button.repo[title="Qwen/Qwen3.5-0.8B"]').click()
      const dialog = page.getByRole('dialog')
      await dialog.getByRole('button', { name: /^下载/ }).click()
      await dialog.getByText(/(ModelScope|Hugging Face) · 7 个文件/).waitFor()
      assert.doesNotMatch(await dialog.innerText(), /大小待确认|运行环境不可用/)
      assert.equal(await dialog.locator('option[value=xet]').evaluate((option) => option.disabled), true)
      const started = page.waitForRequest((r) => r.url() === state.base + '/api/hub/download')
      const partial = page.waitForResponse(
        async (r) => r.url().includes('/api/hub/download-progress?') && (await r.json()).downloaded_bytes >= 65536
      )
      await dialog.getByRole('button', { name: '开始下载' }).click()
      const input = (await started).postDataJSON()
      assert.equal(input.repo_id, 'Qwen/Qwen3.5-0.8B')
      assert.equal(input.transport_mode, 'auto')
      assert.ok(!input.gguf_variant && input.revision && input.hub_source)
      await partial
      await page.getByRole('button', { name: '取消', exact: true }).click()
      await page.getByText('已取消', { exact: true }).waitFor()
      const retry = page.waitForRequest((r) => r.url() === state.base + '/api/hub/download')
      await page.getByRole('button', { name: '重新下载' }).click()
      assert.deepEqual((await retry).postDataJSON(), input)
      assert.ok(requests.has('/api/hub/download/cancel'))
      await page.getByText('已完成', { exact: true }).waitFor()
      await page.getByText('本地模型', { exact: true }).click()
      await page.locator('.entry button.title').filter({ hasText: 'Qwen3.5-0.8B' }).waitFor()
      for (const endpoint of [
        'transport-status',
        'models-folder',
        'download',
        'download-status',
        'download-progress',
        'cached-models',
      ])
        assert.ok(requests.has('/api/hub/' + endpoint), endpoint)
      assert.deepEqual(errors, [])
      console.log(
        input.hub_source + ': Vue → gateway → snapshot → cancel → resume → completed → local Qwen entry passed'
      )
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
        if (query === 'stopped') return route.fulfill({ status: 503, body: '运行环境不可用\n' })
        if (query === 'private')
          return route.fulfill({
            json: { _deferred_error: { status_code: 403, detail: '<html>fixture-secret</html>' } },
          })
        return route.continue()
      })
      await search.fill('stopped')
      await failed.filter({ hasText: '运行环境不可用' }).waitFor()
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
      console.log(
        'Vue → Go → simulated ModelScope: errors, search, paging, detail, GGUF and HF mirror switch passed'
      )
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
    await page.getByRole('button', { name: '路径与更新' }).click()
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
