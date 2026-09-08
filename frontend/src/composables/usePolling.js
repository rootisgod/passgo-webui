import { ref, onMounted, onUnmounted } from 'vue'
import { createPollingLoop } from './pollingLoop.js'

export function usePolling(callback, intervalMs = 3000) {
  const active = ref(true)
  const loop = createPollingLoop(callback, intervalMs)
  function pause() { active.value = false; loop.stop() }
  function resume() { active.value = true; loop.start() }
  function handleVisibility() { document.hidden ? pause() : resume() }
  onMounted(() => {
    handleVisibility()
    document.addEventListener('visibilitychange', handleVisibility)
  })
  onUnmounted(() => {
    loop.stop()
    document.removeEventListener('visibilitychange', handleVisibility)
  })
  return { active, pause, resume, trigger: loop.trigger }
}
