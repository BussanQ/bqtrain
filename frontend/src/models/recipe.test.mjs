import test from 'node:test'
import assert from 'node:assert/strict'
import {
  configProblem,
  dependencies,
  hasLiteralSecret,
  networkNotice,
  normalizePayload,
  placeNode,
  recipeGraph,
  remapColumn,
  seedPayload,
  serializeGraph,
  templatePayload,
  templates,
} from './recipe.ts'

test('ready templates have usable fields and document templates request a source', () => {
  for (const t of templates) {
    const payload = templatePayload(t.id)
    assert.equal(Boolean(configProblem(payload)), t.id === 'summary')
    assert.ok(payload.recipe.columns.length)
    assert.equal(networkNotice(payload.recipe), '')
    assert.equal(hasLiteralSecret(payload), false)
  }
})

test('rename follows references without changing string literals, attributes or filter names', () => {
  const p = templatePayload('math')
  p.recipe.columns[0].name = 'left'
  p.recipe.columns.push({ name: 'extra', column_type: 'expression', expr: '{{ a + obj.a }} {{ "a" }} {{ b|a }}' })
  p.recipe.processors.push({ name: 'copy', processor_type: 'schema_transform', template: { value: '{{ a }}' } })
  remapColumn(p, 'a', 'left')
  assert.match(p.recipe.columns[2].expr, /left \| int/)
  assert.equal(p.recipe.columns.at(-1).expr, '{{ left + obj.a }} {{ "a" }} {{ b|a }}')
  assert.equal(p.recipe.processors[0].template.value, '{{ left }}')
  assert.deepEqual(dependencies(p.recipe.columns[3], ['left', 'b']), ['left', 'b'])
})

test('graph persists user geometry and model-provider relationships without overwriting notes', () => {
  const p = templatePayload('dialog')
  p.ui.nodes.push({ id: 'note', x: 4, y: 6, node_type: 'markdown_note', text: 'A note' })
  const b = recipeGraph(p).find((x) => x.id === 'instruction')
  placeNode(p, b, { x: 18, y: 42 })
  const wire = serializeGraph(p)
  assert.ok(wire.ui.edges.some((e) => e.from === 'local' && e.to === 'generator'))
  assert.ok(wire.ui.edges.some((e) => e.from === 'generator' && e.to === 'instruction'))
  assert.ok(wire.ui.edges.some((e) => e.from === 'instruction' && e.to === 'output'))
  assert.equal(wire.ui.nodes.find((n) => n.id === 'note').text, 'A note')
  assert.equal(recipeGraph(wire).find((x) => x.id === b.id).x, 18)
  assert.deepEqual(serializeGraph(wire), wire)
})

test('older local aliases stay intact and saved connections are disclosed before use', () => {
  const p = templatePayload('dialog')
  p.recipe.model_configs[0].provider = 'studio'
  p.recipe.model_providers[0].name = 'studio'
  const wire = serializeGraph(normalizePayload(p))
  assert.ok(wire.ui.edges.some((e) => e.from === 'studio' && e.to === 'generator'))
  assert.equal(networkNotice(wire.recipe), '')
  wire.recipe.model_providers[0] = {
    name: 'remote',
    endpoint: 'https://example.invalid/v1',
    bq_provider_id: 'mock-provider',
    is_local: false,
  }
  assert.match(networkNotice(wire.recipe), /example\.invalid\/v1.*本机保存的连接/)
})

test('cycle in an unfinished draft does not break layout', () => {
  const p = normalizePayload({
    columns: [
      { name: 'a', column_type: 'expression', expr: '{{ b }}' },
      { name: 'b', column_type: 'expression', expr: '{{ a }}' },
    ],
  })
  assert.equal(recipeGraph(p).length, 2)
  assert.ok(recipeGraph(p).every((b) => Number.isFinite(b.x) && Number.isFinite(b.y)))
})

test('payload import supports bare and wrapped forms, unknown extension fields and invalid input', () => {
  const config = {
    columns: [{ name: 'x', column_type: 'expression', expr: 'x', vendor_option: 3 }],
    custom: { k: 1 },
  }
  const p = normalizePayload(config)
  assert.deepEqual(normalizePayload({ payload: p }), p)
  assert.equal(p.recipe.custom.k, 1)
  assert.equal(p.recipe.columns[0].vendor_option, 3)
  assert.throws(() => normalizePayload({ columns: {} }))
  assert.throws(() => normalizePayload({ columns: [], seed_config: {} }))
  assert.throws(() => normalizePayload({ columns: [], tool_configs: 'no' }))
})

test('seed handoff keeps source metadata and leaves online resolution explicit', () => {
  const local = seedPayload({ dataset: '/samples/parquet-files', seed: 'local', columns: '["body"]' })
  assert.equal(local.recipe.seed_config.source.path, '/samples/parquet-files/*.parquet')
  assert.deepEqual(local.ui.seed_columns, ['body'])
  const hf = seedPayload({ dataset: 'org/repo', seed: 'hf', subset: 'zh', split: 'test' })
  assert.equal(hf.ui.seed_dataset_name, 'org/repo')
  assert.equal(hf.ui.seed_split, 'test')
  assert.equal(hf.recipe.seed_config.source.path, '')
})

test('draft checks missing model, empty output, invalid row budget and literal credentials', () => {
  const p = templatePayload('dialog')
  p.recipe.model_configs = []
  assert.match(configProblem(p), /模型/)
  const q = templatePayload('math')
  q.run.rows = 0
  assert.match(configProblem(q), /行数/)
  q.recipe.columns.forEach((c) => {
    c.drop = true
  })
  assert.match(configProblem(q), /保留/)
  assert.equal(hasLiteralSecret({ api_key_env: 'STUDIO_TOKEN' }), false)
  assert.equal(hasLiteralSecret({ extra_headers: { Authorization: 'synthetic' } }), true)
  assert.equal(hasLiteralSecret([{ api_key: 'synthetic' }]), true)
  q.recipe.mcp_providers = [{ provider_type: 'stdio', command: 'example', args: ['arg'] }]
  assert.match(networkNotice(q.recipe), /example arg/)
})
