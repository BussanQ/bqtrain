import test from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { compileScript, compileTemplate, parse } from 'vue/compiler-sfc'
import {
  applyRoute,
  headers,
  hydrate,
  newForm,
  reward,
  trainPayload,
  type Capability,
  type Family,
} from './config.ts'
import { mediaParams, useMediaParams, deployment, suggestedSteps } from './media.ts'
import { validate } from './validation.ts'
import { resetDeviceChoices, trainingBackend, cpuOptimizer } from './resources.ts'
import { csv, duration, mediaDetail, metrics, safeConfig } from './metrics.ts'
import { issue, localLoraId, options, plan, requestFor } from './exporting.ts'

const setup = () => {
  const f = newForm()
  applyRoute(f, { model: 'org/model', dataset: 'org/corpus' })
  return f
}
const exportSetup = () => ({ ...options(), checkpoint: '/workspace/outputs/course' })

test('all training, history and export Vue templates compile after formatting', () => {
  const dir = new URL('./', import.meta.url)
  const pages = readdirSync(dir).filter((s) => s.endsWith('.vue'))
  assert.ok(pages.includes('Runs.vue') && pages.includes('Train.vue') && pages.includes('Export.vue'))
  for (const filename of pages) {
    const raw = readFileSync(new URL(filename, dir), 'utf8')
    const { descriptor, errors } = parse(raw, { filename })
    assert.deepEqual(errors, [], filename)
    const script = compileScript(descriptor, { id: filename })
    const result = compileTemplate({
      source: descriptor.template!.content,
      id: filename,
      filename,
      compilerOptions: { bindingMetadata: script.bindings, expressionPlugins: ['typescript'] },
    })
    assert.deepEqual(result.errors, [], filename)
  }
})

