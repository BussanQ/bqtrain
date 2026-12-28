import test from 'node:test'
import assert from 'node:assert/strict'
import {
  branch,
  completionRequest,
  defaults,
  keyOf,
  lastDescendant,
  localProjectTurn,
  modelRequestID,
  parseModelKey,
  requestMessages,
  restoreSettings,
  restrictProjectMCP,
  threadSettings,
  visibleMessage,
} from './protocol.ts'
import { acceptEvent, appendReport, responseStop, settleMessage } from './events.ts'
import { extraOptions, serializeSrt } from './media.ts'
import { sourceRef, readTranscript } from './audio.ts'
import { readPrompts, writePrompts } from './prompts.ts'
import { readHistory, trainingHistory, withoutSystemMessages } from './history.ts'
import { asContext, retrievalBudget, searchBody, separateSources } from './retrieval.ts'

const message = (id, role = 'user', parentId = null, text = '问') => ({
  id,
  role,
  threadId: 'thread',
  parentId,
  createdAt: 1,
  content: [{ type: 'text', text }],
})
const local = { id: 'org/model', name: 'model', quant: 'Q4_K_M' }
const provider = {
  id: 'connection',
  display_name: '服务',
  provider_type: 'openai',
  api_type: 'responses',
  is_enabled: true,
}
const remote = { id: 'org/模型:a::b', name: '模型', provider }
const thread = { id: 'thread', projectId: 'project', title: 'title', modelType: 'base', createdAt: 1 }
const raw = (v) => JSON.stringify(v)

test('分支选择、导入的平铺历史和损坏父指针均能终止', () => {
  const tree = [
    message('q'),
    message('a', 'assistant', 'q'),
    message('b', 'assistant', 'q'),
    message('c', 'user', 'a'),
  ]
  assert.deepEqual(
    branch(tree, 'b').map((m) => m.id),
    ['q', 'b']
  )
  assert.equal(lastDescendant(tree, 'a'), 'c')
  assert.deepEqual(
    branch(tree).map((m) => m.id),
    ['q', 'a', 'c']
  )
  assert.deepEqual(
    branch([message('x'), message('y')]).map((m) => m.id),
    ['x', 'y']
  )
  const cycle = [message('x', 'user', 'y'), message('y', 'assistant', 'x')]
  assert.equal(branch(cycle).length, 2)
  assert.ok(lastDescendant(cycle, 'y'))
  for (const kind of ['opening', 'turn'])
    assert.equal(visibleMessage({ ...tree[0], metadata: { roleplay: { kind } } }), false)
})

test('外部连接模型和 GGUF 的标识独立编码', () => {
  assert.deepEqual(parseModelKey(keyOf(remote)), { providerId: 'connection', id: remote.id })
  assert.equal(modelRequestID(local), 'org/model:Q4_K_M')
  assert.equal(modelRequestID({ ...local, id: '/models/test.gguf' }), '/models/test.gguf')
  assert.equal(modelRequestID({ ...local, id: 'org/model:Q4_K_M' }), 'org/model:Q4_K_M')
  const payload = completionRequest(thread, [message('q')], remote, defaults(), 'run', '')
  assert.equal(payload.provider_id, 'connection')
  assert.equal(payload.external_model, remote.id)
  assert.ok(!Object.hasOwn(payload, 'top_k'))
  assert.equal(payload.session_id, 'project')
  assert.equal(payload.thread_id, 'thread')
  assert.equal(payload.enable_tools, false)
})

