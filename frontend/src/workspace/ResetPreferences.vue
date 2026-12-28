<script setup lang="ts">
import { confirmAction } from '../api'
import { accountKey } from '../web'
import { useAction } from './common'

// Never clear the origin. Training presets, account credentials and other
// users' preferences can share the same WebView or browser profile.
const localPreferences = [
  'bq-prefs',
  'workspace-display',
  'bq-chatgpt-welcome',
  'bq-translate-model',
  'translation-prefs',
  'log-view',
  'language',
  'chat-display',
  'chat-surfaces',
  'bq-voice-input',
  'chat-links',
  'composer-menu',
]
const { busy, perform } = useAction()
function reset() {
  perform(async () => {
    if (
      !(await confirmAction(
        '将清除当前账户在此设备上的界面、语言和对话显示偏好，然后重新载入。训练预设、对话记录、密钥和数据库设置都会保留。',
        '重置本地偏好并重新加载？'
      ))
    )
      return
    for (const key of localPreferences) localStorage.removeItem(accountKey(key))
    window.location.reload()
  })
}
</script>
<template>
  <section class="panel stack">
    <h2>本地偏好</h2>
    <p class="hint">仅清除本设备上当前账户的偏好。对话、训练预设、API 访问权限和数据库中的设置不受影响。</p>
    <div class="end"><button class="danger" :disabled="busy" @click="reset">重置本地偏好</button></div>
  </section>
</template>
