const assert = require('node:assert/strict')
module.exports = async (page, requests, errors) => {
  const button = (name, scope = page) => scope.getByRole('button', { name, exact: true })
  const dialog = page.getByRole('dialog')
  await page.locator('nav [aria-controls="submenu-data"]').click()
  await page.locator('nav button[title="数据配方"]').click()
  await button('新建配方').click()
  await page.getByLabel('配方名称').fill('Local recipe validation')
  const add = async (kind, name, source) => {
    await button('添加列', page.locator('.designer .controls')).click()
    await dialog.getByLabel('生成方式', { exact: true }).selectOption(kind)
    await dialog.getByPlaceholder('instruction', { exact: true }).fill(name)
    if (kind === 'expression') await dialog.getByLabel('Jinja 表达式').fill(source)
    else {
      await dialog.getByLabel('校验器', { exact: true }).selectOption(source)
      if (source === 'typescript') {
        await dialog.getByLabel('代码形式', { exact: true }).selectOption('module')
        await dialog.getByLabel('检查模式', { exact: true }).selectOption('syntax+lint')
        await dialog.getByLabel('过滤校验失败的行并跳过后续步骤').check()
      }
      for (const check of await dialog.locator('.wrap-row input[type="checkbox"]').all()) await check.uncheck()
      await dialog.getByLabel(name + '_input', { exact: true }).check()
    }
    await button('添加到配方', dialog).click()
    await dialog.waitFor({ state: 'hidden' })
  }
  for (const [key, lang, sample] of [
    ['typed', 'typescript', 'export const year:number=2026'],
    ['record', 'json', '{"ok":true}'],
    ['notes', 'markdown', '# Hello\n~~~\nbqtrain\n~~~'],
  ]) {
    await add('expression', key + '_input', sample)
    await add('validation', key, lang)
  }
  await button('预览').click()
  await dialog.locator('input[type=number]').first().fill('3')
  await button('开始预览', dialog).click()
  await dialog.getByText(/显示列 · 6 \/ 6/).click()
  await dialog.getByLabel('typed_input', { exact: true }).uncheck()
  await dialog.getByText(/显示列 · 5 \/ 6/).waitFor()
  assert.equal(await dialog.locator('th[title="typed_input"]').count(), 0)
  await button('质量分析', dialog).click()
  await dialog.getByText(/typed · 已校验 3 行，未通过 0 行/).waitFor()
  await dialog.getByText(/record · 已校验 3 行，未通过 0 行/).waitFor()
  await dialog.getByText(/notes · 已校验 3 行，未通过 0 行/).waitFor()
  assert.ok(requests.has('/api/data-recipe/jobs'))
  // A new profile has no recoverable job yet.
  assert.deepEqual(
    errors.filter((e) => e !== '404 /api/data-recipe/jobs/current'),
    []
  )
  console.log('Recipe checks: typed modules, JSON, Markdown, analysis and sample selection')
}
