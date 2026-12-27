// Called from TestTrainingBrowser with an offline synthetic model and dataset.
const path = require('node:path')
const assert = require('node:assert/strict')
module.exports = async function verifyTraining(page, state, requests, errors) {
  const button = (name) => page.getByRole('button', { name, exact: true }).first()
  const model = path.join(state.home, 'tiny-llama')
  const wait = (endpoint) =>
    page.waitForResponse((r) => r.url().startsWith(state.base + '/api/' + endpoint) && r.ok())
  try {
    await page.locator('nav .nav-btn[title="训练"]').click()
    await page.getByPlaceholder('组织名/模型名，或选择本地模型').fill(model)
    await button('下一步').click()
    await button('本地数据').click()
    const uploaded = wait('hub/datasets/upload')
    await page.locator('.paths input[type="file"]').first().setInputFiles(path.join(model, 'example.jsonl'))
    await uploaded
    await page.getByTitle('从本次训练移除').first().waitFor()
    await button('下一步').click()
    for (const [key, value] of Object.entries({
      max_steps: '3',
      batch_size: '1',
      gradient_accumulation_steps: '1',
    }))
      await page.locator('input[name="' + key + '"]').fill(value)
    await button('下一步').click()
    const mode = page.getByLabel('并行策略')
    await mode.selectOption('ddp')
    const preview = wait('train/parallel/plan')
    await button('检查分配').click()
    const plan = await (await preview).json()
    assert.equal(plan.world_size, 2)
    assert.equal(plan.distributed_backend, 'Gloo')
    assert.equal(plan.launcher, 'go')
    await mode.selectOption('auto')
    const start = wait('train/start')
    await button('开始训练').click()
    const job = (await (await start).json()).job_id
    assert.ok(job)
    await page.getByRole('heading', { name: '训练监控' }).waitFor()
    await page.getByText('已完成', { exact: true }).first().waitFor({ timeout: 45000 })
    await button('导出成果').click()
    const exported = wait('export/run')
    await button('开始导出').click()
    assert.equal((await (await exported).json()).phase, 'success')
    if (process.env.BQTRAIN_COMPRESSION_TEST === '1') {
      const formats = page.locator('.formats')
      await formats.getByRole('button', { name: /^LoRA/ }).click()
      await formats.getByRole('button', { name: /^合并模型/ }).click()
      const probe = page.waitForResponse((r) => r.url().endsWith('/api/export/llm-compressor-probe'), {
        timeout: 90000,
      })
      await button('检查压缩格式').click()
      assert.ok((await (await probe).json()).methods.includes('torchao_int8'))
      await button('FP16').click()
      await button('torchao INT8').click()
      await page.getByLabel('保存目录', { exact: true }).fill('compressed-int8')
      const compressed = page.waitForResponse((r) => r.url().endsWith('/api/export/run'), { timeout: 90000 })
      await button('开始导出').click()
      const reply = await compressed
      assert.equal(reply.request().postDataJSON().merged[0].compressed_method, 'torchao_int8')
      assert.equal((await reply.json()).phase, 'success')
      console.log('Go staged one local model and exported torchao INT8')
    }
    const record = wait('train/runs/' + job)
    await page.locator('nav .nav-btn[title="训练记录"]').click()
    const detail = await (await record).json()
    assert.equal(detail.run.final_step, 3)
    assert.equal(detail.run.can_resume, true)
    assert.equal(detail.metrics.loss.length, 3)
    await button('恢复训练').click()
    await page.getByRole('heading', { name: '恢复训练', exact: true }).waitFor()
    await button('下一步').click()
    await button('下一步').click()
    await page.locator('input[name="max_steps"]').fill('5')
    await button('下一步').click()
    const draft = process.env.BQTRAIN_UNSLOTH_TEST === '1'
    if (draft) {
      await page.getByLabel('微调后训练').check()
      const probe = wait('train/drafter-capability')
      await button('检查支持情况').click()
      assert.equal((await (await probe).json()).strategy, 'eagle3')
      await page.locator('input[name="max_examples"]').fill('4')
    }
    const resume = wait('train/start')
    await button('恢复训练').click()
    const resumed = await (await resume).json()
    assert.notEqual(resumed.job_id, job)
    await page.getByRole('heading', { name: '训练监控' }).waitFor()
    await page.getByText('已完成', { exact: true }).first().waitFor({ timeout: 45000 })
    const after = wait('train/runs/' + resumed.job_id)
    await button('查看训练记录').click()
    const result = await (await after).json()
    assert.deepEqual(result.metrics.steps, [4, 5])
    if (draft) {
      assert.equal(result.run.drafter.strategy, 'eagle3')
      assert.equal(result.run.drafter.status, 'completed')
      await page.getByTitle('复制草稿目录').waitFor()
      await page.locator('nav .nav-btn[title="导出"]').click()
      await page.getByLabel('模型来源', { exact: true }).fill(path.join(state.home, 'base'))
      const inspect = wait('export/moe-info')
      await button('检查模型').click()
      assert.equal((await (await inspect).json()).num_experts, 8)
      await page.getByLabel('导出完整模型').check()
      await page.getByLabel('REAP 专家裁剪').check()
      await page.getByLabel('校准样本数').fill('8')
      await page.getByLabel('REAP 校准数据').fill(path.join(state.home, 'calibration.jsonl'))
      await page.getByLabel('保存目录', { exact: true }).fill('moe-export')
      const pruned = wait('export/export/base')
      await button('开始导出').click()
      assert.equal((await (await pruned).json()).success, true)
      console.log('REAP expert pruning through the Go export scheduler passed')
    }
    assert.ok(requests.has('/api/train/status'))
    assert.deepEqual(errors, [])
    console.log('Vue → Go → MLX (3 steps) → local adapter export → history → resume (steps 4 & 5) passed')
  } catch (e) {
    console.error((await page.locator('.pane').innerText()).slice(-1350), errors)
    throw e
  }
}
