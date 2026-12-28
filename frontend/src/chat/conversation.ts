import { reactive, watch } from 'vue'
import { requestNotices, sendNotice } from '../notices'
import { accountKey } from '../web'
import { defaults, keyOf, restoreSettings, type Model, type ChatSettings } from './protocol'

export type Visibility = 'auto' | 'expanded' | 'collapsed'
export const displayDefaults = {
  autoScroll: true,
  replyNotification: false,
  showLinkPreviews: true,
  showResponseModel: true,
  showReplyTimes: true,
  showGenerationDetails: false,
  realtime: true,
  inlineEditResponse: true,
  turnNavigation: true,
  composerPosition: 40,
  pastedTextThreshold: 0,
  thinking: 'collapsed' as Visibility,
  toolVisibility: 'collapsed' as Visibility,
  foldTools: false,
  collapseHtml: false,
  previewResources: false,
  pickerWidth: 0,
  pickerHeight: 0,
  pickerScale: 100,
  expandQuantizations: false,
  showAllQuantizations: false,
  showMemoryBar: true,
  fitOnly: false,
  expandLoaded: true,
  monochrome: false,
}
function localOptions() {
  const next = { ...displayDefaults }
  try {
    const raw = JSON.parse(localStorage.getItem(accountKey('chat-display')) || '{}')
    for (const [k, v] of Object.entries(next)) {
      if (typeof raw?.[k] !== typeof v) continue
      if (typeof v === 'string' && !['auto', 'expanded', 'collapsed'].includes(raw[k])) continue
      if (typeof v === 'number' && (!Number.isSafeInteger(raw[k]) || raw[k] < 0 || raw[k] > 500000)) continue
      Object.assign(next, { [k]: raw[k] })
    }
  } catch {}
  return next
}
export const chatDisplay = reactive(localOptions())
watch(chatDisplay, (value) => {
  try {
    localStorage.setItem(accountKey('chat-display'), JSON.stringify(value))
  } catch {}
})
export const accountDefaults = {
  setupComplete: false,
  confirmBeforeDeleting: true,
  alwaysDeleteFiles: false,
  autoTitleNewChats: true,
  temporaryByDefault: false,
  projectAttachments: false,
  rememberParamsPerModel: false,
  autoCompact: false,
  compactPercent: 80,
  continueOnClose: true,
  askUserEnabled: false,
}
export type ChatPreferences = typeof accountDefaults
export type ChatSample = ReturnType<typeof sampler>
export type ModelSamples = Record<string, Partial<ChatSample>>
export function chatPreferences(saved?: Partial<ChatPreferences>) {
  const next = { ...accountDefaults }
  for (const [k, v] of Object.entries(next)) {
    const value = saved?.[k as keyof ChatPreferences]
    if (typeof value === typeof v) Object.assign(next, { [k]: value })
  }
  next.compactPercent = Math.min(98, Math.max(40, Math.round(next.compactPercent)))
  return next
}

export function sampleKey(model: Model) {
  return keyOf(model) + (model.quant ? '\u0000' + model.quant : '')
}
// Never restore permissions, tools, attachments or selected data sources
// from a model or a named generation preset.
export function sampler(s: ChatSettings) {
  const {
    temperature,
    topP,
    topK,
    minP,
    repetitionPenalty,
    presencePenalty,
    maxTokens,
    systemPrompt,
    seed,
    reasoningEnabled,
    reasoningEffort,
    stop,
    json,
    autoCompact,
    compactPercent,
  } = s
  return {
    temperature,
    topP,
    topK,
    minP,
    repetitionPenalty,
    presencePenalty,
    maxTokens,
    systemPrompt,
    seed,
    reasoningEnabled,
    reasoningEffort,
    stop,
    json,
    autoCompact,
    compactPercent,
  }
}
export function applySample(s: ChatSettings, patch?: Partial<ChatSample>) {
  if (!patch) return { ...s }
  const safe: Partial<ChatSample> = {}
  for (const key of Object.keys(sampler(s)) as (keyof ChatSample)[]) {
    if (patch[key] !== undefined) Object.assign(safe, { [key]: patch[key] })
  }
  return restoreSettings({ ...s, maxTokens: patch.maxTokens ?? s.maxTokens }, safe)
}
export function accountPreset(settings: ChatPreferences, params?: Partial<ChatSample>) {
  const next = applySample(defaults(), params)
  next.autoCompact = settings.autoCompact
  next.compactPercent = settings.compactPercent
  next.askUserEnabled = settings.askUserEnabled
  return next
}
export function showActivity(mode: Visibility, active: boolean) {
  return mode === 'expanded' || (mode === 'auto' && active)
}

export const requestReplyNotifications = requestNotices
export function replyReady(id: string) {
  if (chatDisplay.replyNotification) sendNotice('reply', id)
}