test('dataset handoff keeps column direction and clears paths when switching sources', () => {
  const f = setup()
  applyRoute(f, {
    dataset: 'org/example',
    dataset_local_path: '/cache/data',
    subset: 'zh',
    train_split: 'examples',
    mapping: '{"q":"user","a":"assistant","__system_prompt":"Answer"}',
  })
  const b = trainPayload(f)
  assert.equal(b.dataset_known_cached, true)
  assert.equal(b.subset, 'zh')
  assert.deepEqual(b.custom_format_mapping, { q: 'user', a: 'assistant', __system_prompt: 'Answer' })
  applyRoute(f, { dataset: '/data/training.jsonl' })
  const local = trainPayload(f)
  assert.deepEqual(local.local_datasets, ['/data/training.jsonl'])
  for (const key of ['subset', 'hf_dataset', 'custom_format_mapping', 'dataset_local_path'])
    assert.equal(key in local, false)
  assert.deepEqual(validate(f, 'mlx'), [])
  f.objective = 'cpt'
  assert.equal(trainPayload(f).format_type, 'raw')
  assert.equal(trainPayload(f).train_on_completions, false)
})
test('secrets and custom code approval are excluded from saved presets and restored requests', () => {
  const f = setup()
  f.source = 's3'
  Object.assign(f.s3, {
    bucket: 'files',
    use_iam_role: false,
    access_key_id: 'secret-id',
    secret_access_key: 'secret-key',
  })
  f.hfToken = 'secret-hf'
  f.p.enable_wandb = true
  f.wandbToken = 'secret-wb'
  f.trustFingerprint = 'secret-approval'
  f.resume = '/outputs/secret-resume'
  const stored = trainPayload(f)
  assert(!JSON.stringify(stored).includes('secret'))
  assert.equal(stored.trust_remote_code, false)
  const payload = trainPayload(f, true)
  assert.equal(payload.hf_token, 'secret-hf')
  assert.equal(payload.trust_remote_code, true)
  assert.notEqual(payload.start_request_id, trainPayload(f, true).start_request_id)
  assert(!JSON.stringify(safeConfig(payload)).includes('secret-'))
  const restored = hydrate(payload)
  assert.equal(restored.source, 's3')
  assert.equal(restored.s3.access_key_id, '')
  assert.equal(restored.s3.secret_access_key, '')
  assert.equal(restored.resume, '')
  assert.equal(restored.trustFingerprint, '')
  assert.equal(restored.hfToken, '')
  assert(validate(restored).some((i) => i.message.includes('S3')))
  assert.deepEqual(headers(' a '), { 'X-HF-Token': 'a' })
  assert.deepEqual(headers(' '), {})
})
test('presets accept only supported fields and retain explicit zero and false', () => {
  const f = hydrate({
    training_type: 'Full Finetuning',
    model_name: 'm',
    start_request_id: 'fake',
    max_steps: 0,
    num_epochs: 2,
    warmup_steps: 0,
    learning_rate: 0.0002,
    train_on_completions: false,
    gradient_checkpointing: false,
    lora_r: '64',
    load_in_4bit: true,
    gpu_ids: ['bad input'],
    local_datasets: ['/data/train.json'],
    trust_remote_code: true,
    approved_remote_code_fingerprint: 'abc',
  })
  assert.equal(f.p.learning_rate, '0.0002')
  assert.equal(f.p.lora_r, 64)
  assert.deepEqual(f.p.gpu_ids, [])
  assert.equal(f.warmupBySteps, true)
  const b = trainPayload(f)
  assert.equal(b.training_type, 'Full Finetuning')
  assert.equal(b.warmup_steps, 0)
  assert.equal(b.num_epochs, 2)
  assert.equal(b.load_in_4bit, false)
  assert.equal(b.gradient_checkpointing, 'none')
  assert.deepEqual(b.target_modules, [])
  assert.equal(b.use_lora, false)
  assert(!('start_request_id' in b))
})
test('embedding and decision training avoid unused chat and quantization settings', () => {
  const f = setup()
  f.p.qat_scheme = 'int4'
  f.p.lora_base_precision = 'fp8'
  f.manualMapping = true
  f.mapping = { q: 'user', a: 'assistant' }
  f.mode = 'embedding'
  assert.equal(trainingBackend(f, 'mlx'), 'cpu')
  assert.deepEqual(validate(f, 'cpu'), [])
  assert.equal(trainPayload(f).load_in_4bit, false)
  f.objective = 'cpt'
  assert(validate(f, 'cpu').some((e) => e.message.includes('嵌入')))
  f.objective = 'sft'
  f.mode = 'decision'
  f.decisionLayout = 'laya'
  f.p.model_subfolder = 'default'
  f.p.decision_head = 'd1'
  const b = trainPayload(f)
  assert.equal(b.load_in_4bit, false)
  assert.equal(b.packing, false)
  assert.equal(b.is_decision, true)
  assert.equal(b.model_subfolder, 'default')
  for (const key of ['custom_format_mapping', 'decision_head', 'qat_scheme', 'decision_layout'])
    assert(!Object.hasOwn(b, key))
})
test('RL serialization and validation distinguish GRPO, ORPO, DPO and paired or labelled KTO', () => {
  const f = setup()
  f.objective = 'grpo'
  f.p.parallel_mode = 'ddp'
  f.p.offload_layers = 'auto'
  f.p.offload_vram_gb = 14
  f.p.dataset_streaming = true
  f.grpo.rewards = [{ ...reward(), type: 'xml_format', answer_tag: '' }]
  f.grpo.use_vllm = false
  f.grpo.vllm_gpu_memory_utilization = 0.2
  const grpo = trainPayload(f)
  assert.equal(grpo.rl_method, 'grpo')
  assert.equal(grpo.parallel_mode, 'single')
  assert.equal(grpo.dataset_streaming, false)
  assert.equal(grpo.offload_layers, 0)
  assert(!Object.hasOwn(grpo, 'offload_vram_gb'))
  assert(!Object.hasOwn(grpo.grpo as object, 'vllm_gpu_memory_utilization'))
  assert.equal(hydrate(grpo).grpo.rewards[0].answer_tag, '')
  f.grpo.use_vllm = true
  f.variant = 'use_dora'
  f.p.gpu_ids = [0, 1]
  assert(validate(f, 'cuda').filter((i) => i.message.includes('vLLM')).length >= 2)
  f.objective = 'kto'
  f.p.batch_size = 1
  f.preference.completion_column = 'answer'
  f.preference.label_column = 'label'
  assert(validate(f, 'cuda').some((i) => i.message.includes('KTO')))
  f.preference.loss_type = 'apo_zero_unpaired'
  assert(!validate(f, 'cuda').some((i) => i.message.includes('KTO')))
  assert.deepEqual(trainPayload(f).preference, {
    loss_type: 'apo_zero_unpaired',
    completion_column: 'answer',
    label_column: 'label',
  })
  Object.assign(f.preference, {
    completion_column: '',
    label_column: '',
    chosen_column: 'yes',
    rejected_column: 'no',
  })
  assert.deepEqual(trainPayload(f).preference, {
    loss_type: 'apo_zero_unpaired',
    chosen_column: 'yes',
    rejected_column: 'no',
  })
  f.objective = 'dpo'
  f.preference.loss_type = 'sigmoid'
  f.p.eval_steps = 0.2
  assert.deepEqual(trainPayload(f).preference, {
    loss_type: 'sigmoid',
    chosen_column: 'yes',
    rejected_column: 'no',
  })
  assert.equal(trainPayload(f).eval_steps, 0)
  f.objective = 'orpo'
  assert.deepEqual(trainPayload(f).preference, { chosen_column: 'yes', rejected_column: 'no' })
})
test('device capabilities gate special precision, memory budgets and parallel layouts', () => {
  const f = setup()
  const cap: Capability = {
    device: 'cuda',
    gpus: [0, 2].map((index) => ({ index, name: 'GPU', total_gb: 24, free_gb: 20 })),
    modes: [{ mode: 'fsdp2', min_gpus: 2, available: true }],
  }
  Object.assign(f.p, {
    offload_layers: 'auto',
    offload_vram_gb: 12,
    offload_vram_gb_per_device: [8, null, 10],
    parallel_mode: 'fsdp2',
    gpu_ids: [2],
    async_checkpoint: true,
    lora_base_precision: 'fp8_lora',
  })
  const b = trainPayload(f)
  assert.deepEqual(b.offload_vram_gb_per_device, [8, null, 10])
  assert(!Object.hasOwn(b, 'offload_vram_gb'))
  assert.equal(b.load_in_4bit, false)
  const problems = validate(f, 'cuda', cap, {
    lora_precision_support: { fp8_lora: { supported: false, reason: 'SM too old' } },
  })
  assert(problems.some((e) => e.message === 'SM too old'))
  assert(problems.some((e) => e.message.includes('异步')))
  assert(problems.some((e) => e.message.includes('至少需要 2 张')))
  resetDeviceChoices(f, 'cuda')
  assert.deepEqual(validate(f, 'cuda', cap), [])
  assert.equal(f.p.model_name, 'org/model')
  assert.equal(f.p.hf_dataset, 'org/corpus')
})
test('diffusion configuration uses distinct fields and step basis with no approval leakage', () => {
  const f = setup()
  f.mode = 'diffusion'
  f.hfToken = 'sensitive'
  Object.assign(f.media, {
    base_model: 'base',
    model_family: 'sdxl',
    output_dir: 'out',
    data_dir: 'photos',
    gradient_checkpointing: false,
    snr_gamma: null,
    sample_every: 25,
    sample_prompts: ['a', 'a', 'b'],
  })
  const b = trainPayload(f)
  assert(!JSON.stringify(b).includes('sensitive'))
  assert.equal(b.num_epochs, 0)
  assert.deepEqual(b.sample_prompts, ['a', 'b'])
  assert(!Object.hasOwn(b, 'model_name'))
  const again = hydrate(b)
  assert.equal(again.mode, 'diffusion')
  assert.equal(again.media.snr_gamma, null)
  assert.equal(again.media.gradient_checkpointing, false)
  assert.deepEqual(validate(again, 'mlx'), [])
  again.media.model_family = 'flux'
  assert.equal(trainingBackend(again, 'mlx'), 'cpu')
  assert.deepEqual(validate(again, 'cpu'), [])
  again.media.resolution = 72
  assert(validate(again, 'cpu').some((i) => i.message.includes('16')))
  again.media.model_family = 'wan'
  again.media.num_frames = 16
  assert(validate(again, 'cpu').some((i) => i.message.includes('帧数')))
})
test('sparse metrics keep the correct step axis and repeated final values are coalesced', () => {
  const result = metrics(
    {
      steps: [1, 2, 3],
      loss: [2, 1, 0.98],
      lr: [null, 0.002, null],
      grad_norm: [null, 2, 1],
      eval_steps: [2],
      eval_loss: [1.8],
      rl: [{ step: 2, reward: 0.7, rewards: { custom: 0.4 } }],
    },
    { step: 3, total_steps: 3, loss: 0.95 }
  )
  assert.deepEqual(result.loss, [
    [1, 2],
    [2, 1],
    [3, 0.95],
  ])
  assert.deepEqual(result.eval_loss, [[2, 1.8]])
  assert.deepEqual(result['rewards.custom'], [[2, 0.4]])
  const rows = csv(result).split('\r\n')
  assert.equal(rows.length, 4)
  assert.equal(rows[2], '2,1,1.8,0.002,2,0.7,0.4')
  assert.equal(duration(0.137), '0.14 秒')
  const media = mediaDetail({
    job_id: 'd',
    message: '',
    status: 'completed',
    saved: true,
    step: 5,
    avg_loss: 0.3,
    total_steps: 5,
    can_resume: false,
    metric_history: { steps: [3, 5], audio_loss: [1, null], video_loss: [null, 0.2] },
  })
  assert.deepEqual(metrics(media.metrics).video_loss, [[5, 0.2]])
})
test('multi-format export isolates output paths, credentials and calibration inputs', () => {
  const f = exportSetup()
  Object.assign(f, {
    hf: 'secret',
    fingerprint: 'SHA',
    directory: 'demo',
    push: true,
    repo: 'owner/model',
    gguf: true,
    quants: ['IQ2_XXS', 'Q4_K_M'],
    merged: true,
    methods: ['fp16', 'fp8'],
    adapterGguf: true,
    adapterFormat: 'mlx',
  })
  assert.equal(issue(f, { device_backend: 'cuda' }), '')
  assert.equal(plan(f).length, 4)
  assert.equal(new Set(plan(f).map((o) => o.path)).size, 4)
  const req = requestFor(f)
  assert(req.kind === 'run')
  assert(!JSON.stringify(req.body.summary).includes('secret'))
  assert(!Object.hasOwn(req.body.merged[1], 'install_missing_dependencies'))
  assert.equal(req.body.gguf?.imatrix, true)
  assert.equal(req.body.lora?.adapter_format, 'peft')
  assert.equal(req.body.lora?.repo_id, 'owner/model-lora')
  assert.equal(req.body.load.trust_remote_code, true)
  f.methods = ['torchao_int8', 'fp8_static']
  assert.match(issue(f), /本地量化校准数据/)
  f.calibrationFile = '/local/calib.jsonl'
  assert.equal(issue(f, { device_backend: 'mlx' }), '')
  const compress = requestFor(f)
  assert(compress.kind === 'run')
  assert(!Object.hasOwn(compress.body.merged[0], 'calibration_dataset'))
  assert.equal(compress.body.merged[1].calibration_dataset, f.calibrationFile)
  assert.equal(compress.body.merged[1].num_calibration_samples, 128)
  f.methods = ['qat']
  f.reap = true
  assert.match(issue(f), /QAT/)
})
test('expert pruning requires explicit calibration data and leaves standalone adapters unchanged', () => {
  const f = exportSetup()
  Object.assign(f, { merged: true, reap: true, samples: 8 })
  assert.match(issue(f), /校准文件/)
  f.dataset = '/local/calibrate.jsonl'
  assert.match(issue(f, undefined, { num_experts: 8, top_k: 7 }), /剩余专家数/)
  assert.equal(issue(f, undefined, { num_experts: 8, top_k: 2 }), '')
  const req = requestFor(f)
  assert(req.kind === 'run')
  assert.deepEqual(req.body.merged[0].reap, { dataset: f.dataset, num_calibration_samples: 8, sparsity: 0.25 })
  assert(!Object.hasOwn(req.body.lora!, 'reap'))
  assert.match(plan(f)[0].label, /REAP/)
  assert.doesNotMatch(plan(f)[1].label, /REAP/)
})
test('dedicated exports are bound to a checkpoint or local LoRA and cannot inherit stale publication flags', () => {
  const f = exportSetup()
  f.original = true
  f.hf = 'secret'
  const base = requestFor(f)
  assert(base.kind === 'base')
  assert.equal(base.load.checkpoint_path, base.body.expected_checkpoint)
  assert.equal(base.load.op_id, base.body.op_id)
  f.source = 'diffusion'
  f.push = true
  f.loraId = 'styles'
  const media = requestFor(f)
  assert.equal(media.kind, 'diffusion')
  assert.ok(media.body.op_id)
  assert.deepEqual(media.body, { op_id: media.body.op_id, save_directory: 'styles-export', lora_id: 'styles' })
  assert.equal(localLoraId('/outputs/styles.safetensors', []), 'styles')
  f.source = 'q4nx'
  f.ggufFile = '/models/model.gguf'
  f.base = 'nearby/base'
  const q = requestFor(f)
  assert(q.kind === 'q4nx' && 'gguf_path' in q.body)
  assert.ok(q.body.op_id && q.body.op_id !== media.body.op_id)
  assert.equal(q.body.gguf_path, f.ggufFile)
  assert(!Object.hasOwn(q.body, 'push_to_hub'))
  f.directory = '../outside'
  assert(issue(f))
})

