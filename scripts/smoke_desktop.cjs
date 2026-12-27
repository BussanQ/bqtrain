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
    await page.locator('button[title="设置"]').first().click()
    const settings = page.locator('nav.options')
    for (const tab of [
      '对话与记忆',
      '网络与工具',
      '嵌入与语音',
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
    }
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
    assert.deepEqual(errors, [])
    console.log('Offline settings, inference keys, eight tool pages, training setup and history passed')
  } catch (e) {
    console.error((await pane.innerText()).slice(-800), errors, [...requests].slice(-16))
    throw e
  }
}
