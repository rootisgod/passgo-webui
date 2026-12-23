import test from 'node:test'
import assert from 'node:assert/strict'
import { readAnsibleOutput } from './ansibleOutput.js'
import { getAnsibleRunOutput, cancelAnsibleRun } from '../api/client.js'

test('handles split Unicode, blank lines and explicit success across network chunks', async () => {
  const bytes = new TextEncoder().encode(
    'data: {"type":"output","content":"✓"}\r\n\r\ndata: {"type":"output","content":""}\n\ndata: {"type":"done","exit_code":0}\n\n',
  )
  const body = new ReadableStream({
    start(controller) {
      for (const byte of bytes) controller.enqueue(Uint8Array.of(byte))
      controller.close()
    },
  })
  const output = []
  assert.equal(await readAnsibleOutput(body, line => output.push(line)), 0)
  assert.deepEqual(output, ['✓', ''])
  assert.equal(body.locked, false)
})

test('distinguishes nonzero exits from a lost connection or malformed completion', async () => {
  const read = str => readAnsibleOutput(new Response(str).body, () => {})
  assert.equal(await read('data: {"type":"done","exit_code":2}'), 2)
  await assert.rejects(read('data: {"type":"output","content":"starting"}\n\n'), /disconnected/)
  await assert.rejects(read('data: {"type":"done"}\n\n'), /exit code/)
  await assert.rejects(read('data: {"type":"error","content":"failed"}\n\n'), /failed/)
})

test('stale run controls address only the displayed job and propagate API errors', async t => {
  const calls = []
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    calls.push([options.method, url])
    return Response.json({ error: 'another run' }, { status: 409 })
  })
  await assert.rejects(getAnsibleRunOutput('run-a'), /another run/)
  await assert.rejects(cancelAnsibleRun('run-a'), /another run/)
  assert.deepEqual(calls, [
    ['GET', '/api/v1/ansible/run/output?id=run-a'],
    ['DELETE', '/api/v1/ansible/run?id=run-a'],
  ])
})