test('媒体附件和工具轨迹按顺序重放，工具授权、知识库范围可独立配置', () => {
  const user = message('u')
  user.attachments = [
    {
      content: [
        { type: 'image', image: 'data:image/png;base64,AAA' },
        { type: 'audio', audio: { data: 'BBB', format: 'wav' } },
      ],
    },
  ]
  const response = message('r', 'assistant', 'u', '工具前')
  response.content.push(
    { type: 'tool-call', toolCallId: 'call-1', toolName: 'python', args: { x: 1 }, result: 2 },
    { type: 'text', text: '工具后' }
  )
  const settings = {
    ...defaults(),
    toolsEnabled: true,
    codeToolsEnabled: true,
    webFetchToolsEnabled: true,
    ragEnabled: true,
    ragSource: { type: 'kb', kbId: 'k' },
    mcpEnabledForChat: true,
    mcpChatServerIds: ['s'],
  }
  const payload = completionRequest(
    thread,
    [user, response, message('u2', 'user', 'r')],
    local,
    settings,
    'run',
    '指令'
  )
  assert.deepEqual(
    payload.messages.map((m) => m.role),
    ['system', 'user', 'assistant', 'tool', 'assistant', 'user']
  )
  assert.equal(payload.messages[1].content[1].type, 'image_url')
  assert.equal(payload.messages[1].content[2].type, 'input_audio')
  assert.equal(payload.messages[3].tool_call_id, 'call-1')
  assert.equal(payload.messages[3].content, '2')
  assert.equal(payload.messages[4].content, '工具后')
  assert.equal(payload.rag_scope.kb_id, 'k')
  assert.equal(payload.enable_tools, true)
  assert.deepEqual(payload.enabled_tools, [
    'web_search',
    'python',
    'terminal',
    'edit_file',
    'search_knowledge_base',
  ])
  assert.equal(payload.sandbox_level, 'high')
  assert.equal(payload.tool_call_timeout, settings.toolTimeout)
  assert.equal(payload.max_tool_calls_per_message, settings.toolLimit)
  assert.equal(payload.confirm_tool_calls, true)
  assert.equal(payload.permission_mode, 'ask')
  assert.deepEqual(payload.mcp_server_ids, ['s'])
  assert.equal(requestMessages([user], settings, remote)[0].content[2].replay, undefined)
  assert.equal(restoreSettings(defaults(), { permissionMode: 'full' }).permissionMode, 'ask')
  assert.ok(!Object.hasOwn(threadSettings(settings), 'maxTokens'))
})

test('项目 MCP 允许列表只能缩小本轮选择，禁用和空列表不会自动授予工具', () => {
  const original = { ...defaults(), toolsEnabled: true, mcpEnabledForChat: true, mcpChatServerIds: ['a', 'b'] }
  const settings = restrictProjectMCP(original, ['b', 'c'])
  assert.deepEqual(settings.mcpChatServerIds, ['b'])
  assert.deepEqual(original.mcpChatServerIds, ['a', 'b'])
  assert.deepEqual(restrictProjectMCP(original, null), original)
  assert.equal(restrictProjectMCP(original, []).mcpEnabledForChat, false)
  assert.equal(restrictProjectMCP({ ...original, mcpEnabledForChat: false }, ['a']).mcpEnabledForChat, false)
  assert.equal(restrictProjectMCP({ ...original, mcpChatServerIds: [] }, ['a']).mcpEnabledForChat, false)
  const req = completionRequest({ id: 'thread', projectId: 'project' }, [message('q')], local, settings, 'run', '')
  assert.deepEqual(req.mcp_server_ids, ['b'])
  assert.equal(req.thread_id, 'thread')
  assert.equal(req.session_id, 'project')
})

test('项目资料仅暂停本轮可执行工具，保留原始检索和设置', () => {
  const original = {
    ...defaults(),
    toolsEnabled: true,
    mcpEnabledForChat: true,
    mcpChatServerIds: ['a'],
    codeToolsEnabled: true,
    webFetchToolsEnabled: true,
    ragEnabled: true,
  }
  const turn = localProjectTurn(original)
  const req = completionRequest({ id: 'thread', projectId: 'p' }, [message('q')], local, turn, 'run', '')
  assert.equal(turn.ragEnabled, true)
  assert.equal(req.enable_tools, false)
  assert.equal(req.mcp_enabled, false)
  assert.equal(req.mcp_server_ids, undefined)
  assert.equal(original.toolsEnabled, true)
  assert.deepEqual(original.mcpChatServerIds, ['a'])
})

