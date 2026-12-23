<script setup>
import { ref, computed, markRaw, onMounted, onUnmounted } from 'vue'
import { useToastStore } from '../../stores/toastStore.js'
import * as api from '../../api/client.js'
import CloudInitEditor from './CloudInitEditor.vue'
import ConfirmModal from '../modals/ConfirmModal.vue'
import ActionButton from '../shared/ActionButton.vue'
import KeyboardShortcuts from '../shared/KeyboardShortcuts.vue'
import { Plus, Trash2, Save, FileCode, AlertCircle, CheckCircle, Copy, Lock, Maximize2, Minimize2, WrapText, ExternalLink } from 'lucide-vue-next'

const SaveIcon = markRaw(Save)
const CopyIcon = markRaw(Copy)

const toasts = useToastStore()

const templates = ref([])
const selectedTemplate = ref(null)
const editorContent = ref('')
const originalContent = ref('')
const newFileName = ref('')
const isNew = ref(false)
const saving = ref(false)
const loading = ref(true)
const dirty = ref(false)
const showDeleteConfirm = ref(false)
const editorFullscreen = ref(false)
const wordWrap = ref(false)

const validation = ref({ valid: true, errors: [] })
const errorCount = computed(() => validation.value.errors.filter(e => e.severity === 'error').length)
const warningCount = computed(() => validation.value.errors.filter(e => e.severity === 'warning').length)

const isBuiltIn = computed(() => selectedTemplate.value?.builtIn && !isNew.value)

const builtinTemplates = computed(() => templates.value.filter(t => t.builtIn))
const userTemplates = computed(() => templates.value.filter(t => !t.builtIn))

const DEFAULT_TEMPLATE = `#cloud-config

packages: []

runcmd: []
`

let listRequest = 0
let selectionRequest = 0

async function loadTemplates() {
  const request = ++listRequest
  loading.value = true
  try {
    const result = await api.listCloudInitTemplates(true)
    if (request === listRequest) templates.value = Array.isArray(result) ? result : []
  } catch (e) {
    if (request === listRequest) toasts.error(`Failed to list templates: ${e.message}`)
  } finally {
    if (request === listRequest) loading.value = false
  }
}

async function selectTemplate(tmpl) {
  if (saving.value || (dirty.value && !confirm('Discard unsaved changes?'))) return
  const request = ++selectionRequest
  try {
    const result = await api.getCloudInitTemplate(tmpl.label, tmpl.builtIn ? 'builtin' : 'custom')
    if (request !== selectionRequest) return
    selectedTemplate.value = tmpl
    editorContent.value = result.content
    originalContent.value = result.content
    isNew.value = false
    dirty.value = false
  } catch (e) {
    if (request === selectionRequest) toasts.error(`Failed to load template: ${e.message}`)
  }
}

function startNew() {
  if (saving.value || (dirty.value && !confirm('Discard unsaved changes?'))) return
  selectionRequest++
  selectedTemplate.value = null
  editorContent.value = DEFAULT_TEMPLATE
  originalContent.value = DEFAULT_TEMPLATE
  newFileName.value = ''
  isNew.value = true
  dirty.value = false
}

function copyToEdit() {
  selectionRequest++
  const baseName = selectedTemplate.value.label.replace(/\.ya?ml$/i, '')
  newFileName.value = `${baseName}-custom.yml`
  isNew.value = true
  selectedTemplate.value = null
  dirty.value = true
}

function onContentChange(val) {
  if (val !== editorContent.value) selectionRequest++
  editorContent.value = val
  dirty.value = val !== originalContent.value
}

function onValidation(v) {
  validation.value = v
}

async function save() {
  if (saving.value || isBuiltIn.value) return
  selectionRequest++
  const content = editorContent.value
  saving.value = true
  try {
    if (isNew.value) {
      let name = newFileName.value.trim()
      if (!name) {
        toasts.error('File name is required')
        return
      }
      if (!/\.ya?ml$/i.test(name)) name += '.yml'
      await api.createCloudInitTemplate(name, content)
      toasts.success(`Created ${name}`)
      await loadTemplates()
      selectedTemplate.value = userTemplates.value.find(t => t.label === name) || { label: name }
      isNew.value = false
    } else if (selectedTemplate.value) {
      const name = selectedTemplate.value.label
      await api.updateCloudInitTemplate(name, content)
      toasts.success(`Saved ${name}`)
    }
    originalContent.value = content
    dirty.value = editorContent.value !== content
  } catch (e) {
    toasts.error(e.message)
  } finally {
    saving.value = false
  }
}

