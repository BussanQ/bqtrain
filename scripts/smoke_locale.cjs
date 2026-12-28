const assert = require('node:assert/strict')
module.exports = async function (page, state, requests, errors) {
  page.setDefaultTimeout(6000)
  const draft = page.locator('textarea').first()
  const example = '模型库'
  await draft.fill(example)
  await page.locator('.nav-btn[title="设置"]').click()
  const menu = page.locator('.language-select select').first()
  await menu.selectOption('en')
  await page.locator('.nav-btn[title="Model hub"]').waitFor()
  await page.waitForFunction(() => window.nativeLanguage === 'en')
  await page.getByRole('heading', { name: 'Settings', exact: true }).waitFor()
  await page.getByRole('button', { name: 'Chat and memory', exact: true }).waitFor()
  await page.getByText('Hardware detection', { exact: true }).first().waitFor()
  const choices = page.locator('nav.options')
  const checkDiagnostic = async (english) => {
    const endpoint = '**/api/settings/developer'
    const key = '模型库_v2'
    await page.route(endpoint, (route) =>
      route.fulfill({ status: 400, json: { detail: '训练参数 ' + key + ' 超出范围' } })
    )
    await choices.getByRole('button', { name: english ? 'Developer mode' : '开发者模式', exact: true }).click()
    const expected = english ? 'Training parameter ' + key + ' out of range.' : '训练参数 ' + key + ' 超出范围'
    await page.locator('.failure').filter({ hasText: expected }).first().waitFor()
    await page.unroute(endpoint)
    assert.equal(errors.pop(), '400 /api/settings/developer')
    await choices.getByRole('button', { name: english ? 'Desktop preferences' : '桌面偏好', exact: true }).click()
  }
  await checkDiagnostic(true)
  await choices.getByRole('button', { name: 'Keyboard shortcuts', exact: true }).click()
  await page.getByTitle('Add shortcut New chat', { exact: true }).first().waitFor()
  await choices.getByRole('button', { name: 'Chat preferences', exact: true }).click()
  await page.getByLabel('Create chat titles from the first message').waitFor()
  await page.locator('nav .nav-btn[title="Chat"]').click()
  assert.equal(await draft.inputValue(), example)
  await page.reload()
  await page.locator('nav .nav-btn[title="Model hub"]').waitFor()
  await page.locator('nav .nav-btn[title="Training"]').click()
  const form = page.locator('.pane .ft')
  const model = form.getByLabel('Base model', { exact: true })
  await model.fill('模型库.git')
  await form.getByRole('button', { name: 'Next', exact: true }).click()
  await form
    .getByText(/Enter an absolute path or valid Hub model ID/)
    .first()
    .waitFor()
  assert.equal(await model.inputValue(), '模型库.git')
  await form.getByText('Check the ID', { exact: true }).waitFor()
  await form.getByRole('button', { name: 'Start with current settings', exact: true }).waitFor()
  await form.getByText('Find a base model online', { exact: true }).click()
  await form.getByLabel('Search training repositories').waitFor()
  assert.ok(!requests.has('/api/train/catalog'))
  const group = page.locator('nav [aria-controls="submenu-train"]')
  if ((await group.getAttribute('aria-expanded')) === 'false') await group.click()
  await page.locator('nav .nav-btn[title="Export"]').click()
  await page.getByRole('button', { name: 'Models and checkpoints', exact: true }).waitFor()
  await page.getByRole('button', { name: 'Image and video LoRA', exact: true }).waitFor()
  const dataMenu = page.locator('nav [aria-controls="submenu-data"]')
  if ((await dataMenu.getAttribute('aria-expanded')) === 'false') await dataMenu.click()
  await page.locator('nav .nav-btn[title="Data recipes"]').click()
  await page.getByText('Mental arithmetic', { exact: true }).waitFor()
  await page.getByText('Stratified sampling', { exact: true }).waitFor()
  await page
    .getByText(/Runs offline/)
    .first()
    .waitFor()
  await page.locator('.nav-btn[title="Settings"]').click()
  await menu.waitFor()
  assert.deepEqual(await menu.locator('option').evaluateAll((options) => options.map((o) => o.value)), [
    'auto',
    'zh-CN',
    'en',
  ])
  await menu.selectOption('auto')
  await page.waitForFunction(
    () => document.documentElement.lang === (navigator.language.startsWith('en') ? 'en' : 'zh-CN')
  )
  await menu.selectOption('zh-CN')
  await page.locator('nav .nav-btn[title="模型库"]').waitFor()
  await page.waitForFunction(() => window.nativeLanguage === 'zh-CN')
  await checkDiagnostic(false)
  assert.deepEqual(errors, [])
  console.log('UI language switching, formatted service error, persisted choice and unchanged user text verified')
}
