const assert = require('node:assert/strict')
module.exports = async function (page, state, errors, send) {
  page.setDefaultTimeout(7000)
  const nav = (title) => page.locator('.nav-btn[title="' + title + '"]')
  const btn = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  const dlg = page.getByRole('dialog')
  const field = page.getByLabel('消息内容', { exact: true })
  const settings = async () => {
    await nav('设置').click()
    await btn('对话偏好').click()
    await page.locator('.chat-options fieldset:enabled').waitFor()
  }
  const api = (path, body, method) =>
    page.evaluate(
      async ({ path, body, method, base }) => {
        const r = await fetch(base + '/api/' + path, {
          method: method || (body ? 'POST' : 'GET'),
          headers: body ? { 'content-type': 'application/json' } : {},
          body: JSON.stringify(body),
        })
        if (!r.ok) throw Error(path + ' ' + r.status)
        return r.json()
      },
      { path, body, method, base: state.base }
    )
  const set = async (name, checked = true) => page.getByLabel(name).setChecked(checked)
  const apply = async () => {
    await page.locator('button[form=chat-settings]').click()
    await dlg.waitFor({ state: 'hidden' })
  }
  const turn = async (text, n) => {
    await send(text)
    await page
      .locator('article[data-turn]')
      .nth(n * 2 - 1)
      .locator('button[aria-label="重新生成"]:enabled')
      .waitFor()
  }
  const choose = async (name) => {
    await page.locator('button.choose').click()
    await dlg.locator('button.model[title="' + name + '"]').click()
  }
  await settings()
  await set('新对话默认为临时对话')
  await set('按模型记住推理设置')
  await set('默认在项目内共享新附件')
  await set('关闭标签页后继续生成', false)
  await set('显示回复模型', false)
  await set('在回复下方直接显示编辑按钮', false)
  await set('折叠回复中的 HTML 代码')
  await set('显示菜单说明')
  await set('生成图片', true)
  await page.getByLabel('分区名称').first().fill('资料区')
  await page.getByLabel('分区名称').first().press('Tab')
  await page.getByLabel('从资料库添加').locator('../..').locator('[title="上移"]').click()
  await page.getByLabel('长文本转为附件的字符数').fill('5')
  const saved = page.waitForResponse(
    (r) => r.url().includes('/api/chat/settings') && r.request().method() === 'PUT'
  )
  await btn('保存对话偏好').click()
  assert.equal((await (await saved).json()).settings.continueOnClose, false)
  await page.addInitScript(() => {
    window.runtime = {
      EventsOn: () => () => {},
      OnFileDrop: (fn, useTarget) => {
        if (useTarget) window.nativeDrop = fn
      },
      OnFileDropOff: () => {
        delete window.nativeDrop
      },
    }
  })
  await page.reload()
  await page.locator('.temporary').waitFor()
  await page.waitForFunction(() => !!window.nativeDrop)
  assert.equal(
    await page
      .locator('main.chat')
      .evaluate((el) => getComputedStyle(el).getPropertyValue('--wails-drop-target').trim()),
    'drop'
  )
  const before = await api('inference/status')
  const pathGGUF = process.env.BQ_TEST_DROP
  await page.evaluate((path) => window.nativeDrop(0, 0, [path]), pathGGUF)
  const dropArea = page.getByLabel('拖入的模型')
  await dropArea.getByText('drop-q4.gguf', { exact: true }).waitFor()
  await btn('取消选择', dropArea).click()
  await dropArea.waitFor({ state: 'hidden' })
  await page.evaluate((path) => window.nativeDrop(0, 0, [path]), pathGGUF)
  await btn('仅选择', dropArea).click()
  await page.locator('button.choose').getByText('drop-q4.gguf', { exact: true }).waitFor()
  assert.deepEqual((await api('inference/status')).serving, before.serving)
  assert.equal(await page.locator('.attached').count(), 0)
  await choose('demo-model')
  const pixels = await page.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 80
    canvas.height = 54
    const c = canvas.getContext('2d')
    const sample = (color) => {
      c.fillStyle = color
      c.fillRect(0, 0, 80, 54)
      return canvas.toDataURL().split(',')[1]
    }
    window.go.main.App.SavePNG = async (name, data) => {
      window.savedImage = { name, data }
      return true
    }
    Object.defineProperty(navigator, 'clipboard', {
      value: {
        write: async (items) => {
          const raw = await items[0].getType('image/png')
          window.copiedImage = Array.from(new Uint8Array(await raw.arrayBuffer()))
        },
        writeText: async (text) => {
          window.testClipboard = text
        },
      },
      configurable: true,
    })
    return [sample('#117755'), sample('#662266')]
  })
  await page
    .locator('.composer input[type=file]')
    .first()
    .setInputFiles(
      pixels.map((v, i) => ({
        name: 'draft' + i + '.png',
        buffer: Buffer.from(v, 'base64'),
        mimeType: 'image/png',
      }))
    )
  const photos = page.locator('.attached img[data-picture]')
  await photos.nth(1).waitFor()
  await photos.first().click()
  const viewer = page.locator('.photo-viewer')
  await viewer.getByText('80 × 54').waitFor()
  await viewer.getByTitle('放大', { exact: true }).click()
  assert.equal(await viewer.getByTitle('原始尺寸').innerText(), '130%')
  await page.keyboard.press('ArrowRight')
  await viewer.getByText('draft1.png', { exact: true }).waitFor()
  await viewer.getByTitle('复制图片').click()
  await page.waitForFunction(() => !!window.copiedImage)
  assert.deepEqual(await page.evaluate(() => window.copiedImage), [...Buffer.from(pixels[1], 'base64')])
  await viewer.getByTitle('下载图片').click()
  await page.waitForFunction(() => !!window.savedImage)
  assert.deepEqual(await page.evaluate(() => window.savedImage), { name: 'draft1.png', data: pixels[1] })
  await viewer.getByTitle('从消息中移除').click()
  await viewer.getByText('draft0.png', { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  await viewer.waitFor({ state: 'hidden' })
  assert.equal(await photos.count(), 1)
  await page.getByRole('button', { name: '移除 draft0.png', exact: true }).click()
  await photos.waitFor({ state: 'hidden' })

  const menu = page.locator('.add-menu')
  const openMenu = async () => {
    await btn('添加附件和工具').click()
    await menu.waitFor()
  }
  await openMenu()
  await menu.getByText('资料区', { exact: true }).waitFor()
  assert.equal(await menu.locator('button:focus').getAttribute('aria-label'), '从资料库添加')
  assert.equal(await btn('代码工具', menu).count(), 0)
  assert.equal(await btn('电脑操作', menu).count(), 0)
  assert.equal(await btn('生成图片', menu).count(), 1)
  await page.keyboard.press('ArrowDown')
  assert.equal(await menu.locator('button:focus').getAttribute('aria-label'), '添加图片和文件')
  await page.keyboard.press('End')
  await page.keyboard.press('ArrowRight')
  await btn('自定义菜单', menu).waitFor()
  await page.keyboard.press('ArrowLeft')
  await btn('添加图片和文件', menu).waitFor()
  await page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden' })
  await page.evaluate(async (base) => {
    const body = new FormData()
    body.append('files', new File(['library fixture'], 'memo.txt', { type: 'text/plain' }))
    const r = await fetch(base + '/api/library/uploads', { method: 'POST', body })
    if (!r.ok) throw Error(await r.text())
  }, state.base)
  await openMenu()
  await btn('从资料库添加', menu).click()
  await dlg.locator('.files button').filter({ hasText: 'memo.txt' }).first().click()
  await page.locator('button[aria-label="移除 memo.txt"]').click()
  await field.evaluate((el) => {
    const data = new DataTransfer()
    data.setData('text/plain', '成段粘贴的内容')
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
  })
  await page.locator('button[aria-label^="移除 paste-"]').click()
  assert.equal(await field.inputValue(), '')
  await turn('save this explicitly', 1)
  assert.equal((await api('chat/threads')).threads.length, 0)
  assert.equal(await page.locator('article:not(.user) .source').count(), 0)
  await btn('保存到历史').click()
  await page.locator('.temporary').waitFor({ state: 'hidden' })
  const savedThread = (await api('chat/threads')).threads[0]
  assert.equal(savedThread.title, 'save this explicitly')
  assert.ok(savedThread.settings.memoryDisabled)
  assert.equal((await api('chat/threads/' + savedThread.id + '/messages')).messages.length, 2)
  await api('settings/chat-memory', { enabled: true, text: 'local-only-fixture' }, 'PUT')
  await send('/context')
  const ctx = page.getByRole('dialog', { name: '上下文用量与压缩' })
  await ctx.getByText('此对话已暂停记忆。').waitFor()
  assert.equal(await ctx.getByLabel('使用此对话的记忆').isChecked(), false)
  const opt = ctx.getByLabel('启用自动压缩')
  await opt.check()
  await ctx.getByLabel('自动压缩阈值（%）').fill('72')
  await ctx.getByLabel('自动压缩应用范围').selectOption('model')
  await ctx.getByLabel('使用此对话的记忆').check()
  await btn('保存上下文设置', ctx).click()
  await ctx.getByText(/已排除未允许分享/).waitFor()
  await page.keyboard.press('Escape')
  assert.equal((await api('chat/threads/' + savedThread.id + '/messages')).messages.length, 2)
  assert.deepEqual(Object.values((await api('chat/settings')).settings.compactByModel), [
    { autoCompact: true, compactPercent: 72 },
  ])
  await page.getByTitle('上下文用量与压缩', { exact: true }).click()
  await ctx.getByText(/已排除未允许分享/).waitFor()
  assert.ok(!(await ctx.innerText()).includes('local-only-fixture'))
  assert.equal(await ctx.getByLabel('自动压缩阈值（%）').inputValue(), '72')
  await ctx.getByLabel('自动压缩应用范围').selectOption('inherit')
  await ctx.getByLabel('使用此对话的记忆').uncheck()
  await btn('保存上下文设置', ctx).click()
  await ctx.getByText('此对话已暂停记忆。').waitFor()
  assert.equal(await opt.isChecked(), false)
  await page.keyboard.press('Escape')
  await openMenu()
  await btn('电脑操作', menu).waitFor()
  await page.keyboard.press('Escape')
  await btn('推理参数').click()
  const prompt = dlg.getByPlaceholder('设定回答风格、任务和约束')
  await prompt.fill('模型甲的专用提示')
  await btn('保存当前参数', dlg).click()
  await dlg.getByPlaceholder('预设名称').fill('fixture preset')
  await btn('保存', dlg).click()
  await btn('fixture preset', dlg).waitFor()
  await apply()
  await choose('other')
  await btn('推理参数').click()
  assert.equal(await prompt.inputValue(), '')
  await prompt.fill('模型乙的专用提示')
  await apply()
  await choose('demo-model')
  await btn('推理参数').click()
  assert.equal(await prompt.inputValue(), '模型甲的专用提示')
  await apply()
  await turn('fold sample', 2)
  await page.evaluate(() => {
    const app = window.go.main.App
    app.External = async (url) => {
      window.externalLink = url
    }
    app.Download = async (path, name, body) => {
      window.testDownload = { path, name, body }
      return true
    }
    app.WorkspaceFile = async (...args) => {
      window.fileAction = args
      return '/temp/example.txt'
    }
  })
  const link = page.getByRole('link', { name: 'fixture link' })
  const linkUrl = 'https://fixture.invalid/readme.txt?part=1'
  const popup = page.locator('dialog.resource-menu')
  const chooseResource = (name) => popup.getByRole('menuitem', { name, exact: true }).click()
  const showLink = () => link.click({ button: 'right' })
  await showLink()
  await popup.waitFor()
  await page.keyboard.press('End')
  assert.equal(await popup.locator('button:focus').getAttribute('role'), 'menuitemcheckbox')
  await page.keyboard.press('Home')
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  await page.waitForFunction((url) => window.externalLink === url, linkUrl)
  await showLink()
  await chooseResource('复制链接')
  assert.equal(await page.evaluate(() => window.testClipboard), linkUrl)
  await showLink()
  await chooseResource('链接另存为…')
  const savedLink = await page.evaluate(() => window.testDownload)
  assert.equal(savedLink.name, 'readme.txt')
  assert.equal(savedLink.path, '/api/browser/save-link')
  assert.deepEqual(JSON.parse(savedLink.body), { url: linkUrl, confirmed: true })
  for (const links of ['panel', 'external']) {
    await showLink()
    const state = page.waitForResponse(
      (r) => r.url().endsWith('/api/browser/data') && r.request().method() === 'POST'
    )
    await popup.getByRole('menuitemcheckbox').click()
    assert.equal((await (await state).json()).options.links, links)
    await page.waitForFunction((x) => localStorage.getItem('chat-links') === x, links)
  }
  await showLink()
  await page.keyboard.press('Escape')
  await popup.waitFor({ state: 'hidden' })
  const snippet = page.locator('.html-snippet')
  await snippet.waitFor()
  assert.equal(await snippet.locator('pre').isVisible(), false)
  await btn('展开代码', snippet).click()
  assert.equal(await snippet.locator('pre').innerText(), '<h1>local-only</h1>')
  if (process.env.BQTRAIN_BROWSER_TEST === '1') {
    await btn('预览作品', snippet).click()
    const panel = page.locator('.browser-panel')
    await panel
      .getByLabel('预览源代码')
      .fill(
        '<h2>hello</h2><script>console.log("hello-from-preview");throw Error("test-failure")</script><img src="https://preview.invalid/offline">'
      )
    await btn('运行预览', panel).click()
    await btn('查看详情', panel).click()
    await panel.locator('.console').getByText('hello-from-preview', { exact: true }).waitFor()
    await panel
      .locator('.console')
      .getByText(/test-failure/)
      .first()
      .waitFor()
    await btn('清空控制台', panel).click()
    await panel.getByText('暂无控制台消息').waitFor()
    await panel.getByTitle('关闭面板').click()
  }
  await turn('test navigation', 3)
  await turn('test navigation 4', 4)
  const rail = page.locator('.turn-nav')
  await rail.locator('.rail button').first().hover()
  await rail.getByTitle('添加书签').click()
  await rail.locator('.rail button.marked').waitFor()
  await page.locator('summary[aria-label="更多回复操作"]').last().click()
  await btn('编辑回复').last().waitFor()
  await page.keyboard.press('Escape')
  const forkTarget = page.locator('article:not(.user)[data-turn]').nth(1)
  const sourceMessage = await forkTarget.getAttribute('data-turn')
  await forkTarget.hover()
  await btn('从此处新建对话', forkTarget).click()
  const origin = btn('打开来源对话')
  await origin.waitFor()
  const forked = (await api('chat/threads')).threads.find((t) => t.forkedFromThreadId === savedThread.id)
  assert.equal(forked.forkedFromMessageId, sourceMessage)
  assert.equal(await page.locator('.fork-line').count(), 1)
  await origin.click()
  const childList = page.locator('article[data-turn="' + sourceMessage + '"] .fork-list')
  await childList.locator('summary').click()
  assert.ok((await childList.innerText()).includes(forked.title))
  await childList.locator('button').click()
  await origin.waitFor()
  await origin.click()
  await childList.waitFor()
  const path = 'chat/threads/' + savedThread.id + '/workdir/content'
  await api(path, { path: 'example.txt', text: 'file fixture <script>sample</script>', create: true }, 'PUT')
  await btn('对话资料').click()
  await btn('工作目录', dlg).click()
  const fileButton = dlg.getByRole('button', { name: 'example.txt', exact: true })
  await fileButton.click({ button: 'right' })
  await chooseResource('复制文件内容')
  await page.waitForFunction(() => window.testClipboard === 'file fixture <script>sample</script>')
  await dlg.getByTitle('文件操作').click()
  await chooseResource('复制路径')
  assert.equal(await page.evaluate(() => window.testClipboard), '/temp/example.txt')
  assert.deepEqual(await page.evaluate(() => window.fileAction), ['path', savedThread.id, '', 'example.txt'])
  await fileButton.click({ button: 'right' })
  await chooseResource('添加到新对话')
  await page.locator('.temporary').waitFor()
  await page.locator('button[aria-label="移除 example.txt"]').click()
  assert.equal(await field.inputValue(), '')
  assert.equal((await api('chat/threads')).threads.length, 2)
  await settings()
  assert.equal(await page.getByLabel('关闭标签页后继续生成').isChecked(), false)
  assert.equal(await page.getByLabel('长文本转为附件的字符数').inputValue(), '5')
  const deleted = page.waitForResponse(
    (r) => r.url().endsWith('/api/chat/threads') && r.request().method() === 'PATCH'
  )
  await btn('清除所有对话').click()
  assert.equal((await (await deleted).json()).count, 2)
  assert.deepEqual((await api('chat/threads')).threads, [])
  const prefs = (await api('chat/settings')).settings
  assert.equal(prefs.customPresets.length, 1)
  assert.equal(Object.keys(prefs.inferenceParamsByModel).length, 2)
  await nav('对话').click()
  await page.locator('.temporary').waitFor()
  assert.equal(await page.locator('article[data-turn]').count(), 0)
  assert.deepEqual(errors, [])
  console.log(
    'Temporary save, history cleanup, model-scoped parameters, paste threshold, rail, HTML folding, keyboard menu and library attachment passed'
  )
}
