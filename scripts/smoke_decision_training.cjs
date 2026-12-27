const assert = require('node:assert/strict')
const path = require('node:path')

module.exports = async function verifyDecision(page, state, requests, errors) {
  const button = (name) => page.getByRole('button', { name, exact: true }).first()
  const wait = (endpoint, method = 'POST') =>
    page.waitForResponse(
      (r) => r.request().method() === method && r.url().startsWith(state.base + '/api/' + endpoint),
      { timeout: 60000 }
    )
  try {
    await page.locator('nav .nav-btn[title="训练"]').click()
    await page.getByLabel('任务类型').first().selectOption('decision')
    await page.getByPlaceholder('组织名/模型名，或选择本地模型').fill(path.join(state.home, 'tiny-llama'))
    await page.getByLabel('决策任务').selectOption('clef')
    await page.getByLabel('决策头宽度').fill('64')
    await page.getByLabel('最大序列长度').fill('512')
    await page.getByLabel('加载精度').selectOption({ label: '16 位 · LoRA' })
    await button('下一步').click()
    await button('本地数据').click()
    const rows = ['sky', 'rose', 'ocean', 'apple'].map((name, i) =>
      JSON.stringify({
        state: { object: name },
        questions: {
          color: {
            type: 'choice',
            instructions: 'What is the color?',
            criteria: { blue: 'blue item', red: 'red item' },
          },
        },
        gold: { color: i % 2 ? 'red' : 'blue' },
      })
    )
    await page
      .locator('.paths input[type=file]')
      .first()
      .setInputFiles({
        name: 'decisions.jsonl',
        mimeType: 'application/x-ndjson',
        buffer: Buffer.from(rows.join('\n') + '\n'),
      })
    await page.getByTitle('从本次训练移除').first().waitFor()
    await button('下一步').click()
    for (const [key, value] of Object.entries({
      max_steps: '2',
      batch_size: '1',
      gradient_accumulation_steps: '1',
      lora_r: '4',
      lora_alpha: '4',
    }))
      await page.locator('input[name="' + key + '"]').fill(value)
    await button('下一步').click()
    const start = wait('train/start')
    await button('开始训练').click()
    const reply = await start
    assert.ok(reply.ok(), await reply.text())
    assert.equal(reply.request().postDataJSON().decision_head, 'clef')
    await page.getByText('已完成', { exact: true }).first().waitFor({ timeout: 60000 })
    await button('查看训练记录').click()
    await page.getByText('试用 Clef 决策模型', { exact: true }).click()
    const prediction = wait('train/decision/score')
    await button('本机评分').click()
    const result = await (await prediction).json()
    assert.ok(['blue', 'red'].includes(result.choice))
    assert.ok(Math.abs(result.probabilities.red + result.probabilities.blue - 1) < 1e-6)
    await page.getByText('模型选择 ' + result.choice, { exact: true }).waitFor()
    await button('导出成果').click()
    const info = wait('export/moe-info', 'GET')
    await button('检查模型').click()
    assert.deepEqual((await (await info).json()).decision, { layout: 'clef', adapter: true })
    await page.getByText('决策模型 · clef', { exact: true }).waitFor()
    assert.equal(await page.locator('.formats').getByText('GGUF', { exact: true }).count(), 0)
    const output = wait('export/run')
    await button('开始导出').click()
    assert.equal((await (await output).json()).phase, 'success')
    assert.deepEqual(errors, [])
    console.log('Local Clef training, history, offline scoring and adapter export passed')
  } catch (e) {
    console.error((await page.locator('.pane').innerText()).slice(-1100), errors, [...requests].slice(-8))
    throw e
  }
}
