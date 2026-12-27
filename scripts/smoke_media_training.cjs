const path = require('node:path')
const assert = require('node:assert/strict')
module.exports = async function verifyMediaTrain(page, state, requests, errors) {
  const button = (name) => page.getByRole('button', { name, exact: true }).first()
  const wait = (endpoint) =>
    page.waitForResponse(
      (r) => r.request().method() === 'POST' && r.url().startsWith(state.base + '/api/' + endpoint)
    )
  try {
    await page.locator('nav .nav-btn[title="训练"]').click()
    await page.getByLabel('任务类型').first().selectOption('diffusion')
    await page.getByLabel('模型系列').first().selectOption('sd15')
    await page.getByLabel('基础模型', { exact: true }).fill(path.join(state.home, 'tiny-sd'))
    await button('下一步').click()
    await button('示例集').click()
    const example = wait('train/diffusion/dataset/import-example')
    await button('导入素材').click()
    const meta = await (await example).json()
    assert.equal(meta.image_count, 12)
    assert.equal(meta.caption_count, 12)
    await button('下一步').click()
    for (const [name, value] of Object.entries({ train_steps: '1', resolution: '64', lora_rank: '2' }))
      await page.locator('input[name="' + name + '"]').fill(value)
    await button('下一步').click()
    const start = wait('train/diffusion/start')
    await button('开始训练').click()
    assert.ok((await (await start).json()).job_id)
    await page.getByRole('heading', { name: '训练监控' }).waitFor()
    await page.getByText('已完成', { exact: true }).first().waitFor({ timeout: 30000 })
    await button('查看训练记录').click()
    await button('试用适配器').waitFor()
    await page.getByTitle('重命名', { exact: true }).click()
    const edit = page.getByPlaceholder('清空使用默认名称')
    await edit.fill('本机样本测试')
    await edit.press('Enter')
    await page.getByRole('heading', { name: '本机样本测试', exact: true }).waitFor()
    assert.deepEqual(errors, [])
    console.log('Offline Vue image training → synthetic captions → Go → Diffusers → saved adapter passed')
  } catch (e) {
    console.error((await page.locator('.pane').innerText()).slice(-1000), errors, [...requests].slice(-9))
    throw e
  }
}