test('持久化事件断线重放不重复追加，保留推理、文本、工具确认、取消和服务端时间戳', () => {
  const m = { ...message('a', 'assistant', 'q'), content: [] }
  const pos = { seq: 0, status: 'queued' }
  const emit = (seq, payload) => acceptEvent(m, pos, raw({ type: 'chunk', seq, payload }), true)
  emit(1, { choices: [{ delta: { reasoning_content: '想' } }] })
  emit(2, { choices: [{ delta: { content: '答' } }] })
  emit(2, { choices: [{ delta: { content: '答' } }] })
  assert.throws(() => emit(4, {}), /不连续/)
  assert.equal(pos.seq, 2)
  emit(3, {
    _toolEvent: {
      type: 'tool_start',
      tool_name: 'python',
      approval_id: 'a',
      tool_call_id: 't',
      awaiting_confirmation: true,
    },
  })
  assert.equal(m.content.at(-1).pending, true)
  emit(4, { _toolEvent: { type: 'tool_end', tool_call_id: 't', result: '2' } })
  emit(5, { usage: { completion_tokens: 3, prompt_tokens: 2 } })
  assert.deepEqual(
    m.content.map((p) => p.type),
    ['reasoning', 'text', 'tool-call']
  )
  assert.equal(m.content[1].text, '答')
  assert.equal(m.content[2].pending, false)
  const original = {
    ...m,
    createdAt: 381,
    metadata: { generationRunId: 'g', incomplete: { reason: 'cancelled' }, roleplay: { speakerId: 'a' } },
  }
  const run = { id: 'g', status: 'cancelled', lastEventSeq: 5, startedAt: 400, completedAt: 460 }
  const committed = settleMessage(original, m.content, pos, run, 'model')
  assert.equal(committed.createdAt, 381)
  assert.equal(committed.metadata.incomplete.reason, 'cancelled')
  assert.equal(committed.metadata.roleplay.speakerId, 'a')
  assert.equal(committed.metadata.generationSettled, true)
  assert.equal(committed.metadata.bq.tokens, 3)
  assert.equal(committed.metadata.bq.elapsed, 60)
  assert.equal(settleMessage(committed, [], pos, run, 'x'), committed)
  assert.throws(() => settleMessage(original, [], pos, { ...run, lastEventSeq: 6 }, 'x'), /重新打开/)
})

test('直接流的错误和中断可区分', () => {
  const answer = { ...message('a', 'assistant'), content: [] }
  const cursor = { seq: 0, status: 'running' }
  for (const chunk of ['你', '好'])
    acceptEvent(answer, cursor, raw({ choices: [{ delta: { content: chunk } }] }), false)
  acceptEvent(answer, cursor, raw({ error: { message: '模型繁忙' } }), false)
  acceptEvent(answer, cursor, '[DONE]', false)
  assert.equal(answer.content[0].text, '你好')
  assert.equal(cursor.status, 'failed')
  assert.equal(cursor.error, '模型繁忙')
})

test('列表与单条提示词支持含逗号、多行、引号、重复列表名的 CSV 和 JSONL 往返', () => {
  let n = 0
  const id = () => String(++n)
  const entries = [
    { name: '示例,一', text: 'hi\n"世界"' },
    { name: '公式', text: '=1+2' },
  ]
  const lists = [
    { name: '第一组', items: ['A\nB', 'C'] },
    { name: '第一组', items: ['D', 'E'] },
  ]
  for (const ext of ['json', 'jsonl', 'csv']) {
    const group = readPrompts(writePrompts(lists, ext), 'lists.' + ext, id)
    assert.deepEqual(
      group.lists.map((x) => x.items),
      lists.map((x) => x.items)
    )
    const singles = readPrompts(writePrompts(entries, ext), 'test.' + ext, id)
    assert.equal(singles.entries[0].text, entries[0].text)
    assert.equal(singles.entries[1].text, ext === 'csv' ? "'=1+2" : '=1+2')
  }
  const training = JSON.parse(writePrompts([lists[0]], 'training'))
  assert.deepEqual(
    training.conversations.map((t) => t.from),
    ['human', 'gpt', 'human', 'gpt']
  )
  assert.throws(() => readPrompts('broken', 'x.jsonl', id), /JSON/)
})

