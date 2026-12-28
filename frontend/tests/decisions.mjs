import test from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import { exampleDraft, examples, toRequest, parseDraft, draftQuestion } from '../src/training/decision.ts'

test('示例可以在表单和 JSON 之间往返且用户内容不变', () => {
  const en = JSON.parse(fs.readFileSync(new URL('../src/locales/en.json', import.meta.url)))
  for (const name of [...examples, 'color']) {
    const draft = exampleDraft(name, (s) => en[s] || s)
    assert.doesNotMatch(JSON.stringify(draft), /[\u3400-\u9fff]/)
    draft.state = '测试选择题 输入【模型】'
    const request = toRequest(draft)
    assert.equal(request.state, draft.state)
    assert.deepEqual(toRequest(parseDraft(JSON.stringify(request))), request)
  }
})
test('多问题支持结构化状态并拒绝重复名称和错误等级', () => {
  const form = exampleDraft('routing')
  form.state = '[{"a":123}]'
  form.structured = true
  form.questions.push(exampleDraft('approval').questions[0])
  form.questions.push(exampleDraft('grading').questions[0])
  const request = toRequest(form)
  assert.deepEqual(request.state, [{ a: 123 }])
  assert.deepEqual(Object.keys(request.questions), ['route', 'permission', 'grade'])
  const score = form.questions[2]
  score.levels = Array(11).fill('a')
  assert.throws(() => toRequest(form))
  score.levels = ['x', 'y']
  score.id = 'route'
  assert.throws(() => toRequest(form))
  score.id = '__proto__'
  assert.ok(Object.hasOwn(toRequest(form).questions, '__proto__'))
  form.questions[0].options[0].name = form.questions[0].options[1].name
  assert.throws(() => toRequest(form))
})
test('JSON 不能更改请求目标或外发权限', () => {
  const req = toRequest(exampleDraft('moderation'))
  for (const k of ['job_id', 'model', 'provider_id', 'allow_external', 'images', 'api_key']) {
    assert.throws(() => parseDraft(JSON.stringify({ ...req, [k]: true })))
  }
  const form = exampleDraft('grading')
  form.questions = [{ ...draftQuestion('test', 'noul'), instructions: 'ok?' }]
  assert.ok(!Object.hasOwn(toRequest(form).questions.test, 'criteria'))
  form.state = 'x'.repeat(256 * 1024)
  assert.throws(() => toRequest(form))
})
