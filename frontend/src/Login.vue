<script setup lang="ts">
import SeasonWeather from './SeasonWeather.vue'
import { label } from './words'
import LanguageSelect from './workspace/LanguageSelect.vue'
import { ref } from 'vue'
import { ArrowRight, KeyRound, LockKeyhole, Loader2 } from 'lucide-vue-next'
import { session } from './web'
const locationHost = () => location.host
const snow = ref(false)
try {
  snow.value = localStorage.getItem('bq-login-snow') === 'yes'
} catch {}
function toggleSnow() {
  snow.value = !snow.value
  try {
    localStorage.setItem('bq-login-snow', snow.value ? 'yes' : 'no')
  } catch {}
}
const alias = ref('owner'),
  password = ref(''),
  confirm = ref(''),
  code = ref('')
const setup = ref(location.pathname === '/setup'),
  busy = ref(false),
  error = ref('')
function switchMode() {
  setup.value = !setup.value
  password.value = confirm.value = code.value = error.value = ''
}
async function enter() {
  if (busy.value) return
  error.value = ''
  if (setup.value && confirm.value !== password.value) {
    error.value = label('两次输入的密码不一致')
    return
  }
  busy.value = true
  try {
    await session(setup.value ? '/setup' : '/login', {
      alias: alias.value,
      password: password.value,
      code: setup.value ? code.value : undefined,
    })
    location.replace(['/setup', '/login'].includes(location.pathname) ? '/' : location.pathname + location.search)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <main class="auth-screen">
    <SeasonWeather v-if="snow" snow />
    <form @submit.prevent="enter">
      <header>
        <img src="/mark.svg" width="36" alt="" />
        BQTrain
        <button
          type="button"
          class="snow"
          :aria-pressed="snow"
          :title="snow ? '隐藏雪花' : '显示雪花'"
          @click="toggleSnow"
        >
          ❄
        </button>
      </header>
      <LanguageSelect simple />
      <h1>{{ setup ? '设置账户密码' : '登录工作台' }}</h1>
      <p>{{ setup ? '使用服务端或管理员签发的一次性设置码。' : '连接到 ' + locationHost() }}</p>
      <label>
        登录名
        <input v-model.trim="alias" required maxlength="64" autocomplete="username" />
      </label>
      <label v-if="setup">
        一次性设置码
        <input v-model.trim="code" required autocomplete="one-time-code" />
      </label>
      <label>
        {{ setup ? '新密码' : '密码' }}
        <input
          v-model="password"
          type="password"
          :placeholder="setup ? '至少 10 个字符' : ''"
          required
          :autocomplete="setup ? 'new-password' : 'current-password'"
        />
      </label>
      <label v-if="setup">
        确认新密码
        <input type="password" v-model="confirm" required autocomplete="new-password" />
      </label>
      <div v-if="error" role="alert" class="failure">{{ error }}</div>
      <button class="primary" :disabled="busy">
        <Loader2 v-if="busy" class="spin" :size="16" />
        {{ setup ? '保存并登录' : '登录' }}
        <ArrowRight :size="16" />
      </button>
      <button type="button" @click="switchMode" :disabled="busy">
        <LockKeyhole v-if="setup" :size="15" />
        <KeyRound v-else :size="15" />
        {{ setup ? '使用密码登录' : '首次登录或重置密码' }}
      </button>
    </form>
  </main>
</template>
<style scoped>
.snow {
  margin-left: auto;
  background: transparent;
  color: var(--muted);
  font-size: 18px;
}
.snow[aria-pressed='true'] {
  color: var(--accent);
  background: var(--tint);
}
.auth-screen {
  position: relative;
  height: 100%;
  display: grid;
  place-items: center;
  overflow: auto;
  padding: 28px 16px;
  background: radial-gradient(ellipse at 50% 6%, var(--tint), transparent 68%), var(--bg);
}
form {
  position: relative;
  z-index: 2;
  width: min(100%, 394px);
  display: flex;
  flex-direction: column;
  gap: 16px;
  padding: 34px;
  background: var(--surface);
  border-radius: 22px;
  border: 1px solid var(--border);
  box-shadow: var(--shadow);
}
header {
  display: flex;
  gap: 10px;
  align-items: center;
  color: var(--accent);
  font-size: 21px;
  font-weight: 700;
  letter-spacing: -0.5px;
  margin-bottom: 12px;
}
h1 {
  font-size: 24px;
  margin: 0;
}
p {
  color: var(--muted);
  margin: -10px 0 4px;
  overflow-wrap: anywhere;
}
label {
  display: flex;
  flex-direction: column;
  gap: 7px;
  font-weight: 500;
}
input,
button {
  min-height: 40px;
}
.failure {
  color: var(--danger);
}
</style>