test('media recipes round-trip only supported settings and deploy to the family inference base', () => {
  const f = setup()
  f.mode = 'diffusion'
  Object.assign(f.media, {
    model_family: 'test',
    data_dir: 'dataset-location',
    output_dir: 'save-location',
    base_model: 'qa/custom',
    instance_prompt: 'sample-prompt',
    flow_shift: 1.2,
    lora_rank: 32,
    train_batch_size: 2,
    gradient_accumulation_steps: 2,
  })
  f.hfToken = 'transient'
  const family: Family = {
    name: 'test',
    label: 'Test',
    default_base: 'test/model',
    base_repos: ['test/model'],
    defaults: {},
    params: '1B',
    gated: false,
    precision_modes: ['bf16'],
    recommended_precision: 'bf16',
    supports_samples: false,
    supports_block_swap: false,
    supports_compile: false,
    supports_checkpoints: true,
    supports_bucketing: true,
    is_video: true,
    vram_note: '',
    note: '',
    step_guidance: { steps: 50, items: 10, batch_size: 1 },
    deploy_bases: { 'qa/custom': 'qa/deploy' },
  }
  const saved = mediaParams(f, family)
  assert.equal(saved.baseChoice, '__custom__')
  for (const hidden of ['dataset-location', 'save-location', 'sample-prompt', 'transient'])
    assert(!JSON.stringify(saved).includes(hidden))
  f.media.lora_rank = 4
  useMediaParams(f, saved, [family])
  assert.equal(f.media.data_dir, 'dataset-location')
  assert.equal(f.media.lora_rank, 32)
  assert.equal(f.media.flow_shift, 1.2)
  assert.equal(f.media.base_model, 'qa/custom')
  assert.deepEqual(deployment([family], f.media.base_model), { type: 'image', model: 'qa/custom' })
  assert.deepEqual(deployment([family], f.media.base_model, 'test'), { type: 'video', model: 'qa/deploy' })
  assert.equal(
    suggestedSteps(f, family, { name: 'qa', path: 'qa', image_count: 0, clip_count: 20, caption_count: 0 }),
    25
  )
})

