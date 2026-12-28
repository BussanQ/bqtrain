<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { api, confirmAction, notify, route } from '../api'
import { useAction } from './common'
const path = '/api/settings/web-search'
const { busy, perform } = useAction()
const images = ref(false)
const address = ref(''),
  key = ref(''),
  saved = ref(false),
  enabled = ref(false),
  clear = ref(false)
function show(v: any) {
  address.value = v.url || ''
  saved.value = !!v.has_key
  images.value = v.images_enabled === true
  enabled.value = !!v.is_enabled
  clear.value = false
  key.value = ''
}
onMounted(() => perform(async () => show(await api(path))))
function save() {
  perform(async () => {
    if (
      enabled.value &&
      !(await confirmAction(
        '搜索词可能包含对话或文档信息，将发送至 ' + address.value + '。仅使用可信服务。确认启用？'
      ))
    )
      return
    show(
      await api(
        path,
        {
          url: address.value,
          is_enabled: enabled.value,
          images_enabled: images.value,
          key: clear.value ? '' : key.value || undefined,
        },
        'PUT'
      )
    )
    notify('搜索设置已保存')
  })
}
</script>
<template>
  <details class="panel spaced" :open="route.params.section === 'search'">
    <summary>
      联网搜索 · SearXNG
      <span class="badge">{{ enabled ? '已启用' : '未启用' }}</span>
    </summary>
    <form class="stack spaced" @submit.prevent="save">
      <p class="hint">服务需支持 JSON。使用 HTTPS 或本机回环地址，地址变更将清除原密钥。聊天中每次搜索前询问。</p>
      <div class="grid2">
        <label>
          搜索地址
          <input type="url" v-model.trim="address" placeholder="http://127.0.0.1:8080/search" required />
        </label>
        <label>
          Bearer 密钥
          <input
            type="password"
            autocomplete="off"
            :disabled="clear"
            v-model="key"
            :placeholder="saved ? '已加密保存，留空保留' : '可选'"
          />
        </label>
      </div>
      <label class="check">
        <input type="checkbox" v-model="images" />
        在搜索来源中显示缩略图
      </label>
      <p class="hint">
        开启后会请求图片结果并由 Go 直接向图片所在的公网网站读取缩略图。图片仅用于来源卡片，不附加到模型请求中。
      </p>
      <div class="tools">
        <label class="check">
          <input type="checkbox" v-model="enabled" />
          启用联网搜索
        </label>
        <label v-if="saved" class="check">
          <input type="checkbox" v-model="clear" />
          清除密钥
        </label>
        <button class="secondary" :disabled="busy">保存搜索设置</button>
      </div>
    </form>
  </details>
</template>