function byteStream(text) {
  const bytes = new TextEncoder().encode(text)
  return new ReadableStream({
    start(c) {
      for (let i = 0; i < bytes.length; i += 2) c.enqueue(bytes.slice(i, i + 2))
      c.close()
    },
  })
}
test('音频 NDJSON 支持断字节、心跳、末尾无换行和服务端错误', async () => {
  const events = [{ type: 'heartbeat' }, { type: 'progress', text: '你' }, { type: 'complete', text: '你好' }]
  const seen = []
  const result = await readTranscript(byteStream(events.map(raw).join('\r\n')), (p) => seen.push(p.type))
  assert.deepEqual(seen, ['progress', 'complete'])
  assert.equal(result.text, '你好')
  await assert.rejects(
    readTranscript(byteStream(raw({ type: 'error', message: '设备不支持' })), () => {}),
    /设备不支持/
  )
  await assert.rejects(
    readTranscript(byteStream(raw(events[0])), () => {}),
    /中断/
  )
  assert.deepEqual(sourceRef({ kind: 'voice', id: 'v' }), { voice_id: 'v' })
  assert.equal(
    serializeSrt([{ start: 59.9999, end: 3671.005, text: ' 内容 ' }]),
    '1\n00:01:00,000 --> 01:01:11,005\n内容\n'
  )
})

test('附加媒体选项只合并已支持字段', () => {
  assert.deepEqual(extraOptions('{"speed_mode":"eager"}', ['speed_mode']), { speed_mode: 'eager' })
  for (const raw of ['{"provider_id":"external"}', '{"__proto__":{}}', '[]', 'null'])
    assert.throws(() => extraOptions(raw, ['speed_mode']))
})

test('导入恢复分支，隔离原始标识、生成任务、权限、失效参数和远程资源', () => {
  const data = readHistory(
    raw({
      projects: [{ id: 'p', name: '项目', instructions: '项目提示词' }],
      threads: [
        {
          id: 't',
          title: '测试',
          projectId: 'p',
          settings: {
            systemPrompt: '提示词',
            temperature: 15,
            topP: 0.88,
            topK: 1.5,
            permissionMode: 'auto',
            toolsEnabled: true,
            codeToolsEnabled: true,
          },
        },
      ],
      messages: [
        {
          ...message('u'),
          threadId: 't',
          attachments: [
            { id: 'old', name: 'x', content: [{ type: 'image', image: 'https://example.org/x.jpg' }] },
          ],
        },
        { ...message('s', 'system', 'u', '系统指令'), threadId: 't' },
        { ...message('a', 'assistant', 's', '原回复'), threadId: 't', metadata: { generationRunId: 'g' } },
        {
          ...message('b', 'assistant', 's'),
          threadId: 't',
          content: [
            {
              type: 'tool-call',
              toolName: 'x',
              toolCallId: 'c',
              pending: true,
              toolApprovalId: 'abc',
              result: '已完成',
            },
          ],
        },
      ],
    }),
    'backup.json'
  )
  const { thread, messages } = data.conversations[0]
  assert.equal(data.format, 'BQTrain')
  assert.equal(data.conversations[0].projectID, 'p')
  assert.notEqual(thread.id, 't')
  assert.equal(thread.settings.temperature, defaults().temperature)
  assert.equal(thread.settings.topP, 0.88)
  assert.equal(thread.settings.topK, defaults().topK)
  assert.equal(thread.settings.permissionMode, 'ask')
  assert.equal(thread.settings.toolsEnabled, false)
  assert.equal(thread.settings.codeToolsEnabled, false)
  assert.equal(messages[0].attachments, null)
  assert.equal(messages[2].metadata, null)
  assert.equal(messages[3].content[0].pending, false)
  assert.equal(messages[3].content[0].toolApprovalId, undefined)
  const filtered = withoutSystemMessages(messages)
  assert.equal(filtered.length, 3)
  assert.ok(filtered.every((m) => m.threadId === thread.id))
  assert.equal(filtered[2].parentId, filtered[0].id)
  assert.equal(filtered[1].parentId, filtered[0].id)
  assert.equal(branch(filtered).length, 2)
})