test('the displayed backend matches the worker and preserves CPU optimizers', () => {
  const f = setup()
  assert.equal(trainingBackend(f, 'mlx'), 'mlx')
  f.objective = 'dpo'
  assert.equal(trainingBackend(f, 'mlx'), 'cpu')
  assert.equal(trainingBackend(f, 'cuda'), 'cuda')
  f.mode = 'vision'
  f.objective = 'sft'
  assert.equal(trainingBackend(f, 'mlx'), 'cpu')
  assert.equal(cpuOptimizer('sgd'), 'sgd')
  assert.equal(cpuOptimizer('adafactor'), 'adafactor')
  assert.equal(cpuOptimizer('adamw_8bit'), 'adamw_torch')
})

test('DDP plans count all replicas and use CPU on an Apple host only when requested', () => {
  const f = setup()
  f.p.parallel_mode = 'ddp'
  assert.equal(trainingBackend(f, 'mlx'), 'cpu')
  assert.equal(trainPayload(f).cpu_processes, 2)
  assert.deepEqual(validate(f, 'cpu'), [])
  f.p.cpu_processes = 1
  assert(validate(f, 'cpu').some((e) => e.message.includes('进程数')))
  f.p.offload_layers = 'auto'
  assert(validate(f, 'cuda').some((e) => e.message.includes('DDP')))
  resetDeviceChoices(f, 'mlx')
  assert.equal(trainingBackend(f, 'mlx'), 'mlx')
  assert(!Object.hasOwn(trainPayload(f), 'cpu_processes'))
})

