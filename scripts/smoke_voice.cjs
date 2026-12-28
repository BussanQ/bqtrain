// Never touch the host microphone or OS recognition. The test bootstrap
// provides a deterministic speech stream before the app bundle loads.
const assert = require('node:assert/strict')
module.exports = async (page) => {
  const button = (name) => page.getByRole('button', { name, exact: true })
  const form = page.locator('.settings .voice')
  const chooseTab = async () => {
    await page.locator('button[title="设置"]').click()
    await page.locator('.settings .options').getByText('语音与听写', { exact: true }).click()
    await page.waitForFunction(() => document.querySelector('.voice .end .primary:enabled'))
  }
  const visit = () => page.locator('button.nav-btn[title="对话"]').click()
  await chooseTab()
  const target = form.getByLabel('麦克风按钮', { exact: true })
  await target.selectOption({ label: '听写到草稿' })
  await form.getByLabel('听写来源', { exact: true }).selectOption('browser')
  await form.getByLabel('保留听写记录', { exact: true }).check()
  await button('检测麦克风').click()
  const input = form.getByLabel('录音输入', { exact: true })
  await input.selectOption('fixture')
  assert.equal(await page.evaluate(() => window.fakeStopped), 1)
  await button('朗读').click()
  await form.getByLabel('显示朗读按钮').uncheck()
  await button('专用词表').click()
  await button('添加词条').click()
  await form.getByLabel('识别结果').fill('bee queue')
  await form.getByLabel('指定写法').fill('BQ')
  await button('保存语音设置').click()
  await page.getByText('语音设置已保存', { exact: true }).waitFor()
  await page.reload()
  await page.locator('button.choose').waitFor()
  await chooseTab()
  assert.equal(await input.inputValue(), 'fixture')
  await button('朗读').click()
  assert.equal(await form.getByLabel('显示朗读按钮').isChecked(), false)
  await visit()
  const draft = page.getByLabel('消息内容', { exact: true })
  const dictation = button('语音听写')
  await page.evaluate(() => (window.allowDictation = false))
  await dictation.click()
  await page.waitForFunction(() => window.askedForDictation === 1)
  assert.equal(await button('完成录音').count(), 0)
  await page.evaluate(() => (window.allowDictation = true))
  await dictation.click()
  await page.locator('.recording').getByText('取消', { exact: true }).click()
  assert.equal(await draft.inputValue(), '')
  const capture = async () => {
    await dictation.click()
    await page.locator('.recording').getByText('bee queue test', { exact: true }).waitFor()
    await button('完成录音').click()
    await page.waitForFunction(
      () => document.querySelector('textarea[aria-label="消息内容"]')?.value === 'BQ test'
    )
    await draft.fill('')
  }
  await capture()
  await page.getByLabel('临时对话', { exact: true }).click()
  await capture()
  await page.getByLabel('临时对话', { exact: true }).click()
  await chooseTab()
  await button('历史记录').click()
  await form.getByText('BQ test', { exact: true }).waitFor()
  assert.equal(await form.locator('.history').count(), 1)
  await form.getByTitle('移除听写记录').click()
  await form.getByText('暂无记录', { exact: true }).waitFor()
}
module.exports.mock = () => {
  window.askedForDictation = 0
  window.fakeStopped = 0
  window.SpeechRecognition = class {
    start() {
      this.onresult({ resultIndex: 0, results: [{ isFinal: true, 0: { transcript: 'bee queue test' } }] })
    }
    stop() {
      this.onend()
    }
    abort() {
      this.onend()
    }
  }
  window.addEventListener('DOMContentLoaded', () => {
    window.go.main.App.Confirm = async (msg) => {
      if (msg.startsWith('浏览器的语音识别')) {
        window.askedForDictation++
        return window.allowDictation
      }
      return true
    }
  })
  Object.defineProperty(navigator, 'mediaDevices', {
    value: {
      getUserMedia: async () => ({ getTracks: () => [{ stop: () => window.fakeStopped++ }] }),
      enumerateDevices: async () => [{ kind: 'audioinput', deviceId: 'fixture', label: 'Test microphone' }],
    },
  })
}

module.exports.workspace = async (page) => {
  const button = (name) => page.getByRole('button', { name, exact: true })
  await button('音频').first().click()
  const work = page.locator('.media-workspace.audio')
  const task = work.getByLabel('选择音频任务')
  const models = work.getByLabel('本机音频模型', { exact: true })
  await work.getByLabel('识别引擎', { exact: true }).selectOption('audiocpp')
  await work.getByLabel('可用音频模型', { exact: true }).selectOption('audiocpp-qwen3-asr-0.6b')
  await work.getByText('模型加载选项', { exact: true }).click()
  const quant = work.getByLabel('音频量化版本')
  await quant.selectOption('f16')
  await work.getByLabel('识别引擎').selectOption('mtmd')
  assert.equal(await quant.inputValue(), '')
  await quant.selectOption('bf16')
  await work.getByText('模型加载选项', { exact: true }).click()
  for (const [flow, id] of Object.entries({
    clone: 'moss-tts-nano',
    convert: 'seed-vc',
    edit: 'dots-tts-edit',
    separate: 'htdemucs',
    music: 'stable-audio-3-small-sfx',
    speak: 'kokoro-82m',
  })) {
    await task.selectOption(flow)
    await models.selectOption('audiocpp-' + id)
    if (flow !== 'speak') assert.equal(await models.locator('option[value="audiocpp-kokoro-82m"]').count(), 0)
  }
  if (process.env.BQTRAIN_AUDIO_ASSETS_TEST !== '1') return
  await button('选用').click()
  await work.getByText('已选用 · audiocpp-kokoro-82m', { exact: false }).waitFor()
  await work.getByText('模型加载选项', { exact: true }).click()
  await quant.selectOption('bf16')
  assert.ok(await button('下载并选用').isEnabled())
  await quant.selectOption('')
  assert.ok(await button('选用').isDisabled())
  await work.getByText('模型加载选项', { exact: true }).click()
  await page.getByLabel('模型音色', { exact: true }).fill('af_heart')
  await work.getByPlaceholder('输入需要朗读的文字…').fill('Hello, testing local speech synthesis.')
  await button('生成音频').click()
  await page.waitForFunction(() => document.querySelector('.tracks audio')?.duration > 0.5)
  await button('取消选用').click()
  await work.getByText('已选用 · audiocpp-kokoro-82m', { exact: false }).waitFor({ state: 'hidden' })
}