test('读取 ChatGPT 隐藏节点、Claude 多段内容与 ShareGPT / OpenAI 训练文件', () => {
  const chatGPT = readHistory(
    raw([
      {
        mapping: {
          n0: { parent: null, message: null },
          n1: {
            parent: 'n0',
            message: { author: { role: 'user' }, content: { parts: ['你好'] }, create_time: 1700000000 },
          },
          n2: {
            parent: 'n1',
            message: {
              author: { role: 'assistant' },
              content: { parts: ['内部步骤'] },
              metadata: { is_visually_hidden_from_conversation: true },
            },
          },
          n3: { parent: 'n2', message: { author: { role: 'assistant' }, content: { parts: ['欢迎'] } } },
        },
      },
    ]),
    'chatgpt.json'
  )
  const first = chatGPT.conversations[0].messages
  assert.equal(chatGPT.format, 'ChatGPT')
  assert.equal(first.length, 2)
  assert.equal(first[0].createdAt, 1700000000000)
  assert.equal(first[1].parentId, first[0].id)
  const claude = readHistory(
    raw({
      chat_messages: [
        { uuid: 'id1', sender: 'human', text: '请回答' },
        {
          uuid: 'id2',
          sender: 'assistant',
          content: [
            { type: 'text', text: '第' },
            { type: 'text', text: '二' },
          ],
          parent_message_uuid: 'id1',
        },
      ],
    }),
    'claude.json'
  ).conversations[0].messages
  assert.equal(claude[1].parentId, claude[0].id)
  for (const shareGPT of [true, false]) {
    const set = readHistory(trainingHistory([first, claude], shareGPT), 'train.jsonl')
    assert.equal(set.conversations[0].messages[1].content[0].text, '欢迎')
    assert.equal(set.conversations[1].messages[1].content[0].text, '第二')
  }
  assert.throws(() => readHistory('{"broken"\n{}', 'x.jsonl'), /第 1 行/)
})

test('检索范围和引用独立处理，工具参数保留原始大整数文本', () => {
  const doc = { documentId: 'doc', filename: '说明书', chunkId: 'chunk', score: 0.8, text: '片段', page: 3 }
  const sentinel = '工具返回\n__RAG_SOURCES__:' + raw([doc])
  const scoped = { ...defaults(), ragEnabled: true, toolsEnabled: true, ragMode: 'lexical' }
  const query = searchBody(' 问题 ', scoped, 'thread', 'project')
  assert.deepEqual(query, {
    query: '问题',
    mode: 'lexical',
    top_k: 5,
    min_score: 0,
    thread_id: 'thread',
    project_id: 'project',
  })
  const kb = searchBody('问题', { ...scoped, ragSource: { type: 'kb', kbId: 'kb' } }, 'thread', 'project')
  assert.equal(kb.kb_id, 'kb')
  assert.equal(kb.thread_id, undefined)
  assert.match(asContext([doc]), /说明书/)
  assert.match(asContext([]), /没有检索到/)
  assert.deepEqual(separateSources(sentinel), { text: '工具返回', references: [doc] })
  const answer = { ...message('a', 'assistant'), content: [] }
  const cursor = { seq: 0, status: 'running' }
  const args = '{"id":9007199254740993}'
  for (const event of [
    { type: 'tool_status', content: '查询中' },
    {
      type: 'tool_start',
      tool_name: 'search_knowledge_base',
      tool_call_id: 't',
      arguments: JSON.parse(args),
      arguments_text: args,
    },
    { type: 'tool_end', tool_call_id: 't', result: sentinel },
  ])
    acceptEvent(answer, cursor, raw({ _toolEvent: event }), false)
  assert.equal(cursor.phase, '查询中')
  assert.equal(answer.content.length, 1)
  assert.deepEqual(answer.content[0].sources, [doc])
  const replay = requestMessages([answer], scoped, local)
  assert.equal(replay[0].tool_calls[0].function.arguments, args)
  assert.equal(replay[1].content, '工具返回')
})

