<script setup>
import { ref, onMounted } from 'vue'
import { useVmStore } from '../../stores/vmStore.js'
import { useToastStore } from '../../stores/toastStore.js'
import * as api from '../../api/client.js'
import { Plus, Pencil, Trash2, Play } from 'lucide-vue-next'
import ScheduleForm from './ScheduleForm.vue'

const store = useVmStore()
const toasts = useToastStore()

const DAY_NAMES = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']

const schedules = ref([])
const playbooks = ref([])
const history = ref([])
const loading = ref(true)
const NEW_SCHEDULE = Symbol('new schedule')
const editing = ref(null)
const saving = ref(false)
const running = ref(new Set())

async function fetchHistory() {
  try {
    const h = await api.getScheduleHistory()
    history.value = Array.isArray(h) ? h : []
  } catch { /* ignore */ }
}

onMounted(async () => {
  try {
    const [scheds, pbs] = await Promise.all([
      api.listSchedules().catch(() => []),
      api.listPlaybooks().catch(() => []),
    ])
    schedules.value = Array.isArray(scheds) ? scheds : []
    playbooks.value = Array.isArray(pbs) ? pbs : []
    await fetchHistory()
  } catch { /* ignore */ }
  loading.value = false
})

function formatTimestamp(ts) {
  try {
    const d = new Date(ts)
    return d.toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  } catch { return ts }
}

function resultClass(result) {
  switch (result) {
    case 'success': return 'text-[var(--success)]'
    case 'partial': return 'text-[var(--warning,orange)]'
    case 'failed': return 'text-[var(--danger)]'
    case 'no_targets': return 'text-[var(--text-secondary)]'
    default: return ''
  }
}

async function saveSchedule(schedule) {
  if (saving.value) return
  saving.value = true
  try {
    const creating = editing.value === NEW_SCHEDULE
    const saved = creating
      ? await api.createSchedule(schedule)
      : await api.updateSchedule(editing.value, schedule)
    if (creating) schedules.value.push(saved)
    else schedules.value = schedules.value.map(s => s.id === saved.id ? saved : s)
    toasts.success(`Schedule "${saved.name}" ${creating ? 'created' : 'updated'}`)
    editing.value = null
  } catch (e) {
    toasts.error(e.message)
  } finally {
    saving.value = false
  }
}

async function deleteSchedule(id, name) {
  if (!confirm(`Delete schedule "${name}"?`)) return
  try {
    await api.deleteSchedule(id)
    toasts.success(`Schedule "${name}" deleted`)
    if (editing.value === id) editing.value = null
    schedules.value = await api.listSchedules()
  } catch (e) {
    toasts.error(e.message)
  }
}

function missingGroup(s) {
  return !!s.group && !store.groups.includes(s.group)
}

async function runNow(s) {
  if (running.value.has(s.id) || missingGroup(s)) return
  running.value.add(s.id)
  try {
    const run = await api.runScheduleNow(s.id)
    const summary = `${s.name} — ${run.message}`
    if (run.result === 'success') toasts.success(summary)
    else if (run.result === 'queued' || run.result === 'no_targets') toasts.info(summary)
    else toasts.error(summary)
    await fetchHistory()
    if (s.action !== 'playbook') store.fetchVMs()
  } catch (e) {
    toasts.error(e.message)
  } finally {
    running.value.delete(s.id)
  }
}

async function toggleEnabled(s) {
  try {
    await api.updateSchedule(s.id, { ...s, enabled: !s.enabled })
    schedules.value = await api.listSchedules()
  } catch (e) {
    toasts.error(e.message)
  }
}

function formatDays(days) {
  if (!days || days.length === 0) return 'No days'
  if (days.length === 7) return 'Every day'
  const weekdays = [1, 2, 3, 4, 5]
  const weekends = [0, 6]
  if (days.length === 5 && weekdays.every(d => days.includes(d))) return 'Weekdays'
  if (days.length === 2 && weekends.every(d => days.includes(d))) return 'Weekends'
  return [...days].sort((a, b) => a - b).map(d => DAY_NAMES[d]).join(', ')
}

function actionLabel(action) {
  switch (action) {
    case 'start': return 'Start'
    case 'stop': return 'Stop'
    case 'playbook': return 'Playbook'
    default: return action
  }
}

function scheduleSummary(s) {
  const parts = [actionLabel(s.action), s.time, formatDays(s.days)]
  if (s.group) parts.push(`[${s.group}]`)
  else if (s.vms?.length) parts.push(`${s.vms.length} VM${s.vms.length > 1 ? 's' : ''}`)
  if (s.action === 'playbook' && s.playbook) parts.push(s.playbook)
  return parts.join(' · ')
}

</script>

