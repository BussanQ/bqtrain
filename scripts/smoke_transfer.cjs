const assert = require('node:assert/strict')
module.exports = async function (page, state, requests, errors) {
  const btn = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  const text = (name) => page.getByText(name, { exact: true }).first()
  await page.evaluate((base) => {
    window.go.main.App.Download = async (path, name, body) => {
      if (path.includes('/stats/export')) {
        const r = await fetch(base + path)
        if (!r.ok) throw Error('CSV failed')
        window.usageCSV = await r.text()
        return true
      }
      const response = await fetch(base + path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body,
      })
      if (!response.ok) throw Error('archive failed')
      if (path.includes('format=training')) window.fixtureCorpus = await response.text()
      else window.fixtureBackup = await response.json()
      return true
    }
  }, state.base)
  await page.locator('button[title="设置"]').first().click()
  await btn('导入与导出').click()
  await btn('检测本机目录').click()
  await btn('Codex').click()
  await page.getByLabel('同时检查此来源的 MCP 服务器配置').check()
  await btn('扫描并预览').click()
  await text('测试项目聊天').waitFor()
  await text('Fixture instructions').waitFor()
  await page.getByLabel('追加到全局记忆').check()
  await page.getByLabel(/localfixture/).check()
  await page.getByLabel('自动同步所选内容').check()
  await page.getByLabel('同步间隔').selectOption('30')
  await page.getByLabel(/单独的对话/).uncheck()
  await btn('确认导入 1 条').click()
  await text('每 30 分钟').waitFor()
  await btn('暂停同步').click()
  await btn('启用同步').waitFor()
  await btn('立即同步').click()
  await page.getByText('1 条无变化', { exact: false }).first().waitFor()
  await btn('调整范围').click()
  await btn('确认导入 1 条').waitFor()
  await btn('返回', page.getByRole('dialog')).click()
  const chatData = page.locator('.chat-data')
  await btn('归档全部对话', chatData).click()
  await chatData.getByRole('button', { name: /已归档对话.*1/ }).waitFor()
  await btn('恢复全部归档对话', chatData).click()
  await chatData.getByRole('button', { name: /已归档对话.*0/ }).waitFor()
  await btn('选择导出内容').click()
  await btn('导出 1 条对话').click()
  await page.waitForFunction(() => !!window.fixtureBackup)
  const archive = await page.evaluate(() => window.fixtureBackup)
  assert.equal(archive.projects.length, 1)
  assert.equal(archive.messages.length, 2)
  assert.equal(archive.threads[0].title, '测试项目聊天')
  await page.getByRole('dialog').locator('header button[title="关闭"]').click()
  async function reviewChatData() {
    await btn('将对话用作训练数据').click()
    await btn('预览训练样本').click()
    await page.locator('.corpus .example').filter({ hasText: '测试回复' }).waitFor()
  }
  async function returnToExport() {
    await page.locator('button[title="设置"]').first().click()
    await btn('导入与导出').click()
  }
  await reviewChatData()
  await btn('导出 JSONL').click()
  await page.waitForFunction(() => !!window.fixtureCorpus)
  const row = await page.evaluate(() => JSON.parse(window.fixtureCorpus))
  assert.deepEqual(row, {
    messages: [
      { role: 'user', content: '测试项目聊天' },
      { role: 'assistant', content: '测试回复' },
    ],
  })
  await btn('加载到训练页').click()
  const dataset = page.locator('dd[title$=".jsonl"]').first()
  await dataset.waitFor()
  assert.match(await dataset.innerText(), /chats-\w+\.jsonl/)
  await returnToExport()
  await reviewChatData()
  await btn('在配方中打开').click()
  await page.getByLabel('配方名称', { exact: true }).waitFor()
  assert.match(await page.getByLabel('配方名称', { exact: true }).inputValue(), /对话训练数据/)
  await returnToExport()
  await btn('从文件或文件夹导入').click()
  const choose = page.waitForEvent('filechooser')
  await btn('选择文件夹').click()
  await (await choose).setFiles(process.env.BQ_TEST_IMPORT_FOLDER)
  await btn('导入 3 条').waitFor()
  await page.getByText('未读文件 1 · 空文件 0 · 部分可读 1').waitFor()
  await btn('导入 3 条').click()
  await page.getByRole('heading', { name: '导入完成' }).waitFor()
  await page.keyboard.press('Escape')
  await page.keyboard.press('Escape')
  await btn('个人资料与统计').click()
  await page.getByLabel('显示名称', { exact: true }).fill('示例用户')
  await page.getByLabel('希望模型怎样称呼你').fill('测试者')
  await page.getByLabel('问候语模式').selectOption('custom')
  await page.getByLabel('问候语文字').fill('今天读点什么？')
  const fixture = await page.evaluate(() => {
    const c = document.createElement('canvas')
    c.width = 48
    c.height = 48
    const ctx = c.getContext('2d')
    ctx.fillStyle = 'teal'
    ctx.fillRect(0, 0, 48, 48)
    return c.toDataURL().split(',')[1]
  })
  for (const title of ['上传头像', '上传问候图片']) {
    const receive = page.waitForResponse(
      (r) => r.request().method() === 'PUT' && r.url().includes('/api/settings/profile/')
    )
    const picker = page.waitForEvent('filechooser')
    await btn(title).click()
    await (
      await picker
    ).setFiles({ name: 'sample.png', mimeType: 'image/png', buffer: Buffer.from(fixture, 'base64') })
    assert.ok((await receive).ok())
  }
  await page.getByLabel('头像形状').selectOption('rounded')
  await btn('保存个人资料').click()
  await text('个人资料已保存').waitFor()
  await page.getByLabel('统计模式').selectOption('weekly')
  assert.ok((await page.locator('.graph.weekly button').count()) >= 52)
  await page.getByLabel('统计模式').selectOption('cumulative')
  await page.getByRole('group', { name: '累计用量' }).waitFor()
  await btn('导出 CSV').click()
  await page.waitForFunction(() => !!window.usageCSV)
  const csv = await page.evaluate(() => window.usageCSV)
  assert.ok(csv.includes('input_tokens') && !csv.includes('示例用户') && !csv.includes('单独的对话'))
  await page.reload()
  await text('今天读点什么？').waitFor()
  await page.waitForFunction(
    () =>
      document.querySelector('.greeting-image')?.naturalWidth === 48 &&
      document.querySelector('.profile-button img')?.naturalHeight === 48
  )
  await btn('个人资料与统计').click()
  assert.equal(await page.getByLabel('显示名称', { exact: true }).inputValue(), '示例用户')
  assert.equal(await page.getByLabel('头像形状').inputValue(), 'rounded')
  await btn('移除照片').click()
  await btn('移除问候图片').click()
  await page.getByRole('img', { name: '问候图片预览' }).waitFor({ state: 'detached' })
  assert.deepEqual(errors, [])
  for (const path of [
    'settings/imports',
    'settings/imports/detect',
    'settings/imports/preview',
    'settings/imports/apply',
    'settings/imports/sync',
    'chat/export',
    'chat/import-files',
  ])
    assert.ok(requests.has('/api/' + path), path)
  console.log('History transfer browser verified')
}
