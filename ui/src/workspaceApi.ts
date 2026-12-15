import { ensureFreshAccessToken } from './api'

export interface SkillRef { kind: 'tool' | 'instruction'; id: string }
export interface CodingRevision {
  id: string; base: string; diff: string; digest: string; paths: string[]
  test: string; output?: string; decision?: string; commit?: string
}
export interface PrivateOutputMetadata { id: string; state: string; finished_at: string }
export interface PrivateOutput {
  type: 'private_result'; proof: string; conversation: string; generation: number
  execution: string; stdout: string; stderr: string; truncated: boolean
}
export interface WorkspaceRepository { id: string; label: string }
export interface SourceTree { name: string; commit: string; paths: string[] }
export interface Capability extends SkillRef { description: string; requires_full_access?: boolean }
export interface Conversation {
  ID: string
  Title: string
  Version: number
  Generation: number
  Archived: boolean
  full_access?: boolean
  UpdatedAt: string
  Settings: { ProfileID: string; MemoryMode: string }
}
export interface Message { ID: string; TurnID?: string; Role: 'user' | 'assistant'; Text: string; CreatedAt: string; MessageSeq: number }
export interface BrowserSkill extends SkillRef { state: string }
export interface Turn { BrowserSkills?: BrowserSkill[]; ID: string; State: string; CancellationRequested: boolean; ClientMessageID: string }
export interface LiveProgress { text: string; skill: string }
export interface WorkspacePrompt {
  id: string; turn: string; generation: number; question: string; kind: 'choice' | 'confirmation'
  preview?: string; operation?: string; nonce?: string; fingerprint?: string; can_reissue?: boolean
  choices: { ID: string; Label: string }[] | null; allow_text: boolean; expires_at: string
}
export interface ChatState { prompts?: WorkspacePrompt[]; live: LiveProgress; conversation: Conversation; messages: Message[] | null; turns: Turn[] | null }
export interface TurnInput { client_message_id: string; text: string; expected_generation: number; skill_refs: SkillRef[] }

export class WorkspaceError extends Error {
  constructor(public status: number, public code: string, public skill?: SkillRef) { super(code) }
}

export function operationID(): string {
  // randomUUID is restricted to secure contexts. getRandomValues is available
  // on explicitly configured HTTP self-hosted dashboard installations too.
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 15) | 64
  bytes[8] = (bytes[8] & 63) | 128
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-')
}

