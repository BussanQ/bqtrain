// Run only via TestServiceBrowser or TestTaskStudioBrowser. A pipe substitutes the desktop bridge;
// only traffic to this test's disposable loopback gateway is allowed.
const { chromium } = require(process.env.BQ_NATIVE_PLAYWRIGHT)
const assert = require('node:assert/strict')
const path = require('node:path')
const lines = require('node:readline').createInterface({ input: process.stdin })
const pending = []
lines.on('line', (line) => pending.shift()(JSON.parse(line)))
const bridge = (action) => new Promise((resolve) => {
  pending.push(resolve)
  process.stdout.write(action + '\n')
})
async function taskStudio(page, origin, requests, nav, button) {
  const row = title => page.locator('.task').filter({ has: page.getByRole('heading', { name: title, exact: true }) })
  const form = page.getByRole('dialog')
  const start = form.getByRole('button', { name: '启动 Studio', exact: true })
  const rowStart = row('external').getByRole('button', { name: '启动 Studio', exact: true })
  const title = form.locator('input[maxlength="120"]')
  const access = form.locator('select:has(option[value="full"])')
  const preview = '/api/scheduled-tasks/requirements'
  const started = () => page.evaluate(() => window.startCalls)
  const refreshed = () => page.waitForResponse(r => r.url().endsWith('/api/scheduled-tasks') && r.ok())
  const hidden = { state: 'hidden' }
  await page.goto(origin + '/?tasks#online')
  await row('external').waitFor()
  await row('external').locator('button[title="编辑"]').click()
  await title.waitFor()
  await form.locator('summary').click()
  await access.selectOption('full')
  assert.equal(await button('启动 Studio').count(), 0)
  assert(!requests.includes(preview))
  assert.equal(await started(), 0)
  await page.goto(origin + '/?tasks-login#login')
  await row('external').getByText(/登录或重设密码/).waitFor()
  assert.equal(await button('启动 Studio').count(), 0)
  await page.goto(origin + '/?tasks-stopping#stopping')
  assert(await row('external').getByRole('button', { name: '正在停止' }).isDisabled())
  await page.goto(origin + '/?tasks-native#native')
  await row('external').locator('button[title="编辑"]').click()
  await title.fill('unsaved')
  await form.getByRole('button', { name: '运行环境' }).click()
  await nav('定时任务')
  assert.equal(await title.inputValue(), 'unsaved')
  assert.equal(await started(), 0)

  await page.goto(origin + '/?tasks-local')
  await rowStart.waitFor()
  assert.equal(await button('启动 Studio').count(), 1)
  assert.equal(await page.locator('.page-head').getByText(/Studio/).count(), 0)
  await row('blocked').getByText(/禁用了工具/).waitFor()
  await button('新建任务').first().click()
  await form.locator('summary').click()
  await access.selectOption('full')
  await start.waitFor()
  await access.selectOption('sandboxed')
  await start.waitFor(hidden)
  const tool = form.locator('input[value="web_search"]')
  await tool.check()
  await form.getByText(/禁用了工具/).waitFor()
  assert.equal(await start.count(), 0)
  await tool.uncheck()
  await form.getByText(/禁用了工具/).waitFor(hidden)
  await button('取消').click()
  await row('external').locator('button[title="编辑"]').click()
  await start.waitFor()
  const model = form.locator('select:has(option[value="external::fixture"])')
  await model.selectOption('')
  await start.waitFor(hidden)
  await title.fill('edited')
  await form.locator('textarea').fill('draft prompt')
  await form.locator('summary').click()
  await access.selectOption('full')
  await start.waitFor()
  // Observe a full polling cycle before the first explicit action.
  await page.waitForResponse(r => r.url().endsWith('/api/scheduled-tasks'), { timeout: 13000 })
  assert.equal(await started(), 0)
  assert.equal((await bridge('state')).pid, 0)
  await start.click()
  assert(await form.getByRole('button', { name: '正在启动' }).isDisabled())
  await start.waitFor()
  assert.equal(await started(), 1)
  await Promise.all([refreshed(), start.click()])
  await start.waitFor(hidden)
  assert.equal(await started(), 2)
  assert.equal(await title.inputValue(), 'edited')
  assert.equal(await form.locator('textarea').inputValue(), 'draft prompt')
  assert.equal(await access.inputValue(), 'full')
  assert((await bridge('state')).pid > 0)
  await button('取消').click()
  await page.locator('.connection').click()
  await button('停止 Studio').click()
  await button('启动 Studio').waitFor()
  await nav('定时任务')
  await rowStart.waitFor()
  await Promise.all([refreshed(), rowStart.click()])
  await rowStart.waitFor(hidden)
  assert.equal(await started(), 3)
  assert((await bridge('state')).pid > 0)
  assert(!requests.some(p => p.endsWith('/run')))
  console.error('Task requirements, offline editor, login, remote, polling, explicit retry, retained draft and row startup passed')
}
async function test() {
  const initial = await bridge('state')
  const browser = await chromium.launch({ executablePath: process.env.BQ_NATIVE_CHROMIUM })
  const origin = 'http://localhost:34115'
  const page = await browser.newPage({ viewport: { width: 1380, height: 960 }, serviceWorkers: 'block' })
  page.setDefaultTimeout(8000)
  const errors = []
  const requests = []
  page.on('pageerror', (e) => errors.push(e.message))
  await page.exposeFunction('callDesktop', bridge)
  const hints = process.argv[2] === 'task-studio'
  const bases = [initial.base]
  if (hints) bases.push((await bridge('remote')).base)
  await page.addInitScript((hints) => {
    localStorage.setItem('bq-prefs', JSON.stringify({ landing: 'tasks' }))
    window.startCalls = 0
    const noop = async () => {}
    window.go = { main: { App: {
      State: async () => {
        const state = await window.callDesktop(location.hash === '#online' ? 'remote' : 'state')
        if (location.hash === '#remote') {
          state.phase = 'stopped'
          state.base = ''
          state.config.remote = 'https://example.invalid'
        } else if (location.hash === '#login') {
          state.studioLogin = true
        } else if (location.hash === '#stopping') {
          state.studioStopping = true
        } else if (location.hash === '#native') {
          state.python = ''
          state.config.python = ''
          state.candidates = []
        }
        return state
      },
      StartStudio: async () => {
        if (hints && ++window.startCalls === 1) {
          await new Promise(resolve => setTimeout(resolve, 350))
          throw new Error('synthetic launch failure')
        }
        return window.callDesktop('start')
      },
      StopStudio: () => window.callDesktop('stop'),
      Logs: async () => [], Confirm: async () => true,
      SetMenuBar: noop, NotificationCount: noop, NavigationReady: noop,
    } } }
  }, hints)
  await page.route('**/*', async (route) => {
    const req = route.request()
    const url = new URL(req.url())
    if (url.origin === origin) {
      const file = url.pathname === '/' ? 'index.html' : url.pathname
      return route.fulfill({ path: path.join(process.env.BQ_SERVICE_UI, file) }).catch(() => route.abort())
    }
    const base = bases.find(b => req.url().startsWith(b + '/api/'))
    if (!base) return route.abort()
    const endpoint = req.url().slice(base.length)
    requests.push(endpoint)
    if (hints && req.method() !== 'GET' && endpoint !== '/api/scheduled-tasks/requirements') {
      errors.push(req.method() + ' ' + endpoint)
      return route.abort()
    }
    const response = await route.fetch({ headers: { ...req.headers(), origin }, maxRedirects: 0 })
    if (response.status() === 503) errors.push(endpoint)
    return route.fulfill({ response }).catch(() => {})
  })
  const nav = (title) => page.locator('.nav-btn[title="' + title + '"]').click()
  const button = (name) => page.getByRole('button', { name, exact: true })
  try {
    if (hints) {
      await taskStudio(page, origin, requests, nav, button)
      assert.deepEqual(errors, [])
      return
    }
    await page.goto(origin + '/#remote')
    for (const title of ['模型库', '对话', '定时任务', '设置']) {
      await nav(title)
      await page.locator('.pane h1').filter({ hasText: title }).waitFor()
      assert.equal(await page.locator('.topbar>b').innerText(), title)
      await page.getByText('远程服务未连接', { exact: true }).waitFor()
    }
    assert.equal(requests.length, 0)
    await page.goto(origin + '/?local#native')
    await button('新建任务').first().waitFor()
    await nav('训练')
    await page.getByText('请在运行环境中选择或安装 Studio 解释器。').waitFor()
    await nav('对话')
    await page.locator('.pane .chat').waitFor()
    await page.goto(origin + '/?local2')
    await button('新建任务').first().waitFor()
    assert.equal((await bridge('state')).pid, 0)
    await nav('训练')
    await button('启动 Studio').waitFor()
    await nav('导出')
    await button('启动 Studio').waitFor()
    await page.locator('.topbar button[title="后退"]').click()
    await page.locator('.pane h1').filter({ hasText: '训练' }).waitFor()
    await page.locator('.topbar button[title="前进"]').click()
    await page.locator('.pane h1').filter({ hasText: '导出' }).waitFor()
    assert.equal((await bridge('state')).pid, 0)
    assert(!requests.some(p => p.startsWith('/api/train/') || p.startsWith('/api/export/')))
    await Promise.all([
      page.waitForResponse(r => r.url().includes('/api/export/') && r.ok(), { timeout: 25000 }),
      button('启动 Studio').click(),
    ])
    await page.locator('.connection').click()
    await button('停止 Studio').waitFor({ timeout: 25000 })
    assert((await bridge('state')).pid > 0)
    await button('停止 Studio').click()
    await button('启动 Studio').waitFor({ timeout: 25000 })
    assert.equal((await bridge('state')).pid, 0)
    await nav('训练')
    await button('启动 Studio').waitFor()
    await nav('模型库')
    await page.locator('.pane h1').filter({ hasText: '模型库' }).waitFor()
    await nav('系统监控')
    await page.locator('.pane h1').filter({ hasText: '系统监控' }).waitFor()
    await nav('定时任务')
    await button('新建任务').first().click()
    const form = page.locator('#schedule-edit')
    await form.locator('input[maxlength="120"]').fill('isolated-test')
    await form.locator('textarea').fill('apple')
    await form.locator('select:has(option[value="test"])').selectOption('test')
    await form.locator('select:has(option[value="failures"])').selectOption('none')
    await button('保存任务').click()
    await page.locator('button[title="暂停"]').click()
    await page.locator('button[title="启用"]').click()
    await Promise.all([
      page.waitForResponse(r => r.url().endsWith('/run') && r.status() === 202),
      button('立即运行').click(),
    ])
    await button('运行记录').click()
    for (let i = 0; i < 20 && !(await button('查看对话').count()); i++) {
      await page.waitForTimeout(300)
      await page.locator('.pane button[title="刷新"]').click()
    }
    await button('查看对话').click()
    await page.locator('.pane .chat').waitFor()
    await page.waitForTimeout(600)
    assert.equal((await bridge('state')).pid, 0)
    assert.deepEqual(errors, [])
    console.error('tasks landing, navigation/history, explicit Studio start/stop, monitor, task create/pause/resume/run/history/chat passed')
  } catch (e) {
    console.error((await page.locator('body').innerText()).slice(-600), requests.slice(-12), errors)
    throw e
  } finally {
    await browser.close()
  }
}
test().catch((e) => { console.error(e); process.exitCode = 1 }).finally(() => lines.close())
