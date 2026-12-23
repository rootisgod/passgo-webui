<script setup>
import { ref, computed, onMounted, onUnmounted, nextTick } from 'vue'
import { useVmStore } from '../../stores/vmStore.js'
import { useToastStore } from '../../stores/toastStore.js'
import { usePolling } from '../../composables/usePolling.js'
import { readAnsibleOutput } from '../../composables/ansibleOutput.js'
import * as api from '../../api/client.js'
import PlaybookEditor from '../vm/PlaybookEditor.vue'
import ConfirmModal from '../modals/ConfirmModal.vue'
import ActionButton from '../shared/ActionButton.vue'
import KeyboardShortcuts from '../shared/KeyboardShortcuts.vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { Plus, Trash2, Save, Maximize2, Minimize2, WrapText } from 'lucide-vue-next'

const props = defineProps({
  vmName: { type: String, default: '' },
})

const store = useVmStore()
const toasts = useToastStore()

// Ansible status
const ansibleInstalled = ref(false)
const ansibleVersion = ref('')
const statusLoading = ref(true)

// Playbook CRUD state
const playbooks = ref([])
const selectedPlaybook = ref(null)
const editorContent = ref('')
const originalContent = ref('')
const dirty = computed(() => editorContent.value !== originalContent.value)
const isNew = ref(false)
const newFileName = ref('')
const saving = ref(false)
const selecting = ref(false)
const confirmAction = ref(null)
const editorFullscreen = ref(false)
const wordWrap = ref(false)

// Target VM selection
const targetVM = ref(props.vmName)
const runningVMs = computed(() => store.vms.filter(vm => vm.state === 'Running' && !store.isTemplate(vm.name)))

// Execution state
const isRunning = ref(false)
const runStatus = ref('idle')
const runId = ref('')
let abortController = null
let disposed = false
let selection = 0

// Queue state
const ansibleQueue = ref([])
usePolling(pollQueue, 5000)

// Terminal output
const termRef = ref(null)
let term = null
let fitAddon = null
let resizeObserver = null

const canRun = computed(() =>
  selectedPlaybook.value && !isNew.value && !dirty.value && !isRunning.value && !saving.value && !selecting.value && ansibleInstalled.value &&
  runningVMs.value.some(vm => vm.name === targetVM.value)
)

function initTerminal() {
  if (term || !termRef.value) return
  term = new Terminal({
    cursorBlink: false,
    fontSize: 13,
    fontFamily: "'JetBrains Mono', 'Fira Code', 'Cascadia Code', monospace",
    disableStdin: true,
    convertEol: true,
    theme: {
      background: '#1a1a2e',
      foreground: '#e2e8f0',
      cursor: '#1a1a2e',
      selectionBackground: '#3b82f640',
    },
  })
  fitAddon = new FitAddon()
  term.loadAddon(fitAddon)
  term.open(termRef.value)
  fitAddon.fit()

  resizeObserver = new ResizeObserver(() => {
    if (fitAddon) fitAddon.fit()
  })
  resizeObserver.observe(termRef.value)
}

async function checkStatus() {
  try {
    const status = await api.getAnsibleStatus()
    ansibleInstalled.value = status.installed
    ansibleVersion.value = status.version || ''
  } catch {
    ansibleInstalled.value = false
  } finally {
    statusLoading.value = false
  }
}

async function loadPlaybooks() {
  try {
    const list = await api.listPlaybooks()
    playbooks.value = Array.isArray(list) ? list : []
  } catch { playbooks.value = [] }
}

async function selectPlaybook(name) {
  if (dirty.value && !confirm('Discard unsaved changes?')) return
  const request = ++selection
  selecting.value = true
  try {
    const result = await api.getPlaybook(name)
    if (disposed || request !== selection) return
    selectedPlaybook.value = name
    editorContent.value = result.content
    originalContent.value = result.content
    isNew.value = false
  } catch (e) {
    if (!disposed && request === selection) toasts.error(e.message)
  } finally {
    if (request === selection) selecting.value = false
  }
}

function newPlaybook() {
  if (dirty.value && !confirm('Discard unsaved changes?')) return
  selection++
  selecting.value = false
  selectedPlaybook.value = null
  editorContent.value = '---\n- hosts: all\n  become: true\n  tasks:\n    - name: Example task\n      ping:\n'
  originalContent.value = ''
  isNew.value = true
  newFileName.value = ''
}