<template>
  <div class="h-full flex flex-col">
    <div class="flex items-center justify-between px-6 py-4 border-b border-[var(--border)]">
      <h2 class="text-lg font-semibold">Scheduled Operations</h2>
      <button
        @click="editing = NEW_SCHEDULE"
        :disabled="saving || editing === NEW_SCHEDULE"
        class="flex items-center gap-1.5 px-3 py-1.5 text-xs rounded bg-[var(--accent)] hover:bg-blue-600 transition-colors disabled:opacity-40"
      >
        <Plus class="w-3.5 h-3.5" />
        New Schedule
      </button>
    </div>

    <div v-if="loading" class="flex-1 flex items-center justify-center text-[var(--text-secondary)] text-sm">
      Loading...
    </div>

    <div v-else class="flex-1 overflow-y-auto">
      <!-- Empty state -->
      <div v-if="schedules.length === 0 && editing !== NEW_SCHEDULE" class="p-6 text-center text-[var(--text-secondary)] text-sm">
        <p>No scheduled operations yet.</p>
        <p class="mt-1">Schedules automate VM start/stop and playbook runs at specific times.</p>
      </div>

      <div class="divide-y divide-[var(--border)]">
        <ScheduleForm
          v-if="editing === NEW_SCHEDULE"
          :day-names="DAY_NAMES" :playbooks="playbooks" :saving="saving"
          @save="saveSchedule" @cancel="editing = null"
        />
        <div v-for="s in schedules" :key="s.id">
          <ScheduleForm
            v-if="editing === s.id"
            :schedule="s" :day-names="DAY_NAMES" :playbooks="playbooks" :saving="saving"
            @save="saveSchedule" @cancel="editing = null"
          />
          <!-- View mode -->
          <div v-else class="flex items-center gap-3 px-4 py-3 hover:bg-[var(--bg-hover)] transition-colors">
            <button @click="toggleEnabled(s)" :disabled="saving || (!s.enabled && missingGroup(s))"
              class="w-8 h-4 rounded-full transition-colors relative flex-shrink-0 disabled:opacity-40"
              :class="s.enabled ? 'bg-[var(--accent)]' : 'bg-[var(--border)]'"
              :title="s.enabled ? 'Disable' : 'Enable'"
            >
              <span class="absolute top-0.5 w-3 h-3 rounded-full bg-white transition-transform"
                :class="s.enabled ? 'left-4' : 'left-0.5'" />
            </button>
            <div class="flex-1 min-w-0">
              <div class="text-sm font-medium" :class="s.enabled ? 'text-[var(--text-primary)]' : 'text-[var(--text-secondary)]'">{{ s.name }}</div>
              <div class="text-xs text-[var(--text-secondary)] truncate">{{ scheduleSummary(s) }}</div>
              <div v-if="missingGroup(s)" class="text-xs text-[var(--warning)]">Group removed. Edit the schedule to choose a new target.</div>
            </div>
            <button @click="runNow(s)" :title="running.has(s.id) ? 'Running' : 'Run Now'"
              :disabled="running.has(s.id) || missingGroup(s)"
              class="p-1.5 rounded disabled:opacity-40 hover:bg-[var(--bg-primary)] transition-colors text-[var(--text-secondary)] hover:text-[var(--success)]">
              <Play class="w-3.5 h-3.5" />
            </button>
            <button @click="editing = s.id" :disabled="saving" title="Edit schedule"
              class="p-1.5 rounded hover:bg-[var(--bg-primary)] transition-colors text-[var(--text-secondary)] hover:text-[var(--text-primary)]">
              <Pencil class="w-3.5 h-3.5" />
            </button>
            <button @click="deleteSchedule(s.id, s.name)" :disabled="saving" title="Delete schedule"
              class="p-1.5 rounded hover:bg-[var(--bg-primary)] transition-colors text-[var(--text-secondary)] hover:text-[var(--danger)]">
              <Trash2 class="w-3.5 h-3.5" />
            </button>
          </div>
        </div>
      </div>

      <!-- Run History -->
      <div v-if="history.length > 0" class="max-h-[35%] overflow-y-auto border-t border-[var(--border)]">
        <div class="px-4 py-3">
          <h3 class="text-sm font-medium text-[var(--text-secondary)] uppercase tracking-wider mb-3">Run History</h3>
          <div class="space-y-1.5">
            <div v-for="(h, i) in history" :key="i"
              class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 rounded bg-[var(--bg-primary)] text-xs">
              <span class="text-[var(--text-secondary)] flex-shrink-0 w-32">{{ formatTimestamp(h.timestamp) }}</span>
              <span class="font-medium text-[var(--text-primary)] flex-shrink-0">{{ h.schedule_name }}</span>
              <span class="text-[var(--text-secondary)]">{{ actionLabel(h.action) }}</span>
              <span v-if="h.targets?.length" class="text-[var(--text-secondary)] truncate">{{ h.targets.join(', ') }}</span>
              <span class="ml-auto flex-shrink-0 font-medium" :class="resultClass(h.result)">{{ h.result === 'no_targets' ? 'No targets' : h.result }}</span>
              <div v-if="h.errors?.length" class="basis-full text-[var(--danger)] break-words">{{ h.errors.join(' · ') }}</div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