test('语音回复和历史音频重放遵循模型能力，只把最新录音送给非重放引擎', () => {
  const user = (id, data) => ({
    ...message(id),
    attachments: [{ content: [{ type: 'audio', audio: { format: 'wav', data } }] }],
  })
  const speaking = { id: 'voice', name: 'voice', capabilities: { speaks: true } }
  const input = [user('1', 'AAAA'), message('a', 'assistant'), user('2', 'BBBB')]
  const settings = { ...defaults(), spokenReply: true }
  const payload = completionRequest(thread, input, speaking, settings, 'run', '')
  assert.equal(payload.messages[0].content[1].type, 'text')
  assert.equal(payload.messages[2].content[1].input_audio.data, 'BBBB')
  assert.equal(payload.messages[2].content[1].replay, undefined)
  assert.deepEqual(payload.modalities, ['text', 'audio'])
  const replay = completionRequest(thread, input, local, settings, 'run', '')
  assert.equal(replay.messages[0].content[1].replay, true)
  assert.equal(replay.modalities, undefined)
  const answer = { ...message('a', 'assistant'), content: [] }
  acceptEvent(
    answer,
    { seq: 0, status: 'running' },
    raw({ choices: [{ delta: { content: '答复', audio: { data: 'AAAA', format: 'wav' } } }] }),
    false
  )
  assert.deepEqual(
    answer.content.map((p) => p.type),
    ['text', 'audio']
  )
})

test('研究报告按 Python 字符位置合并，忽略已覆盖片段和缺口', () => {
  const report = '资料📘'
  assert.equal(appendReport(report, { offset: 3, delta: '[1]' }), '资料📘[1]')
  assert.equal(appendReport(report, { offset: 1, delta: '料📘[1]' }), '资料📘[1]')
  assert.equal(appendReport(report, { offset: 0, delta: '资料' }), report)
  assert.equal(appendReport(report, { offset: 8, delta: '[2]' }), report)
})

test('群聊保留角色名和对话树，训练样本只包含可见发言', () => {
  const first = message('u', 'user', null, 'What color?')
  const a = {
    ...message('a', 'assistant', 'u', 'Blue.'),
    metadata: { roleplay: { kind: 'reply', speakerName: 'A' } },
  }
  const hidden = {
    ...message('turn', 'user', 'a', 'Internal signal'),
    metadata: { roleplay: { kind: 'turn', speakerName: 'B' } },
  }
  const b = {
    ...message('b', 'assistant', 'turn', 'Green.'),
    metadata: { roleplay: { kind: 'reply', speakerName: 'B' } },
  }
  const turns = branch([first, a, hidden, b], 'b')
  const delivered = requestMessages(turns, { ...defaults(), groupConversation: true }, local)
  assert.equal(delivered[1].content, '「A」 Blue.')
  assert.equal(delivered[3].content, '「B」 Green.')
  assert.equal(requestMessages(turns, defaults(), local)[1].content, 'Blue.')
  assert.equal(JSON.parse(trainingHistory([turns])).messages.length, 3)
  assert(!trainingHistory([turns], true).includes('Internal signal'))
})