async function save() {
  if (saving.value || selecting.value) return
  saving.value = true
  selection++
  const content = editorContent.value
  try {
    if (isNew.value) {
      let name = newFileName.value.trim()
      if (!name) { toasts.error('Filename is required'); return }
      if (!/\.ya?ml$/i.test(name)) name += '.yml'
      await api.createPlaybook(name, content)
      selectedPlaybook.value = name
      originalContent.value = content
      isNew.value = false
      toasts.success(`Playbook ${name} created`)
      await loadPlaybooks()
    } else if (selectedPlaybook.value) {
      await api.updatePlaybook(selectedPlaybook.value, content)
      originalContent.value = content
      toasts.success('Playbook saved')
    }
  } catch (e) { toasts.error(e.message) }
  finally { saving.value = false }
}

function confirmDelete() {
  const name = selectedPlaybook.value
  if (!name || selecting.value) return
  confirmAction.value = {
    fn: () => doDelete(name),
    message: `Delete playbook '${name}'?`,
  }
}

async function doDelete(name) {
  if (saving.value || selecting.value || selectedPlaybook.value !== name) return
  saving.value = true
  try {
    await api.deletePlaybook(name)
    if (disposed) return
    toasts.success('Playbook deleted')
    selectedPlaybook.value = null
    editorContent.value = ''
    originalContent.value = ''
    isNew.value = false
    await loadPlaybooks()
  } catch (e) { toasts.error(e.message) }
  finally { saving.value = false }
}

async function executeConfirmed() {
  const fn = confirmAction.value?.fn
  confirmAction.value = null
  if (fn) await fn()
}

function disconnectOutput() {
  abortController?.abort()
  abortController = null
}

async function checkExistingRun() {
  try {
    const status = await api.getAnsibleRunStatus()
    if (disposed || !status.active || runId.value || isRunning.value) return
    if (props.vmName && !status.vms?.includes(props.vmName)) return
    runId.value = status.id
    if (!props.vmName && status.vms?.length === 1) targetVM.value = status.vms[0]
    if (!selectedPlaybook.value && !isNew.value && !selection) selectPlaybook(status.playbook)
    isRunning.value = status.status === 'running'
    runStatus.value = status.status
    connectToOutput(status.id)
  } catch (e) {
    if (!disposed) toasts.error(e.message)
  }
}

async function connectToOutput(id) {
  disconnectOutput()
  if (runStatus.value === 'disconnected') {
    // The server replays the retained log from the beginning.
    term?.reset()
    isRunning.value = true
    runStatus.value = 'running'
  }
  const controller = new AbortController()
  abortController = controller
  try {
    const body = await api.getAnsibleRunOutput(id, controller.signal)
    const exitCode = await readAnsibleOutput(body, line => {
      if (!controller.signal.aborted) term?.writeln(line)
    })
    if (!controller.signal.aborted) runStatus.value = exitCode === 0 ? 'success' : 'failed'
  } catch (e) {
    if (!controller.signal.aborted) {
      runStatus.value = 'disconnected'
      term?.writeln('\x1b[31m' + e.message + '\x1b[0m')
    }
  } finally {
    if (abortController === controller) {
      abortController = null
      isRunning.value = false
    }
  }
}

async function runPlaybook() {
  if (!canRun.value) return
  disconnectOutput()
  term?.reset()
  runId.value = ''
  runStatus.value = 'running'
  isRunning.value = true
  try {
    const run = await api.startAnsibleRun(selectedPlaybook.value, [targetVM.value])
    if (disposed) return
    runId.value = run.id
    connectToOutput(run.id)
  } catch (e) {
    term?.writeln('\x1b[31m' + e.message + '\x1b[0m')
    runStatus.value = 'failed'
    isRunning.value = false
  }
}

async function cancelRun() {
  if (!runId.value) return
  try {
    await api.cancelAnsibleRun(runId.value)
  } catch (e) { toasts.error(e.message) }
}

async function clearOutput() {
  disconnectOutput()
  term?.reset()
  runStatus.value = 'idle'
  const id = runId.value
  runId.value = ''
  if (!id) return
  try { await api.clearAnsibleRun(id) } catch (e) { toasts.error(e.message) }
}

async function pollQueue() {
  if (!ansibleInstalled.value) return
  try {
    const q = await api.getAnsibleRunQueue()
    ansibleQueue.value = Array.isArray(q) ? q : []
  } catch { ansibleQueue.value = [] }
}

async function clearQueue() {
  try {
    await api.clearAnsibleRunQueue()
    ansibleQueue.value = []
  } catch (e) { toasts.error(e.message) }
}

const statusColor = computed(() => {
  switch (runStatus.value) {
    case 'running': return 'text-[var(--accent)]'
    case 'success': return 'text-[var(--success)]'
    case 'failed': return 'text-[var(--danger)]'
    default: return 'text-[var(--muted)]'
  }
})

