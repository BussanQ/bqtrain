import { api, confirmAction } from '../api'
export interface AvailableSkill {
  name: string
  description: string
  enabled: boolean
  user_invocable?: boolean
  linked?: boolean
  source: string
  instructions?: string
  digest?: string
}
const path = (id: string) => (id ? '?project_id=' + encodeURIComponent(id) : '')
export async function availableSkills(project: string) {
  const rows = await api<AvailableSkill[]>('/api/skills' + path(project))
  return rows.filter((x) => x.enabled && x.user_invocable !== false)
}

// Match only text composed by the user, before replay, file and role injections.
export async function reviewSkills(message: string, project: string, destinations: string[], tools: boolean) {
  const names = new Set<string>()
  for (const [i, token] of message.trim().split(/\s+/).entries()) {
    if (!token.startsWith('@') && !(i === 0 && token.startsWith('/'))) continue
    const id = token.slice(1).replace(/[,，.。:：;；!?！？]+$/, '')
    if (/^[a-z0-9][a-z0-9-]{0,63}$/.test(id)) names.add(id)
    if (names.size >= 12) break
  }
  const pins: Record<string, string> = {}
  if (!names.size) return pins
  const active = await availableSkills(project)
  const reviewed: string[] = []
  let bytes = 0
  for (const name of names) {
    const skill = active.find((x) => x.name === name)
    if (!skill) continue
    const doc = await api<AvailableSkill>('/api/skills/' + encodeURIComponent(name) + path(project))
    if (doc.user_invocable === false || !doc.enabled || !doc.digest) continue
    const size = new TextEncoder().encode(doc.instructions || '').length
    bytes += size
    if (bytes > 65536) throw new Error('所选技能超过 64 KiB')
    if (doc.linked || destinations.length || tools)
      reviewed.push(
        '@' + name + ' · ' + size + ' 字节\n' + (doc.instructions || '').slice(0, 500) + (size > 500 ? '…' : '')
      )
    pins[name] = doc.digest
  }
  if (reviewed.length) {
    const target = destinations.length ? '发送给外部模型 ' + destinations.join('、') : '用于本轮本机模型'
    const detail = tools ? '模型可申请使用已启用的工具。' : ''
    if (
      !(await confirmAction('确认将以下技能的完整指令' + target + '？' + detail + '\n\n' + reviewed.join('\n\n')))
    )
      return null
  }
  return pins
}