import { repositoryName, localPath, modelBudget, budgetStatus } from './catalog.ts'
test('training selections preserve local paths and only extract known Hub repositories', () => {
  const f = setup()
  assert.equal(repositoryName('https://hf.co/foo/bar', 'models'), 'foo/bar')
  assert.equal(repositoryName('https://huggingface.co/datasets/foo/bar', 'datasets'), 'foo/bar')
  for (const bad of [
    'https://private.example/foo/bar',
    'foo/bar.git',
    'foo/../secret',
    'a--b',
    'a//b',
    'https://hf.co/foo/bar?token=private',
    'https://hf.co/datasets/foo/bar',
    '/workspace/cache',
    'a'.repeat(97),
  ])
    assert.equal(repositoryName(bad, 'models'), '')
  assert.equal(repositoryName('demo', 'datasets'), 'demo')
  assert.ok(localPath('C:\\weights\\demo'))
  assert.ok(localPath('/models/demo'))
  const cards = [
    { index: 0, name: 'A', total_gb: 24, free_gb: 8 },
    { index: 1, name: 'B', total_gb: 12, free_gb: 10 },
  ]
  assert.deepEqual(modelBudget(f, 'cuda', cards), { key: 'qlora', limit: 24 })
  assert.equal(modelBudget(f, 'cpu').key, 'cpu')
  f.p.parallel_mode = 'ddp'
  assert.equal(modelBudget(f, 'cuda', cards).limit, 12)
  f.objective = 'full'
  f.p.gpu_ids = [1]
  assert.deepEqual(modelBudget(f, 'cuda', cards), { key: 'full', limit: 12 })
  assert.equal(budgetStatus(25, 24), 'over')
  assert.equal(budgetStatus(22, 24), 'tight')
  assert.equal(budgetStatus(undefined, 2), '')
  f.p.hf_dataset = 'data.git'
  assert.ok(validate(f, 'cuda').some((i) => i.step === 1))
})

test('训练目标边界在提交之前可见', () => {
  const f = setup()
  const has = (text: string) => validate(f, 'cpu').some((i) => i.message.includes(text))
  f.p.loraplus_lr_ratio = 1025
  assert.ok(has('LoRA+'))
  f.p.loraplus_lr_ratio = 1024
  assert.ok(!has('LoRA+'))
  f.objective = 'cpt'
  f.p.target_modules = ['lm_head', 'embed_tokens']
  f.p.embedding_learning_rate = 1
  assert.ok(has('嵌入学习率') && has('投影模块'))
  f.p.embedding_learning_rate = 0.00001
  f.p.target_modules.push('q_proj')
  assert.ok(!has('嵌入学习率') && !has('投影模块'))
  f.objective = 'grpo'
  f.grpo.rewards = [{ ...reward(), type: 'exact_match', weight: 0 }]
  assert.ok(has('权重需要非零'))
  f.grpo.rewards[0].weight = -1
  assert.ok(!has('权重需要非零'))
  f.objective = 'kto'
  f.preference.undesirable_weight = 101
  assert.ok(has('样本权重'))
})
