import { api, confirmAction } from '../api'
import { modelRequestID, textOf, type Message, type Model } from './protocol'
import type { Person } from './people'
export type ComposeKind = 'rewrite' | 'reply' | 'continue' | 'assistant' | 'commit' | 'title'
export async function compose(
  model: Model,
  kind: ComposeKind,
  text: string,
  instructions: string,
  signal?: AbortSignal
) {
  const provider = model.provider
  if (
    provider &&
    !(await confirmAction(
      '将这次选中的文本与写作要求发送给「' +
        provider.display_name +
        '」的 ' +
        model.name +
        '，可能产生费用。要继续吗？'
    ))
  )
    return
  return api<{ text: string; draft?: Person }>(
    '/api/chat/compose',
    {
      kind,
      text,
      instructions,
      model: modelRequestID(model),
      provider: provider?.id,
      version: provider?.updated_at,
      share: !!provider,
    },
    'POST',
    {},
    signal
  )
}
export function textHistory(messages: Message[]) {
  let available = 54000
  const rows: string[] = []
  for (const msg of messages.slice(-30).reverse()) {
    const text = textOf(msg).trim()
    if (!text || msg.role === 'system') continue
    const row = (msg.metadata?.roleplay?.speakerName || msg.role) + ' · ' + text
    rows.unshift(row.slice(-available))
    available -= row.length + 2
    if (available <= 0) break
  }
  return rows.join('\n\n')
}
