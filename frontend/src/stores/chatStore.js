import { defineStore } from 'pinia'
import { getChatConfig, streamChat, updateChatConfig } from '../api/client.js'
import { readEvents } from '../composables/readEvents.js'
import { useVmStore } from './vmStore.js'

// Tools that change VM state — trigger a VM list refresh after completion
const stateChangingTools = new Set([
  'start_vm', 'stop_vm', 'suspend_vm', 'delete_vm', 'recover_vm',
  'create_vm', 'create_snapshot', 'restore_snapshot', 'delete_snapshot',
  'exec_command',
  'create_group', 'rename_group', 'delete_group', 'assign_vm_to_group',
  'create_cloud_init_template', 'update_cloud_init_template', 'delete_cloud_init_template',
])

const cloudInitTools = new Set([
  'create_cloud_init_template', 'update_cloud_init_template', 'delete_cloud_init_template',
])

let nextId = 1

const STORAGE_KEY = 'passgo-chat-history'

// Store each tool once in display order. The plain text is also sent as
// provider history, without transient progress or command arguments.
function appendText(message, text, isError = false) {
  if (!text) return
  const last = message.blocks.at(-1)
  message.content += text
  if (isError) message.isError = true
  if (last?.type === 'text' && !!last.isError === isError) last.content += text
  else message.blocks.push({ type: 'text', content: text, isError })
}

function finishTool(message, event) {
  const block = message.blocks.findLast(b => b.name === event.name && b.status === 'running')
  if (block) {
    block.status = event.failed ? 'failed' : 'done'
    block.result = event.result
    delete block.progress
  }
  if (event.failed) return
  if (stateChangingTools.has(event.name)) useVmStore().fetchVMs()
  if (cloudInitTools.has(event.name)) window.dispatchEvent(new Event('cloud-init-changed'))
}

function loadPersistedMessages() {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (!raw) return []
    const msgs = JSON.parse(raw)
    if (!Array.isArray(msgs)) return []
    // Restore nextId past any existing message IDs
    for (const m of msgs) {
      if (m.id >= nextId) nextId = m.id + 1
      // Migrate older histories that kept tool events in a separate list.
      if (m.role === 'assistant' && !m.blocks?.length) {
        m.blocks = (m.toolEvents || []).map(tool => ({ ...tool, type: 'tool' }))
        if (m.content) m.blocks.push({ type: 'text', content: m.content, isError: m.isError })
      }
      for (const block of m.blocks || []) {
        if (block.type !== 'tool') continue
        delete block.args
        if (block.status === 'running' || block.status === 'pending_confirm') block.status = 'interrupted'
      }
      delete m.toolEvents
    }
    return msgs
  } catch {
    return []
  }
}

function persistMessages(messages) {
  try {
    // Only persist user/assistant messages, strip transient state
    const toSave = messages.map(m => ({
      id: m.id,
      role: m.role,
      content: m.content,
      blocks: m.blocks || undefined,
      isError: m.isError || undefined,
    }))
    localStorage.setItem(STORAGE_KEY, JSON.stringify(toSave))
  } catch {
    // localStorage full or unavailable — silently ignore
  }
}

