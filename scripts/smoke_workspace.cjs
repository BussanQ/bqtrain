// Invoked by TestNativeWorkspaceBrowser. All fixtures and requests stay on loopback.
const assert = require('node:assert/strict')
module.exports = async function verifyWorkspace(page, state, requests, errors) {
  await page.addInitScript(() =>
    localStorage.setItem('bq-prefs', JSON.stringify({ landing: 'recipes', requestStats: false }))
  )
  await page.goto('http://localhost:34115/')
  await page.evaluate((base) => {
    window.saved = []
    window.go.main.App.Download = async (path, name, body) => {
      const r = await fetch(base + path, {
        method: body ? 'POST' : 'GET',
        body: body || undefined,
        headers: body ? { 'Content-Type': 'application/json' } : {},
      })
      if (!r.ok) throw new Error('download failed')
      const bytes = await r.arrayBuffer()
      window.saved.push({ name, head: new TextDecoder().decode(bytes.slice(0, 50)) })
      return true
    }
  }, state.base)
  const click = (name) => page.getByRole('button', { name, exact: true }).first().click()
  const dialog = page.getByRole('dialog').last()
  const btn = (name) => dialog.getByRole('button', { name, exact: true }).first().click()
  const rail = (name) => page.locator('button.nav-btn[title="' + name + '"]').click()
  const template = (name) => page.locator('button.panel').filter({ hasText: name }).first().click()
  await template('口算练习')
  await click('后处理')
  await btn('转换结构')
  await btn('应用后处理')
  await click('校验')
  await page.getByText('配方结构校验通过', { exact: false }).first().waitFor()
  await click('预览')
  await btn('开始预览')
  await dialog.locator('.samples tbody tr').first().waitFor()
  const first = await dialog.locator('.samples tbody tr').first().innerText()
  assert.ok(first.includes('计算'))
  await dialog.locator('select').selectOption({ index: 1 })
  await dialog.locator('.samples thead').getByText('messages', { exact: true }).waitFor()
  await btn('JSONL')
  await page.waitForFunction(() => window.saved.length === 1)
  assert.ok((await page.evaluate(() => window.saved[0].head)).includes('messages'))
  await btn('关闭')
  await click('生成')
  await dialog.getByLabel('目标行数').fill('23')
  await btn('开始生成')
  await dialog.locator('.samples tbody tr').first().waitFor()
  await dialog.getByTitle('下一页').click()
  await dialog.getByText('第 2 / 2 页').waitFor()
  assert.equal(await dialog.locator('.samples tbody tr').count(), 3)
  await btn('Parquet')
  await page.waitForFunction(() => window.saved.length === 2)
  assert.ok((await page.evaluate(() => window.saved[1].head)).startsWith('PK'))
  await btn('质量分析')
  await dialog.getByText('有效记录 23 / 23').waitFor()
  await btn('查看数据集')
  await page.getByText('口算练习', { exact: false }).first().waitFor()
  console.log('preview, chat transform, full generation, paging, both downloads and dataset handoff passed')
  await page.reload()
  for (const name of ['分层抽样', '问答数据', '摘要提取', '编程练习', '回答评分']) {
    await template(name)
    if (name === '摘要提取') {
      await dialog.locator('input[type=file]').setInputFiles({
        name: '文档.md',
        mimeType: 'text/markdown',
        buffer: Buffer.from('项目使用本地 Go 服务生成数据。'),
      })
      await btn('应用种子')
    }
    if (name !== '分层抽样') {
      await page
        .getByRole('button', { name: /模型与工具/ })
        .first()
        .click()
      const source = dialog.locator('select').filter({ hasText: '测试回环' })
      await source.selectOption({ index: 2 })
      await dialog.locator('select').filter({ hasText: 'shell-test' }).waitFor()
      await btn('应用配置')
      console.log('saved model provider selected')
    }
    await click('预览')
    await btn('开始预览')
    await dialog.locator('.samples tbody tr').first().waitFor()
    assert.equal(await dialog.locator('.samples tbody tr').count(), 5)
    if (name === '摘要提取') assert.ok((await dialog.innerText()).includes('摘要内容'))
    if (name === '编程练习') assert.ok((await dialog.innerText()).includes('true'))
    await btn('关闭')
    await click('返回配方列表')
    console.log(name, 'preview passed')
  }
  await page.locator('.cat-table .title').filter({ hasText: '口算练习' }).click()
  await click('运行记录')
  await dialog.locator('.entry').filter({ hasText: '23 行' }).getByRole('button').click()
  await dialog.locator('.samples tbody tr').first().waitFor()
  console.log('historical dataset after changing active recipe passed')
  await btn('关闭')
  await rail('项目')
  await click('新建文件夹')
  await dialog.getByLabel('文件夹名称').fill('课程')
  await btn('保存')
  await click('新建子文件夹')
  await dialog.getByLabel('文件夹名称').fill('课程实验')
  await btn('保存')
  await page.getByRole('button', { name: '重命名或移动' }).waitFor()
  await click('新建项目')
  await page.getByPlaceholder('例如 课程助手').fill('临时项目')
  await btn('保存')
  await page.getByTitle('所有项目').click()
  const project = (p) => page.locator('.card').filter({ hasText: p }).first()
  const sample = project('临时项目')
  await sample.getByTitle('置顶项目').click()
  await sample.getByTitle('取消置顶').waitFor()
  await sample.locator('select').selectOption({ label: '课程' })
  await sample.locator('button.tile').click()
  await click('文件')
  await click('新建文本')
  await page.getByPlaceholder('说明.md').fill('hello.md')
  await page.getByPlaceholder('UTF-8 文本').fill('first')
  await btn('创建')
  await page.getByText('hello.md', { exact: true }).first().click()
  await page.getByLabel('编辑文本文件').fill('second')
  await btn('保存修改')
  await page.keyboard.press('Escape')
  await rail('资源库')
  await page
    .locator('input[type=file]')
    .first()
    .setInputFiles({ name: 'upload.txt', mimeType: 'text/plain', buffer: Buffer.from('数据文件') })
  const row = page.locator('tr').filter({ hasText: 'upload.txt' }).first()
  await row.getByTitle('收藏').click()
  await row.locator('.warning').waitFor()
  await row.getByTitle('管理资源').click()
  await dialog.locator('select').filter({ hasText: '临时项目' }).selectOption({ index: 1 })
  await btn('复制到项目')
  await page.getByText('已复制到项目', { exact: true }).first().waitFor()
  await page.keyboard.press('Escape')
  console.log('project file and library upload, favorite, copy passed')
  await rail('多媒体')
  await page.getByText('本机引擎与连接', { exact: false }).first().waitFor()

  const png = await page.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 40
    canvas.height = 32
    canvas.getContext('2d').fillRect(0, 0, 20, 28)
    return canvas.toDataURL().split(',')[1]
  })
  await page
    .locator('.gallery input[type=file]')
    .setInputFiles({ name: 'fixture.png', mimeType: 'image/png', buffer: Buffer.from(png, 'base64') })
  await page.getByLabel('查看图片', { exact: true }).first().click()
  await page.waitForFunction(() => document.querySelector('img.preview')?.naturalWidth === 40)
  await page.keyboard.press('Escape')
  console.log('gallery import and image preview passed')
  await rail('数据集')
  await page.locator('h1').filter({ hasText: '数据集' }).waitFor()
  await page.getByText('口算练习', { exact: false }).first().waitFor()

  await click('上传数据集')
  await dialog.locator('input[type=file]').setInputFiles({
    name: 'questions.jsonl',
    mimeType: 'application/jsonl',
    buffer: Buffer.from(JSON.stringify({ instruction: '本机数据集测试', output: '已读取' }) + '\n'),
  })
  await btn('开始上传')
  await dialog.getByText('本机数据集测试', { exact: false }).first().waitFor()
  for (const route of [
    'chat/projects',
    'library',
    'inference/images/gallery/import',
    'hub/datasets/upload',
    'hub/datasets/check-format',
    'data-recipe/jobs',
    'data-recipe/providers',
  ]) {
    assert.ok(requests.has('/api/' + route), route)
  }
  // A fresh workspace has no current recipe until the first run.
  assert.deepEqual(
    errors.filter((x) => x !== '404 /api/data-recipe/jobs/current'),
    []
  )
  console.log('workspace, gallery, library, dataset and recipe flows passed')
}
