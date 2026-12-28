<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed } from 'vue'
import {
  ArrowDownToLine,
  AudioLines,
  CircleStop,
  Download,
  Folder,
  Headphones,
  LoaderCircle,
  Mic,
  Power,
  PowerOff,
  RefreshCw,
  Settings2,
  Sparkles,
  Type,
} from 'lucide-vue-next'
import { alertError, blobURL, download, navigate, pick } from '../api'
import { assetPath } from './media'
import { audioTime, workflows } from './audio'
import { bytes } from './protocol'
import { useAudio } from './useAudio'
import AudioInput from './AudioInput.vue'
import Gallery from './Gallery.vue'
import Transcripts from './Transcripts.vue'

const a = useAudio()
const engineNames = {
  transformers: 'Transformers · Whisper',
  mtmd: 'llama.cpp · Qwen3-ASR',
  gguf: 'whisper.cpp',
  audiocpp: 'audio.cpp',
}
const canStop = computed(() => ['download', 'load', 'run'].includes(a.working))
const canLoad = computed(() => !!a.selected.trim() && !a.providerId && !a.working)
const isDownloaded = computed(() => a.downloaded)
const canPick = computed(() => a.stt && ['gguf', 'transformers'].includes(a.engine) && !a.providerId)
const row = computed(() => a.catalog.find((m) => m.id === a.selected))
const output = computed(() => a.result?.clips.filter((c) => c.role !== 'source') || [])
async function browse() {
  try {
    const path =
      a.engine === 'gguf'
        ? await pick('file', '选择 whisper.cpp 的 .bin 权重')
        : await pick('directory', '选择音频模型目录')
    if (path) a.selected = path
  } catch (e) {
    alertError(e)
  }
}
function save(id: string) {
  void download(assetPath('audio', id), id + '.wav').catch(alertError)
}
</script>
<template>
  <div class="media-workspace audio">
    <section class="panel controls">
      <fieldset :disabled="!!a.working">
        <div class="between">
          <h3>音频任务</h3>
          <button
            class="icon"
            title="刷新模型与音色"
            @click="
              () => {
                a.updateStatus().catch(alertError)
                a.refreshVoices()
              }
            "
          >
            <RefreshCw :size="14" />
          </button>
        </div>
        <select v-model="a.workflow" aria-label="选择音频任务" :disabled="a.inputBusy">
          <option v-for="(name, key) in workflows" :key="key" :value="key">{{ translateUI(name) }}</option>
        </select>
        <select v-if="a.providers.length" v-model="a.providerId" aria-label="音频服务来源">
          <option value="">本地推理</option>
          <option v-for="p in a.providers" :key="p.id" :value="p.id">{{ p.display_name }}</option>
        </select>
        <label class="field" v-if="!a.stt && !a.providerId">
          本机音频模型
          <select v-model="a.selected" aria-label="本机音频模型">
            <option v-if="!a.models.length" value="">没有可用的本机模型</option>
            <option
              v-for="item of a.catalog.filter((m) => a.models.includes(m.id))"
              :key="item.id"
              :value="item.id"
            >
              {{ item.display_name }}{{ item.downloaded && item.family !== 'say' ? ' · 已下载' : '' }}
            </option>
          </select>
        </label>
        <label v-if="a.localAudio && a.workflow === 'speak' && row?.voices?.length" class="field">
          模型音色
          <input
            v-model.trim="a.remoteVoice"
            list="local-voice-list"
            aria-label="模型音色"
            placeholder="自动选择"
          />
          <datalist id="local-voice-list"><option v-for="voice of row.voices" :value="voice" /></datalist>
          <small v-if="row.family === 'kokoro_tts'">
            普通话可用 zf_xiaobei，英文可用 af_heart。可使用加号混合同一语言的音色。
          </small>
        </label>
        <small v-if="a.localAudio && !a.status.available">
          {{ row?.unsupported_reason || '需要 audio.cpp 命令行引擎。' }}
          <button class="link" @click="navigate('models', { tab: 'engines' })">推理引擎</button>
        </small>
        <label v-if="a.offersTaskAudio" class="row">
          <input v-model="a.useTaskAudio" type="checkbox" />
          使用本机 audio.cpp 参考音色与高级参数
        </label>
        <label v-if="a.systemSpeech && a.systemVoices.length" class="field">
          系统音色
          <select v-model="a.systemVoice">
            <option value="">系统默认</option>
            <option v-for="voice in a.systemVoices" :key="voice.id" :value="voice.id">{{ voice.name }}</option>
          </select>
        </label>
        <small v-if="a.systemSpeech && !a.models.length">当前没有可用的系统语音，请配置语音服务商。</small>
        <div v-if="a.stt && !a.providerId" class="columns">
          <label class="field">
            识别引擎
            <select v-model="a.engine" aria-label="识别引擎" :disabled="!a.current">
              <option v-for="(name, id) in engineNames" :key="id" :value="id">{{ name }}</option>
            </select>
          </label>
          <label class="field">
            运行设备
            <select v-model="a.device">
              <option value="default">跟随语音设置</option>
              <option value="auto">自动</option>
              <option v-if="a.engine === 'transformers'" value="gpu">GPU</option>
              <option value="cpu">CPU</option>
            </select>
          </label>
        </div>
        <label v-if="a.stt || a.providerId" class="field">
          模型
          <div class="row">
            <input
              v-model.trim="a.selected"
              list="audio-models"
              :placeholder="a.stt ? '输入转写模型 ID' : '选择模型或输入仓库 ID'"
              autocomplete="off"
            />
            <button v-if="canPick" class="icon secondary" title="选择音频模型" @click="browse">
              <Folder :size="15" />
            </button>
            <button v-if="a.providerId" class="icon secondary" title="获取在线模型" @click="a.fetchProvider()">
              <RefreshCw :size="15" />
            </button>
          </div>
          <datalist id="audio-models"><option v-for="model in a.models" :key="model" :value="model" /></datalist>
        </label>
        <select
          v-if="a.models.length && (a.stt || a.providerId)"
          :value="''"
          aria-label="可用音频模型"
          @change="a.selected = ($event.target as HTMLSelectElement).value"
        >
          <option disabled value="">可选模型（{{ a.models.length }}）</option>
          <option v-for="model in a.models" :key="model" :value="model">
            {{ model }}{{ a.current?.downloaded_models?.includes(model) ? ' · 已下载' : '' }}
          </option>
        </select>
        <template v-if="!a.providerId && !a.systemSpeech">
          <small v-if="a.stt && a.current?.available === false">
            未找到 {{ engineNames[a.engine] }}。{{
              a.engine === 'transformers'
                ? '请先配置独立计算环境。'
                : a.engine === 'mtmd'
                  ? '需要 llama-mtmd-cli 以及配套投影权重。'
                  : '可在推理引擎页安装所需组件。'
            }}
            <button
              v-if="a.engine !== 'transformers'"
              class="link"
              @click="navigate('models', { tab: 'engines' })"
            >
              推理引擎
            </button>
          </small>
          <small v-if="a.localAudio && row?.family === 'pocket_tts'">已包含配套音色，可离线使用。</small>
          <details v-if="!a.stt || a.variants.length > 1">
            <summary>模型加载选项</summary>
            <div class="stack">
              <label v-if="!a.stt" class="field">
                运行设备
                <select v-model="a.device">
                  <option value="auto">自动</option>
                  <option value="cpu">CPU</option>
                </select>
              </label>
              <label v-if="a.variants.length" class="field">
                量化版本
                <select aria-label="音频量化版本" v-model="a.variant">
                  <option v-for="(v, i) of a.variants" :value="i ? v : ''" :key="v">{{ v.toUpperCase() }}</option>
                </select>
              </label>
              <label v-if="a.stt && a.engine === 'mtmd'" class="field">
                上下文长度
                <input v-model.number="a.contextLength" type="number" min="0" max="65536" />
              </label>
            </div>
          </details>
          <div class="button-row">
            <button
              v-if="
                !a.stt ||
                a.current?.models.includes(a.selected) ||
                (a.current?.custom_repo && /^[^/]+\/[^/]+$/.test(a.selected))
              "
              class="secondary"
              :disabled="!canLoad || (a.stt && isDownloaded)"
              @click="a.check"
            >
              <ArrowDownToLine :size="14" />
              {{ a.stt ? (isDownloaded ? '已下载' : '下载') : '检查文件' }}
            </button>
            <button
              class="secondary"
              :disabled="!canLoad || a.matches || (a.stt ? a.current?.available === false : !a.status.available)"
              @click="a.load"
            >
              <Power :size="14" />
              {{ a.localAudio && !isDownloaded ? '下载并选用' : '选用' }}
            </button>
            <button v-if="a.active" title="取消选用" @click="a.unload">
              <PowerOff :size="14" />
              取消选用
            </button>
          </div>
          <small v-if="a.active" class="online">
            已选用 · {{ a.active }} {{ a.stt ? a.current?.gguf_variant : a.status.audio_options?.variant }}
          </small>
          <small v-if="a.stt && !a.matches">
            请先下载模型{{
              a.engine === 'gguf'
                ? '或选择本地 .bin 文件'
                : a.engine === 'transformers'
                  ? '或选择本地 Whisper 目录'
                  : ''
            }}，再点击“选用”。
          </small>
          <small v-if="a.plan">
            {{
              a.plan.incompatible_reason ||
              (a.plan.plan_failed
                ? '文件列表不完整'
                : '待下载 ' + bytes(a.plan.total_bytes) + ' · 共需 ' + bytes(a.plan.required_bytes))
            }}
          </small>
        </template>
        <template v-else-if="a.providerId">
          <small v-if="a.audioCpp">
            音频任务将交给本机 {{ a.provider?.display_name }}，仅共享本次所选音频的临时文件。
          </small>
          <small v-else>
            {{ a.stt ? '音频' : '文本' }}将发送至 {{ a.provider?.display_name || '所选服务' }}。
          </small>
          <label v-if="a.workflow === 'speak'" class="field">
            在线音色
            <div class="row">
              <input v-model.trim="a.remoteVoice" list="remote-voices" placeholder="输入音色 ID" />
              <button
                class="icon secondary"
                title="获取在线音色"
                :disabled="!a.selected"
                @click="a.fetchProvider(true)"
              >
                <RefreshCw :size="15" />
              </button>
            </div>
            <datalist id="remote-voices">
              <option v-for="v in a.remoteVoices" :key="v.id" :value="v.id">{{ v.name }}</option>
            </datalist>
          </label>
        </template>
        <label v-if="a.music" class="field">
          模式
          <select v-model="a.song.mode" :disabled="a.inputBusy">
            <option value="song" v-if="!a.selected.endsWith('-sfx')">
              {{ row?.family === 'stable_audio' ? '纯音乐' : '歌曲' }}
            </option>
            <option
              value="sfx"
              v-if="!a.localAudio || (row?.family === 'stable_audio' && !a.selected.endsWith('-music'))"
            >
              音效
            </option>
            <option value="edit">编辑音乐</option>
          </select>
        </label>
        <AudioInput
          v-if="a.needsSource"
          v-model="a.source"
          :title="a.stt ? '待转写音频' : '源音频'"
          :voices="a.workflow === 'edit' ? [] : a.voices"
          @refresh="a.refreshVoices"
          @busy="a.transferring.source = $event"
        />
        <template v-if="a.stt">
          <div class="columns">
            <label class="field">
              语言
              <input v-model.trim="a.language" placeholder="自动识别" maxlength="64" />
            </label>
            <label class="field">
              口音提示
              <input v-model.trim="a.accent" placeholder="可选" maxlength="200" />
            </label>
          </div>
          <label class="field">
            记录名称
            <input v-model="a.title" placeholder="默认使用文件名" maxlength="255" />
          </label>
          <div class="button-row flags">
            <label>
              <input v-model="a.timestamps" type="checkbox" />
              时间戳
            </label>
            <label v-if="a.providerId || a.current?.translate">
              <input type="checkbox" v-model="a.translateSpeech" />
              翻译为英语
            </label>
            <label>
              <input v-model="a.speakers" type="checkbox" />
              区分说话人
            </label>
          </div>
          <div class="stack" v-if="!a.providerId && a.speakers">
            <small>使用本机 Sortformer 区分最多四位说话人。请自行核对交叠语音。</small>
            <button
              class="secondary"
              v-if="!a.diarization.available"
              @click="navigate('models', { tab: 'engines' })"
            >
              安装 audio.cpp
            </button>
            <button class="secondary" v-else-if="!a.diarization.downloaded" @click="a.downloadDiarization()">
              下载 Sortformer（约 168 MiB）
            </button>
          </div>
          <small v-if="a.timestamps">模型未提供时间轴时，会按实际音频片段标记起止时间。</small>
        </template>
        <template v-if="a.workflow === 'convert'">
          <div class="columns">
            <label class="field">
              模式
              <select v-model="a.conversion.mode">
                <option value="speech">说话</option>
                <option v-if="row?.family !== 'chatterbox'" value="singing">歌唱</option>
              </select>
            </label>
            <label class="field">
              风格来源
              <select v-model="a.conversion.style">
                <option value="source">源音频</option>
                <option v-if="!a.localAudio || row?.family === 'vevo2'" value="target">目标音色</option>
              </select>
            </label>
            <label class="field" v-if="row?.family !== 'chatterbox'">
              音高（半音）
              <input
                v-model.number="a.conversion.pitch"
                type="number"
                min="-24"
                max="24"
                :disabled="a.conversion.auto"
              />
            </label>
            <label class="row" v-if="!a.localAudio || row?.family === 'seed_vc'">
              <input v-model="a.conversion.auto" type="checkbox" />
              自动音高
            </label>
          </div>
          <label class="field" v-if="!a.localAudio">
            目标音色
            <select v-model="a.conversion.voice" :disabled="a.inputBusy">
              <option value="">参考录音</option>
              <option v-for="voice in ['default', 'manthos', 'chocola', 'fraise']" :key="voice">
                {{ voice }}
              </option>
            </select>
          </label>
        </template>
        <template
          v-if="
            a.advanced &&
            ((a.tts && (!a.localAudio || a.workflow === 'clone')) ||
              (a.workflow === 'convert' && !a.conversion.voice))
          "
        >
          <AudioInput
            v-model="a.reference"
            :title="a.workflow === 'speak' ? '参考音色（可选）' : '参考音色'"
            :voices="a.voices"
            @refresh="a.refreshVoices"
            @busy="a.transferring.reference = $event"
          />
          <small v-if="a.reference || a.workflow === 'clone'">请仅使用你有权使用的声音。</small>
        </template>
        <label
          v-if="
            a.advanced &&
            ((a.workflow === 'convert' && (!a.localAudio || a.conversion.style === 'target')) ||
              (a.workflow === 'edit' && !a.localAudio) ||
              (a.tts && a.reference && (!a.localAudio || a.workflow === 'clone')))
          "
          class="field"
        >
          {{ a.tts ? '参考音色文本' : '源音频原文' }}
          <textarea v-model="a.referenceText" rows="3" placeholder="与音频内容一致的文字"></textarea>
        </label>
        <label v-if="a.requiresText" class="field">
          {{ a.music ? '创作描述' : a.workflow === 'edit' ? '编辑后的文本' : '合成文本' }}
          <textarea
            v-model="a.text"
            rows="5"
            :placeholder="a.music ? '描述风格、节奏、氛围和乐器…' : '输入需要朗读的文字…'"
          ></textarea>
        </label>
        <template v-if="a.tts">
          <label
            v-if="
              !a.systemSpeech &&
              (!a.localAudio || ['qwen3_tts', 'voxcpm2', 'firered_audio'].includes(row?.family || ''))
            "
            class="field"
          >
            声音描述
            <textarea
              v-model="a.instructions"
              rows="2"
              placeholder="语气、语速和情绪（可选）"
              maxlength="4000"
            ></textarea>
          </label>
          <div class="columns">
            <label v-if="a.advanced" class="field">
              语言
              <input v-model="a.language" placeholder="由模型决定" />
            </label>
            <label class="field">
              语速倍数
              <input v-model.number="a.speed" type="number" min=".25" max="4" step=".05" placeholder="1.0" />
            </label>
          </div>
        </template>
        <template v-if="a.workflow === 'edit'">
          <label class="field" v-if="!a.localAudio || row?.family === 'firered_audio'">
            编辑模式
            <select v-model="a.edit.mode">
              <option value="words">修改文本</option>
              <option value="delivery">调整表达</option>
            </select>
          </label>
          <template v-if="a.edit.mode === 'words'">
            <label class="field" v-if="!a.localAudio || row?.family === 'dots_tts'">
              DotTTS 标记
              <textarea
                v-model="a.edit.markup"
                rows="3"
                maxlength="5000"
                placeholder='完整原文，用 &lt;sub targ="新词"&gt;原词&lt;/sub&gt; 标记要替换的部分'
              ></textarea>
            </label>
            <label class="field" v-if="!a.localAudio || row?.family === 'firered_audio'">
              FireRedAudio 指令
              <textarea v-model="a.edit.delivery" rows="3" placeholder="每行一条，最多 8 条"></textarea>
            </label>
          </template>
          <div v-else class="columns">
            <label class="field">
              语速倍数
              <input v-model.number="a.speed" type="number" min=".5" max="2" step=".05" placeholder="1.0" />
            </label>
            <label class="field">
              音高步长
              <input v-model.number="a.edit.pitch" type="number" min="-12" max="12" />
            </label>
          </div>
          <small>源音频限定在 30 秒内，编辑指令格式由模型决定。</small>
        </template>
        <template v-if="a.music">
          <template v-if="a.song.mode === 'song' && row?.family !== 'stable_audio'">
            <label class="row">
              <input v-model="a.song.instrumental" type="checkbox" />
              纯音乐
            </label>
            <label v-if="!a.song.instrumental" class="field">
              歌词
              <textarea v-model="a.song.lyrics" rows="5" maxlength="20000"></textarea>
            </label>
          </template>
          <template v-if="a.song.mode === 'edit'">
            <label class="field">
              编辑操作
              <select v-model="a.song.action">
                <option v-if="!a.localAudio || row?.family === 'ace_step'" value="repaint">局部重绘</option>
                <option v-if="!a.localAudio || row?.family === 'stable_audio'" value="inpaint">填充</option>
                <option v-if="!a.localAudio || row?.family === 'ace_step'" value="extend">延长</option>
                <option v-if="!a.localAudio || row?.family === 'ace_step'" value="continue">续写</option>
                <option v-if="!a.localAudio || row?.family === 'ace_step'" value="cover">翻唱</option>
                <option v-if="!a.localAudio || row?.family === 'stable_audio'" value="restyle">更换风格</option>
              </select>
            </label>
            <div v-if="['repaint', 'inpaint'].includes(a.song.action)" class="columns">
              <label class="field">
                开始（秒）
                <input v-model.number="a.song.start" type="number" step=".25" min="0" />
              </label>
              <label class="field">
                结束（秒）
                <input v-model.number="a.song.end" type="number" step=".25" min=".25" />
              </label>
            </div>
            <label v-if="['continue', 'extend'].includes(a.song.action)" class="field">
              延长（秒）
              <input v-model.number="a.song.extend" type="number" min="1" max="600" />
            </label>
            <label v-else class="field">
              强度 {{ a.song.strength }}
              <input v-model.number="a.song.strength" type="range" min="0" max="1" step=".05" />
            </label>
          </template>
          <div class="columns">
            <label v-if="a.song.mode !== 'edit'" class="field">
              时长（秒）
              <input v-model.number="a.song.duration" type="number" min=".5" max="600" step=".5" />
            </label>
            <label class="field">
              变体数
              <input v-model.number="a.song.variations" type="number" min="1" max="4" />
            </label>
          </div>
        </template>
        <details v-if="!a.stt && a.advanced">
          <summary>生成选项</summary>
          <div class="stack">
            <AudioInput
              v-if="a.tts && !a.localAudio"
              v-model="a.emotion"
              title="情绪参考（可选）"
              :voices="a.voices"
              @refresh="a.refreshVoices"
              @busy="a.transferring.emotion = $event"
            />
            <div class="columns">
              <label class="field">
                随机种子
                <input v-model.number="a.seed" type="number" placeholder="随机" />
              </label>
              <label v-if="a.tts || a.workflow === 'edit'" class="field">
                最大 Token
                <input v-model.number="a.maxTokens" type="number" min="1" placeholder="默认" />
              </label>
            </div>
            <label class="field">
              模型参数（JSON）
              <textarea v-model="a.options" rows="3" spellcheck="false" placeholder="{}"></textarea>
            </label>
            <small v-if="a.localAudio">
              可填写 temperature、top_p、top_k、guidance_scale 或 num_inference_steps 等参数，支持情况取决于模型。
            </small>
          </div>
        </details>
      </fieldset>
      <button v-if="canStop" class="secondary danger submit" :disabled="a.stopping" @click="a.stop">
        <CircleStop :size="16" />
        停止
      </button>
      <button v-else class="primary submit" :disabled="!a.ready" @click="a.submit">
        <component :is="a.stt ? Type : Sparkles" :size="16" />
        {{ a.stt ? '开始转写' : '生成音频' }}
      </button>
      <button class="muted" @click="navigate('settings', { tab: 'providers' })">
        <Settings2 :size="14" />
        管理服务商
      </button>
    </section>
    <section class="viewer">
      <div v-if="a.problem" role="alert" class="issue">{{ a.problem }}</div>
      <div v-if="a.notice" role="status" class="hint notice">{{ a.notice }}</div>
      <div v-if="a.working" class="output" role="status">
        <span class="empty-icon"><LoaderCircle class="spin" :size="26" /></span>
        <h3>{{ a.activity }}</h3>
        <progress :value="a.progress || undefined" max="1"></progress>
        <p>{{ a.selected }} {{ a.progress ? Math.round(a.progress * 100) + '%' : '' }}</p>
      </div>
      <div v-else-if="!a.stt && a.result" class="output tracks">
        <span class="empty-icon"><Headphones :size="23" /></span>
        <h3>{{ a.result.model }}</h3>
        <div v-for="clip in output" :key="clip.id" class="track">
          <div class="between">
            <span>
              {{ clip.role === 'output' ? '输出音频' : clip.role }} · {{ audioTime(clip.duration_s) }} ·
              {{ clip.sample_rate }} Hz
            </span>
            <button title="保存 WAV" @click="save(clip.id)">
              <Download :size="15" />
              WAV
            </button>
          </div>
          <audio :src="blobURL(assetPath('audio', clip.id))" controls preload="metadata"></audio>
        </div>
        <template v-if="a.result.audio">
          <audio controls :src="'data:audio/wav;base64,' + a.result.audio.data"></audio>
          <p>记录保存失败，请通过播放器保存音频。</p>
        </template>
      </div>
      <div v-else-if="!a.stt || (!a.partial && !a.transcript)" class="output">
        <span class="empty-icon"><component :is="a.stt ? Mic : AudioLines" :size="25" /></span>
        <h3>{{ translateUI(workflows[a.workflow]) }}</h3>
        <p>
          {{
            a.stt
              ? '选择或录制一段音频，将语音转成可导出的文字和字幕。'
              : '加载支持当前任务的音频模型，生成后的音轨可以在这里试听和保存。'
          }}
        </p>
      </div>
      <Transcripts
        v-if="a.stt"
        v-model="a.transcript"
        :revision="a.revision"
        :partial="a.partial"
        :running="!!a.working"
        @clear="a.partial = ''"
      />
      <Gallery kind="audio" :revision="a.revision" @removed="a.removed" @use="a.useClip" @reuse="a.reuse" />
    </section>
  </div>
</template>
<style scoped>
.between {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
}
.flags {
  gap: 18px !important;
}
.flags label {
  display: flex;
  align-items: center;
  gap: 7px;
}
.online {
  color: var(--accent) !important;
}
.notice {
  white-space: pre-wrap;
  padding: 12px 14px;
  background: var(--soft);
  border-radius: 10px;
}
.track {
  width: min(100%, 500px);
  font-size: 13px;
}
.tracks audio {
  width: 100%;
  height: 40px;
}
pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 210px;
  overflow: auto;
  margin: 0;
  font-size: 12px;
  user-select: text;
}
.spin {
  animation: rotate-audio 1.8s linear infinite;
}
@keyframes rotate-audio {
  to {
    transform: rotate(360deg);
  }
}
</style>