async function request<T>(path: string, method = 'GET', body?: unknown, id?: string, view?: string, active?: AbortSignal): Promise<T> {
  const token = await ensureFreshAccessToken()
  if (!token) throw new WorkspaceError(401, 'workspace_login_required')
  const headers: Record<string, string> = { Authorization: `Bearer ${token}`, Accept: 'application/json' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (id) headers['Idempotency-Key'] = id
  if (view) headers['X-Iulita-View'] = view
  const deadline = AbortSignal.timeout(12000)
  const res = await fetch('/api/workspace/v1' + path, {
    method, headers, body: body === undefined ? undefined : JSON.stringify(body),
    cache: 'no-store', signal: active ? AbortSignal.any([active, deadline]) : deadline,
  })
  if (!res.ok) {
    const data = await res.json().catch(() => null)
    throw new WorkspaceError(res.status, data?.error || 'workspace_unavailable', data?.skill)
  }
  return res.status === 204 ? undefined as T : res.json()
}

const chatPath = (id: string) => '/conversations/' + encodeURIComponent(id)
const codingPath = (chat: string, revision: string) => chatPath(chat) + '/coding/' + encodeURIComponent(revision)
const repoQuery = (repository: string, extra?: Record<string, string>) => '?' + new URLSearchParams({ repository, ...extra })

export const workspaceAPI = {
  answerPrompt: (id: string, prompt: WorkspacePrompt, answer: {choice: string} | {text: string}, key: string) =>
    request(chatPath(id) + '/turns/' + encodeURIComponent(prompt.turn) + '/prompts/' + encodeURIComponent(prompt.id) + '/answer',
      'POST', { generation:prompt.generation, ...answer }, key),
  mainChat: () => request<Conversation>('/legacy/main'),
  importLegacy: (title: string) => request<Conversation>('/legacy/import', 'POST', { title }),
  decidePrompt: (id: string, prompt: WorkspacePrompt, decision: 'approve' | 'deny' | 'reissue', key: string, view: string) =>
    request(chatPath(id) + '/turns/' + encodeURIComponent(prompt.turn) + '/prompts/' + encodeURIComponent(prompt.id) +
      (decision === 'reissue' ? '/reissue' : '/decision'), 'POST',
      { generation:prompt.generation, decision, operation:prompt.operation, nonce:prompt.nonce, fingerprint:prompt.fingerprint }, key, view),
  privateOutputs: (id: string) => request<PrivateOutputMetadata[]>(chatPath(id) + '/private-output'),
  deliverPrivateOutput: (id: string, execution: string, view: string) =>
    request<void>(chatPath(id) + '/private-output', 'POST', { execution }, undefined, view),
  streamTicket: () => request<{ ticket: string }>('/stream-tickets', 'POST'),
  logout: () => request<void>('/logout', 'POST', {}),
  capabilities: () => request<{ skills: Capability[]; profiles: { ID: string }[]; default_profile: string; repositories: WorkspaceRepository[]; private_output_available?: boolean }>('/capabilities'),
  codingSelection: (chat: string) => request<{ repository: string }>(chatPath(chat) + '/repository'),
  selectCoding: (chat: string, repository: string) => request<{ repository: string }>(chatPath(chat) + '/repository', 'PUT', { repository }),
  prepareCoding: (chat: string, repository: string, base: string, patch: string, key: string) =>
    request<CodingRevision>(chatPath(chat) + '/coding' + repoQuery(repository), 'POST', { base, patch }, key),
  readCoding: (chat: string, repository: string, revision: string) => request<CodingRevision>(codingPath(chat, revision) + repoQuery(repository)),
  testCoding: (chat: string, repository: string, revision: CodingRevision, key: string) =>
    request<CodingRevision>(codingPath(chat, revision.id) + '/test' + repoQuery(repository), 'POST', { digest:revision.digest }, key),
  cancelCoding: (chat: string, repository: string, revision: CodingRevision) =>
    request<CodingRevision>(codingPath(chat, revision.id) + '/cancel' + repoQuery(repository), 'POST', {}),
  decideCoding: (chat: string, repository: string, revision: CodingRevision, decision: 'accepted' | 'rejected', view: string) =>
    request<CodingRevision>(codingPath(chat, revision.id) + '/decision' + repoQuery(repository), 'POST', { digest:revision.digest, decision, view }),
  checkPatch: (chat: string, repository: string, commit: string, patch: string) =>
    request<{ commit: string; paths: string[] }>(chatPath(chat) + '/source/check' + repoQuery(repository), 'POST', { commit, patch }),
  source: (chat: string, repository: string) => request<SourceTree>(chatPath(chat) + '/source' + repoQuery(repository)),
  sourceFile: (chat: string, repository: string, commit: string, path: string) =>
    request<{ text: string }>(chatPath(chat) + '/source/file' + repoQuery(repository, { commit, path })),
  list: (cursor = '', q = '', archived = false, limit = 50, signal?: AbortSignal) =>
    request<{ conversations: Conversation[]; next: string }>('/conversations?' + new URLSearchParams({ cursor,q,archived:String(archived),limit:String(limit) }), 'GET', undefined, undefined, undefined, signal),
  remember: (id: string, message: string) => request<{ fact_id: number }>(chatPath(id) + '/messages/' + encodeURIComponent(message) + '/remember', 'POST', { confirm_account_export:true }),
  read: (id: string, before?: number, view?: string) =>
    request<ChatState>(chatPath(id) + (before ? '?before=' + before : ''), 'GET', undefined, undefined, view),
  create: (title: string, memory_mode: string, profile_id: string, operation: string) =>
    request<Conversation>('/conversations', 'POST', { title, memory_mode, profile_id }, operation),
  update: (chat: Conversation, change: { title: string; publish_draft?: boolean } | { archived: boolean } | { full_access: boolean }, key = operationID()) =>
    request<Conversation>(chatPath(chat.ID), 'PATCH', { version: chat.Version, ...change }, key),
  send: (id: string, input: TurnInput, view?: string) => request<Turn>(chatPath(id) + '/turns', 'POST', input, undefined, view),
  findTurn: (id: string, client: string) => request<Turn>(chatPath(id) + '/turns/by-client/' + encodeURIComponent(client)),
  cancel: (chat: Conversation, turn: Turn) =>
    request<Turn>(chatPath(chat.ID) + '/turns/' + encodeURIComponent(turn.ID) + '/cancel', 'POST', { expected_generation: chat.Generation }),
}


export async function workspaceLogin(username: string, password: string): Promise<{
  access_token: string; refresh_token: string; must_change_password?: boolean
}> {
  const res = await fetch('/api/workspace/v1/auth/login', {
    method:'POST', headers:{ 'Content-Type':'application/json' },
    body:JSON.stringify({ username,password }), cache:'no-store', signal:AbortSignal.timeout(12000),
  })
  if (!res.ok) throw new WorkspaceError(res.status, 'workspace_login_required')
  return res.json()
}
