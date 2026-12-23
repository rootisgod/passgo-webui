import test from 'node:test'
import assert from 'node:assert/strict'
import { createPinia, setActivePinia } from 'pinia'
import { useVmStore } from './vmStore.js'
import { getHistory, clearAllMetrics } from '../composables/useMetricsHistory.js'

function newStore() {
  setActivePinia(createPinia())
  clearAllMetrics()
  return useVmStore()
}

test('a dashboard refresh requests one overview and one host sample', async t => {
  const store = newStore()
  const urls = []
  t.mock.method(globalThis, 'fetch', async url => {
    urls.push(url)
    if (url === '/api/v1/host/resources') return Response.json({ load_avg_1: 0.2 })
    return Response.json({
      vms: [{ name: 'new', state: 'Unknown' }, { name: 'base', state: 'Stopped' }],
      launches: [{ name: 'new', status: 'launching' }],
      groups: ['dev'], vmGroups: { new: 'dev' }, templates: { base: true },
      profiles: [{ id: 'small' }],
    })
  })
  await store.fetchVMs()
  assert.deepEqual(urls, ['/api/v1/overview', '/api/v1/host/resources'])
  assert.equal(store.error, null)
  assert.equal(store.groupedVms('dev')[0].state, 'Creating')
  assert.equal(store.isTemplate('base'), true)
  assert.equal(store.profiles[0].id, 'small')
  assert.deepEqual(getHistory('__host__').cpu, [0.2])
})

test('overlapping mutations queue a single fresh inventory after a slow request', async t => {
  const store = newStore()
  let release
  const first = new Promise(resolve => { release = resolve })
  let calls = 0
  t.mock.method(globalThis, 'fetch', async url => {
    if (url.endsWith('/resources')) return Response.json({})
    calls++
    if (calls === 1) await first
    return Response.json({ vms: [{ name: 'vm-' + calls }] })
  })
  const requests = [store.fetchVMs(), store.fetchVMs(), store.fetchVMs()]
  assert.equal(calls, 1)
  release()
  await Promise.all(requests)
  assert.equal(calls, 2)
  assert.equal(store.vms[0].name, 'vm-2')
  assert.equal(store.loading, false)
})

test('inventory errors retain selections, template tags and the last successful sample', async t => {
  const store = newStore()
  store.applyOverview({ vms: [{ name: 'base' }], templates: { base: true } })
  store.selectNode('base')
  store.toggleVmSelection('base')
  const last = store.lastRefresh
  t.mock.method(globalThis, 'fetch', async () => Response.json({ error: 'offline' }, { status: 500 }))
  await store.fetchVMs()
  assert.equal(store.error, 'offline')
  assert.equal(store.isTemplate('base'), true)
  assert.equal(store.lastRefresh, last)
  assert.equal(store.selectedVm.name, 'base')
  store.applyOverview({ vms: [] })
  assert.equal(store.selectedNode, null)
  assert.deepEqual(store.selectedVms, [])
  store.selectNode('__profiles__')
  store.applyOverview({ vms: [] })
  assert.equal(store.selectedNode, '__profiles__')
})

test('ordinary VM names that match object properties retain independent metrics', () => {
  const store = newStore()
  store.applyOverview({ vms: [{ name: 'constructor', state: 'Running', load: '0.25 0.32 0.31' }] })
  assert.equal(store.isTemplate('constructor'), false)
  assert.equal(store.ungroupedVms.length, 1)
  assert.deepEqual(getHistory('constructor').cpu, [0.25])
  store.applyOverview({ vms: [] })
  assert.deepEqual(getHistory('constructor').cpu, [])
})

test('a stale dashboard response cannot repopulate a logged-out session', async t => {
  const store = newStore()
  let release
  const earlier = new Promise(resolve => { release = resolve })
  t.mock.method(globalThis, 'fetch', async () => {
    await earlier
    return Response.json({ vms: [{ name: 'old' }] })
  })
  const request = store.fetchVMs()
  store.endSession()
  release()
  await request
  assert.equal(store.authenticated, false)
  assert.deepEqual(store.vms, [])
  assert.equal(store.loading, false)
  assert.equal(store.lastRefresh, null)
})

test('an offline daemon preserves the login and local settings until recovery', async t => {
  const store = newStore()
  let online = false
  t.mock.method(globalThis, 'fetch', async url => {
    if (url.endsWith('/resources')) return Response.json({ total_cpus: 8 })
    return Response.json({
      vms: online ? [{ name: 'vm' }] : null,
      inventoryError: online ? undefined : 'daemon offline',
      profiles: [{ id: 'configured' }], templates: { base: true },
    })
  })
  await store.fetchVMs()
  assert.equal(store.authenticated, true)
  assert.equal(store.lastRefresh, null)
  assert.equal(store.hostResources.total_cpus, 8)
  assert.equal(store.profiles[0].id, 'configured')
  assert.equal(store.isTemplate('base'), true)
  assert.equal(store.error, 'daemon offline')
  online = true
  await store.fetchVMs()
  const last = store.lastRefresh
  assert.ok(last)
  assert.equal(store.error, null)
  store.selectNode('vm')
  online = false
  await store.fetchVMs()
  assert.equal(store.lastRefresh, last)
  assert.equal(store.selectedVm.name, 'vm')
})

test('Windows uses measured CPU percentages and skips the initial baseline', () => {
  const store = newStore()
  store.recordHostResources({ platform: 'windows', load_avg_1: 0 })
  store.recordHostResources({ platform: 'windows', cpu_usage_percent: 32 })
  store.recordHostResources({ platform: 'windows', cpu_usage_percent: 0 })
  assert.deepEqual(getHistory('__host__').cpu, [32, 0])
})
