const assert = require('node:assert/strict')
module.exports = async function (page, state, requests, errors) {
  page.setDefaultTimeout(4500)
  const dlg = page.getByRole('dialog')
  const pick = page.locator('button.choose')
  const headers = {
    'access-control-allow-origin': 'http://localhost:34115',
    'access-control-allow-headers': '*',
    'access-control-allow-methods': 'GET',
  }
  let lookups = 0
  const prefix = 'test/models-gguf'
  await page.route('**/api/inference/models?picker=true', (route) =>
    route.fulfill({
      headers,
      json: {
        capacity: { total: 1000, ram: 1000, available: 500, vram: 0 },
        data: ['Q4', 'Q5'].map((q, i) => ({
          id: '/fixture/path/' + q + '.gguf',
          display_name: 'Demo ' + q,
          repo_id: prefix,
          model_format: 'gguf',
          quant: q,
          loaded: !i,
          is_gguf: true,
          engine: 'llama.cpp',
          memory: {
            weights_bytes: 300,
            kv_bytes: 100,
            draft_bytes: 40,
            total_bytes: 500,
            n_ctx: 1024,
            kv_estimable: true,
          },
        })),
      },
    })
  )
  await page.route('**/api/hub/gguf-variants?*', (route) => {
    const u = new URL(route.request().url())
    assert.equal(u.searchParams.get('repo_id'), prefix)
    assert.equal([...u.searchParams.keys()].length, 1)
    lookups++
    return route.fulfill({
      headers,
      json: {
        variants: [
          { quant: 'Q4', downloaded: true },
          { quant: 'Q8', size_bytes: 9999 },
          { quant: 'Q3', size_bytes: 240 },
        ],
      },
    })
  })
  await pick.click()
  const family = dlg.locator('button.family')
  await family.waitFor()
  assert.equal(await dlg.locator('.model').count(), 0)
  await family.click()
  assert.equal(await dlg.locator('.model').count(), 2)
  assert.equal(await dlg.locator('.space-meter').count(), 2)
  assert.ok((await dlg.locator('.space-meter').first().getAttribute('title')).includes('草稿模型 40 B'))
  assert.equal(lookups, 0)
  await dlg.getByText('只看已加载', { exact: true }).click()
  assert.equal(await dlg.locator('.model').count(), 1)
  await dlg.getByText('显示所有模型', { exact: true }).click()
  await dlg.getByTitle('选择器显示设置').click()
  const panel = page.locator('.picker-options')
  await panel.getByLabel('在线查询未下载的量化版本').check()
  await panel.getByLabel('隐藏已知超出容量的模型').check()
  await panel.getByLabel('展开本机 GGUF 量化版本').check()
  await panel.getByLabel('宽度（px）').fill('750')
  await panel.getByLabel('列表高度（px）').fill('460')
  await panel.getByLabel('文字与图标大小（%）').fill('110')
  await panel.getByLabel('单色模型图标').check()
  await page.locator('.nav-btn[title="对话"]').click()
  await pick.click()
  await dlg.locator('.model').filter({ hasText: 'Q3' }).waitFor()
  assert.equal(await dlg.locator('.model').count(), 3)
  assert.equal(await dlg.locator('.model').filter({ hasText: 'Q8' }).count(), 0)
  assert.equal(await dlg.locator('.picker.monoIcons').count(), 1)
  assert.equal(await dlg.evaluate((el) => el.style.width), '750px')
  assert.equal(lookups, 1)
  await dlg.locator('.model').filter({ hasText: 'Q3' }).click()
  await dlg.waitFor({ state: 'hidden' })
  assert.equal(
    [...requests].some((s) => s.endsWith('/inference/load')),
    false
  )
  assert.deepEqual(errors, [])
  console.log('Model picker grouping, memory totals, online opt-in, fit filter and sizing passed')
}
