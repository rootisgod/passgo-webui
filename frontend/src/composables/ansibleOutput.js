import { readEvents } from './readEvents.js'

// A stream may disconnect before the process exits. Only an explicit
// completion event tells us the exit status.
export async function readAnsibleOutput(body, onLine) {
  for await (const event of readEvents(body)) {
    if (event.type === 'output') onLine(event.content ?? '')
    if (event.type === 'error') throw new Error(event.content)
    if (event.type === 'done') {
      if (!Number.isInteger(event.exit_code)) throw new Error('Missing playbook exit code')
      return event.exit_code
    }
  }
  throw new Error('Playbook output disconnected before completion')
}
