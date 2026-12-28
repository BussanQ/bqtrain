<script setup lang="ts">
import { Settings2 } from 'lucide-vue-next'
import { route, engine, navigate } from '../api'

import { useSettings } from './settings'
import SettingsHead from './SettingsHead.vue'
import NativeRuntime from './NativeRuntime.vue'
const {
  state: s,
  errors,
  busy,
  loading,
  reload,
  commit,
} = useSettings(() => [
  'multi-model',
  'model-memory',
  'vram-budget',
  'first-token-timeout',
  'upload-limit',
  'tool-result-limit',
])
const limits = [
  {
    key: 'first-token-timeout',
    field: 'minutes',
    min: 0,
    max: 'max_minutes',
    label: '首个令牌超时',
    unit: '分钟',
  },
  {
    key: 'upload-limit',
    field: 'max_upload_size_mb',
    min: 'min_upload_size_mb',
    max: 'max_allowed_upload_size_mb',
    label: '上传大小限制',
    unit: 'MB',
  },
  {
    key: 'tool-result-limit',
    field: 'max_chars',
    min: 'min_chars',
    max: 'max_allowed_chars',
    label: '单次工具输出',
    unit: '字符',
  },
]
</script>
<template>
  <div class="stack">
    <SettingsHead title="推理与资源" :errors="errors" :loading="loading" @refresh="reload" />
    <NativeRuntime v-if="route.page === 'settings' && engine && !engine.ownerLocked" :key="engine.base" />
    <section class="panel stack">
      <h2>模型驻留与显存</h2>
      <div v-if="s['multi-model']" class="between">
        <h3>同时加载多个模型</h3>
        <select
          :value="s['multi-model'].mode"
          :disabled="busy"
          @change="commit('multi-model', { mode: ($event.target as HTMLSelectElement).value })"
        >
          <option value="off">关闭</option>
          <option value="fit">内存足够时</option>
          <option value="always">总是允许</option>
        </select>
      </div>
      <form
        v-if="s['model-memory']"
        class="stack"
        @submit.prevent="
          commit('model-memory', {
            keep_resident: s['model-memory'].keep_resident,
            no_ram_reserve: s['model-memory'].no_ram_reserve,
          })
        "
      >
        <label class="check">
          <input
            type="checkbox"
            v-model="s['model-memory'].keep_resident"
            :disabled="!s['model-memory'].mlock_applicable"
          />
          尽量让模型留在物理内存中
        </label>
        <label class="check">
          <input type="checkbox" v-model="s['model-memory'].no_ram_reserve" />
          取消系统内存预留
        </label>
        <p class="callout" v-if="s['model-memory'].no_ram_reserve">
          使用全部内存可能导致系统响应变慢或模型加载失败。
        </p>
        <div class="between">
          <span class="hint">更改在下次加载模型时生效</span>
          <button class="secondary" :disabled="busy">保存内存设置</button>
        </div>
      </form>
      <form
        class="stack"
        v-if="s['vram-budget']"
        @submit.prevent="commit('vram-budget', { fraction: s['vram-budget'].fraction })"
      >
        <div class="between">
          <h3>显存预算</h3>
          <b>{{ Math.round(100 * s['vram-budget'].fraction) }}%</b>
        </div>
        <input
          aria-label="显存预算"
          type="range"
          v-model.number="s['vram-budget'].fraction"
          :min="s['vram-budget'].min_fraction"
          :max="s['vram-budget'].max_fraction"
          step="0.01"
        />
        <div class="end">
          <button type="button" @click="commit('vram-budget', { fraction: null })">恢复默认</button>
          <button class="secondary" :disabled="busy">应用显存预算</button>
        </div>
      </form>
      <button class="secondary" @click="navigate('models')">
        <Settings2 :size="15" />
        在模型库配置单个模型
      </button>
    </section>
    <section class="panel stack">
      <h2>请求限制</h2>
      <template v-for="o in limits" :key="o.key">
        <form v-if="s[o.key]" class="tools" @submit.prevent="commit(o.key, { [o.field]: s[o.key][o.field] })">
          <h3 class="fill">{{ o.label }}</h3>
          <input
            type="number"
            v-model.number="s[o.key][o.field]"
            :min="typeof o.min === 'number' ? o.min : s[o.key][o.min]"
            :max="s[o.key][o.max]"
            style="max-width: 120px; min-width: 84px"
            :aria-label="o.label"
            :disabled="s[o.key].locked_by_environment"
            required
          />
          <span class="hint">{{ o.unit }}</span>
          <button class="secondary" :disabled="busy || s[o.key].locked_by_environment">保存</button>
        </form>
        <p v-if="o.key === 'first-token-timeout' && s[o.key]" class="hint">
          0 表示无限等待。设置有限等待时，外部连接至少保留 5 分钟。只影响后续请求。
        </p>
        <p v-if="o.key === 'tool-result-limit' && s[o.key]" class="hint">
          <span v-if="s[o.key].locked_by_environment">已由 BQTRAIN_TOOL_RESULT_MAX_CHARS 指定。</span>
          外部模型最多读取 {{ s[o.key].default_chars }} 字符。较长的终端和 Python
          输出保存在本对话工作目录，单个文件最多 4 MiB。可启用文件工具分段读取。
        </p>
      </template>
    </section>
  </div>
</template>