test('本机审批事件重放后保持拒绝状态，MCP 历史向模型重放授权别名，来源和原始审批不外发', () => {
  const answer = { ...message('answer', 'assistant'), content: [] }
  const state = { seq: 0, status: 'running' }
  const emit = (seq, payload) => acceptEvent(answer, state, raw({ type: 'chunk', seq, payload }), true)
  const start = {
    type: 'tool_start',
    tool_name: '连接 / read',
    tool_call_id: 'id',
    approval_id: 'bqa-only',
    awaiting_confirmation: true,
    arguments: { query: 'q' },
    provenance: { function_name: 'mcp_alias' },
  }
  emit(1, start)
  emit(2, {
    type: 'tool_end',
    tool_call_id: 'id',
    provenance: { function_name: 'mcp_alias', approval_outcome: 'denied' },
    result: '拒绝',
  })
  emit(1, start)
  assert.equal(answer.content[0].pending, false)
  assert.equal(answer.content[0].isError, true)
  const refs = [{ filename: '来源', text: '摘录', url: 'https://example.invalid/source', citationId: 1 }]
  emit(3, {
    type: 'tool_end',
    tool_call_id: 'search',
    tool_name: 'web_search',
    result: '结果\n__RAG_SOURCES__:' + JSON.stringify(refs),
  })
  assert.deepEqual(answer.content[1].sources, refs)
  const replay = requestMessages([answer], { ...defaults(), toolsEnabled: true }, { id: 'tool-model' })
  assert.equal(replay[0].tool_calls[0].function.name, 'mcp_alias')
  assert.equal(replay[1].tool_call_id, 'id')
  assert.equal(replay[3].content, '结果')
  assert.doesNotMatch(JSON.stringify(replay), /bqa-only|__RAG_SOURCES__/)
  const original = { ...answer, metadata: { generationRunId: 'r', bq: { citations: refs } } }
  const saved = settleMessage(
    original,
    answer.content,
    state,
    { id: 'r', lastEventSeq: 3, status: 'completed' },
    'fixture'
  )
  assert.deepEqual(saved.metadata.bq.citations, refs)
})

test('检索预算限制注入量并预留聊天历史和回答空间', () => {
  assert.equal(retrievalBudget(4096, 256, []), 1365)
  assert.equal(retrievalBudget(100000, 0, []), 12000)
  assert.throws(() => retrievalBudget(1024, 512, ['测试'.repeat(80)]), /上下文不足/)
})

test('电脑操作仅本轮有效，不能复用其他工具或写入对话配置', () => {
  const s = {
    ...defaults(),
    computerSession: 'grant',
    toolsEnabled: true,
    webFetchToolsEnabled: true,
    browserToolsEnabled: true,
    mcpEnabledForChat: true,
    mcpChatServerIds: ['m'],
    fileProject: 'project',
    projectFileAccess: 'write',
    codeToolsEnabled: true,
  }
  const req = completionRequest(thread, [message('q')], local, s, 'run', '')
  assert.deepEqual(req.enabled_tools, ['computer'])
  assert.equal(req.computer_session, 'grant')
  assert.equal(req.mcp_enabled, false)
  assert.equal(req.project_file_access, undefined)
  assert.equal(req.sandbox_attachments, undefined)
  assert.equal(req.mcp_server_ids, undefined)
  assert.equal(threadSettings(s).computerSession, undefined)
  assert.equal(restoreSettings(defaults(), s).computerSession, undefined)
})

