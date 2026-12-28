<script setup lang="ts">
import { dayOnly } from '../formatting.ts'
import { computed, ref, watch } from 'vue'
import { RefreshCw, ExternalLink } from 'lucide-vue-next'
import { alertError, api, external, notify } from '../api'
import { remote } from '../web'
import { esc, useAction } from './common'

const props = defineProps<{ provider: any }>()
const emit = defineEmits<{ reload: [] }>()
const { busy, perform } = useAction()
const account = ref<any>()
const quota = ref<Record<string, any>>()
const search = ref('')
const root = computed(() => '/api/providers/' + esc(props.provider.id))
const subscription = computed(
  () => props.provider.auth_kind === 'github_oauth' || props.provider.auth_kind === 'chatgpt_oauth'
)
const cards = computed(() => Object.values<any>(props.provider.model_info || {}))
const matches = computed(() =>
  cards.value.filter((item) =>
    (item.id + ' ' + (item.name || '')).toLowerCase().includes(search.value.toLowerCase())
  )
)
watch(
  () => props.provider.updated_at,
  () => {
    account.value = quota.value = undefined
  }
)
function sync() {
  void perform(async () => {
    const r = await api(root.value + '/catalog', { if_updated_at: props.provider.updated_at })
    emit('reload')
    notify('已同步 ' + r.count + ' 个模型')
  })
}
function identify() {
  if (account.value) {
    account.value = quota.value = undefined
    return
  }
  void perform(async () => {
    account.value = await api(root.value + '/account')
  })
}
function usage() {
  void perform(async () => {
    quota.value = await api(root.value + '/quota')
  })
}
function usd(v: number) {
  return v.toLocaleString('zh-CN', { maximumFractionDigits: 6 })
}
</script>
<template>
  <div
    class="stack"
    v-if="
      !remote &&
      !provider.shared_by_owner &&
      provider.is_enabled &&
      (!subscription || provider.auth_status === 'connected') &&
      provider.api_type !== 'systemone'
    "
  >
    <div class="tools">
      <button class="secondary" :disabled="busy" @click="sync">
        <RefreshCw :size="14" :class="{ spin: busy }" />
        同步模型信息
      </button>
      <button v-if="subscription" :disabled="busy" @click="identify">
        {{ account ? '隐藏账户' : '查看登录账户' }}
      </button>
      <span v-if="provider.auth_kind === 'chatgpt_oauth'" class="badge tinted">使用 ChatGPT 套餐</span>
      <button
        v-if="provider.auth_kind === 'chatgpt_oauth'"
        @click="external('https://chatgpt.com/settings/usage').catch(alertError)"
      >
        管理用量
        <ExternalLink :size="13" />
      </button>
      <button v-if="provider.auth_kind === 'github_oauth'" @click="usage" :disabled="busy">检查配额</button>
    </div>
    <p v-if="account" class="hint">
      {{ account.account || '已登录' }}
      <button v-if="provider.auth_kind === 'github_oauth'" @click="external(account.usage_url).catch(alertError)">
        管理用量
      </button>
    </p>
    <div v-if="quota" class="list">
      <p v-if="!Object.keys(quota).length" class="hint">当前账户没有返回配额数据</p>
      <div v-for="(value, key) of quota" class="between">
        <span>{{ key }}</span>
        <span>
          {{
            value.unlimited
              ? '不限量'
              : value.used + ' / ' + value.total + ' · 剩余 ' + Number(value.remaining_percent).toFixed(1) + '%'
          }}
        </span>
        <small v-if="value.reset_at">{{ dayOnly(value.reset_at) }} 重置</small>
      </div>
    </div>
    <details v-if="cards.length">
      <summary>模型能力与价格 · {{ cards.length }}</summary>
      <div class="stack">
        <p class="hint">
          仅显示上次同步时提供商返回的信息。输入、输出和缓存价格以美元 / 百万 tokens
          显示，实际费用以提供商账单为准。
        </p>
        <input v-if="cards.length > 6" type="search" v-model="search" placeholder="按名称或模型 ID 筛选" />
        <div class="list price-list">
          <div v-for="item of matches" :key="item.id">
            <b>{{ item.name || item.id }}</b>
            <small v-if="item.name && item.name !== item.id">· {{ item.id }}</small>
            <div class="tools">
              <span v-if="item.context" class="badge">上下文 {{ item.context.toLocaleString() }}</span>
              <span v-if="item.output" class="badge">最大输出 {{ item.output.toLocaleString() }}</span>
              <span v-if="item.vision" class="badge">视觉</span>
              <span v-if="item.reasoning" class="badge">思考</span>
              <span v-if="item.tools" class="badge">工具</span>
              <small v-if="item.input_usd_million != null">输入 ${{ usd(item.input_usd_million) }}</small>
              <small v-if="item.output_usd_million != null">输出 ${{ usd(item.output_usd_million) }}</small>
              <small v-if="item.cached_usd_million != null">缓存 ${{ usd(item.cached_usd_million) }}</small>
              <small v-if="item.multiplier != null">倍率 {{ item.multiplier }}×</small>
            </div>
          </div>
          <p v-if="!matches.length" class="hint">没有匹配的模型</p>
        </div>
      </div>
    </details>
  </div>
</template>
<style scoped>
.price-list {
  max-height: 330px;
  overflow: auto;
  overflow-wrap: anywhere;
}
.price-list > div {
  padding: 9px 0;
  display: block;
  font-size: 13px;
}
.price-list .tools {
  margin-top: 6px;
}
</style>
