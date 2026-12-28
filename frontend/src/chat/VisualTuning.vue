<script setup lang="ts">
import { computed } from 'vue'
import type { RenderTuning, RenderStatus } from './media'
const props = defineProps<{ tuning: RenderTuning; status: RenderStatus; family?: string }>()
const cuda = computed(() => props.status.backend === 'cuda')
const gpu = computed(() => cuda.value || props.status.backend === 'rocm')
const attention = computed(() => [
  'auto',
  'native',
  'sdpa',
  ...(gpu.value ? ['flash_sdpa', 'flash2', 'sage', 'xformers'] : []),
  ...(cuda.value ? ['flash3', 'cudnn'] : []),
])
const quant = computed(() => ['auto', 'off', 'int8', ...(cuda.value ? ['fp8', 'nvfp4'] : [])])
</script>
<template>
  <div class="stack">
    <div v-if="status.cards?.length" class="stack">
      <b>加速卡</b>
      <label v-for="card in status.cards" :key="card.index" class="row">
        <input type="checkbox" v-model="tuning.gpu_ids" :value="card.index" />
        {{ card.index }} · {{ card.name }} {{ card.free_gb ? card.free_gb.toFixed(1) + ' GB 可用' : '' }}
      </label>
      <small>不选择时由引擎决定。多卡会按可用设备均衡放置管线组件。</small>
    </div>
    <div class="params">
      <label>
        生成网络精度
        <select v-model="tuning.transformer_quant">
          <option v-for="key in quant" :key="key" :value="key">{{ key }}</option>
          <option value="mxfp8" v-if="cuda">mxfp8</option>
        </select>
      </label>
      <label>
        文本编码器精度
        <select v-model="tuning.text_encoder_quant">
          <option v-for="key in quant" :key="key" :value="key">{{ key }}</option>
          <option value="fp8_dynamic" v-if="cuda">动态 FP8</option>
        </select>
      </label>
      <label>
        注意力后端
        <select v-model="tuning.attention_backend">
          <option v-for="a in attention" :key="a" :value="a">{{ a }}</option>
        </select>
      </label>
      <label>
        LoRA 合并
        <select v-model="tuning.lora_fuse">
          <option value="auto">自动</option>
          <option value="off">动态加载</option>
          <option value="on">合并至内存</option>
        </select>
      </label>
      <label>
        计算加速
        <select v-model="tuning.speed_mode">
          <option value="off">默认执行</option>
          <option value="eager">即时优化</option>
          <option value="default" v-if="status.backend !== 'mlx'">编译</option>
          <option value="max" v-if="status.backend !== 'mlx'">编译并调优</option>
        </select>
      </label>
      <label>
        Transformer 缓存
        <select v-model="tuning.transformer_cache">
          <option value="off">关闭</option>
          <template v-if="!['sd15', 'sdxl'].includes(family || '')">
            <option value="fbcache">首块缓存</option>
            <option value="static">文本键值缓存</option>
          </template>
        </select>
      </label>
      <label v-if="tuning.transformer_cache === 'fbcache'">
        残差阈值
        <input type="number" v-model.number="tuning.transformer_cache_threshold" min="0" max="1" step=".01" />
      </label>
    </div>
    <small>
      运行时量化使用
      TorchAO，加载前仍需容纳原始权重。自选注意力后端和缓存需要模型与已装计算库支持。编译会增加首次生成时间。
    </small>
  </div>
</template>
<style scoped>
.params {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}
.params label {
  display: grid;
  gap: 5px;
  font-size: 12px;
  min-width: 0;
}
.params input,
.params select {
  width: 100%;
  min-width: 0;
}
small {
  color: var(--muted);
  line-height: 1.6;
}
</style>
