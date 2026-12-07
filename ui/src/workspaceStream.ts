import type { PrivateOutput } from './workspaceApi'
import { operationID, workspaceAPI } from './workspaceApi'

export function watchWorkspace(
  onSignal: (resynchronizing: boolean) => void,
  onConnection: (connected: boolean) => void,
  onView: (proof: string) => void,
  onPrivateOutput: (output: PrivateOutput) => void,
) {
  let stopped = false
  let socket: WebSocket | undefined
  let retry: ReturnType<typeof setTimeout> | undefined
  let retryDelay = 1000

  let ready = false
  let view: { conversation: string; generation: number } = { conversation:'', generation:0 }
  let requestID = ''
  let proof = ''
  let cursor = '0'

  function sendView() {
    proof = ''
    onView('')
    if (!ready || socket?.readyState !== WebSocket.OPEN) return
    requestID = operationID()
    socket.send(JSON.stringify({ type:'view', conversation:view.conversation, generation:view.generation, request:requestID }))
  }

  function reconnect() {
    if (stopped) return
    const delay = retryDelay + Math.random() * 500
    retryDelay = Math.min(30000, retryDelay * 2)
    retry = setTimeout(connect, delay)
  }

  async function connect() {
    if (stopped) return
    try {
      const { ticket } = await workspaceAPI.streamTicket()
      if (stopped) return
      const url = new URL('/workspace-stream', window.location.origin)
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
      const current = new WebSocket(url, ['iulita.workspace.v1', 'ticket.' + ticket])
      socket = current
      current.onmessage = ({ data }) => {
        if (stopped || socket !== current || typeof data !== 'string') return
        let signal: Partial<PrivateOutput> & { type?: string; request?: string; cursor?: string } | { type?: string; request?: string; proof?: string; cursor?: string }
        try { signal = JSON.parse(data) } catch { current.close(); return }
        if (!signal || typeof signal !== 'object') { current.close(); return }
        if (signal.type === 'ready') {
          ready = true
          current.send(JSON.stringify({ type:'resume', cursor }))
          sendView()
          retryDelay = 1000
          onConnection(true)
          onSignal(true)
        } else if (signal.type === 'changed' || signal.type === 'resync') {
          if (typeof signal.cursor === 'string') cursor = signal.cursor
          onSignal(signal.type === 'resync')
        }
        else if (signal.type === 'view' && signal.request === requestID) {
          proof = signal.proof ?? ''
          onView(proof)
        } else if (signal.type === 'private_result' && 'conversation' in signal &&
            proof && signal.proof === proof && signal.conversation === view.conversation &&
            signal.generation === view.generation && typeof signal.execution === 'string' &&
            typeof signal.stdout === 'string' && typeof signal.stderr === 'string' &&
            !document.hidden) {
          onPrivateOutput(signal as PrivateOutput)
        }
      }
      current.onclose = () => {
        if (stopped || socket !== current) return
        socket = undefined
        ready = false
        proof = ''
        onView('')
        onConnection(false)
        reconnect()
      }
    } catch { reconnect() }
  }

  void connect()
  return {
    bind(conversation: string, generation: number) {
      view = { conversation, generation }
      sendView()
    },
    close() {
      stopped = true
      clearTimeout(retry)
      socket?.close()
    },
  }
}
