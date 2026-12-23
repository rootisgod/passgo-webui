<script setup>
import { computed, reactive, ref } from 'vue'
import { Save, X } from 'lucide-vue-next'
import { useVmStore } from '../../stores/vmStore.js'

const props = defineProps({
  schedule: Object,
  dayNames: { type: Array, required: true },
  playbooks: { type: Array, required: true },
  saving: Boolean,
})
const emit = defineEmits(['cancel', 'save'])
const store = useVmStore()

// Edits stay local until Save. In particular, day and VM selections must
// not mutate the live row when the user cancels.
const initial = props.schedule
const targetMode = ref(initial?.group ? 'group' : 'vms')
const draft = reactive({
  id: initial?.id ?? '',
  name: initial?.name ?? '',
  enabled: initial?.enabled ?? true,
  action: initial?.action ?? 'start',
  time: initial?.time ?? '08:00',
  days: [...(initial?.days ?? [1, 2, 3, 4, 5])],
  vms: [...(initial?.vms ?? [])],
  group: initial?.group ?? '',
  playbook: initial?.playbook ?? '',
})

const availableVMs = computed(() => new Set(store.vms.map(vm => vm.name)))
const vmNames = computed(() => [...new Set([...availableVMs.value, ...draft.vms])])
const hasPlaybook = computed(() => props.playbooks.some(pb => pb.name === draft.playbook))
const canSave = computed(() => {
  if (!/^[a-zA-Z0-9_-]+$/.test(draft.id) || !draft.name.trim() || !draft.time || !draft.days.length) return false
  if (draft.action === 'playbook' && !hasPlaybook.value) return false
  return targetMode.value === 'group' ? store.groups.includes(draft.group) : draft.vms.length > 0
})

function toggleDay(day) {
  const index = draft.days.indexOf(day)
  if (index < 0) draft.days.push(day)
  else draft.days.splice(index, 1)
}

function setAllDays() {
  draft.days = draft.days.length === 7 ? [] : [0, 1, 2, 3, 4, 5, 6]
}

function save() {
  if (!canSave.value || props.saving) return
  emit('save', {
    ...draft,
    name: draft.name.trim(),
    vms: targetMode.value === 'vms' ? draft.vms : [],
    group: targetMode.value === 'group' ? draft.group : '',
    playbook: draft.action === 'playbook' ? draft.playbook : '',
  })
}
</script>

