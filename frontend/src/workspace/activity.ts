/** The activity cursor is inclusive. New completions can share a millisecond
 * with the final item on the previous page. Track those IDs across requests. */
export type TaskResult = {
  id: string
  trainingJob?: string
  media?: boolean
  taskTitle: string
  taskNotify: 'all' | 'failures' | 'none'
  finishedAt: number
  threadId?: string | null
  status: 'failed' | 'succeeded'
  error?: string
}
export type ActivityPage = {
  now: number
  more: boolean
  runs: TaskResult[]
  activeRuns: number
  trainingCursor?: number
  training?: { job: string; media: number; status: 'completed' | 'failed'; finishedAt: number }[]
  moreTraining?: boolean
  nextRunAt?: number | null
}
export class ActivityCursor {
  since?: number
  private seen = new Set<string>()
  push(page: ActivityPage) {
    const added: TaskResult[] = []
    const start = this.since
    for (const run of page.runs) {
      if (this.since !== undefined && run.finishedAt < this.since) continue
      if (run.finishedAt !== this.since) this.seen.clear()
      this.since = run.finishedAt
      if (this.seen.has(run.id)) continue
      this.seen.add(run.id)
      if (run.taskNotify === 'all' || (run.taskNotify === 'failures' && run.status === 'failed')) added.push(run)
    }
    if (!page.more && (!this.since || page.now > this.since)) {
      this.since = page.now
      this.seen.clear()
    } else if (page.more && this.since !== undefined && start === this.since && !added.length) {
      // A full page with identical timestamps would otherwise stall all future pages.
      this.since++
      this.seen.clear()
    }
    return added
  }
}