async function confirmDelete() {
  if (!selectedTemplate.value || isBuiltIn.value || saving.value) return
  selectionRequest++
  saving.value = true
  try {
    const name = selectedTemplate.value.label
    await api.deleteCloudInitTemplate(name)
    toasts.success(`Deleted ${name}`)
    selectedTemplate.value = null
    originalContent.value = ''
    editorContent.value = ''
    isNew.value = false
    dirty.value = false
    await loadTemplates()
  } catch (e) {
    toasts.error(e.message)
  } finally {
    saving.value = false
    showDeleteConfirm.value = false
  }
}

onMounted(() => {
  loadTemplates()
  window.addEventListener('cloud-init-changed', loadTemplates)
})
onUnmounted(() => {
  selectionRequest++
  listRequest++
  window.removeEventListener('cloud-init-changed', loadTemplates)
})
</script>

<template>
  <div class="flex h-full">
    <!-- Template list sidebar -->
    <div class="w-64 flex-shrink-0 border-r border-[var(--border)] bg-[var(--bg-secondary)] flex flex-col">
      <div class="p-3 border-b border-[var(--border)] flex items-center justify-between">
        <h3 class="text-sm font-semibold">Cloud-Init Templates</h3>
        <button
          @click="startNew"
          class="p-1.5 rounded hover:bg-[var(--bg-hover)] transition-colors text-[var(--accent)]"
          title="New template"
        >
          <Plus class="w-4 h-4" />
        </button>
      </div>

      <div class="flex-1 overflow-y-auto p-2 space-y-0.5">
        <div v-if="loading" class="text-xs text-[var(--text-secondary)] p-2">Loading...</div>
        <template v-else>
          <!-- Built-in templates -->
          <div v-if="builtinTemplates.length > 0">
            <div class="text-[10px] uppercase tracking-wider text-[var(--muted)] px-2 pt-2 pb-1">Built-in</div>
            <button
              v-for="tmpl in builtinTemplates"
              :key="tmpl.path"
              @click="selectTemplate(tmpl)"
              class="w-full flex items-center gap-2 px-2 py-1.5 rounded text-left text-sm transition-colors"
              :class="selectedTemplate?.path === tmpl.path && !isNew
                ? 'bg-[var(--accent)]/20 text-[var(--accent)]'
                : 'hover:bg-[var(--bg-hover)] text-[var(--text-secondary)]'"
            >
              <Lock class="w-3 h-3 flex-shrink-0 opacity-50" />
              <span class="truncate">{{ tmpl.label }}</span>
            </button>
          </div>

          <!-- User templates -->
          <div v-if="userTemplates.length > 0">
            <div class="text-[10px] uppercase tracking-wider text-[var(--muted)] px-2 pt-3 pb-1">Custom</div>
            <button
              v-for="tmpl in userTemplates"
              :key="tmpl.path"
              @click="selectTemplate(tmpl)"
              class="w-full flex items-center gap-2 px-2 py-1.5 rounded text-left text-sm transition-colors"
              :class="selectedTemplate?.path === tmpl.path && !isNew
                ? 'bg-[var(--accent)]/20 text-[var(--accent)]'
                : 'hover:bg-[var(--bg-hover)] text-[var(--text-secondary)]'"
            >
              <FileCode class="w-3.5 h-3.5 flex-shrink-0" />
              <span class="truncate">{{ tmpl.label }}</span>
            </button>
          </div>

          <div
            v-if="builtinTemplates.length === 0 && userTemplates.length === 0"
            class="text-xs text-[var(--text-secondary)] p-2"
          >
            No templates found.
          </div>
        </template>
      </div>
    </div>

    <!-- Editor area -->
    <div class="flex-1 flex flex-col min-w-0">
      <!-- Toolbar -->
      <div class="flex items-center gap-3 px-4 py-2 border-b border-[var(--border)] bg-[var(--bg-secondary)]">
        <template v-if="isNew">
          <input
            v-model="newFileName"
            :disabled="saving"
            type="text"
            placeholder="filename.yml"
            class="bg-[var(--bg-primary)] border border-[var(--border)] rounded px-2 py-1 text-sm text-[var(--text-primary)] focus:border-[var(--accent)] focus:ring-1 focus:ring-[var(--accent)] w-48"
          />
        </template>
        <template v-else-if="selectedTemplate">
          <span class="text-sm font-medium">{{ selectedTemplate.label }}</span>
          <span v-if="isBuiltIn" class="text-[10px] uppercase tracking-wider px-1.5 py-0.5 rounded bg-[var(--muted)]/20 text-[var(--muted)]">read-only</span>
        </template>
        <template v-else>
          <span class="text-sm text-[var(--text-secondary)]">Select or create a template</span>
        </template>

        <div class="flex-1" />

        <!-- Reference link -->
        <a
          v-if="isNew || selectedTemplate"
          href="https://docs.cloud-init.io/en/latest/reference/examples.html"
          target="_blank"
          rel="noopener noreferrer"
          class="p-1.5 rounded hover:bg-[var(--bg-hover)] transition-colors text-[var(--muted)] hover:text-[var(--accent)]"
          title="Cloud-init reference"
        >
          <ExternalLink class="w-4 h-4" />
        </a>

        <!-- Word wrap toggle -->
        <button
          v-if="isNew || selectedTemplate"
          @click="wordWrap = !wordWrap"
          class="p-1.5 rounded hover:bg-[var(--bg-hover)] transition-colors"
          :class="wordWrap ? 'text-[var(--accent)]' : 'text-[var(--text-secondary)]'"
          title="Toggle word wrap"
        >
          <WrapText class="w-4 h-4" />
        </button>

        <!-- Fullscreen toggle -->
        <button
          v-if="isNew || selectedTemplate"
          @click="editorFullscreen = !editorFullscreen"
          class="p-1.5 rounded hover:bg-[var(--bg-hover)] transition-colors text-[var(--text-secondary)]"
          :title="editorFullscreen ? 'Exit fullscreen' : 'Fullscreen editor'"
        >
          <Minimize2 v-if="editorFullscreen" class="w-4 h-4" />
          <Maximize2 v-else class="w-4 h-4" />
        </button>

        <!-- Keyboard shortcuts -->
        <KeyboardShortcuts v-if="isNew || selectedTemplate" />

        <!-- Validation badge -->
        <div v-if="isNew || selectedTemplate" class="flex items-center gap-1.5 text-xs">
          <template v-if="errorCount > 0">
            <AlertCircle class="w-3.5 h-3.5 text-[var(--danger)]" />
            <span class="text-[var(--danger)]">{{ errorCount }} error{{ errorCount !== 1 ? 's' : '' }}</span>
          </template>
          <template v-else-if="warningCount > 0">
            <AlertCircle class="w-3.5 h-3.5 text-[var(--warning)]" />
            <span class="text-[var(--warning)]">{{ warningCount }} warning{{ warningCount !== 1 ? 's' : '' }}</span>
          </template>
          <template v-else>
            <CheckCircle class="w-3.5 h-3.5 text-[var(--success)]" />
            <span class="text-[var(--success)]">Valid YAML</span>
          </template>
        </div>

        <!-- Actions -->
        <template v-if="isBuiltIn">
          <ActionButton
            @click="copyToEdit"
            :icon="CopyIcon"
            label="Copy to edit"
            variant="default"
          />
        </template>
        <template v-else-if="isNew || selectedTemplate">
          <ActionButton
            @click="save"
            :disabled="saving || (isNew && !newFileName.trim())"
            :icon="SaveIcon"
            :label="'Save' + (dirty ? '*' : '')"
            variant="default"
          />
          <button
            v-if="selectedTemplate && !isNew"
            :disabled="saving"
            @click="showDeleteConfirm = true"
            class="p-1.5 rounded hover:bg-[var(--danger)]/20 transition-colors text-[var(--danger)]"
            title="Delete template"
          >
            <Trash2 class="w-4 h-4" />
          </button>
        </template>
      </div>

      <!-- Editor -->
      <div v-if="isNew || selectedTemplate" class="flex-1 min-h-0">
        <!-- Each document owns its editability and undo history. -->
        <CloudInitEditor
          :key="selectedTemplate?.path || 'new'"
          :model-value="editorContent"
          :readonly="isBuiltIn"
          :fullscreen="editorFullscreen"
          :word-wrap="wordWrap"
          @update:model-value="onContentChange"
          @validation="onValidation"
          @exit-fullscreen="editorFullscreen = false"
        />
      </div>

      <!-- Empty state -->
      <div v-else class="flex-1 flex items-center justify-center text-[var(--text-secondary)]">
        <div class="text-center">
          <FileCode class="w-12 h-12 mx-auto mb-3 opacity-30" />
          <p class="text-sm">Select a template to view or create a new one</p>
          <a
            href="https://docs.cloud-init.io/en/latest/reference/examples.html"
            target="_blank"
            rel="noopener noreferrer"
            class="inline-flex items-center gap-1 mt-3 text-xs text-[var(--accent)] hover:underline"
          >
            <ExternalLink class="w-3 h-3" />
            Cloud-init reference & examples
          </a>
        </div>
      </div>
    </div>
  </div>

  <!-- Delete confirmation -->
  <ConfirmModal
    v-if="showDeleteConfirm"
    :message="`Delete '${selectedTemplate?.label}'? This cannot be undone.`"
    @confirm="confirmDelete"
    @cancel="showDeleteConfirm = false"
  />
</template>
