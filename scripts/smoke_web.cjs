// Launch the packaged web server without a desktop bridge or a user's data.
const { chromium } = require(process.env.BQ_NATIVE_PLAYWRIGHT)
const assert = require('node:assert/strict')
const fs = require('node:fs')
const { spawn } = require('node:child_process')
const { once } = require('node:events')
const os = require('node:os')
const path = require('node:path')
const home = fs.mkdtempSync(path.join(os.tmpdir(), 'bqtrain-web-'))
const folders = path.join(home, 'test-profile')
fs.mkdirSync(path.join(folders, 'Sample Models'), { recursive: true })
fs.mkdirSync(path.join(folders, '.hidden-models'))
fs.writeFileSync(path.join(folders, 'Sample Models', 'sample.safetensors'), 'fixture')
const scheduler = process.argv.includes('--scheduler') ? require('./smoke_service_training.cjs') : undefined
const server = spawn(process.argv[2] || 'build/bin/bqtraind', ['-listen', '127.0.0.1:0'], {
  env: {
    ...process.env,
    HOME: folders,
    USERPROFILE: folders,
    BQTRAIN_HOME: path.join(home, 'service'),
    BQTRAIN_PYTHON: scheduler?.setup(home) || '',
    BQTRAIN_DISABLE_WARMUP: '1',
    BQTRAIN_DISABLE_HELPER: '1',
    CUDA_VISIBLE_DEVICES: '-1',
    HF_DATASETS_OFFLINE: '1',
    HF_HUB_OFFLINE: '1',
  },
  stdio: ['ignore', 'ignore', 'pipe'],
})
const done = once(server, 'exit')
async function run() {
  let boot = ''
  for await (const chunk of server.stderr.iterator({ destroyOnReturn: false })) {
    boot += chunk.toString()
    if (boot.includes('http://127.0.0.1:')) break
  }
  const addr = boot.match(/http:\/\/127.0.0.1:\d+/)?.[0]
  const code = boot.match(/一次性设置码 (\S+)/)?.[1]
  assert.ok(addr && code, 'server did not start')
  const browser = await chromium.launch({
    args: ['--disable-gpu'],
    executablePath: process.env.BQ_NATIVE_CHROMIUM || undefined,
  })
  const errors = []
  async function open() {
    const page = await browser.newPage({ viewport: { width: 1380, height: 960 } })
    page.setDefaultTimeout(7000)
    page.on('pageerror', (e) => errors.push(String(e)))
    page.on('response', (res) => {
      const path = new URL(res.url()).pathname
      if (!res.ok() && path.startsWith('/api/') && !(res.status() === 401 && path.startsWith('/api/session')))
        errors.push(res.status() + ' ' + path)
    })
    page.on('console', (message) => {
      if (message.type() === 'error' && !message.text().includes('Failed to load resource'))
        errors.push(message.text())
    })
    await page.goto(addr)
    await page.getByText('登录工作台').waitFor()
    return page
  }
  const button = (page, name) => page.getByRole('button', { name, exact: true })
  const setup = async (page, alias, code) => {
    await button(page, '首次登录或重置密码').click()
    await page.getByLabel('登录名').fill(alias)
    await page.getByLabel('一次性设置码').fill(code)
    await page.getByLabel('新密码', { exact: true }).fill('temporary-password')
    await page.getByLabel('确认新密码').fill('temporary-password')
    if (alias === 'owner') {
      const language = page.getByLabel('界面语言')
      assert.deepEqual(await language.locator('option').evaluateAll((opts) => opts.map((o) => o.value)), [
        'auto',
        'zh-CN',
        'en',
      ])
      await language.selectOption('en')
      assert.equal(await page.getByLabel('Username', { exact: true }).inputValue(), alias)
      await button(page, 'Save and sign in').click()
      await button(page, 'Sign out').waitFor()
      await button(page, 'Settings').click()
      assert.equal(await page.getByLabel('Interface language', { exact: true }).inputValue(), 'en')
      await page.getByLabel('Interface language', { exact: true }).selectOption('zh-CN')
      await page.locator('nav .nav-btn[title="对话"]').click()
    } else await button(page, '保存并登录').click()
    await button(page, '退出登录').waitFor()
    await page.locator('.pane').getByRole('textbox').last().waitFor()
  }
  let page
  try {
    page = await open()
    await setup(page, 'owner', code)
    if (scheduler) {
      await scheduler.verify(page, home)
      assert.deepEqual(errors, [])
      return
    }
    const drop = () =>
      page.locator('main.chat').evaluate((el) => {
        const raw = new Uint8Array(24)
        raw.set([71, 71, 85, 70, 3, 0, 0, 0, 1])
        const transfer = new DataTransfer()
        transfer.items.add(new File([raw], 'browser-q4.gguf'))
        el.dispatchEvent(new DragEvent('drop', { dataTransfer: transfer, bubbles: true, cancelable: true }))
      })
    let uploads = 0,
      loads = 0
    page.on('request', (r) => {
      if (r.url().includes('/api/models/gguf-drop')) uploads++
      if (r.url().endsWith('/api/inference/load')) loads++
    })
    await drop()
    const dropped = page.getByLabel('拖入的模型')
    await button(dropped, '确认复制').waitFor()
    await button(dropped, '取消选择').click()
    assert.equal(uploads, 0)
    await drop()
    await button(dropped, '确认复制').click()
    await dropped.getByText(/已复制到模型库/).waitFor()
    await button(dropped, '仅选择').click()
    await page.locator('button.choose').getByText('browser-q4.gguf', { exact: true }).waitFor()
    assert.equal(uploads, 1)
    assert.equal(loads, 0)
    await button(page, '模型库').click()
    await button(page, '扫描目录').click()
    const scan = page.getByRole('dialog', { name: '模型扫描目录' })
    await button(scan, '选择').click()
    const folder = page.getByRole('dialog', { name: '选择模型扫描目录' })
    const filter = folder.getByLabel('筛选子目录', { exact: true })
    await filter.fill('Sample Mo')
    await filter.press('Tab')
    assert.equal(await filter.inputValue(), 'Sample Models')
    await filter.press('ArrowDown')
    await filter.press('Enter')
    await folder.getByText(/当前目录有.*1.*个模型文件/).waitFor()
    await filter.press('Backspace')
    await folder.getByRole('option', { name: 'Sample Models' }).waitFor()
    await folder.getByLabel('显示隐藏项').check()
    await folder.getByRole('option', { name: '.hidden-models' }).waitFor()
    await filter.fill(path.join(folders, 'Sample Models'))
    await filter.press('Enter')
    await folder.getByText(/当前目录有.*1.*个模型文件/).waitFor()
    await folder.getByTitle('新建目录').click()
    await folder.getByPlaceholder('新目录名称').fill('New folder')
    await button(folder, '创建').click()
    await folder.locator('.path').filter({ hasText: 'New folder' }).waitFor()
    await button(folder, '使用当前目录').click()
    await folder.waitFor({ state: 'hidden' })
    assert.equal(await scan.getByLabel('扫描位置').inputValue(), path.join(folders, 'Sample Models', 'New folder'))
    await button(scan, '浏览服务端').click()
    await button(scan, '清空最近位置').click()
    await button(scan, '清空最近位置').waitFor({ state: 'hidden' })
    await button(scan, '关闭').click()
    await page.goto(addr + '/runtime')
    await page.getByRole('heading', { name: '服务端训练环境' }).waitFor()
    await page.getByRole('heading', { name: '更多推理引擎' }).waitFor()
    await page.getByLabel('安装目标').selectOption('cpu')
    assert.equal(await page.getByLabel('安装目标').inputValue(), 'cpu')
    await page.getByText(/CPU 训练通常耗时较长/).waitFor()
    await page
      .getByText(/工作区可用空间/)
      .first()
      .waitFor()
    assert.equal(await button(page, '停止').count(), 0)
    await button(page, '设置').click()
    await button(page, '代码沙盒').click()
    await page.getByText('尚未添加受信任的文件夹。').waitFor()
    page.once('dialog', (d) => d.accept())
    await button(page, '添加文件夹').click()
    const trusted = page.getByRole('dialog', { name: '关联服务端文件夹' })
    const input = trusted.getByLabel('筛选子目录', { exact: true })
    await input.fill(path.join(folders, 'Sample Models', 'New folder'))
    await input.press('Enter')
    await trusted.locator('.path').filter({ hasText: 'New folder' }).waitFor()
    page.once('dialog', (d) => d.accept())
    await button(trusted, '使用当前目录').click()
    await page.locator('.trusted code').filter({ hasText: 'New folder' }).waitFor()
    await button(page, '对话').click()
    await button(page, '推理参数').click()
    const params = page.getByRole('dialog', { name: '推理参数' })
    await button(params, '工具与检索').click()
    await params.getByLabel('允许模型使用工具').check()
    await params.getByLabel(/代码与文件工具/).check()
    await params.getByLabel('受信任的文件夹').selectOption({ index: 1 })
    await params.getByText(/仅本次对话使用/).waitFor()
    await page.keyboard.press('Escape')
    await button(page, '设置').click()
    await button(page, '代码沙盒').click()
    page.once('dialog', (d) => d.accept())
    await button(page, '移除信任').click()
    await page.getByText('尚未添加受信任的文件夹。').waitFor()
    assert.ok(fs.statSync(path.join(folders, 'Sample Models', 'New folder')).isDirectory())
    await button(page, '账户与权限').click()
    await button(page, '添加成员').click()
    await page.getByLabel('成员名称').fill('webtest')
    await button(page, '保存成员').click()
    await button(page, '签发设置码').click()
    await button(page, '生成设置码').click()
    await button(page, '复制一次性设置码').waitFor()
    const token = await page.locator('dialog code').last().innerText()
    await button(page, '完成').click()
    const member = await open()
    await setup(member, 'webtest', token)
    await button(member, '模型库').click()
    await member.getByText('我的模型库').waitFor()
    await member.getByLabel('Hugging Face 仓库').fill('fixture/tiny')
    await button(member, '数据集').click()
    await member.getByText('本地数据', { exact: true }).first().waitFor()
    await button(member, '资源库').click()
    await member.getByRole('heading', { name: '资源库' }).first().waitFor()
    assert.equal(await member.getByTitle('存储位置').count(), 0)
    await button(member, '多媒体').first().click()
    await member.getByText('模型加载选项', { exact: true }).first().waitFor()
    await button(member, '训练').first().click()
    await member.locator('.ft-main').first().waitFor()
    await button(member, '设置').click()
    await button(member, 'API 密钥').click()
    await member.getByText('OpenAI 兼容接口', { exact: true }).waitFor()
    assert.equal(await button(member, 'API 监控').count(), 0)
    await button(member, '设置').click()
    await button(member, '账户与权限').click()
    await member.getByLabel('当前密码').fill('temporary-password')
    await member.getByLabel('新密码', { exact: true }).fill('new-long-password')
    await member.getByLabel('确认新密码').fill('new-long-password')
    await button(member, '更新登录信息').click()
    await member.getByText(/登录信息已更新/).waitFor()
    await button(member, '退出登录').click()
    await member.getByText('登录工作台').waitFor()
    await member.getByLabel('登录名').fill('webtest')
    await member.getByLabel('密码', { exact: true }).fill('new-long-password')
    await button(member, '登录').click()
    await button(member, '退出登录').waitFor()
    await button(page, '刷新状态').click()
    await page.getByText(/在线会话 · 2/).waitFor()
    page.once('dialog', (d) => d.accept())
    await button(page, '停用').click()
    await member.getByText('登录工作台').waitFor({ timeout: 12000 })
    assert.deepEqual(errors, [])
    console.log('Web setup, login, password rotation, member suspension and session invalidation OK')
  } catch (e) {
    if (page) {
      console.error((await page.locator('body').innerText()).replace(/[a-zA-Z0-9_-]{26,}/g, '***').slice(-700))
    }
    console.error(errors)
    throw e
  } finally {
    await browser.close()
  }
}
run()
  .catch((e) => {
    console.error(e)
    process.exitCode = 1
  })
  .finally(async () => {
    if (server.exitCode === null) server.kill('SIGTERM')
    await done
    fs.rmSync(home, { recursive: true, force: true })
  })
