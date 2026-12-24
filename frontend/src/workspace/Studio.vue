<script setup lang="ts">
import { ExternalLink } from 'lucide-vue-next'
import { engine, openStudio } from '../api'
import { pages } from '../navigation'
import './common.css'
const shortcuts = pages.filter(
  (p) =>
    ![
      'settings',
      'runtime',
      'studio',
      'knowledge',
      'prompts',
      'more',
      'skills',
      'connectors',
      'data',
      'runs',
    ].includes(p.id)
)
const media = [
  { title: '图像', studio: '/images' },
  { title: '视频', studio: '/video' },
  { title: '音频', studio: '/audio' },
  { title: '设置与账户', studio: '/settings' },
]
</script>
<template>
  <div class="page space">
    <div class="page-head">
      <div>
        <h1>Studio 工作台</h1>
        <p>打开当前运行时提供的网页端，使用高级设置及扩展工作流。</p>
      </div>
      <button class="primary" @click="openStudio()">
        <ExternalLink :size="16" />
        打开工作台
      </button>
    </div>
    <div class="panel stack">
      <h2>直接打开</h2>
      <div class="grid3">
        <button
          class="secondary"
          v-for="p in [...shortcuts, ...media]"
          :key="p.title"
          @click="openStudio(p.studio)"
        >
          {{ p.title }}
          <ExternalLink :size="14" />
        </button>
      </div>
      <p class="info">
        当前地址为 {{ engine?.origin }}。工作台与 BQTrain 共用当前服务中的模型、文件和会话。{{
          engine?.config.remote ? '远程网页需要重新登录。' : 'macOS 独立窗口将使用单独的本地会话。'
        }}
      </p>
    </div>
  </div>
</template>
