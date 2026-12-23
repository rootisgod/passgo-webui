<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useVmStore } from '../../stores/vmStore.js'
import { getVersion } from '../../api/client.js'
import { Wifi, WifiOff } from 'lucide-vue-next'

const store = useVmStore()
const buildTime = ref('')
const now = ref(Date.now())
const serverTimezone = ref('')
const serverOffset = ref(null)
let clockInterval = null

const serverTime = computed(() => {
  if (serverOffset.value === null) return ''
  return new Date(now.value + serverOffset.value).toISOString().slice(11, 19)
})

onMounted(async () => {
  clockInterval = setInterval(() => { now.value = Date.now() }, 1000)
  try {
    const data = await getVersion()
    if (clockInterval === null) return
    store.hostname = data.hostname || 'localhost'
    buildTime.value = data.build_time || 'unknown'
    if (data.server_time) {
      // Keep the wall time paired with the server's zone label, even when
      // the browser is in another time zone.
      const wallTime = Date.parse(data.server_time.slice(0, 19) + 'Z')
      if (Number.isFinite(wallTime)) {
        now.value = Date.now()
        serverOffset.value = wallTime - now.value
        serverTimezone.value = data.timezone || ''
      }
    }
  } catch {
    buildTime.value = 'unknown'
  }
})

onUnmounted(() => {
  clearInterval(clockInterval)
  clockInterval = null
})

const timeSinceRefresh = computed(() => {
  if (!store.lastRefresh) return 'never'
  const secs = Math.floor((now.value - store.lastRefresh.getTime()) / 1000)
  return secs < 5 ? 'just now' : `${secs}s ago`
})
</script>

<template>
  <footer class="flex items-center justify-between px-4 py-1.5 bg-[var(--bg-secondary)] border-t border-[var(--border)] text-xs text-[var(--text-secondary)]">
    <div class="flex items-center gap-2">
      <Wifi v-if="!store.error" class="w-3 h-3 text-[var(--success)]" />
      <WifiOff v-else class="w-3 h-3 text-[var(--danger)]" />
      <span>{{ store.error ? 'Disconnected' : 'Connected' }}</span>
    </div>
    <div v-if="buildTime" class="text-[var(--text-muted)]">
      Built: {{ buildTime }}
    </div>
    <div class="flex items-center gap-4">
      <span v-if="serverTime" class="font-mono">{{ serverTime }}<span v-if="serverTimezone" class="ml-1 text-[var(--text-muted)]">{{ serverTimezone }}</span></span>
      <span>{{ store.totalCount }} VMs</span>
      <span>Last refresh: {{ timeSinceRefresh }}</span>
    </div>
  </footer>
</template>
