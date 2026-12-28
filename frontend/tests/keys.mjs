import assert from 'node:assert/strict'
import test from 'node:test'
import { keyStroke, formatStroke, sendIntent } from '../src/keyNames.ts'

test('键盘平台、标点、输入法和 AltGraph', () => {
  const e = { key: 'p', code: 'KeyP', metaKey: true, shiftKey: true }
  assert.equal(keyStroke(e, true), 'Mod+Shift+P')
  assert.equal(keyStroke(e, false), '')
  assert.equal(keyStroke({ ...e, metaKey: false, ctrlKey: true }, false), 'Mod+Shift+P')
  assert.equal(keyStroke({ ...e, metaKey: false, ctrlKey: true }, true), 'Ctrl+Shift+P')
  assert.equal(keyStroke({ ...e, key: '?', code: 'Slash' }, true), 'Mod+Shift+/')
  assert.equal(keyStroke({ ...e, keyCode: 229 }, true), '')
  assert.equal(keyStroke({ ...e, isComposing: true }, true), '')
  assert.equal(
    keyStroke({ ...e, metaKey: false, ctrlKey: true, altKey: true, getModifierState: () => true }, false),
    ''
  )
  assert.equal(formatStroke('Mod+Alt+K', true), '⌘⌥K')
})
test('多行发送、反向排队和自定义替换', () => {
  const send = (key, mode = 'enter', running = false, queue = true, draft = 'hi', keys = ['Enter']) =>
    sendIntent(key, keys, draft, mode, running, queue)
  assert.equal(send('Enter'), 'send')
  assert.equal(send('Shift+Enter'), undefined)
  assert.equal(send('Enter', 'always'), undefined)
  assert.equal(send('Enter', 'multiline', false, true, 'line\nline'), undefined)
  assert.equal(send('Mod+Enter', 'multiline', false, true, 'line\nline'), 'send')
  assert.equal(send('Mod+Enter', 'enter', true), 'steer')
  assert.equal(send('Mod+Shift+Enter', 'always', true, false), 'queue')
  assert.equal(send('Mod+Enter', 'always', true, true), 'queue')
  assert.equal(send('Enter', 'enter', true, false), 'steer')
  assert.equal(send('Enter', 'enter', false, false, 'hi', ['Mod+Y']), undefined)
  assert.equal(send('Mod+Y', 'always', false, false, 'hi', ['Mod+Y']), 'send')
})