<template>
  <form @submit.prevent="save" class="p-4 bg-[var(--bg-primary)]/50">
    <fieldset :disabled="saving" class="min-w-0 space-y-3">
      <div class="grid grid-cols-2 gap-3">
        <div>
          <label for="schedule-id" class="block text-xs text-[var(--text-secondary)] mb-1">ID</label>
          <input id="schedule-id" v-model.trim="draft.id" :disabled="!!schedule" type="text" placeholder="e.g. stop-dev-vms" title="Letters, digits, hyphens and underscores"
            class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]" />
        </div>
        <div>
          <label for="schedule-name" class="block text-xs text-[var(--text-secondary)] mb-1">Name</label>
          <input id="schedule-name" v-model="draft.name" type="text" placeholder="e.g. Stop dev VMs at night"
            class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]" />
        </div>
      </div>

      <!-- Action -->
      <div>
        <label for="schedule-action" class="block text-xs text-[var(--text-secondary)] mb-1">Action</label>
        <select id="schedule-action" v-model="draft.action"
          class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]">
          <option value="start">Start VMs</option>
          <option value="stop">Stop VMs</option>
          <option value="playbook">Run Playbook</option>
        </select>
      </div>

      <!-- Time -->
      <div>
        <label for="schedule-time" class="block text-xs text-[var(--text-secondary)] mb-1">Time</label>
        <input id="schedule-time" v-model="draft.time" type="time"
          class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]" />
      </div>

      <!-- Days -->
      <div>
        <label class="block text-xs text-[var(--text-secondary)] mb-1">Days</label>
        <div class="flex flex-wrap gap-1.5 items-center">
          <button type="button" v-for="(name, idx) in dayNames" :key="idx"
            :aria-pressed="draft.days.includes(idx)" @click="toggleDay(idx)"
            class="px-2 py-1 text-xs rounded transition-colors"
            :class="draft.days.includes(idx) ? 'bg-[var(--accent)] text-white' : 'bg-[var(--bg-primary)] border border-[var(--border)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)]'"
          >{{ name }}</button>
          <button type="button" @click="setAllDays"
            class="ml-2 px-2 py-1 text-xs rounded bg-[var(--bg-primary)] border border-[var(--border)] text-[var(--text-secondary)] hover:bg-[var(--bg-hover)] transition-colors"
          >{{ draft.days.length === 7 ? 'Clear' : 'All' }}</button>
        </div>
      </div>

      <!-- Target mode -->
      <div>
        <label class="block text-xs text-[var(--text-secondary)] mb-1">Target</label>
        <div class="flex gap-4 mb-2">
          <label class="flex items-center gap-1.5 text-sm text-[var(--text-primary)] cursor-pointer">
            <input v-model="targetMode" type="radio" value="vms" class="accent-[var(--accent)]" />
            Specific VMs
          </label>
          <label class="flex items-center gap-1.5 text-sm text-[var(--text-primary)] cursor-pointer">
            <input v-model="targetMode" type="radio" value="group" class="accent-[var(--accent)]" />
            VM Group
          </label>
        </div>

        <!-- VM checkboxes -->
        <div v-if="targetMode === 'vms'" class="max-h-32 overflow-y-auto bg-[var(--bg-primary)] border border-[var(--border)] rounded p-2 space-y-1">
          <div v-if="!vmNames.length" class="text-xs text-[var(--text-secondary)]">No VMs available</div>
          <label v-for="vm in vmNames" :key="vm" class="flex items-center gap-2 text-sm text-[var(--text-primary)] cursor-pointer">
            <input type="checkbox" v-model="draft.vms" :value="vm" class="accent-[var(--accent)]" />
            {{ vm }} <span v-if="!availableVMs.has(vm)" class="text-[var(--warning)]">Unavailable</span>
          </label>
        </div>

        <!-- Group dropdown -->
        <select v-if="targetMode === 'group'" v-model="draft.group" aria-label="Target group"
          class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]">
          <option value="">Select a group</option>
          <option v-if="draft.group && !store.groups.includes(draft.group)" disabled :value="draft.group">{{ draft.group }} (removed)</option>
          <option v-for="g in store.groups" :key="g" :value="g">{{ g }}</option>
        </select>
      </div>

      <!-- Playbook (only for playbook action) -->
      <div v-if="draft.action === 'playbook'">
        <label for="schedule-playbook" class="block text-xs text-[var(--text-secondary)] mb-1">Playbook</label>
        <select id="schedule-playbook" v-model="draft.playbook"
          class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-2.5 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]">
          <option value="">Select a playbook</option>
          <option v-if="draft.playbook && !hasPlaybook" disabled :value="draft.playbook">{{ draft.playbook }} (unavailable)</option>
          <option v-for="pb in playbooks" :key="pb.name" :value="pb.name">{{ pb.name }}</option>
        </select>
      </div>

      <!-- Enabled -->
      <label class="flex items-center gap-2 text-sm text-[var(--text-primary)] cursor-pointer">
        <input v-model="draft.enabled" type="checkbox" class="accent-[var(--accent)]" />
        Enabled
      </label>

      <div class="flex justify-end gap-2 pt-1">
        <button type="button" @click="emit('cancel')"
          class="flex items-center gap-1 px-3 py-1.5 text-xs rounded bg-[var(--bg-hover)] hover:bg-[var(--border)] transition-colors">
          <X class="w-3.5 h-3.5" /> Cancel
        </button>
        <button type="submit" :disabled="!canSave || saving"
          class="flex items-center gap-1 px-3 py-1.5 text-xs rounded bg-[var(--accent)] hover:bg-blue-600 transition-colors disabled:opacity-40">
          <Save class="w-3.5 h-3.5" /> {{ schedule ? 'Save' : 'Create' }}
        </button>
      </div>
    </fieldset>
  </form>
</template>
