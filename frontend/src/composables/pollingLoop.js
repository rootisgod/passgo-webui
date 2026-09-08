// Timer, visibility and manual refreshes share one operation. Schedule the next
// refresh after completion so slow requests never accumulate.
export function createPollingLoop(callback, intervalMs, timers = globalThis) {
  let timer = null
  let inFlight = null
  let started = false
  function clearTimer() {
    if (timer !== null) timers.clearTimeout(timer)
    timer = null
  }
  async function trigger() {
    if (inFlight) return inFlight
    clearTimer()
    inFlight = Promise.resolve().then(callback)
    try { return await inFlight } finally {
      inFlight = null
      if (started) timer = timers.setTimeout(() => {
        timer = null
        trigger().catch(console.error)
      }, intervalMs)
    }
  }
  return {
    trigger,
    start() {
      if (started) return
      started = true
      trigger().catch(console.error)
    },
    stop() { started = false; clearTimer() },
  }
}
