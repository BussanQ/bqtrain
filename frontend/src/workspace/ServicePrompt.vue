<script setup lang="ts">
import { Server } from 'lucide-vue-next'
import { engine, navigate } from '../api'
defineProps<{ title:string }>()
</script>
<template>
 <div class="page">
  <div class="page-head"><h1>{{ title }}</h1></div>
  <section class="panel stack">
   <Server :size="24"/>
   <h2>{{engine?.ownerLocked ? '旧工作区已锁定' : '本机网关尚未就绪'}}</h2>
   <p class="muted">{{engine?.ownerLocked ? '请恢复原有的 local.key，或使用 BQTRAIN_HOME 指向新的独立目录。' : engine?.error || '请在运行环境检查本机服务状态。'}}</p>
   <button class="secondary" @click="navigate('runtime')">运行环境</button>
  </section>
 </div>
</template>