export const useChatStore = defineStore('chat', {
  state: () => ({
    messages: loadPersistedMessages(),
    isOpen: false,
    isStreaming: false,
    config: {
      baseUrl: '',
      model: '',
      hasApiKey: false,
      apiKeySource: 'none',
      provider: 'openai_compatible',
      readOnly: false,
    },
    pendingConfirmation: null,
    sessionUsage: { prompt: 0, completion: 0, total: 0 },
    error: null,
    abortController: null,
  }),

  actions: {
    togglePanel() {
      this.isOpen = !this.isOpen
      if (this.isOpen && !this.config.baseUrl) {
        this.loadConfig()
      }
    },
    openPanel() { this.isOpen = true },
    closePanel() { this.isOpen = false },

    clearHistory() {
      if (this.isStreaming) return
      this.pendingConfirmation = null
      this.messages = []
      this.error = null
      this.sessionUsage = { prompt: 0, completion: 0, total: 0 }
      persistMessages(this.messages)
    },

    endSession() {
      // Detach first so a previous stream cannot write into a new login.
      const controller = this.abortController
      this.abortController = null
      controller?.abort()
      this.isStreaming = false
      this.isOpen = false
      this.clearHistory()
    },

    async loadConfig() {
      try {
        const cfg = await getChatConfig()
        this.config = {
          baseUrl: cfg.base_url,
          model: cfg.model,
          hasApiKey: cfg.has_api_key,
          apiKeySource: cfg.api_key_source || 'none',
          provider: cfg.provider || 'openai_compatible',
          readOnly: cfg.read_only,
        }
      } catch (e) {
        console.error('Failed to load chat config:', e)
      }
    },

    async saveConfig(cfg) {
      try {
        const result = await updateChatConfig({
          base_url: cfg.baseUrl,
          api_key: cfg.apiKey || '',
          model: cfg.model,
          provider: cfg.provider || '',
          read_only: cfg.readOnly,
        })
        this.config = {
          baseUrl: result.base_url,
          model: result.model,
          hasApiKey: result.has_api_key,
          apiKeySource: result.api_key_source || 'none',
          provider: result.provider || 'openai_compatible',
          readOnly: result.read_only,
        }
        return true
      } catch (e) {
        console.error('Failed to save chat config:', e)
        return false
      }
    },

    async sendMessage(text, confirmedTools = []) {
      if (!text.trim() || this.isStreaming) return

      const approved = confirmedTools.length > 0
      if (!approved && this.pendingConfirmation) this.denyDestructiveAction()
      const history = approved ? [] : this.messages
        .filter(m => m.content && (m.role === 'user' || m.role === 'assistant'))
        .slice(-39)
        .map(m => ({ role: m.role, content: m.content }))

      if (!approved) this.messages.push({ id: nextId++, role: 'user', content: text.trim() })
      if (this.messages.at(-1)?.role !== 'assistant') {
        this.messages.push({ id: nextId++, role: 'assistant', content: '', blocks: [] })
      }
      const message = this.messages.at(-1)
      message.blocks ??= []
      const controller = new AbortController()
      this.abortController = controller
      this.isStreaming = true
      this.error = null
      this.pendingConfirmation = null

      try {
        const body = await streamChat({ message: text.trim(), history, confirmed_tools: confirmedTools }, controller.signal)
        if (this.abortController !== controller) {
          await body.cancel()
          return
        }
        for await (const event of readEvents(body)) {
          if (this.abortController !== controller) return
          switch (event.type) {
            case 'token':
              appendText(message, event.content)
              break
            case 'tool_start':
              message.blocks.push({ type: 'tool', name: event.name, status: 'running' })
              break
            case 'tool_progress': {
              const tool = message.blocks.findLast(b => b.name === event.name && b.status === 'running')
              if (tool) tool.progress = event.content
              break
            }
            case 'tool_done':
              finishTool(message, event)
              break
            case 'confirm_required':
              // The server pauses before starting any of these tools.
              this.pendingConfirmation = {
                confirmId: event.confirm_id,
                toolName: event.name,
                description: event.description,
                originalMessage: text.trim(),
              }
              break
            case 'error':
              appendText(message, '\n' + event.content, true)
              break
            case 'done':
              if (event.usage?.total_tokens > 0) {
                this.sessionUsage.prompt += event.usage.prompt_tokens || 0
                this.sessionUsage.completion += event.usage.completion_tokens || 0
                this.sessionUsage.total += event.usage.total_tokens
              }
              return
          }
        }
        throw new Error('Chat disconnected before completion')
      } catch (e) {
        if (this.abortController !== controller) return
        this.pendingConfirmation = null
        if (e.name === 'AbortError') appendText(message, '\n[Cancelled]')
        else appendText(message, '\n' + e.message, true)
      } finally {
        if (this.abortController === controller) {
          for (const block of message.blocks) {
            if (block.status === 'running') block.status = 'interrupted'
          }
          this.isStreaming = false
          this.abortController = null
          persistMessages(this.messages)
        }
      }
    },

    confirmDestructiveAction() {
      if (!this.pendingConfirmation || this.isStreaming) return
      const { confirmId, originalMessage } = this.pendingConfirmation
      this.pendingConfirmation = null
      return this.sendMessage(originalMessage, [confirmId])
    },

    denyDestructiveAction() {
      if (!this.pendingConfirmation) return
      this.pendingConfirmation = null
      const message = this.messages.findLast(m => m.role === 'assistant')
      if (message) {
        message.blocks ??= []
        appendText(message, '\nAction cancelled.')
      }
      persistMessages(this.messages)
    },

    cancelStream() {
      if (this.abortController) {
        this.abortController.abort()
      }
    },
  },
})
