<script setup>
import { ref, computed, onMounted, watch } from 'vue'
import { useVmStore } from '../../stores/vmStore.js'
import { useToastStore } from '../../stores/toastStore.js'
import * as api from '../../api/client.js'
import { Loader2, Save } from 'lucide-vue-next'

const emit = defineEmits(['close'])
const store = useVmStore()
const toasts = useToastStore()

const name = ref('')
const release = ref('')
const cpus = ref(2)
const memoryMB = ref(1024)
const diskGB = ref(8)
const cloudInit = ref('')
const network = ref('')
const playbook = ref('')
const submitting = ref(false)
const selectedProfile = ref('')

const images = ref([])
const loadingImages = ref(true)
const networks = ref([])
const templates = ref([])
const playbooks = ref([])

const placeholder = ref('VM-????')

// Save as profile state
const showSaveProfile = ref(false)
const profileId = ref('')
const profileName = ref('')
const savingProfile = ref(false)

const imageList = computed(() => images.value.filter(i => i.type === 'image'))
const blueprintList = computed(() => images.value.filter(i => i.type === 'blueprint'))
const userTemplates = computed(() => templates.value.filter(t => !t.builtIn))
const builtInTemplates = computed(() => templates.value.filter(t => t.builtIn))

const selectedProfileObj = computed(() =>
  store.profiles.find(p => p.id === selectedProfile.value)
)

function imageLabel(img) {
  const aliases = img.aliases?.length ? ` (${img.aliases.join(', ')})` : ''
  if (img.type === 'blueprint') return `${img.name} — ${img.release}`
  return `${img.name} — ${img.os} ${img.release}${aliases}`
}

let defaults = { cpus: 2, memory_mb: 1024, disk_gb: 8 }
let defaultRelease = ''
const loadingDefaults = ref(true)

// Switching profiles replaces the whole selection, including optional actions.
// Otherwise a previous profile's playbook can silently run on a different VM.
watch(selectedProfile, () => {
  const p = selectedProfileObj.value
  release.value = p?.release || defaultRelease
  cpus.value = p?.cpus || defaults.cpus
  memoryMB.value = p?.memory_mb || defaults.memory_mb
  diskGB.value = p?.disk_gb || defaults.disk_gb
  cloudInit.value = p?.cloud_init || ''
  network.value = p?.network || ''
  playbook.value = p?.playbook || ''
})

const resourceError = computed(() => {
  if (!Number.isSafeInteger(cpus.value) || cpus.value < 1) return 'Enter a whole number of CPUs, at least 1.'
  if (!Number.isSafeInteger(memoryMB.value) || memoryMB.value < 512) return 'Enter at least 512 MB of RAM in whole megabytes.'
  if (!Number.isSafeInteger(diskGB.value) || diskGB.value < 1) return 'Enter at least 1 GB of disk space in whole gigabytes.'
  return ''
})

onMounted(async () => {
  // Generate placeholder name
  const chars = 'abcdefghijklmnopqrstuvwxyz0123456789'
  let rand = ''
  for (let i = 0; i < 4; i++) rand += chars[Math.floor(Math.random() * chars.length)]
  placeholder.value = 'VM-' + rand

  // The image catalogue can take much longer than the local defaults.
  api.getVMDefaults().then(values => {
    if (values) {
      defaults = values
      cpus.value = values.cpus
      memoryMB.value = values.memory_mb
      diskGB.value = values.disk_gb
    }
  }).catch(e => toasts.error(e.message)).finally(() => { loadingDefaults.value = false })

  const loadList = async request => {
    const result = await request().catch(() => [])
    return Array.isArray(result) ? result : []
  }
  loadList(api.listNetworks).then(items => { networks.value = items })
  loadList(api.listCloudInitTemplates).then(items => { templates.value = items })
  loadList(api.listPlaybooks).then(items => { playbooks.value = items })
  images.value = await loadList(api.listImages)
  const lts = imageList.value.find(i => i.aliases?.includes('lts'))
  defaultRelease = (lts || imageList.value[0])?.name || ''
  if (!release.value) release.value = defaultRelease
  loadingImages.value = false
})

async function submit() {
  if (submitting.value || loadingDefaults.value || resourceError.value) return
  submitting.value = true
  try {
    const opts = {
      name: name.value || '',
      release: release.value,
      cpus: Number(cpus.value),
      memoryMB: Number(memoryMB.value),
      diskGB: Number(diskGB.value),
      cloudInit: cloudInit.value,
      network: network.value,
      playbook: playbook.value,
      profile: selectedProfile.value,
    }
    await api.createVM(opts)
    toasts.success(`VM creation started`)
    store.fetchVMs()
    emit('close')
  } catch (e) {
    toasts.error(e.message)
  } finally {
    submitting.value = false
  }
}

