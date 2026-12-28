import { appearance, calendarDay, season } from './appearance'
import { festivalGreeting } from './seasons'
import { label as translateUI } from './words'
import { computed, shallowRef } from 'vue'
import { api, blobURL, connected, engine } from './api'
import { user } from './web'

export type Profile = {
  revision: string
  name: string
  nickname: string
  share_nickname: boolean
  picture: 'default' | 'none' | 'leaf' | 'moon' | 'star' | 'wave' | 'mountain' | 'flame' | 'upload'
  shape: 'circle' | 'rounded' | 'none'
  greeting: 'default' | 'hidden' | 'custom'
  text: string
  avatar_rev?: string
  greeting_rev?: string
}
export const profilePath = '/api/settings/profile'
export const profile = shallowRef<Profile>()
let request = 0
export function setProfile(data?: Profile) {
  request++
  profile.value = data
}
export async function refreshProfile() {
  const ticket = ++request
  const base = engine.value?.base
  const data = await api<Profile>(profilePath)
  if (ticket === request && base === engine.value?.base) profile.value = data
  return data
}
export function profileAsset(kind: 'avatar' | 'greeting', p?: Profile) {
  const rev = p?.[kind === 'avatar' ? 'avatar_rev' : 'greeting_rev']
  return rev && connected() ? blobURL(profilePath + '/' + kind + '?rev=' + encodeURIComponent(rev)) : ''
}
export const profileName = computed(() => profile.value?.name || user.value?.name || translateUI('个人资料'))
export const greeting = computed(() => {
  const p = profile.value
  if (p?.greeting === 'hidden') return ''
  if (p?.greeting === 'custom' && p.text) return p.text
  const name = p?.nickname || p?.name
  if (season.value && appearance.season_greeting && p?.greeting !== 'custom') {
    const salutation = translateUI(festivalGreeting(season.value, calendarDay.value))
    return name ? salutation + translateUI('，') + name : salutation
  }
  return name ? translateUI('你好，') + name : translateUI('想聊点什么？')
})
