<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed } from 'vue'
import { ListChecks, Plus, Trash2 } from 'lucide-vue-next'
import { reward, rewardTypes, type TrainForm } from './config'
import Numbers from './Numbers.vue'
const props = defineProps<{ form: TrainForm; device: string }>()
const g = computed(() => props.form.grpo)
const p = computed(() => props.form.preference)
const obj = computed(() => props.form.objective)
const extract = {
  auto: '自动',
  full: '完整回答',
  xml_answer: 'XML answer',
  boxed: 'LaTeX boxed',
  hash: '#### 之后',
  last_line: '最后一行',
  last_number: '最后一个数字',
}
</script>
<template>
  <section class="panel ft-main">
    <h2 class="ft-caption">
      <ListChecks :size="18" />
      {{ obj.toUpperCase() }} 参数
    </h2>
    <p class="ft-note">列名留空时由训练框架识别。使用单进程训练，不进行序列打包或回答掩码。</p>
    <template v-if="obj === 'grpo'">
      <div class="ft-grid">
        <label class="ft-label">
          提示列
          <input v-model.trim="g.prompt_column" placeholder="prompt" />
        </label>
        <label class="ft-label">
          参考答案列
          <input v-model.trim="g.answer_column" placeholder="answer" />
        </label>
        <label class="ft-label ft-wide">
          系统提示词
          <textarea v-model="g.system_prompt" maxlength="8000" />
        </label>
        <Numbers
          :target="g"
          :fields="[
            ['num_generations', '每组生成数量', 2, 64],
            ['temperature', '采样温度', 0.01, 4, 'any'],
            ['max_prompt_length', '提示长度上限', 8, 131072],
            ['max_completion_length', '生成长度上限', 8, 131072],
            ['beta', 'KL 系数 β', 0, 10, 'any'],
          ]"
        />
        <label class="ft-label">
          损失函数
          <select v-model="g.loss_type">
            <option value="">默认</option>
            <option v-for="l in ['dapo', 'grpo', 'bnpo', 'dr_grpo']" :key="l">{{ l }}</option>
          </select>
        </label>
        <label v-if="device === 'cuda'" class="ft-label">
          KL 惩罚截断
          <select v-model="g.kl_cap">
            <option value="">默认</option>
            <option v-for="l in ['clamp', 'linear', 'none']" :key="l">{{ l }}</option>
          </select>
        </label>
        <label class="ft-check ft-wide">
          <input v-model="g.use_vllm" type="checkbox" />
          使用 vLLM 生成
        </label>
        <template v-if="g.use_vllm">
          <Numbers :target="g" :fields="[['vllm_gpu_memory_utilization', 'vLLM 显存比例', 0.051, 0.959, 'any']]" />
          <label class="ft-label">
            重要性采样校正
            <select v-model="g.importance_sampling_correction">
              <option :value="null">默认</option>
              <option :value="true">开启</option>
              <option :value="false">关闭</option>
            </select>
          </label>
        </template>
      </div>
      <div class="ft-split">
        <h3>奖励函数 · {{ g.rewards.length }} / 8</h3>
        <button class="secondary" :disabled="g.rewards.length >= 8" @click="g.rewards.push(reward())">
          <Plus :size="14" />
          增加规则
        </button>
      </div>
      <div v-for="(r, i) in g.rewards" :key="i" class="ft-box ft-column">
        <div class="ft-row">
          <select v-model="r.type" aria-label="奖励类型">
            <option v-for="(title, k) in rewardTypes" :key="k" :value="k">{{ translateUI(title) }}</option>
          </select>
          <button
            class="icon danger"
            :disabled="g.rewards.length <= 1"
            title="移除奖励"
            @click="g.rewards.splice(i, 1)"
          >
            <Trash2 :size="15" />
          </button>
        </div>
        <div class="ft-grid">
          <Numbers :target="r" :fields="[['weight', '权重', -100, 100, 'any']]" />
          <label v-if="r.type === 'exact_match' || r.type === 'numeric_match'" class="ft-label">
            抽取方式
            <select v-model="r.extract">
              <option v-for="(title, k) in extract" :key="k" :value="k">{{ translateUI(title) }}</option>
            </select>
          </label>
          <label v-if="r.type === 'exact_match'" class="ft-check">
            <input v-model="r.case_sensitive" type="checkbox" />
            区分大小写
          </label>
          <Numbers
            v-if="r.type === 'numeric_match'"
            :target="r"
            :fields="[['tolerance', '绝对误差', 0, 1e12, 'any']]"
          />
          <Numbers
            v-if="r.type === 'length_penalty'"
            :target="r"
            :fields="[['target_chars', '目标字符数', 1, 1000000]]"
          />
          <template v-if="r.type === 'regex_match'">
            <label class="ft-label">
              正则表达式
              <input v-model="r.pattern" maxlength="1000" />
            </label>
            <label class="ft-check">
              <input v-model="r.full_match" type="checkbox" />
              完整匹配
            </label>
          </template>
          <template v-if="r.type === 'xml_format'">
            <label class="ft-label">
              推理标签
              <input v-model.trim="r.think_tag" />
            </label>
            <label class="ft-label">
              回答标签
              <input v-model.trim="r.answer_tag" placeholder="留空只检查推理标签" />
            </label>
          </template>
        </div>
      </div>
    </template>
    <div v-else class="ft-grid">
      <label class="ft-label">
        提示列
        <input v-model.trim="p.prompt_column" placeholder="prompt" />
      </label>
      <Numbers
        :target="p"
        :fields="[
          ['beta', '偏好强度 β', 0.000001, 10, 'any'],
          ['max_prompt_length', '最大提示长度', 8, 131072],
        ]"
      />
      <label v-if="obj !== 'orpo'" class="ft-label">
        损失函数
        <select v-model="p.loss_type">
          <option value="">默认</option>
          <option v-for="l in obj === 'dpo' ? ['sigmoid', 'ipo', 'hinge'] : ['kto', 'apo_zero_unpaired']" :key="l">
            {{ l }}
          </option>
        </select>
      </label>
      <label class="ft-label">
        偏好回答列
        <input v-model.trim="p.chosen_column" placeholder="chosen" />
      </label>
      <label class="ft-label">
        拒绝回答列
        <input v-model.trim="p.rejected_column" placeholder="rejected" />
      </label>
      <template v-if="obj === 'kto'">
        <p class="ft-note ft-wide">非配对样本可以使用回答列与布尔标签列。</p>
        <label class="ft-label">
          回答列
          <input v-model.trim="p.completion_column" placeholder="completion" />
        </label>
        <label class="ft-label">
          标签列
          <input v-model.trim="p.label_column" placeholder="label" />
        </label>
        <Numbers
          :target="p"
          :fields="[
            ['desirable_weight', '偏好样本权重', 0.000001, 100, 'any'],
            ['undesirable_weight', '拒绝样本权重', 0.000001, 100, 'any'],
          ]"
        />
      </template>
      <label class="ft-label ft-wide">
        系统提示词
        <textarea v-model="p.system_prompt" maxlength="8000" />
      </label>
    </div>
  </section>
</template>
