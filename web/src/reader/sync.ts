import type { PageUpdate, Progress } from '../api/types'

// One writer per reader. The timeout is measured from the first turn, so
// continuous scrubbing cannot starve the cloud save. Only explicit turns enqueue.
export class ProgressWriter {
  private pending: number | undefined
  private timer: ReturnType<typeof setTimeout> | undefined
  private active: Promise<void> | undefined
  private leaving = false
  private state: Progress
  private put: (p: PageUpdate, keepalive: boolean) => Promise<Progress>
  private resume: () => Promise<Progress>
  private notify: (p: Progress, conflict: boolean) => void
  private onError: (e: unknown) => void
  constructor(
    initial: Progress,
    put: ProgressWriter['put'],
    resume: ProgressWriter['resume'],
    notify: ProgressWriter['notify'],
    onError: ProgressWriter['onError'],
  ) {
    this.state = initial
    this.put = put
    this.resume = resume
    this.notify = notify
    this.onError = onError
  }
  turn(page: number) {
    this.pending = page
    if (!this.timer)
      this.timer = setTimeout(() => {
        void this.flush().catch(() => {})
      }, 800)
  }
  flush(leaving = false): Promise<void> {
    clearTimeout(this.timer)
    this.timer = undefined
    this.leaving ||= leaving
    if (this.active) return this.active.then(() => this.flush(leaving))
    if (this.pending === undefined) return Promise.resolve()
    const page = this.pending
    this.pending = undefined
    this.active = this.send(page)
      .catch((err) => {
        this.pending ??= page
        this.onError(err)
        throw err
      })
      .finally(() => {
        this.active = undefined
      })
    return this.active
  }
  private async send(page: number) {
    const { revision_id, row_version } = this.state
    try {
      this.state = await this.put({ revision_id, row_version, current_page: page }, this.leaving)
      this.notify(this.state, false)
    } catch (e) {
      if (!(e && typeof e === 'object' && 'status' in e && e.status === 409)) throw e
      const cloud = await this.resume()
      // Do not replay turns queued during the failed write. Let the reader choose
      // whether to keep its current position, now based on the fresh version.
      this.pending = undefined
      this.state = cloud
      this.notify(cloud, true)
    }
  }
}