async function saveAsProfile() {
  if (savingProfile.value || !profileId.value || !profileName.value || loadingDefaults.value || resourceError.value) return
  savingProfile.value = true
  try {
    const profile = {
      id: profileId.value,
      name: profileName.value,
      release: release.value,
      cpus: Number(cpus.value) !== defaults.cpus ? Number(cpus.value) : 0,
      memory_mb: Number(memoryMB.value) !== defaults.memory_mb ? Number(memoryMB.value) : 0,
      disk_gb: Number(diskGB.value) !== defaults.disk_gb ? Number(diskGB.value) : 0,
      cloud_init: cloudInit.value || '',
      network: network.value,
      playbook: playbook.value,
      group: selectedProfileObj.value?.group || '',
    }
    await api.createProfile(profile)
    toasts.success(`Profile "${profileName.value}" saved`)
    store.fetchVMs()
    showSaveProfile.value = false
    profileId.value = ''
    profileName.value = ''
  } catch (e) {
    toasts.error(e.message)
  } finally {
    savingProfile.value = false
  }
}
</script>

<template>
  <Teleport to="body">
    <div class="fixed inset-0 z-40 flex items-center justify-center">
      <div class="absolute inset-0 bg-black/60 backdrop-blur-sm" @click="emit('close')" />
      <div class="relative bg-[var(--bg-surface)] rounded-lg border border-[var(--border)] p-6 max-w-lg w-full mx-4 shadow-2xl max-h-[90vh] overflow-y-auto">
        <h3 class="text-lg font-semibold mb-6">Create Virtual Machine</h3>

        <div class="space-y-4">
          <!-- Profile -->
          <div v-if="store.profiles.length > 0">
            <label class="block text-xs text-[var(--text-secondary)] mb-1">Profile</label>
            <select
              v-model="selectedProfile"
              :disabled="loadingDefaults"
              class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
            >
              <option value="">No profile</option>
              <option v-for="p in store.profiles" :key="p.id" :value="p.id">{{ p.name }}</option>
            </select>
            <p v-if="selectedProfileObj?.group" class="text-xs text-[var(--text-secondary)] mt-1">
              Auto-assign to group: {{ selectedProfileObj.group }}
            </p>
          </div>

          <!-- Name -->
          <div>
            <label class="block text-xs text-[var(--text-secondary)] mb-1">Name</label>
            <input
              v-model="name"
              type="text"
              :placeholder="placeholder"
              class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
            />
            <p class="text-xs text-[var(--text-secondary)] mt-1">Leave empty for auto-generated name</p>
          </div>

          <!-- Image -->
          <div>
            <label class="block text-xs text-[var(--text-secondary)] mb-1">Image</label>
            <select
              v-model="release"
              :disabled="loadingImages"
              class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)] disabled:opacity-50"
            >
              <option v-if="loadingImages" value="" disabled>Loading images...</option>
              <option v-else-if="!release" value="">Multipass default</option>
              <option v-else-if="!images.some(i => i.name === release)" :value="release">{{ release }}</option>
              <optgroup v-if="imageList.length" label="Images">
                <option v-for="img in imageList" :key="img.name" :value="img.name">{{ imageLabel(img) }}</option>
              </optgroup>
              <optgroup v-if="blueprintList.length" label="Blueprints (Deprecating Soon...)">
                <option v-for="img in blueprintList" :key="img.name" :value="img.name">{{ imageLabel(img) }}</option>
              </optgroup>
            </select>
          </div>

          <!-- Resources -->
          <div class="grid grid-cols-3 gap-4">
            <div>
              <label class="block text-xs text-[var(--text-secondary)] mb-1">CPUs</label>
              <input
                v-model.number="cpus"
                type="number"
                :disabled="loadingDefaults"
                :min="1"
                class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
              />
            </div>
            <div>
              <label class="block text-xs text-[var(--text-secondary)] mb-1">RAM (MB)</label>
              <input
                v-model.number="memoryMB"
                type="number"
                :disabled="loadingDefaults"
                :min="512"
                :step="256"
                class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
              />
            </div>
            <div>
              <label class="block text-xs text-[var(--text-secondary)] mb-1">Disk (GB)</label>
              <input
                v-model.number="diskGB"
                type="number"
                :disabled="loadingDefaults"
                :min="1"
                class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
              />
            </div>
          </div>

          <p v-if="resourceError" role="alert" class="text-xs text-red-400">{{ resourceError }}</p>

          <!-- Cloud-init -->
          <div>
            <label class="block text-xs text-[var(--text-secondary)] mb-1">Cloud-Init Template</label>
            <select
              v-model="cloudInit"
              class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
            >
              <option value="">None</option>
              <option v-if="cloudInit && !templates.some(t => t.path === cloudInit)" :value="cloudInit">{{ cloudInit }} (profile)</option>
              <optgroup v-if="userTemplates.length" label="User Templates">
                <option v-for="t in userTemplates" :key="t.path" :value="t.path">{{ t.label }}</option>
              </optgroup>
              <optgroup v-if="builtInTemplates.length" label="Built-in Templates">
                <option v-for="t in builtInTemplates" :key="t.path" :value="t.path">{{ t.label }}</option>
              </optgroup>
            </select>
          </div>

          <!-- Network -->
          <div>
            <label class="block text-xs text-[var(--text-secondary)] mb-1">Network</label>
            <select
              v-model="network"
              class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
            >
              <option value="">Default (NAT)</option>
              <optgroup label="Bridged Networks">
                <option value="bridged">Auto-detect</option>
                <option v-if="network && network !== 'bridged' && !networks.some(n => n.name === network)" :value="network">{{ network }} (profile)</option>
                <option v-for="n in networks" :key="n.name" :value="n.name">
                  {{ n.name }} — {{ n.type }}{{ n.description ? ' (' + n.description + ')' : '' }}
                </option>
              </optgroup>
            </select>
          </div>

          <!-- Playbook (auto-run after launch) -->
          <div v-if="playbooks.length || playbook">
            <label class="block text-xs text-[var(--text-secondary)] mb-1">Run Playbook After Launch</label>
            <select
              v-model="playbook"
              class="w-full bg-[var(--bg-primary)] border border-[var(--border)] rounded px-3 py-2 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
            >
              <option value="">None</option>
              <option v-if="playbook && !playbooks.some(pb => pb.name === playbook)" :value="playbook">{{ playbook }} (profile)</option>
              <option v-for="pb in playbooks" :key="pb.name" :value="pb.name">{{ pb.name }}</option>
            </select>
          </div>
        </div>

        <!-- Save as Profile -->
        <div v-if="showSaveProfile" class="mt-4 p-3 bg-[var(--bg-primary)] rounded border border-[var(--border)]">
          <p class="text-xs text-[var(--text-secondary)] mb-2 font-medium">Save current settings as a profile</p>
          <div class="grid grid-cols-2 gap-2 mb-2">
            <input
              v-model="profileId"
              type="text"
              placeholder="Profile ID (e.g. k8s-node)"
              class="bg-[var(--bg-surface)] border border-[var(--border)] rounded px-2 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
            />
            <input
              v-model="profileName"
              type="text"
              placeholder="Display name"
              class="bg-[var(--bg-surface)] border border-[var(--border)] rounded px-2 py-1.5 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)]"
            />
          </div>
          <div class="flex justify-end gap-2">
            <button @click="showSaveProfile = false" class="px-3 py-1 text-xs rounded bg-[var(--bg-hover)] hover:bg-[var(--border)] transition-colors">Cancel</button>
            <button
              @click="saveAsProfile"
              :disabled="!profileId || !profileName || savingProfile || loadingDefaults || !!resourceError"
              class="px-3 py-1 text-xs rounded bg-[var(--accent)] hover:bg-blue-600 transition-colors disabled:opacity-40"
            >Save Profile</button>
          </div>
        </div>

        <div class="flex justify-between gap-3 mt-6">
          <button
            v-if="!showSaveProfile"
            @click="showSaveProfile = true"
            class="flex items-center gap-1.5 px-3 py-2 text-xs rounded bg-[var(--bg-hover)] hover:bg-[var(--border)] transition-colors text-[var(--text-secondary)]"
          >
            <Save class="w-3.5 h-3.5" />
            Save as Profile
          </button>
          <div v-else />
          <div class="flex gap-3">
            <button
              @click="emit('close')"
              class="px-4 py-2 text-sm rounded bg-[var(--bg-hover)] hover:bg-[var(--border)] transition-colors"
            >Cancel</button>
            <button
              @click="submit"
              :disabled="submitting || loadingDefaults || !!resourceError"
              class="flex items-center gap-2 px-4 py-2 text-sm rounded bg-[var(--accent)] hover:bg-blue-600 transition-colors disabled:opacity-40"
            >
              <Loader2 v-if="submitting" class="w-4 h-4 animate-spin" />
              Create
            </button>
          </div>
        </div>
      </div>
    </div>
  </Teleport>
</template>
