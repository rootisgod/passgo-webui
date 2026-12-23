<script setup>
import { computed } from 'vue'
import { Wrench, AlertCircle, User, Bot, Ban } from 'lucide-vue-next'
import { renderMarkdown } from '../../composables/useMarkdown.js'

const props = defineProps({
  message: { type: Object, required: true },
})

const renderedBlocks = computed(() => {
  const { role, content, blocks } = props.message
  if (role === 'user') return [{ type: 'text', content }]
  return (blocks || []).map(block => {
    if (block.type !== 'text' || block.isError) return block
    return { ...block, rendered: renderMarkdown(block.content) }
  })
})

function formatToolName(name) {
  return name.replace(/_/g, ' ')
}

function summarizeResult(result) {
  if (!result) return ''
  if (result.length > 120) return result.slice(0, 120) + '...'
  return result
}
</script>

<template>
  <div class="flex gap-2.5 px-3 py-2" :class="message.role === 'user' ? 'justify-end' : 'justify-start'">
    <!-- Avatar -->
    <div v-if="message.role !== 'user'" class="flex-shrink-0 w-7 h-7 rounded-full bg-[var(--bg-hover)] flex items-center justify-center mt-0.5">
      <Bot class="w-4 h-4 text-[var(--accent)]" />
    </div>

    <div class="max-w-[85%] min-w-0 flex flex-col gap-1.5">
      <template v-for="(block, i) in renderedBlocks" :key="i">
        <!-- Tool block -->
        <div
          v-if="block.type === 'tool'"
          class="flex items-center gap-1.5 text-xs px-2 py-1 rounded"
          :class="{
            'bg-[var(--bg-surface)] text-[var(--text-secondary)]': block.status === 'running' || block.status === 'done',
            'bg-red-950/30 text-red-400 border border-red-800/40': ['failed', 'denied', 'interrupted'].includes(block.status),
          }"
        >
          <AlertCircle v-if="block.status === 'failed'" class="w-3 h-3 flex-shrink-0" />
          <Ban v-else-if="['interrupted', 'denied'].includes(block.status)" class="w-3 h-3 flex-shrink-0" />
          <Wrench v-else class="w-3 h-3 flex-shrink-0" />
          <span class="font-medium">{{ formatToolName(block.name) }}</span>
          <span v-if="block.status === 'running' && block.progress" class="truncate opacity-70 animate-pulse" :title="block.progress">{{ block.progress }}</span>
          <span v-else-if="block.status === 'running'" class="animate-pulse">...</span>
          <span v-else-if="block.status === 'interrupted'">interrupted</span>
          <span v-else-if="block.status === 'failed'" class="break-words" :title="block.result">failed · {{ summarizeResult(block.result) }}</span>
          <span v-else-if="block.status === 'denied'" class="opacity-70">cancelled</span>
          <span v-else-if="block.result" class="truncate opacity-70" :title="block.result">
            {{ summarizeResult(block.result) }}
          </span>
        </div>
        <!-- Text block -->
        <div
          v-else-if="block.type === 'text' && block.content"
          class="rounded-lg px-3 py-2 text-sm leading-relaxed"
          :class="{
            'bg-[var(--accent)] text-white': message.role === 'user',
            'bg-[var(--bg-surface)] text-[var(--text-primary)]': message.role === 'assistant' && !block.isError,
            'bg-red-900/30 text-red-300 border border-red-800/50': block.isError,
          }"
        >
          <div v-if="block.rendered" class="md-content break-words" v-html="block.rendered" />
          <span v-else class="whitespace-pre-wrap break-words">{{ block.content }}</span>
        </div>
      </template>
    </div>

    <!-- User avatar -->
    <div v-if="message.role === 'user'" class="flex-shrink-0 w-7 h-7 rounded-full bg-[var(--accent)] flex items-center justify-center mt-0.5">
      <User class="w-4 h-4 text-white" />
    </div>
  </div>
</template>

<style scoped>
.md-content :deep(.md-code-block) {
  background: var(--bg-primary);
  border: 1px solid var(--border);
  border-radius: 0.375rem;
  padding: 0.5rem 0.75rem;
  margin: 0.375rem 0;
  overflow-x: auto;
  font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, monospace;
  font-size: 0.8125rem;
  white-space: pre;
}

.md-content :deep(.md-inline-code) {
  background: var(--bg-primary);
  border: 1px solid var(--border);
  border-radius: 0.25rem;
  padding: 0.1rem 0.35rem;
  font-family: ui-monospace, SFMono-Regular, 'SF Mono', Menlo, monospace;
  font-size: 0.8125rem;
}

.md-content :deep(.md-list) {
  padding-left: 1.25rem;
  margin: 0.25rem 0;
}

.md-content :deep(ul.md-list) {
  list-style: disc;
}

.md-content :deep(ol.md-list) {
  list-style: decimal;
}

.md-content :deep(li) {
  margin: 0.125rem 0;
}

.md-content :deep(strong) {
  font-weight: 600;
}

.md-content :deep(em) {
  font-style: italic;
}

.md-content {
  white-space: pre-wrap;
}
</style>
