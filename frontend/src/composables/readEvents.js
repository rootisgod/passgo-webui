// Chat and Ansible send one JSON object per SSE data line. Chunks can split
// UTF-8 code points and the last line may arrive without a trailing newline.
export async function* readEvents(body) {
  const reader = body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  try {
    while (true) {
      const { done, value } = await reader.read()
      buffer += decoder.decode(value, { stream: !done })
      const lines = buffer.split('\n')
      if (!done) buffer = lines.pop()
      for (const line of lines) {
        if (line.startsWith('data:')) yield JSON.parse(line.slice(5))
      }
      if (done) return
    }
  } finally {
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}
