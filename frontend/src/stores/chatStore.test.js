import test from 'node:test'
import assert from 'node:assert/strict'
import { createPinia, setActivePinia } from 'pinia'
// Keep tests independent of browser storage and previously persisted history.
Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: { getItem: () => null, setItem: () => {} } })
const { useChatStore } = await import('./chatStore.js')

test('confirmation stays available while the preceding stream finishes', () => {
  setActivePinia(createPinia())
  const store = useChatStore()
  store.isStreaming = true
  store.pendingConfirmation = { confirmId: 'plan-token', originalMessage: 'delete these VMs' }
  store.confirmDestructiveAction()
  assert.equal(store.pendingConfirmation?.confirmId, 'plan-token')
})

test('approval sends the pending token without regenerating its conversation', async t => {
  setActivePinia(createPinia())
  const store = useChatStore()
  store.messages = [{ id: 1, role: 'user', content: 'delete these VMs' }, { id: 2, role: 'assistant', content: '', toolEvents: [], blocks: [] }]
  store.pendingConfirmation = { confirmId: 'plan-token', originalMessage: 'delete these VMs' }
  let sent
  t.mock.method(globalThis, 'fetch', async (_url, options) => {
    sent = JSON.parse(options.body)
    return new Response('data: {"type":"token","content":"Approved actions processed."}\n\ndata: {"type":"done"}\n\n')
  })
  await store.confirmDestructiveAction()
  assert.deepEqual(sent.confirmed_tools, ['plan-token'])
  assert.deepEqual(sent.history, [])
  assert.equal(store.messages[1].content, 'Approved actions processed.')
  assert.equal(store.isStreaming, false)
})


test('history cannot disappear beneath an active stream and clearing drops old approval', () => {
  setActivePinia(createPinia())
  const store = useChatStore()
  store.messages = [{ id: 1, role: 'assistant', content: '' }]
  store.isStreaming = true
  store.clearHistory()
  assert.equal(store.messages.length, 1)
  store.isStreaming = false
  store.pendingConfirmation = { confirmId: 'old-plan' }
  store.clearHistory()
  assert.equal(store.messages.length, 0)
  assert.equal(store.pendingConfirmation, null)
})

test('logging out detaches an in-flight chat without resurrecting old content', async t => {
  setActivePinia(createPinia())
  const store = useChatStore()
  let release
  let signal
  const earlier = new Promise(resolve => { release = resolve })
  t.mock.method(globalThis, 'fetch', async (_url, options) => {
    signal = options.signal
    await earlier
    return new Response('data: {"type":"token","content":"old session"}\n\n')
  })
  const pending = store.sendMessage('old question')
  store.endSession()
  assert.equal(signal.aborted, true)
  assert.equal(store.isStreaming, false)
  assert.deepEqual(store.messages, [])
  release()
  await pending
  assert.deepEqual(store.messages, [])
})

function chatStream(...events) {
  return new Response(events.map(event => 'data: ' + JSON.stringify(event) + '\n\n').join(''))
}

test('cancelling a plan is visible after earlier progress with no tool_start', async t => {
  setActivePinia(createPinia())
  const store = useChatStore()
  t.mock.method(globalThis, 'fetch', async () => chatStream(
    { type: 'token', content: 'I can remove it.' },
    { type: 'confirm_required', confirm_id: 'abc', name: 'delete_group', description: 'Delete group one' },
    { type: 'done' },
  ))
  await store.sendMessage('delete group one')
  assert.equal(store.pendingConfirmation.confirmId, 'abc')
  store.denyDestructiveAction()
  const message = store.messages.at(-1)
  assert.equal(store.pendingConfirmation, null)
  assert.match(message.blocks.at(-1).content, /cancelled/)
  assert.match(message.content, /I can remove it/)
})

test('tool failures and approval errors remain visible in ordered blocks', async t => {
  setActivePinia(createPinia())
  const store = useChatStore()
  t.mock.method(globalThis, 'fetch', async () => chatStream(
    { type: 'token', content: 'Checking...' },
    { type: 'tool_start', name: 'get_vm_info' },
    { type: 'tool_done', name: 'get_vm_info', failed: true, result: '{"error":"stopped"}' },
    { type: 'error', content: 'provider unavailable' },
    { type: 'done' },
  ))
  await store.sendMessage('check vm')
  const message = store.messages.at(-1)
  assert.equal(message.blocks[1].status, 'failed')
  assert.match(message.blocks.at(-1).content, /provider unavailable/)
  assert.equal(message.isError, true)
})

test('a disconnected chat does not leave a tool running on screen', async t => {
  setActivePinia(createPinia())
  const store = useChatStore()
  t.mock.method(globalThis, 'fetch', async () => chatStream({ type: 'tool_start', name: 'list_vms' }))
  await store.sendMessage('list vms')
  const message = store.messages.at(-1)
  assert.equal(message.isError, true)
  assert.notEqual(message.blocks[0].status, 'running')
  assert.match(message.blocks.at(-1).content, /disconnected/)
  assert.equal(store.isStreaming, false)
})

test('an expired confirmation keeps the preceding explanation', async t => {
  setActivePinia(createPinia())
  const store = useChatStore()
  let count = 0
  t.mock.method(globalThis, 'fetch', async () => count++ === 0
    ? chatStream({ type: 'token', content: 'Plan' }, { type: 'confirm_required', name: 'delete_group', confirm_id: 'abc' }, { type: 'done' })
    : Response.json({ error: 'Expired' }, { status: 409 }))
  await store.sendMessage('delete group one')
  await store.confirmDestructiveAction()
  const message = store.messages.at(-1)
  assert.match(message.content, /Plan/)
  assert.match(message.blocks.at(-1).content, /Expired/)
  assert.equal(message.isError, true)
})
