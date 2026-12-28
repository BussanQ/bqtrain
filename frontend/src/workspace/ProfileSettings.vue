<script setup lang="ts">
import { label as translateUI } from '../words'
import { ref } from 'vue'
import { RefreshCw, Upload } from 'lucide-vue-next'
import { api, notify } from '../api'
import { type Profile, profilePath, refreshProfile, setProfile, profileAsset } from '../profile'
import { useAction, useLoad } from './common'
import ProfileImage from './ProfileImage.vue'
import UsageStats from './UsageStats.vue'

const form = ref<Profile>()
const avatarFile = ref<HTMLInputElement>(),
  greetingFile = ref<HTMLInputElement>()
const choices: Record<string, string> = {
  default: '简洁',
  leaf: '树叶',
  star: '星光',
  moon: '新月',
  mountain: '山峰',
  wave: '海浪',
  flame: '火焰',
}
const { loading, reload, error } = useLoad(async () => {
  form.value = { ...(await refreshProfile()) }
})
const { perform, busy } = useAction()
const picture = (id: string) => id as Profile['picture']
function save() {
  perform(async () => {
    const data = await api<Profile>(profilePath, form.value, 'PUT')
    setProfile(data)
    form.value = { ...data }
    notify('个人资料已保存')
  })
}
function upload(kind: 'avatar' | 'greeting', event?: Event) {
  const input = event?.target as HTMLInputElement | undefined
  const file = input?.files?.[0]
  if (input) {
    input.value = ''
    if (!file) return
  }
  perform(async () => {
    if (file && (file.size > 10 * 1024 * 1024 || !/^image\/(png|jpeg|webp|gif)$/.test(file.type)))
      throw new Error('请使用不超过 10 MiB 的 PNG、JPEG、WebP 或 GIF')
    const data = await api<Profile>(
      profilePath + '/' + kind + '?revision=' + encodeURIComponent(form.value!.revision),
      file,
      file ? 'PUT' : 'DELETE'
    )
    setProfile(data)
    const fields =
      kind === 'avatar'
        ? { picture: data.picture }
        : { greeting: file ? ('custom' as const) : form.value!.greeting }
    Object.assign(form.value!, fields, {
      revision: data.revision,
      avatar_rev: data.avatar_rev,
      greeting_rev: data.greeting_rev,
    })
    notify(file ? '图片已保存' : '图片已移除')
  })
}
</script>
<template>
  <div class="stack profile-editor">
    <section class="panel stack">
      <div class="between">
        <h2>个人资料</h2>
        <button class="icon" title="重新读取资料" :disabled="busy || loading" @click="reload">
          <RefreshCw :size="16" />
        </button>
      </div>
      <p class="error" v-if="error" role="alert">{{ error }}</p>
      <fieldset class="stack" v-if="form" :disabled="busy || loading">
        <div class="tools">
          <ProfileImage :data="form" :size="70" v-if="form.picture !== 'none'" />
          <div class="col fill">
            <div class="tools">
              <button class="secondary" @click="avatarFile?.click()">
                <Upload :size="14" />
                上传头像
              </button>
              <input
                type="file"
                ref="avatarFile"
                hidden
                accept="image/png,image/jpeg,image/webp,image/gif"
                @change="upload('avatar', $event)"
              />
              <button v-if="form.avatar_rev" @click="upload('avatar')">移除照片</button>
              <select v-model="form.shape" aria-label="头像形状">
                <option value="circle">圆形</option>
                <option value="rounded">圆角矩形</option>
                <option value="none">原始边角</option>
              </select>
            </div>
            <div class="tools">
              <button
                v-for="(title, id) in choices"
                :key="id"
                class="sample"
                :title="translateUI(title)"
                :aria-label="translateUI(title)"
                :aria-pressed="form.picture === id"
                @click="form.picture = picture(id)"
              >
                <ProfileImage :data="{ ...form, picture: picture(id) }" :size="25" />
              </button>
              <button
                v-if="form.avatar_rev"
                class="sample"
                title="上传的照片"
                :aria-pressed="form.picture === 'upload'"
                @click="form.picture = 'upload'"
              >
                <ProfileImage :data="{ ...form, picture: 'upload' }" :size="25" />
              </button>
              <button :class="{ tinted: form.picture === 'none' }" @click="form.picture = 'none'">无头像</button>
            </div>
          </div>
        </div>
        <p class="hint">图片选定后立即保存为静态 PNG。支持不超过 10 MiB 的 PNG、JPEG、WebP 和 GIF。</p>
        <div class="identity">
          <label class="col">
            显示名称
            <input v-model="form.name" maxlength="80" placeholder="仅用于显示" />
          </label>
          <label class="col">
            希望模型怎样称呼你
            <input v-model="form.nickname" maxlength="48" placeholder="昵称" />
          </label>
        </div>
        <label class="row">
          <input type="checkbox" v-model="form.share_nickname" />
          也向外部模型提供称呼
        </label>
        <p class="hint">昵称会随已启用记忆的本地对话提供给模型。登录名和密码可在「账户与权限」中更改。</p>
        <div class="tools">
          <h3>新对话问候语</h3>
          <select aria-label="问候语模式" v-model="form.greeting">
            <option value="default">默认</option>
            <option value="custom">自定义</option>
            <option value="hidden">隐藏</option>
          </select>
        </div>
        <template v-if="form.greeting === 'custom'">
          <input v-model="form.text" aria-label="问候语文字" maxlength="180" placeholder="留空使用默认问候语" />
          <div class="tools">
            <img
              v-if="form.greeting_rev"
              :src="profileAsset('greeting', form)"
              alt="问候图片预览"
              referrerpolicy="no-referrer"
            />
            <button class="secondary" @click="greetingFile?.click()">
              <Upload :size="14" />
              上传问候图片
            </button>
            <input
              type="file"
              ref="greetingFile"
              hidden
              accept="image/png,image/jpeg,image/webp,image/gif"
              @change="upload('greeting', $event)"
            />
            <button v-if="form.greeting_rev" @click="upload('greeting')">移除问候图片</button>
          </div>
        </template>
        <div class="end"><button class="primary" @click="save">保存个人资料</button></div>
      </fieldset>
    </section>
    <UsageStats />
  </div>
</template>
<style scoped>
.profile-editor {
  font-size: 13px;
}
fieldset {
  border: 0;
  padding: 0;
  margin: 0;
  min-width: 0;
}
.identity {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(220px, 100%), 1fr));
  gap: 14px;
}
.sample {
  padding: 3px;
  display: grid;
  border: 1px solid transparent;
  border-radius: 10px;
}
.sample[aria-pressed='true'] {
  border-color: var(--accent);
}
img {
  border-radius: 8px;
  max-height: 65px;
  max-width: 120px;
  object-fit: contain;
}
.error {
  color: var(--danger);
}
</style>
