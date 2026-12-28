// A POSIX standard-library fixture for the real bqtraind scheduler. This
// process can only write synthetic checkpoints. It cannot load a model.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
function setup(home) {
  if (process.platform === 'win32') throw Error('This test uses a POSIX executable fixture')
  const model = path.join(home, 'service-base')
  fs.mkdirSync(model)
  fs.writeFileSync(
    path.join(model, 'config.json'),
    JSON.stringify({ model_type: 'llama', max_position_embeddings: 2048 })
  )
  const program = path.join(home, 'training-fixture')
  fs.writeFileSync(
    program,
    String.raw`#!/usr/bin/env python3
import json, pathlib, sys, time
assert sys.argv[-1]=="train"
job=json.load(sys.stdin)
c=job["config"]
assert job["backend"]=="cpu"
assert pathlib.Path(c["model_name"]).name=="service-base"
assert all(pathlib.Path(x).is_file() for x in c["local_datasets"])
assert c["local_datasets"] and c["max_steps"]==4
assert not job.get("token")
out=pathlib.Path(c["output_dir"])
def emit(**event):
    print("BQ_EVENT "+json.dumps(event),flush=True)
def step(n):
    emit(event="progress",phase="training",step=n,total_steps=4,loss=4/n,learning_rate=0.001)
def write_weights(folder):
    (folder/"adapter_model.safetensors").write_bytes(b"fixture-weights")
    (folder/"adapter_config.json").write_text(json.dumps({"peft_type":"LORA","r":4,"base_model_name_or_path":c["model_name"]}))
if c.get("resume_from_checkpoint"):
    old=pathlib.Path(c["resume_from_checkpoint"])
    assert old.parent!=out and json.loads((old/"bq_state.json").read_text())["step"]==2
    step(3)
    step(4)
    write_weights(out)
    emit(event="result",stopped=False)
else:
    step(1)
    deadline=time.monotonic()+30
    while not (out/".stop").is_file():
        assert time.monotonic()<deadline
        time.sleep(.05)
    dest=out/"checkpoint-2"
    dest.mkdir()
    write_weights(dest)
    (dest/"optimizer.pt").write_bytes(b"fixture-optimizer")
    (dest/"scheduler.pt").write_bytes(b"fixture-scheduler")
    (dest/"trainer_state.json").write_text('{"global_step":2}')
    (dest/"bq_state.json").write_text(json.dumps({"step":2,"model":c["model_name"]}))
    step(2)
    emit(event="checkpoint",step=2)
    emit(event="result",stopped=True)
`,
    { mode: 0o700 }
  )
  return program
}
async function verify(page, home) {
  const button = (name) => page.getByRole('button', { name, exact: true }).first()
  const submit = async (name, endpoint) => {
    const reply = page.waitForResponse(
      (r) => new URL(r.url()).pathname === '/api/' + endpoint && r.request().method() === 'POST'
    )
    page.once('dialog', (d) => d.accept())
    await button(name).click()
    const res = await reply
    const body = await res.json()
    assert.ok(res.ok(), JSON.stringify(body))
    return body
  }
  const detail = (job) =>
    page.evaluate(async (id) => {
      const r = await fetch('/api/train/runs/' + encodeURIComponent(id))
      if (!r.ok) throw Error('missing run ' + r.status)
      return r.json()
    }, job)
  const phase = async (name, id) => {
    const limit = Date.now() + 12000
    for (;;) {
      const state = await page.evaluate(async () => {
        const res = await fetch('/api/train/status', { cache: 'no-store' })
        if (!res.ok) throw Error('status HTTP ' + res.status)
        return res.json()
      })
      assert.equal(state.job_id, id)
      if (state.phase === 'failed') throw Error(state.message)
      if (state.phase === name) return state
      if (Date.now() > limit) throw Error('Timed out waiting for ' + name + ' (actual ' + state.phase + ')')
      await new Promise((resolve) => setTimeout(resolve, 80))
    }
  }
  await page.locator('nav .nav-btn[title="训练"]').click()
  await page.getByLabel('基础模型', { exact: true }).fill(path.join(home, 'service-base'))
  const backend = page.getByLabel('文本训练后端')
  if (await backend.isVisible()) await backend.selectOption('cpu')
  await button('下一步').click()
  await button('本地数据').click()
  const data = page.locator('.paths').first()
  await data.locator('summary').click()
  await data
    .locator('input[type=file]')
    .setInputFiles({
      name: 'fixture.jsonl',
      mimeType: 'application/x-ndjson',
      buffer: Buffer.from('{"text":"hello"}\n'.repeat(12)),
    })
  await data.getByTitle('从本次训练移除').first().waitFor()
  await button('下一步').click()
  for (const [field, value] of Object.entries({ max_steps: 4, batch_size: 1, gradient_accumulation_steps: 1 }))
    await page.locator('input[name="' + field + '"]').fill(String(value))
  await button('下一步').click()
  const { job_id: first } = await submit('开始训练', 'train/start')
  assert.ok(first)
  assert.equal((await phase('training', first)).details.step, 1)
  await page.getByRole('heading', { name: '训练监控', exact: true }).waitFor()
  // Reload mid-run and recover the active job without a second submission.
  await page.reload()
  await page.locator('nav .nav-btn[title="训练"]').click()
  await submit('停止并保存', 'train/stop')
  assert.equal((await phase('stopped', first)).details.step, 2)
  const saved = await detail(first)
  assert.equal(saved.run.final_step, 2)
  assert.equal(saved.run.can_resume, true)
  assert.equal(saved.run.backend, 'cpu')
  assert.deepEqual(saved.metrics.loss, [4, 2])
  await button('查看训练记录').click()
  await button('恢复训练').click()
  await page.getByRole('heading', { name: '恢复训练', exact: true }).waitFor()
  for (let i = 0; i < 3; i++) await button('下一步').click()
  const { job_id: second } = await submit('恢复训练', 'train/start')
  assert.ok(second && second !== first)
  assert.equal((await phase('completed', second)).details.step, 4)
  const resumed = await detail(second)
  assert.equal(resumed.run.final_step, 4)
  assert.notEqual(saved.run.output_dir, resumed.run.output_dir)
  assert.deepEqual(resumed.metrics.loss.slice(-2), [4 / 3, 1])
  assert.ok(fs.existsSync(saved.run.checkpoint_path))
  await button('导出成果').click()
  await page.getByLabel('保存目录', { exact: true }).fill('service-export')
  const exported = await submit('开始导出', 'export/run')
  assert.equal(exported.phase, 'success')
  assert.equal(exported.outputs.length, 1)
  const dest = exported.outputs[0].output_path
  assert.ok(path.relative(home, dest).startsWith('service' + path.sep))
  assert.equal(fs.readFileSync(path.join(dest, 'adapter_model.safetensors'), 'utf8'), 'fixture-weights')
  assert.ok(!fs.existsSync(path.join(home, 'service', 'studio')))
  assert.ok(fs.existsSync(path.join(home, 'service', 'workspace', 'bqtrain.db')))
  console.log(
    'bqtraind browser: upload, Go dispatch, reload, save checkpoint, resume under a new run ID and export passed (synthetic worker)'
  )
}
module.exports = { setup, verify }
