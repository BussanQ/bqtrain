import assert from 'node:assert/strict'
import test from 'node:test'
import { linkName, readResource, readText, previewSource, tabBlob } from '../src/chat/resourceFiles.ts'

const file = { name: '研究.txt', url: '/api/sample' }
test('链接文件名去掉查询参数、路径分隔符和伪装后缀', () => {
  const name = (p) => linkName('https://example.invalid/a/' + p + '?key=test#token')
  assert.equal(name('笔记.txt'), '笔记.txt')
  assert.equal(name('CON.txt'), 'download')
  assert.equal(name('safe.pdf%2Eexe'), 'safe.pdf.exe.download')
  assert.equal(name('page.html'), 'page.html.download')
  assert.equal(name('%2e%2e%2f%5Cbin%3Atest.ps1'), '__bin_test.ps1.download')
  assert.equal(name('file%E2%80%AEcod.scr'), 'file_cod.scr.download')
})
test('文件读取同时限制报告大小和实际字节数，不复制二进制数据', async () => {
  const stub = (text) => async (path) => {
    assert.equal(path, file.url)
    return new Response(text)
  }
  assert.equal(await readText(file, stub('示例')), '示例')
  let reads = 0
  await assert.rejects(
    readResource(
      { ...file, size: 2000000 },
      async () => {
        reads++
      },
      1
    )
  )
  assert.equal(reads, 0)
  await assert.rejects(
    readResource(file, async () => new Response('short', { headers: { 'Content-Length': '2000000' } }), 1)
  )
  await assert.rejects(readResource(file, stub(new Uint8Array(1048577)), 1))
  await assert.rejects(readText(file, stub(Uint8Array.of(0xf5))))
  await assert.rejects(readText(file, stub('a\0b')))
  const result = await readResource(file, stub('测试'))
  assert.equal(result.name, file.name)
  assert.equal(await result.text(), '测试')
})
test('只有独立的作品预览可解释主动内容', async () => {
  const src = '<script>alert(1)</script>'
  const plain = previewSource(file, src)
  assert.ok(!plain.source.includes('<script>') && plain.source.includes('&lt;script&gt;'))
  assert.equal(previewSource({ ...file, name: 'index.html' }, src).source, src)
  for (const type of ['text/html', 'image/svg+xml', 'application/xhtml+xml', 'application/javascript']) {
    const safe = tabBlob(new File([src], file.name, { type }))
    assert.equal(safe.type, 'text/plain;charset=utf-8')
    assert.equal(await safe.text(), src)
  }
})