test('工具调用次数为零时禁用工具，重试或去重不改变权限', () => {
  const turn = (s) => completionRequest(thread, [message('user')], local, s, 'id', '')
  const options = {
    ...defaults(),
    toolsEnabled: true,
    codeToolsEnabled: true,
    nudgeTools: true,
    dedupTools: true,
    healTools: true,
    toolLimit: 0,
    waitForTools: true,
  }
  const disabled = turn(options)
  assert.equal(disabled.enable_tools, false)
  assert.deepEqual(disabled.enabled_tools, [])
  assert.equal(disabled.computer_session, undefined)
  const value = restoreSettings(defaults(), threadSettings({ ...options, unlimitedTools: true }))
  const active = turn(value)
  assert.equal(active.unlimited_tool_calls, true)
  assert.equal(active.wait_for_tools, true)
  assert.equal(active.auto_heal_tool_calls, true)
  assert.equal(active.nudge_tool_calls, true)
  assert.equal(active.deduplicate_tool_calls, true)
  assert.equal(active.confirm_tool_calls, true)
  assert.equal(active.sandbox_level, 'high')
})

test('引用与备注只按原始文本进入草稿，保留多行引用的边界', async () => {
  const { quoteMessage } = await import('./quotes.ts')
  assert.equal(quoteMessage('  draft  ', []), '  draft  ')
  const a = [
    { id: 'private-source', text: 'first\r\nsecond\n\nlast', comment: ' 确认 ' },
    { id: 'other', text: '> nested', comment: '' },
  ]
  const body = quoteMessage('请解释', a)
  assert.equal(body, '> first\n> second\n> \n> last\n\n确认\n\n> > nested\n\n请解释')
  const payload = completionRequest(thread, [message('q', 'user', null, body)], local, defaults(), 'run', '')
  assert.ok(!JSON.stringify(payload).includes('private-source'))
  assert.ok(JSON.stringify(payload).includes('确认'))
})

test('受信任文件夹只应用在当前本机模型，不存入会话或外发工具结果', () => {
  const settings = { ...defaults(), toolsEnabled: true, codeToolsEnabled: true, trustedFolder: 'session-folder' }
  const make = (target, messages = [message('q')]) =>
    completionRequest(thread, messages, target, settings, 'request', '')
  assert.equal(make(local).trusted_folder, 'session-folder')
  assert.ok(make(local).enabled_tools.includes('trusted_run'))
  assert.equal(threadSettings(settings).trustedFolder, undefined)
  assert.equal(localProjectTurn(settings).trustedFolder, undefined)
  const saved = message('r', 'assistant', 'q', 'text')
  saved.content.push({
    type: 'tool-call',
    toolName: 'trusted_read',
    toolCallId: 'x',
    result: 'fixture-private-file',
  })
  const outgoing = make(remote, [message('q'), saved, message('last')])
  assert.equal(outgoing.trusted_folder, undefined)
  assert.ok(!JSON.stringify(outgoing).includes('fixture-private-file'))
  assert.ok(!outgoing.enabled_tools.includes('trusted_read'))
})

test('temporary replies keep stop causes distinct with and without usage', () => {
  const m = message('a', 'assistant'),
    state = { status: 'running', seq: 0 }
  acceptEvent(
    m,
    state,
    JSON.stringify({ choices: [{ finish_reason: 'length' }], usage: { prompt_tokens: 28, completion_tokens: 4 } }),
    false
  )
  assert.equal(responseStop(m.content, state, 32), 'context_window')
  assert.equal(responseStop(m.content, state, 33), 'length')
  assert.equal(responseStop(m.content, state), 'length')
  assert.equal(responseStop([...m.content, { type: 'tool-call' }], state, 31), 'length')
  acceptEvent(m, state, JSON.stringify({ quote_cut: true, choices: [{ finish_reason: 'stop' }] }), false)
  assert.equal(responseStop(m.content, state), 'quote_cut')
  assert.equal(responseStop([{ type: 'reasoning', text: 'only thoughts' }], state), 'empty')
  assert.equal(responseStop([{ type: 'tool-call' }], state), undefined)
  assert.equal(responseStop([{ type: 'audio' }], { finish: 'stop' }), undefined)
  assert.equal(responseStop([], { finish: 'content_filter' }), 'content_filter')
})
