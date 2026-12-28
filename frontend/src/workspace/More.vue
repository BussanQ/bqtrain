<script setup lang="ts">
import { navigate } from '../api'
import { label } from '../language'
import { overflowPages, targets } from '../navigation'
import { ArrowUpRight, ChevronRight } from 'lucide-vue-next'
import './common.css'
const descriptions: Record<string, string> = {
  knowledge: '管理文档、关联目录，测试知识检索',
  translate: '选择模型、翻译文本并查看历史',
  assistants: '为专用助手配置模型、指令与工具',
  characters: '创建对话角色和身份设定',
  prompts: '收藏常用指令并按列表整理',
  connectors: '配置和管理 MCP 服务与连接',
  skills: '浏览、编辑和导入 SKILL.md',
  requests: '检查模型调用、耗时和令牌用量',
}
</script>
<template>
  <div class="page space">
    <div class="page-head">
      <div>
        <h1>更多工具</h1>
        <p>知识检索、对话扩展与服务管理</p>
      </div>
    </div>
    <div class="grid3">
      <button v-for="p in overflowPages" :key="p.id" class="panel tool" @click="navigate(p.id)">
        <span class="mark"><component :is="p.icon" :size="21" /></span>
        <span class="col">
          <b>{{ p.title }}</b>
          <span>{{ label(descriptions[p.id] || '打开工作区') }}</span>
        </span>
        <ArrowUpRight class="arrow" :size="15" />
      </button>
    </div>
    <h2>常用设置</h2>
    <div class="panel list">
      <div class="between" v-for="t of targets" :key="t.id">
        <div class="row">
          <component :is="t.icon" :size="16" />
          {{ label(t.title) }}
        </div>
        <button @click="navigate('settings', { tab: t.tab })">
          管理
          <ChevronRight :size="14" />
        </button>
      </div>
    </div>
  </div>
</template>
<style scoped>
.tool {
  min-height: 145px;
  display: flex;
  gap: 15px;
  align-items: flex-start;
  flex-direction: column;
  position: relative;
  text-align: left;
  border: 1px solid var(--border);
  white-space: normal;
}
.tool:hover:not(:disabled) {
  background: var(--surface);
  border-color: var(--accent);
  box-shadow: 0 4px 14px #07332109;
}
.mark {
  display: grid;
  place-items: center;
  width: 39px;
  height: 39px;
  border-radius: 12px;
  background: var(--tint);
  color: var(--accent);
}
.tool b {
  font-size: 15px;
}
.col span {
  color: var(--muted);
  font-size: 12.5px;
}
.arrow {
  position: absolute;
  right: 18px;
  top: 18px;
  color: var(--muted);
}
h2 {
  margin: 28px 0 12px;
}
.list {
  padding: 6px 20px;
}
.list .between {
  padding-block: 9px !important;
}
</style>