const statusLabel = computed(() => {
  switch (runStatus.value) {
    case 'running': return 'Running...'
    case 'success': return 'Success'
    case 'failed': return 'Failed'
    case 'disconnected': return 'Output disconnected'
    default: return 'Idle'
  }
})

onMounted(async () => {
  await checkStatus()
  if (disposed || !ansibleInstalled.value) return
  await nextTick()
  if (disposed) return
  initTerminal()
  await Promise.all([loadPlaybooks(), checkExistingRun(), pollQueue()])
})

onUnmounted(() => {
  disposed = true
  disconnectOutput()
  resizeObserver?.disconnect()
  term?.dispose()
  term = null
})
</script>

<template>
  <div class="flex flex-col h-full p-4 gap-4" v-if="!statusLoading">
    <!-- Ansible not installed -->
    <div v-if="!ansibleInstalled" class="flex items-center justify-center h-full">
      <div class="text-center max-w-md">
        <h3 class="text-lg font-semibold mb-2 text-[var(--text-primary)]">Ansible Not Found</h3>
        <p class="text-sm text-[var(--text-secondary)] mb-4">
          <code>ansible-playbook</code> was not found in PATH. Install Ansible on the host machine to use this feature.
        </p>
        <div class="bg-[var(--bg-surface)] rounded-lg border border-[var(--border)] p-4 text-left">
          <p class="text-xs text-[var(--text-secondary)] mb-2">Install with:</p>
          <code class="block text-xs font-mono text-[var(--text-primary)] mb-1">pip install ansible</code>
          <code class="block text-xs font-mono text-[var(--text-primary)] mb-1">brew install ansible</code>
          <code class="block text-xs font-mono text-[var(--text-primary)]">apt install ansible</code>
        </div>
      </div>
    </div>

    <template v-else>
      <!-- Toolbar -->
      <div class="flex items-center gap-2 flex-shrink-0">
        <ActionButton label="New" :icon="Plus" @click="newPlaybook" :disabled="isRunning || saving" />
        <ActionButton label="Save" :icon="Save" variant="success" @click="save" :disabled="(!dirty && !isNew) || saving || selecting || isRunning" />
        <ActionButton label="Delete" :icon="Trash2" variant="danger" @click="confirmDelete" :disabled="!selectedPlaybook || isNew || isRunning || saving || selecting" />
        <div class="flex-1" />
        <button
          v-if="selectedPlaybook || isNew"
          @click="wordWrap = !wordWrap"
          class="p-1.5 rounded hover:bg-[var(--bg-hover)] transition-colors"
          :class="wordWrap ? 'text-[var(--accent)]' : 'text-[var(--text-secondary)]'"
          title="Toggle word wrap"
        >
          <WrapText class="w-4 h-4" />
        </button>
        <button
          v-if="selectedPlaybook || isNew"
          @click="editorFullscreen = !editorFullscreen"
          class="p-1.5 rounded hover:bg-[var(--bg-hover)] transition-colors text-[var(--text-secondary)]"
          :title="editorFullscreen ? 'Exit fullscreen' : 'Fullscreen editor'"
        >
          <Minimize2 v-if="editorFullscreen" class="w-4 h-4" />
          <Maximize2 v-else class="w-4 h-4" />
        </button>
        <KeyboardShortcuts v-if="selectedPlaybook || isNew" />
        <span class="text-xs text-[var(--muted)]">{{ ansibleVersion }}</span>
      </div>

      <!-- Main content area -->
      <div class="flex gap-4 flex-1 min-h-0">
        <!-- Playbook list -->
        <div class="w-44 flex-shrink-0 bg-[var(--bg-surface)] rounded-lg border border-[var(--border)] overflow-auto">
          <div class="p-2 text-xs text-[var(--text-secondary)] uppercase tracking-wider font-medium">Playbooks</div>
          <div v-if="playbooks.length === 0" class="px-3 py-2 text-xs text-[var(--muted)]">No playbooks yet</div>
          <button
            v-for="pb in playbooks"
            :key="pb.name"
            class="w-full text-left px-3 py-1.5 text-sm truncate transition-colors"
            :class="selectedPlaybook === pb.name
              ? 'bg-[var(--accent)]/20 text-[var(--accent)]'
              : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)] hover:bg-[var(--bg-primary)]'"
            :disabled="saving || isRunning"
            @click="selectPlaybook(pb.name)"
          >
            {{ pb.name }}
          </button>
        </div>

        <!-- Editor -->
        <div class="flex-1 min-w-0 flex flex-col">
          <!-- New file name input -->
          <div v-if="isNew" class="mb-2">
            <input
              v-model="newFileName"
              :disabled="saving"
              type="text"
              placeholder="playbook-name.yml"
              class="w-full px-3 py-1.5 bg-[var(--bg-surface)] border border-[var(--border)] rounded text-sm text-[var(--text-primary)] focus:outline-none focus:border-[var(--accent)]"
            />
          </div>
          <div class="flex-1 min-h-0" v-if="selectedPlaybook || isNew">
            <PlaybookEditor :key="selectedPlaybook || 'new'" v-model="editorContent" :fullscreen="editorFullscreen" :word-wrap="wordWrap" @exit-fullscreen="editorFullscreen = false" />
          </div>
          <div v-else class="flex-1 flex items-center justify-center text-sm text-[var(--muted)]">
            Select a playbook or create a new one
          </div>
        </div>

        <!-- Run controls -->
        <div class="w-44 flex-shrink-0 bg-[var(--bg-surface)] rounded-lg border border-[var(--border)] flex flex-col">
          <div class="p-2 text-xs text-[var(--text-secondary)] uppercase tracking-wider font-medium">Target</div>
          <div v-if="vmName" class="px-3 py-2 text-sm text-[var(--text-primary)] flex-1">
            {{ vmName }}
            <p v-if="!runningVMs.some(vm => vm.name === vmName)" class="text-xs text-[var(--muted)] mt-1">Start this VM to run a playbook.</p>
          </div>
          <div v-else class="px-3 py-2 flex-1">
            <select
              v-model="targetVM"
              :disabled="isRunning"
              class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-2 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)] disabled:opacity-50"
            >
              <option value="">Select VM...</option>
              <option v-for="vm in runningVMs" :key="vm.name" :value="vm.name">{{ vm.name }}</option>
            </select>
            <p v-if="runningVMs.length === 0" class="text-xs text-[var(--muted)] mt-1">No running VMs</p>
          </div>
          <div class="p-2 border-t border-[var(--border)]">
            <button
              v-if="!isRunning"
              class="w-full px-3 py-2 rounded text-sm font-medium transition-colors"
              :class="canRun
                ? 'bg-[var(--accent)] text-white hover:opacity-90'
                : 'bg-[var(--bg-primary)] text-[var(--muted)] cursor-not-allowed'"
              :disabled="!canRun"
              @click="runPlaybook"
            >
              Run Playbook
            </button>
            <button
              v-else
              class="w-full px-3 py-2 rounded text-sm font-medium bg-[var(--danger)] text-white hover:opacity-90 transition-colors"
              :disabled="!runId"
              @click="cancelRun"
            >
              Cancel
            </button>
          </div>
        </div>
      </div>

      <!-- Queue indicator -->
      <div v-if="ansibleQueue.length > 0" class="flex-shrink-0 px-3 py-2 bg-blue-900/20 border border-blue-800/30 rounded-lg">
        <div class="flex items-center justify-between mb-1">
          <span class="text-xs text-[var(--accent)] font-medium">Queued Runs ({{ ansibleQueue.length }})</span>
          <button @click="clearQueue" class="text-xs text-[var(--muted)] hover:text-[var(--text-primary)] transition-colors">Clear Queue</button>
        </div>
        <div v-for="(entry, i) in ansibleQueue" :key="i" class="text-xs text-[var(--text-secondary)]">
          {{ entry.playbook }} &rarr; {{ entry.vms.join(', ') }}
        </div>
      </div>

      <!-- Output panel -->
      <div class="flex-shrink-0 bg-[var(--bg-surface)] rounded-lg border border-[var(--border)] flex flex-col" style="height: 280px;">
        <div class="flex items-center justify-between px-3 py-1.5 border-b border-[var(--border)]">
          <div class="flex items-center gap-2">
            <span class="text-xs text-[var(--text-secondary)] uppercase tracking-wider font-medium">Output</span>
            <span class="text-xs" :class="statusColor">{{ statusLabel }}</span>
          </div>
          <button
            v-if="runStatus === 'disconnected' && runId"
            class="ml-auto mr-3 text-xs text-[var(--accent)]"
            @click="connectToOutput(runId)"
          >
            Reconnect
          </button>
          <button
            class="text-xs text-[var(--muted)] hover:text-[var(--text-primary)] transition-colors"
            @click="clearOutput"
            :disabled="isRunning"
          >
            Clear
          </button>
        </div>
        <div ref="termRef" class="flex-1 min-h-0" />
      </div>
    </template>

    <ConfirmModal
      v-if="confirmAction"
      :message="confirmAction.message"
      @confirm="executeConfirmed"
      @cancel="confirmAction = null"
    />
  </div>
</template>
