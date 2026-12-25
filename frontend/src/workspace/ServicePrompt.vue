<script setup lang="ts">
import { computed } from 'vue'
import { Server } from 'lucide-vue-next'
import { connected, engine, navigate, startStudio, studioStarting } from '../api'
defineProps<{ title: string; reason?: string }>()
const login = computed(() => engine.value?.studioLogin || engine.value?.phase === 'login')
const configure = computed(() => !connected() || login.value || !engine.value?.python)
const busy = computed(() => studioStarting.value || engine.value?.studioStarting || engine.value?.studioStopping)
</script>
<template>
  <div class="page">
    <div class="page-head"><h1>{{ title }}</h1></div>
    <section class="panel stack">
      <Server :size="24" />
      <h2>{{ login ? '需要登录' : connected() ? reason || '此功能需要 Python Studio' : engine?.config.remote ? '远程服务未连接' : '本机网关尚未就绪' }}</h2>
      <p class="muted" v-if="login">请在运行环境完成登录或重设密码。</p>
      <p class="muted" v-else-if="!connected()">{{ engine?.error || '请在运行环境检查连接，连接后可以返回此页。' }}</p>
      <p class="muted" v-else-if="!engine?.python">请在运行环境中选择或安装 Studio 解释器。</p>
      <p class="muted" v-else><slot>启动后将载入此页，并继续处理等待 Studio 的定时任务。切换页面不会自动启动或停止服务。</slot></p>
      <div class="row">
        <button v-if="!configure" class="primary" :disabled="busy" @click="startStudio">
          {{ engine?.studioStopping ? '正在停止' : busy ? '正在启动' : '启动 Studio' }}
        </button>
        <button class="secondary" @click="navigate('runtime')">运行环境</button>
      </div>
    </section>
  </div>
</template>
