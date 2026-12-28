import assert from 'node:assert/strict'
import test from 'node:test'
import fs from 'node:fs'
import path from 'node:path'
import { transformLabels } from '../ui-labels.mjs'

const root = path.resolve(import.meta.dirname, '../src')
const langDir = path.join(root, 'locales')
const en = JSON.parse(fs.readFileSync(path.join(langDir, 'en.json'), 'utf8'))
test('中文默认界面与唯一的英文资源覆盖静态控件和提示', () => {
  assert.deepEqual(
    fs.readdirSync(langDir).filter((f) => f.endsWith('.json')),
    ['en.json']
  )
  const missing = new Map()
  for (const file of fs.readdirSync(root, { recursive: true })) {
    if (!/\.(vue|ts)$/.test(file) || file.endsWith('.d.ts')) continue
    transformLabels(fs.readFileSync(path.join(root, file), 'utf8'), file, (text) => {
      const key = text.trim()
      if (key && !en[key]?.trim()) missing.set(key, file)
      return false
    })
  }
  assert.deepEqual([...missing], [])
})
test('英文提示不改变原文、表达式判断或表单值', () => {
  const source = `<script setup lang="ts">
import {notify,confirmAction} from '../api'
const text = '模型'
function say(name:string){
 notify('保存'+name)
 confirmAction(name==='模型'?'删除':'取消',name)
}
</script>
<template><button title="保存" :value="text">保存</button>
<option>模型</option><input v-model="text" placeholder="删除" />
<p>{{ text==='模型'? '保存': text }}</p><pre>保持原样</pre></template>`
  const out = transformLabels(source, 'example.vue').code
  assert.match(out, /const text = '模型'/)
  assert.ok(out.includes('notify(__bqText("保存")+name)'))
  assert.ok(out.includes("name==='模型'?" + '__bqText("删除"):__bqText("取消"),name'))
  assert.ok(out.includes("text==='模型'"))
  assert.ok(out.includes('<option>模型</option>') && out.includes('<pre>保持原样</pre>'))
  assert.ok(out.includes(':value="text"') && out.includes(':title=') && out.includes(':placeholder='))
  assert.ok(out.includes('$label("保存")'))
})

test('服务端错误只翻译固定文案并保留插入的路径、名称和数值', async () => {
  const { diagnostic } = await import('../src/words.ts')
  const strings = {
    '路径 %s 失败，编号 %d，原因 %w': 'Path %s failed with code %d. %w',
    模型: 'Model',
    '无法读取 %q': 'Cannot read %q',
  }
  const raw = '路径 $&/模型 失败，编号 42，原因 无法读取 "模型"'
  assert.equal(diagnostic(raw, strings), 'Path $&/模型 failed with code 42. Cannot read "模型"')
  assert.equal(diagnostic(raw, {}), raw)
  assert.equal(diagnostic('模型.txt', strings), '模型.txt')
  assert.equal(
    diagnostic('路径 模型 失败，编号 非数字，原因 模型', strings),
    '路径 模型 失败，编号 非数字，原因 模型'
  )
  const source = transformLabels("throw new Error('请选择模型。')", 'foo.ts').code
  assert.ok(source.includes('new Error(__bqText("请选择模型。"))'))
})

test('服务端固定错误有英文译文，格式化参数保持相同顺序', () => {
  const repo = path.resolve(root, '../..')
  const files = ['internal', 'cmd']
    .flatMap((dir) =>
      fs.readdirSync(path.join(repo, dir), { recursive: true }).map((name) => path.join(dir, name))
    )
    .concat(fs.readdirSync(repo))
  const missing = new Map()
  const args = (text) => text.match(/%[sdqgw]/g) || []
  for (const file of files) {
    if (!file.endsWith('.go') || file.endsWith('_test.go')) continue
    const source = fs.readFileSync(path.join(repo, file), 'utf8')
    const expressions = source.matchAll(
      /(?:\b(?:errors\.New|fmt\.Errorf)\(\s*|\bhttp\.Error\(\s*\w+,\s*)("(?:[^"\\\n]|\\.)*")/g
    )
    for (const [, literal] of expressions) {
      if (!/[一-鿿]/.test(literal)) continue
      const key = JSON.parse(literal).trim()
      if (!en[key]?.trim()) missing.set(key, file)
      else assert.deepEqual(args(en[key]), args(key), key)
    }
  }
  assert.deepEqual([...missing], [])
})

test('英文训练校验保留采样范围，格式化导出名称不修改原始任务', async () => {
  const { dictionary, diagnostic } = await import('../src/words.ts')
  const { newForm } = await import('../src/training/config.ts')
  const { validate } = await import('../src/training/validation.ts')
  const { outputLabel } = await import('../src/training/exporting.ts')
  const { duration } = await import('../src/training/metrics.ts')
  const previous = dictionary.value
  const form = newForm()
  form.p.model_name = '中文权重.git'
  const saved = JSON.stringify(form)
  try {
    dictionary.value = en
    assert.ok(validate(form, 'cpu').some((v) => v.message.startsWith('Enter an absolute path')))
    assert.ok(validate(form, 'cpu').some((v) => v.message === 'Select a training dataset.'))
    assert.equal(JSON.stringify(form), saved)
    assert.equal(
      diagnostic('采样帧数从 5 开始，每次增加 4，最多 129 帧。'),
      'Frame count starts at 5 with increments of 4, up to 129 frames.'
    )
    assert.equal(diagnostic('当前策略至少需要 4 张显卡'), 'This strategy requires at least 4 GPUs')
    assert.equal(outputLabel('合并 · FP16 · REAP'), 'Merge · FP16 · REAP')
    assert.equal(outputLabel('LoRA · 原生'), 'LoRA · Native')
    assert.doesNotMatch(duration(3642), /[\u3400-\u9fff]/)
    dictionary.value = {}
    assert.equal(outputLabel('合并 · FP16'), '合并 · FP16')
  } finally {
    dictionary.value = previous
  }
})

test('周期文字切换语言不影响星期、执行时间和调度格式', async () => {
  const { dictionary } = await import('../src/words.ts')
  const { describeSchedule } = await import('../src/workspace/schedule.ts')
  const weekly = { kind: 'weekly', every: 2, time: '12:03', days: [2, 5] }
  const raw = JSON.stringify(weekly)
  const previous = dictionary.value
  try {
    dictionary.value = en
    assert.equal(describeSchedule(weekly), 'Every 2 weeks Tue, Fri 12:03')
    assert.equal(describeSchedule({ kind: 'hourly', hours: 1, days: [6, 7] }), 'Sat, Sun Every hour')
    dictionary.value = {}
    assert.equal(describeSchedule(weekly), '每 2 周 二、五 12:03')
    assert.equal(JSON.stringify(weekly), raw)
  } finally {
    dictionary.value = previous
  }
})
