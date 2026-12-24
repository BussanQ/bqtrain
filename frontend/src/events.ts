// EventSource doesn't support authenticated POST or cancellation by AbortSignal.
// Lines may cross any number of UTF-8 chunks, including in the middle of CRLF.
export class EventDecoder {
  private buffer = ''
  private data: string[] = []
  private event = ''
  private receive: (data: string, event: string) => void
  constructor(receive: (data: string, event: string) => void) {
    this.receive = receive
  }

  push(chunk: string, final = false) {
    this.buffer += chunk
    let start = 0
    for (let i = 0; i < this.buffer.length; i++) {
      const ch = this.buffer[i]
      if (ch !== '\r' && ch !== '\n') continue
      if (ch === '\r' && i + 1 === this.buffer.length && !final) break
      this.line(this.buffer.slice(start, i))
      if (ch === '\r' && this.buffer[i + 1] === '\n') i++
      start = i + 1
    }
    this.buffer = this.buffer.slice(start)
    if (final) {
      if (this.buffer) this.line(this.buffer)
      this.buffer = ''
      this.line('')
    }
  }

  private line(line: string) {
    if (!line) {
      if (this.data.length) this.receive(this.data.join('\n'), this.event || 'message')
      this.data = []
      this.event = ''
      return
    }
    if (line.startsWith(':')) return
    const split = line.indexOf(':')
    const name = split < 0 ? line : line.slice(0, split)
    const value = split < 0 ? '' : line.slice(split + 1).replace(/^ /, '')
    if (name === 'event') this.event = value
    if (name === 'data') this.data.push(value)
  }
}
