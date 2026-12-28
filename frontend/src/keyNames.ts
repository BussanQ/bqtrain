const punctuation: Record<string, string> = {
  Minus: '-',
  Equal: '=',
  Semicolon: ';',
  Quote: "'",
  BracketLeft: '[',
  BracketRight: ']',
  Backslash: '\\',
  Comma: ',',
  Period: '.',
  Slash: '/',
  NumpadEnter: 'Enter',
}
type Stroke = Pick<
  KeyboardEvent,
  'ctrlKey' | 'altKey' | 'metaKey' | 'shiftKey' | 'key' | 'code' | 'isComposing' | 'keyCode' | 'getModifierState'
>

export function keyStroke(e: Stroke, mac: boolean) {
  if (
    e.isComposing ||
    e.keyCode === 229 ||
    e.key === 'Dead' ||
    e.key === 'Process' ||
    (!mac && e.getModifierState?.('AltGraph'))
  )
    return ''
  if (e.metaKey && !mac) return ''
  const keys: string[] = []
  if (e.metaKey || (e.ctrlKey && !mac)) keys.push('Mod')
  if (e.ctrlKey && mac) keys.push('Ctrl')
  if (e.altKey) keys.push('Alt')
  if (e.shiftKey) keys.push('Shift')
  if (['Alt', 'Meta', 'Control', 'Shift', 'AltGraph', 'CapsLock', 'Unidentified', 'Fn'].includes(e.key)) return ''
  const raw = punctuation[e.code] || (/^(?:Key[A-Z]|Digit[0-9])$/.test(e.code) ? e.code.slice(-1) : e.key)
  const name = raw === ' ' ? 'Space' : raw.length === 1 ? raw.toUpperCase() : raw
  if (!name || name.includes('+')) return ''
  return [...keys, name].join('+')
}
export function formatStroke(stroke: string, mac: boolean) {
  const names: Record<string, string> = {
    Mod: mac ? '⌘' : 'Ctrl',
    Ctrl: '⌃',
    Alt: mac ? '⌥' : 'Alt',
    Shift: mac ? '⇧' : 'Shift',
    Enter: 'Enter',
    Escape: 'Esc',
    ArrowUp: '↑',
    ArrowDown: '↓',
    ArrowRight: '→',
    ArrowLeft: '←',
    Space: '空格',
    Backspace: '退格',
  }
  return stroke
    .split('+')
    .map((v) => names[v] || v)
    .join(mac ? '' : ' + ')
}
export type SendMode = 'enter' | 'multiline' | 'always'
export function sendIntent(
  combo: string,
  keys: string[],
  draft: string,
  mode: SendMode,
  running: boolean,
  queue: boolean
) {
  const multiline = mode === 'always' || (mode === 'multiline' && draft.includes('\n'))
  const enter = keys.includes('Enter')
  const base = enter ? (multiline ? 'Mod+Enter' : 'Enter') : ''
  if (enter && combo === 'Enter' && multiline) return
  if ((combo === base && base) || keys.includes(combo) || (!running && enter && combo === 'Mod+Enter'))
    return running ? (queue ? 'queue' : 'steer') : 'send'
  if (running && enter && combo === (multiline ? 'Mod+Shift+Enter' : 'Mod+Enter')) return queue ? 'steer' : 'queue'
}
