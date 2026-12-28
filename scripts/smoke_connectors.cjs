const assert = require('node:assert/strict')

module.exports = async function (page, requests, errors) {
  const btn = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  const text = (value) => page.getByText(value, { exact: true }).first()
  const dlg = page.getByRole('dialog').last()
  const close = () => dlg.locator('button[title="关闭"]').first().click()
  const tab = (name) => page.locator('.tabs-row button').filter({ hasText: name }).first().click()
  const panel = (name) =>
    page
      .locator('.panel')
      .filter({ has: page.getByRole('heading', { name, exact: true }) })
      .last()
  await page.locator('button[title="更多工具"]').click()
  await text('连接器').click()
  await tab('应用目录')
  await text('Gmail').waitFor()
  assert.equal(await page.locator('.panel.card').count(), 26)
  await btn('连接', panel('Gmail')).click()
  await text('从 Google 桌面客户端 JSON 填写').click()
  await page
    .getByPlaceholder('粘贴客户端 JSON')
    .fill(JSON.stringify({ installed: { client_id: 'fixture-id', client_secret: 'fixture-client-secret' } }))
  await btn('读取配置').click()
  assert.equal(await page.getByLabel('OAuth 客户端 ID').inputValue(), 'fixture-id')
  assert.equal(await page.getByPlaceholder('粘贴客户端 JSON').inputValue(), '')
  await close()
  await btn('导入').click()
  const chooser = page.waitForEvent('filechooser')
  await btn('选择或拖入 JSON、TOML、YAML 配置').click()
  await (
    await chooser
  ).setFiles({
    name: 'custom.toml',
    mimeType: 'text/plain',
    buffer: Buffer.from('[mcp_servers.fromfile]\nurl="https://example.invalid/fixture"\n'),
  })
  await btn('仅导入此项').click()
  await panel('fromfile').waitFor()
  assert.equal(await panel('fromfile').getByRole('checkbox').isChecked(), false)
  await btn('导入').click()
  await btn('查找其他应用的本地配置').click()
  await text('localfixture').waitFor()
  await btn('导入', dlg).click()
  await panel('localfixture').waitFor()
  await btn('导入').click()
  await page
    .getByPlaceholder(/粘贴服务器地址/)
    .fill(
      JSON.stringify({
        mcpServers: {
          pasted: { url: 'https://example.invalid/mcp', headers: { Authorization: 'Bearer fixture-key' } },
        },
      })
    )
  await btn('解析配置').click()
  await text('pasted').waitFor()
  await btn('导入全部配置').click()
  await panel('pasted').waitFor()
  await btn('添加服务器').click()
  await page.getByLabel('连接器名称').fill('本地模拟授权')
  await page.getByLabel('服务器地址').fill(process.env.BQ_TEST_ENDPOINT + '/mcp')
  await page.getByLabel('使用 OAuth 登录').check()
  const pending = page.waitForResponse((r) => r.url().endsWith('/oauth/start') && r.request().method() === 'POST')
  await btn('保存并登录').click()
  const flow = await (await pending).json()
  const url = new URL(flow.authorization_url)
  assert.equal(url.origin, process.env.BQ_TEST_ENDPOINT)
  const cb = new URL(flow.redirect_uri)
  cb.searchParams.set('code', 'fixture-code')
  cb.searchParams.set('state', url.searchParams.get('state'))
  await text('浏览器没有完成跳转').click()
  await page.getByPlaceholder('粘贴浏览器返回的完整回调地址').fill(cb.toString())
  await btn('完成授权').click()
  await text('已登录').waitFor()
  await btn('检查全部').click()
  await text('可用 · 1 个工具').waitFor()
  const auth = panel('本地模拟授权')
  await btn('刷新工具', auth).click()
  await text('fixture_read').waitFor()
  await btn('打开交互面板').click()
  await page
    .getByText(/deny-this/)
    .first()
    .waitFor()
  await btn('拒绝', dlg).click()
  await page
    .getByText(/after-rejection/)
    .first()
    .waitFor()
  await btn('允许一次', dlg).click()
  await text('应用想打开外部地址').waitFor()
  await btn('拒绝', dlg).click()
  await btn('拒绝', dlg).waitFor({ state: 'hidden' })
  const released = page.waitForResponse(
    (r) => r.url().endsWith('/ui-close') && r.ok() && r.request().method() === 'POST'
  )
  await close()
  await released
  await close()
  await btn('工具权限', auth).click()
  await dlg.locator('select.perm').selectOption('ask')
  await btn('保存权限').click()
  await text('工具权限已保存').waitFor()
  await btn('退出登录', auth).click()
  await text('未登录').waitFor()
  await btn('登录', auth).click()
  await btn('取消登录').click()
  await btn('清除应用数据').click()
  await text('已清除连接器凭据与工具授权').waitFor()
  assert.equal(await auth.getByRole('checkbox').isChecked(), false)
  await panel('pasted').locator('[title="删除"]').click()
  await panel('pasted').waitFor({ state: 'detached' })
  await tab('本地工具')
  const blender = page.locator('.panel.list .between').filter({ hasText: 'Blender' }).first()
  await btn('配置', blender).click()
  await dlg.getByLabel('连接方式').selectOption('bridge')
  await dlg.getByLabel('启用连接器').check()
  await btn('保存连接').click()
  await panel('Blender').waitFor()
  await btn('预览', panel('Blender')).click()
  async function pair() {
    await btn('生成配对码').click()
    const code = await page.getByLabel('临时配对码').inputValue()
    assert.match(code, /^[0-9]{1,5}-[0-9a-f]{48}$/)
    const [port, key] = code.split('-')
    const request = async (path, secret, data) => {
      const res = await fetch('http://127.0.0.1:' + port + path, {
        method: 'POST',
        headers: { Authorization: 'Bearer ' + secret, 'Content-Type': 'application/json' },
        body: JSON.stringify(data),
      })
      assert.equal(res.status, 200)
      return res.json()
    }
    const grant = await request('/pair', key, { editor: 'blender' })
    await request('/tick', grant.token, { scene: 'Synthetic scene' })
    await text('Synthetic scene').waitFor()
    assert.equal(await page.getByLabel('临时配对码').count(), 0)
    return (data) => request('/tick', grant.token, data)
  }
  const tick = await pair()
  const moving = page.waitForResponse(
    (r) => r.url().includes('/blender/preview/') && r.request().method() === 'POST' && r.ok()
  )
  await page.locator('.editor-preview button[title="聚焦"]').click()
  await moving
  const { command } = await tick({})
  assert.equal(command.arguments.kind, 'focus')
  await tick({ reply: { id: command.id, result: { ok: true } } })
  await btn('关闭预览').click()
  await page.locator('nav .nav-btn[title="对话"]').click()
  await btn('编辑器预览').click()
  await pair()
  await btn('在本对话启用场景工具').click()
  await page
    .getByText(/MCP · 1/)
    .first()
    .waitFor()
  await btn('关闭预览').click()
  assert.ok(requests.has('/api/mcp/servers/oauth/complete'))
  assert.ok(requests.has('/api/mcp/servers/import/local'))
  assert.deepEqual(
    errors.filter((x) => x !== '404 /api/data-recipe/jobs/current'),
    []
  )
  console.log('Connector catalog, import, OAuth, refresh, permissions and revocation passed')
}
