const assert = require('node:assert/strict')
module.exports = async function (page, requests, errors) {
  const button = (name, parent = page) => parent.getByRole('button', { name, exact: true })
  const dlg = page.getByRole('dialog').last()
  const pick = async (name) => {
    await button('添加提供商').click()
    await dlg.locator('.service').first().waitFor()
    assert.equal(await dlg.locator('.service').count(), 32)
    await dlg.getByPlaceholder('搜索名称').fill(name)
    await dlg.locator('.service').filter({ hasText: name }).first().click()
  }
  const close = () => dlg.locator('header button[title="关闭"]').first().click()
  const save = () => page.locator('button[form="provider-form"]').click()
  await page.locator('button[title="设置"]').first().click()
  await button('模型提供商', page.locator('nav.options')).click()
  await pick('OpenRouter')
  await dlg.locator('input[type="url"]').fill(process.env.BQ_TEST_ENDPOINT)
  await save()
  await button('同步模型信息').click()
  await page.locator('summary').filter({ hasText: '模型能力与价格' }).click()
  await page.getByText('Fixture display', { exact: true }).waitFor()
  await page.getByText('输入 $1.2', { exact: true }).waitFor()
  await page.getByText('输出 $3', { exact: true }).waitFor()
  await pick('ChatGPT')
  assert.equal(await dlg.locator('input[type="url"]').count(), 0)
  await save()
  await button('继续使用 ChatGPT 登录').click()
  await button('打开登录页').waitFor()
  await dlg.getByPlaceholder('浏览器无法返回时粘贴回调地址').waitFor()
  const cancelled = page.waitForResponse(
    (r) => r.url().includes('/oauth/flows/') && r.request().method() === 'DELETE' && r.ok()
  )
  await Promise.all([close(), cancelled])
  await pick('GitHub Copilot')
  await dlg.getByLabel('GitHub OAuth 应用客户端 ID').fill('synthetic-client')
  await save()
  await button('设备代码登录').waitFor()
  assert.equal(await button('继续使用 ChatGPT 登录').count(), 0)
  await close()
  await pick('Claude Code')
  await dlg.getByText(/请先在终端安装并登录/).waitFor()
  await button('检查 Claude Code 登录状态', dlg).click()
  await dlg.getByText(/已登录.*claude.ai/).waitFor()
  assert.equal(await dlg.getByText(/private@example/).count(), 0)
  await dlg.getByPlaceholder('每行一个').first().fill('claude-sonnet-4-6')
  await dlg.locator('summary').filter({ hasText: '上下文与高级设置' }).click()
  await dlg.getByLabel('输出上限').fill('128')
  await save()
  await page.locator('#provider-form').waitFor({ state: 'hidden' })
  await button('开发者模式', page.locator('nav.options')).click()
  const video = page.getByLabel('允许在 CPU 上生成视频')
  const cli = page.getByLabel('允许本机 Claude Code 连接')
  const set = async (box) => {
    await Promise.all([
      page.waitForResponse(
        (r) => r.url().endsWith('/settings/developer') && r.request().method() === 'PUT' && r.ok()
      ),
      box.click(),
    ])
  }
  await set(video)
  await page.waitForFunction(() => document.querySelector('section.panel input[type=checkbox]:checked'))
  assert.ok(await video.isChecked())
  await set(video)
  await set(cli)
  await button('检查 Claude Code 登录状态').waitFor({ state: 'hidden' })
  await button('模型提供商', page.locator('nav.options')).click()
  await button('在开发者模式中开启').click()
  assert.equal(await cli.isChecked(), false)
  await set(cli)
  await button('检查 Claude Code 登录状态').waitFor()
  assert.ok([...requests].some((x) => x.endsWith('/catalog')))
  assert.deepEqual(
    errors.filter((x) => x !== '404 /api/data-recipe/jobs/current'),
    []
  )
  console.log(
    '32 provider presets, price and context sync, account-specific login controls and cancellation passed'
  )
}
