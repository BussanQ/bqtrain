const assert = require('node:assert/strict')
module.exports = async (page, state, requests, errors) => {
  page.setDefaultTimeout(6500)
  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  await page.evaluate(() => {
    window.runtime = {
      ...(window.runtime || {}),
      ClipboardSetText: async (text) => {
        window.lastCopy = text
        return true
      },
    }
  })
  let count = 0
  await page.route('**/api/inference/systemone', async (route) => {
    count++
    const request = route.request().postDataJSON()
    assert.equal(request.state, '客户状态不变')
    assert.equal(request.allow_external, false)
    const answer = Object.fromEntries(
      Object.entries(request.questions).map(([id, q]) => [
        id,
        q.type === 'score'
          ? { score: 2.25, type: 'score', probabilities: { 0: 0.25, 3: 0.75 } }
          : { type: 'noul', noul: 0.75 },
      ])
    )
    if (count === 2) await new Promise((r) => setTimeout(r, 500))
    await route.fulfill({ json: { answers: answer, usage: { input_tokens: 123 } } }).catch(() => {})
  })
  await page.locator('.nav-btn[title="设置"]').click()
  await button('结构化决策', page.locator('nav.options')).click()
  const panel = page.locator('.decision')
  await panel.locator('summary').first().click()
  await button('添加选项', panel).click()
  await panel.getByLabel('选项名称 3').fill('other')
  await panel.getByLabel('选项说明 3').fill('其他情况')
  await button('JSON', panel).click()
  const raw = panel.locator('textarea')
  assert.equal(JSON.parse(await raw.inputValue()).questions.question.criteria.other, '其他情况')
  await button('表单', panel).click()
  assert.equal(await panel.getByLabel('选项名称 3').inputValue(), 'other')
  await panel.getByLabel('决策示例').selectOption('grading')
  await button('应用示例', panel).click()
  await panel.getByLabel('待判断的状态').fill('客户状态不变')
  await button('添加等级', panel).click()
  await panel.getByLabel('评分等级 4').fill('超出预期')
  await button('添加问题', panel).click()
  await panel.getByLabel('问题类型').last().selectOption('noul')
  await panel.getByLabel('问题说明').last().fill('是否完成？')
  await button('预览请求', panel).click()
  await button('复制请求体', panel).waitFor()
  assert.equal(count, 0)
  assert.equal(await button('复制为 cURL', panel).count(), 0)
  await button('开放 API').click()
  await button('设为 API 默认').click()
  await button('取消默认').waitFor()
  await button('预览请求', panel).click()
  await button('复制请求体', panel).click()
  const body = await page.evaluate(() => JSON.parse(window.lastCopy))
  assert.equal(body.state, '客户状态不变')
  assert.equal(body.questions.grade.criteria[4], '超出预期')
  await button('复制为 cURL', panel).click()
  const curl = await page.evaluate(() => window.lastCopy)
  assert.ok(curl.includes('$BQTRAIN_API_KEY') && curl.includes('/systemone'))
  assert.ok(!curl.includes(state.home))
  await panel.getByLabel('待判断的状态').press('Control+Enter')
  await panel.getByText(/等级评分 2.250/).waitFor()
  await panel
    .getByText(/75.00%/)
    .first()
    .waitFor()
  await panel.getByText(/123 输入 token/).waitFor()
  assert.equal(count, 1)
  await button('本机评分', panel).click()
  await button('取消', panel).click()
  await button('本机评分', panel).waitFor()
  await button('关闭 API').click()
  await button('开放 API').waitFor()
  assert.deepEqual(errors, [])
  console.log(
    'PASS editable criteria, JSON round trip, default model, checked request preview, cURL and simulated results'
  )
}
