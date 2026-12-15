import type { MCPConnection, MCPPlan, MCPSnapshot } from "./mcp"
export interface SystemInfo {
  app: string
  version: string
  uptime: string
  uptime_sec: number
  go_version: string
  started_at: string
  setup_mode?: boolean
  workspace_enabled?: boolean
  wizard_completed?: boolean
  encryption_enabled?: boolean
}

export interface Stats {
  messages: number
  facts: number
  insights: number
  reminders: number
  tech_facts: number
}

export interface ChatInfo {
  topic_url?: string
  chat_id: string
  messages: number
}

export interface Fact {
  ID: number
  ChatID: string
  UserID: string
  Content: string
  SourceType: string
  CreatedAt: string
  LastAccessedAt: string
  AccessCount: number
}

export interface Insight {
  id: number | string
  revision?: string
  count?: number
  chat_id: string
  user_id: string
  content: string
  fact_ids: string
  quality: number
  created_at: string
}

export interface Reminder {
  ID: number
  ChatID: string
  UserID: string
  Title: string
  DueAt: string
  Timezone: string
  Status: string
  CreatedAt: string
}

export interface Directive {
  ID: number
  ChatID: string
  Content: string
  CreatedAt: string
  UpdatedAt: string
}

// HTTP artifact (owner-scoped download from http_request).
export interface HTTPArtifactView {
  id: string
  filename: string
  bytes: number
  sha256: string
  mime?: string
  sensitive: boolean
  expires_at: string
}

// HTTP origin grant: which exact scheme+host+port a credential may travel to.
export interface HTTPGrantView {
  id: number
  credential_id: number
  principal_type: 'user' | 'global'
  principal_id?: string
  caller_id?: string
  scheme: string
  host: string
  port: string
  usages: string[]
  expires_at?: string | null
  created_at: string
  created_by: string
}

export interface ArtifactTicketResponse {
  download_url: string
  expires_in: number
}

export interface TranslationServiceStatus {
  provider: 'zai'
  service: 'general_translation'
  state: 'ready' | 'not_configured' | 'forbidden' | 'revoked' | 'runtime_unavailable' | 'disabled'
  checked: false
}

export interface SkillInfo {
  name: string
  description: string
  type: string
  enabled: boolean
  has_capabilities: boolean
  has_config: boolean
  manifest_group?: string
  service_status?: TranslationServiceStatus
}

export interface SkillConfigField {
  key: string
  secret: boolean
  value?: string
  has_value: boolean
  has_override: boolean
}

export interface SkillConfigResponse {
  skill: string
  manifest: string
  description: string
  schema: SkillConfigField[]
  encryption_enabled: boolean
  service_status?: TranslationServiceStatus
}

export interface Message {
  ID: number
  ChatID: string
  Role: string
  Content: string
  CreatedAt: string
}

export interface TechFactEntry {
  id: number
  key: string
  value: string
  confidence: number
  update_count: number
  updated_at: string
}

export type TechFactGroup = Record<string, TechFactEntry[]>

export interface JobInfo {
  name: string
  interval: string
  enabled: boolean
  last_run?: string
  next_run?: string
}

export interface Task {
  id: number
  type: string
  payload: string
  status: string
  priority: number
  capabilities: string
  unique_key: string
  scheduled_at: string
  claimed_at?: string
  started_at?: string
  finished_at?: string
  worker_id: string
  attempts: number
  max_attempts: number
  error: string
  result: string
  created_at: string
}

export type TaskCounts = Record<string, number>

export interface ConfigEntry {
  key: string
  value: string
  encrypted: boolean
  updated_at: string
  updated_by: string
}

export interface ConfigListResponse {
  overrides: ConfigEntry[]
  encryption_enabled: boolean
}

export interface LoginResponse {
  access_token: string
  refresh_token: string
  must_change_password: boolean
}

export interface UserInfo {
  id: string
  username: string
  role: string
  display_name: string
  timezone: string
  must_change_pass: boolean
  created_at: string
}

export interface UserChannel {
  id: number
  user_id: string
  channel_instance_id: string
  channel_type: string
  channel_id: string
  channel_user_id: string
  channel_username: string
  enabled: boolean
  created_at: string
}

export interface ChannelWithUser {
  id: number
  user_id: string
  channel_type: string
  channel_id: string
  channel_user_id: string
  channel_username: string
  enabled: boolean
  created_at: string
  owner_username: string
  owner_display_name: string
}

export interface ChannelInstance {
  id: string
  type: string
  name: string
  config: string
  source: string // "config" | "dashboard"
  enabled: boolean
  credential_id?: number
  credential_name?: string
  created_at: string
  updated_at: string
}

export interface ChannelBinding {
  id: number
  user_id: string
  channel_type: string
  channel_id: string
  channel_user_id: string
  channel_username: string
  enabled: boolean
  created_at: string
  owner_username: string
  owner_display_name: string
}

export interface GoogleAccount {
  id: number
  account_email: string
  account_alias: string
  is_default: boolean
  token_expiry: string
  scopes: string
  created_at: string
}

export interface GoogleCredentialStatus {
  source: string
  credential_type: string
  file_path: string
  db_accounts: number
  active_scopes: string
}

export interface SlackUserStatus {
  source: 'oauth' | 'none'
  team_id?: string
  team_name?: string
  slack_user_id?: string
  scopes?: string[]
  connected_at?: string
}

export interface SlackActivityEntry {
  id: number
  action: string
  success: boolean
  detail: Record<string, unknown>
  created_at: string
}

// External skills (marketplace)
export interface InstalledSkill {
  id: number
  slug: string
  name: string
  version: string
  source: string
  source_ref: string
  isolation: string
  install_dir: string
  enabled: boolean
  pinned: boolean
  checksum: string
  description: string
  author: string
  tags: string
  capabilities: string
  config_keys: string
  secret_keys: string
  requires_bins: string
  requires_env: string
  allowed_tools: string
  has_code: boolean
  effective_mode: string
  install_warnings: string
  installed_at: string
  updated_at?: string
}

export interface ExternalSkillResult {
  slug: string
  name: string
  version: string
  description: string
  author: string
  tags: string[]
  source: string
  source_ref: string
  downloads?: number
  stars?: number
  updated_at?: number
}

export interface ExternalSkillDetail {
  slug: string
  name: string
  version: string
  description: string
  author: string
  owner_display_name?: string
  tags: string[]
  source: string
  source_ref: string
  download_url?: string
  downloads?: number
  stars?: number
  updated_at?: number
}

// Config schema types
export interface ConfigSchemaField {
  key: string
  label: string
  description: string
  type: 'string' | 'int' | 'bool' | 'select' | 'secret' | 'url'
  default?: string
  options?: string[]
  secret: boolean
  required: boolean
  section: string
  model_source?: '' | 'openai' | 'ollama' | 'deepseek'
  restart_required?: boolean
  // Enriched by backend:
  value?: string
  has_value?: boolean
  has_override?: boolean
}

export interface ConfigSchemaSection {
  name: string
  label: string
  description: string
  fields: ConfigSchemaField[]
}

export interface ConfigSchemaResponse {
  sections: ConfigSchemaSection[]
  encryption_enabled: boolean
}

export interface ConfigDebugRow {
  key: string
  label: string
  section: string
  secret: boolean
  base: string
  has_base: boolean
  db: string
  has_db: boolean
  effective: string
  source: 'default' | 'config' | 'database'
}

export interface ConfigDebugPaths {
  config_dir: string
  data_dir: string
  cache_dir: string
  state_dir: string
  config_file: string
  config_exists: boolean
  database_file: string
  models_dir: string
  log_file: string
  sentinel_file: string
  sentinel_exists: boolean
  encryption_key: string
}

export interface ConfigDebugResponse {
  rows: ConfigDebugRow[]
  paths: ConfigDebugPaths
  env_vars: { name: string; value: string }[] | null
  encryption_enabled: boolean
}

export interface ModelsResponse {
  models: string[]
  source: 'static' | 'dynamic'
}

export interface WizardStatus {
  models_ready?: boolean
  model_restart_required?: boolean
  wizard_completed: boolean
  setup_mode: boolean
  encryption_enabled: boolean
  has_llm_provider: boolean
}

export interface WizardSchemaField {
  key: string
  label: string
  description: string
  type: string
  default?: string
  options?: string[]
  secret: boolean
  required: boolean
  section: string
  model_source?: string
  value?: string
  has_value?: boolean
  has_override?: boolean
}

export interface WizardSchemaSection {
  name: string
  label: string
  description: string
  fields: WizardSchemaField[]
  optional: boolean
  is_llm: boolean
}

export interface WizardSchemaResponse {
  sections: WizardSchemaSection[]
  encryption_enabled: boolean
}

export interface WizardCompleteResponse {
  status: string
  message: string
}

export interface ImportTOMLResponse {
  imported: number
  skipped: number
  status: 'ok' | 'partial'
  errors?: string[]
  sentinel_error?: string
}

export interface AgentJob {
  profile_id?: string
  id: number
  user_id?: string
  name: string
  prompt: string
  model: string
  cron_expr: string
  interval: string
  delivery_chat_id: string
  wake_gate_prompt?: string
  enabled: boolean
  last_run?: string
  next_run?: string
  created_at: string
  updated_at: string
}

// Todo items (user-facing tasks)
export interface TodoProvider {
  id: string
  name: string
  available: boolean
  is_default: boolean
}

export interface TodoItem {
  id: number
  user_id: string
  provider: string
  external_id: string
  title: string
  notes: string
  due_date: string | null
  completed_at: string | null
  priority: number
  labels: string
  project_name: string
  url: string
  synced_at: string | null
  created_at: string
  updated_at: string
}

export interface CreateTodoRequest {
  title: string
  notes?: string
  due_date?: string
  priority?: number
  provider?: string
}

export interface TodoCountsResponse {
  today: number
  overdue: number
}

// --- Usage statistics ---

export interface UsageSummaryResponse {
  total_cost_unknown_requests?: number
  total_usage_unknown_requests?: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_read_tokens: number
  total_cache_creation_tokens: number
  total_requests: number
  total_cost_usd: number
}

export interface UsageRow {
  cost_unknown_requests?: number
  usage_unknown_requests?: number
  date: string
  input_tokens: number
  output_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  requests: number
  cost_usd: number
}

export interface UsageDailyResponse {
  rows: UsageRow[]
  summary: UsageSummaryResponse
}

export interface ModelUsageRow {
  cost_unknown_requests?: number
  usage_unknown_requests?: number
  model: string
  provider: string
  input_tokens: number
  output_tokens: number
  cache_read_tokens: number
  cache_creation_tokens: number
  requests: number
  cost_usd: number
}

export interface UsageByModelResponse {
  rows: ModelUsageRow[]
}

export interface SkillStatRow {
  skill_name: string
  total_calls: number
  success_calls: number
  failure_calls: number
  avg_duration_ms: number
  max_duration_ms: number
  last_used: string
}

export interface SkillStatsResponse {
  rows: SkillStatRow[]
  summary: {
    skill_count: number
    total_calls: number
    success_calls: number
    failure_calls: number
  }
}

export interface SkillProposal {
  id: number
  chat_id: string
  user_id: string
  slug: string
  name: string
  description: string
  body: string
  triggers: string
  warnings: string // JSON array string
  status: string // pending | rejected | discarded | installed
  source_message_id: number
  created_at: string
}

export interface SkillProposalsResponse {
  rows: SkillProposal[]
}

// --- Token management ---

const TOKEN_KEY = 'iulita_access_token'
const REFRESH_KEY = 'iulita_refresh_token'

export function getAccessToken(): string | null {
  return localStorage.getItem(TOKEN_KEY)
}

export function getRefreshToken(): string | null {
  return localStorage.getItem(REFRESH_KEY)
}

export function setTokens(access: string, refresh: string) {
  if (currentUser()?.user_id !== parseToken(access)?.user_id) clearWorkspaceDrafts()
  localStorage.setItem(TOKEN_KEY, access)
  localStorage.setItem(REFRESH_KEY, refresh)
}

const logoutCallbacks: (() => void)[] = []

export function onLogout(cb: () => void) {
  logoutCallbacks.push(cb)
}

export function clearWorkspaceDrafts() {
  try {
    for (const key of Object.keys(sessionStorage)) {
      if (key.startsWith('iulita.workspace.draft.')) sessionStorage.removeItem(key)
    }
  } catch { /* session storage may be disabled */ }
}

export function clearTokens() {
  clearWorkspaceDrafts()
  localStorage.removeItem(TOKEN_KEY)
  localStorage.removeItem(REFRESH_KEY)
  for (const cb of logoutCallbacks) cb()
}

export function isLoggedIn(): boolean {
  return !!getAccessToken()
}

// Parse JWT payload without verification (for reading role/username client-side).
export function parseToken(token: string): { user_id: string; username: string; role: string; exp: number } | null {
  try {
    const payload = token.split('.')[1]
    const decoded = atob(payload.replace(/-/g, '+').replace(/_/g, '/'))
    return JSON.parse(new TextDecoder().decode(Uint8Array.from(decoded, value => value.charCodeAt(0))))
  } catch {
    return null
  }
}

export function currentUser(): { user_id: string; username: string; role: string } | null {
  const token = getAccessToken()
  if (!token) return null
  const parsed = parseToken(token)
  if (!parsed) return null
  // Check expiry
  if (parsed.exp * 1000 < Date.now()) {
    if (!getRefreshToken()?.startsWith('w1.')) clearTokens()
    return null
  }
  return { user_id: parsed.user_id, username: parsed.username, role: parsed.role }
}

export function isAdmin(): boolean {
  return currentUser()?.role === 'admin'
}

// --- HTTP helpers with auth ---

function authHeaders(): Record<string, string> {
  const token = getAccessToken()
  if (token) return { Authorization: `Bearer ${token}` }
  return {}
}

async function handleResponse<T>(res: Response): Promise<T> {
  if (res.status === 401) {
    // Try refresh
    const token = getAccessToken()
    const refreshed = await tryRefresh()
    if (!refreshed) {
      if (getAccessToken() === token) {
        clearTokens()
        window.location.href = '/login'
      }
      throw new Error('Session expired')
    }
    // Retry is handled by caller
    throw new Error('TOKEN_REFRESHED')
  }
  if (!res.ok) {
    const body = await res.text()
    let message = `API error ${res.status}: ${body}`
    try {
      const parsed = JSON.parse(body)
      if (typeof parsed?.error === 'string' && parsed.error) message = parsed.error
    } catch { /* The response was not JSON. */ }
    throw Object.assign(new Error(message), { status: res.status })
  }
  // 204 No Content or empty body — return empty object.
  if (res.status === 204 || res.headers.get('content-length') === '0') {
    return {} as T
  }
  return res.json()
}

let refreshPromise: Promise<boolean> | null = null

// WebSocket upgrades do not receive HTTP 401 responses through handleResponse.
// Refresh before connecting, using the same promise as regular API requests.
export async function ensureFreshAccessToken(): Promise<string | null> {
  const token = getAccessToken()
  const claims = token ? parseToken(token) : null
  if (claims && Number.isFinite(claims.exp) && claims.exp * 1000 > Date.now() + 30_000) return token
  if (await tryRefresh()) return getAccessToken()
  if (getAccessToken() === token) clearTokens()
  return null
}

function sameRefreshFamily(old: string, current: string | null): boolean {
  return old.startsWith('w1.') && !!current && current.split('.').slice(0, 3).join('.') === old.split('.').slice(0, 3).join('.')
}

async function tryRefresh(): Promise<boolean> {
  // Deduplicate concurrent refresh attempts
  if (refreshPromise) return refreshPromise
  refreshPromise = (async () => {
    const rt = getRefreshToken()
    if (!rt) return false
    try {
      const res = await fetch(rt.startsWith('w1.') ? '/api/workspace/v1/auth/refresh' : '/api/auth/refresh', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ refresh_token: rt }),
      })
      const current = getRefreshToken()
      if (current !== rt) return sameRefreshFamily(rt, current) && !!getAccessToken()
      if (!res.ok) return false
      const data = await res.json()
      const latest = getRefreshToken()
      if (latest !== rt) return sameRefreshFamily(rt, latest) && !!getAccessToken()
      if (typeof data.refresh_token === 'string') localStorage.setItem(REFRESH_KEY, data.refresh_token)
      localStorage.setItem(TOKEN_KEY, data.access_token)
      return true
    } catch {
      return false
    }
  })().finally(() => { refreshPromise = null })
  return refreshPromise
}

async function get<T>(url: string): Promise<T> {
  const res = await fetch(url, { headers: authHeaders() })
  try {
    return await handleResponse<T>(res)
  } catch (e: any) {
    if (e.message === 'TOKEN_REFRESHED') {
      const retry = await fetch(url, { headers: authHeaders() })
      return handleResponse<T>(retry)
    }
    throw e
  }
}

async function post<T>(url: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { ...authHeaders() }
  if (body) headers['Content-Type'] = 'application/json'
  const res = await fetch(url, {
    method: 'POST',
    headers,
    body: body ? JSON.stringify(body) : undefined,
  })
  try {
    return await handleResponse<T>(res)
  } catch (e: any) {
    if (e.message === 'TOKEN_REFRESHED') {
      const retry = await fetch(url, { method: 'POST', headers: { ...authHeaders(), 'Content-Type': 'application/json' }, body: body ? JSON.stringify(body) : undefined })
      return handleResponse<T>(retry)
    }
    throw e
  }
}

async function put<T>(url: string, body: unknown): Promise<T> {
  const res = await fetch(url, {
    method: 'PUT',
    headers: { ...authHeaders(), 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  try {
    return await handleResponse<T>(res)
  } catch (e: any) {
    if (e.message === 'TOKEN_REFRESHED') {
      const retry = await fetch(url, { method: 'PUT', headers: { ...authHeaders(), 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
      return handleResponse<T>(retry)
    }
    throw e
  }
}

async function del<T>(url: string): Promise<T> {
  const res = await fetch(url, { method: 'DELETE', headers: authHeaders() })
  try {
    return await handleResponse<T>(res)
  } catch (e: any) {
    if (e.message === 'TOKEN_REFRESHED') {
      const retry = await fetch(url, { method: 'DELETE', headers: authHeaders() })
      return handleResponse<T>(retry)
    }
    throw e
  }
}

// Public (no auth) post for login/refresh
async function publicPost<T>(url: string, body: unknown): Promise<T> {
  const res = await fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  if (!res.ok) {
    const text = await res.text()
    throw new Error(`API error ${res.status}: ${text}`)
  }
  return res.json()
}

// Credential management types
export interface CredentialView {
  id: number
  name: string
  type: string
  scope: string
  owner_id: string
  encrypted: boolean
  description: string
  tags: string[]
  created_by: string
  updated_by: string
  created_at: string
  updated_at: string
  rotated_at: string | null
  expires_at: string | null
  has_value: boolean
}

export interface CredentialDetail extends CredentialView {
  bindings: CredentialBinding[]
}

export interface CredentialBinding {
  id: number
  credential_id: number
  consumer_type: string
  consumer_id: string
  created_at: string
  created_by: string
}

export interface CredentialAudit {
  id: number
  credential_id: number | null
  credential_name: string
  action: string
  actor: string
  detail: string
  created_at: string
}

// --- Claude export import ---

export interface ImportRun {
  job_id: string
  user_id: string
  status: string // running | done | failed | canceled
  source_sha: string
  conversations: number
  messages_stored: number
  messages_skipped: number
  facts: number
  skipped_binaries: number
  chunks_embedded: number
  parse_errors: number
  last_phase: string
  last_done: number
  last_total: number
  error: string
  started_at: string
  finished_at: string
}

export interface ImportSearchResult {
  message_id: number
  conversation_uuid: string
  sender: string
  snippet: string
  created_at: string
}

export interface ImportedConversation {
  ID: number
  SourceUUID: string
  Title: string
  Summary: string
  MessageCount: number
  CreatedAt: string
  UpdatedAt: string
}

export interface ImportedMessage {
  ID: number
  SourceUUID: string
  ConversationUUID: string
  Sender: string
  Seq: number
  Content: string
  CreatedAt: string
}

export interface ImportUploadResult {
  status: string // queued | already_queued | already_imported
  job_id: string
  existing?: ImportRun
  finished_at?: string
}

export interface DiagnosticObservation {
  attempt_id: string
  root_id: string
  parent_attempt_id?: string
  family: string
  action: string
  observed_at: string
  observation_quality: string
  result: {
    outcome: string
    dispatch_state: string
    effect_state: string
    verification: string
    verification_scope?: string
    cause?: { category: string; code: string; stage?: string; hop?: number; root_cause_known: boolean }
    facts?: { key: string; number?: number; bool?: boolean; code?: string }[]
  }
}
export interface DiagnosticPage { items: DiagnosticObservation[]; next_cursor?: string; observation_quality: string }

export interface DiagnosticScope { conversation_id: string; domain: string; resource_id?: string }
export interface DiagnosticTarget { operation_id?: string; resource_kind?: string; resource_ref?: string }
export interface DiagnosticCapability { id: string; family: string; repair: boolean; external: boolean; max_dispatches: number; additional_cost_micros: number; cost_known: boolean; supported: boolean; reason?: string }
export interface DiagnosticTool {
  tool: string; state: string; reviewed: boolean; builtin: boolean
  descriptor: { revision: string; actions: { action: string; coverage: string; verification_scope?: string; active_limit?: string; recovery_limit?: string; postcondition_limit?: string; check_ids: string[]; repair_ids: string[] }[] }
}
export interface DiagnosticCapabilities { unavailable_reason?: string; runtime: { active: boolean; recovery: boolean; target: DiagnosticTarget; checks: DiagnosticCapability[] }; tools: DiagnosticTool[] }
export interface DiagnosticPlan {
  id: string; hash: string; revision: number; state: string; run_id?: string; expires_at: string
  additional_budget_micros: number; reserved_cost_micros: number; dispatches: number
  steps: { id: string; definition_id: string; repair: boolean; external?: boolean; max_dispatches?: number; cost_known?: boolean; state: string; dispatches: number; reserved_cost_micros: number; result?: DiagnosticObservation['result'] }[]
}
export interface DiagnosticExportSelection { operation_id?: string; root_id?: string; limit?: number }
export interface DiagnosticExportPreview { expected_hash: string; scope_generation: number; records: number; bytes: number; preview: { originals_included: boolean; executable: boolean; observation_quality: string; [key: string]: unknown } }

function diagnosticURL(path: string, scope: DiagnosticScope, target: DiagnosticTarget = {}): string {
  const query = new URLSearchParams({ domain: scope.domain })
  if (scope.conversation_id) query.set('conversation_id', scope.conversation_id)
  if (scope.resource_id) query.set('resource_id', scope.resource_id)
  Object.entries(target).forEach(([key, value]) => { if (value) query.set(key, value) })
  return '/api/diagnostics' + path + '?' + query.toString()
}

// Diagnostic mutations use one frozen body. Only a rejected authentication
// request may retry after token refresh; transport failures are never replayed.
async function diagnosticPost<T>(url: string, body: unknown, timeout = 15_000): Promise<T> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeout)
  const payload = JSON.stringify(body)
  const send = () => fetch(url, { method: 'POST', headers: { ...authHeaders(), 'Content-Type': 'application/json' }, body: payload, signal: controller.signal })
  try {
    const response = await send()
    try { return await handleResponse<T>(response) }
    catch (error: unknown) {
      if (response.status === 401 && error instanceof Error && error.message === 'TOKEN_REFRESHED') return await handleResponse<T>(await send())
      throw error
    }
  } finally { clearTimeout(timer) }
}

export const api = {
  getDiagnostics: (conversation = '', cursor = '', domain = 'personal', resource = '') => {
    const query = new URLSearchParams({ domain })
    if (conversation) query.set('conversation_id', conversation)
    if (cursor) query.set('cursor', cursor)
    if (resource) query.set('resource_id', resource)
    return get<DiagnosticPage>('/api/diagnostics?' + query.toString())
  },
  getDiagnosticCapabilities: (scope: DiagnosticScope, target: DiagnosticTarget = {}) => get<DiagnosticCapabilities>(diagnosticURL('/capabilities', scope, target)),
  proposeDiagnosticPlan: (scope: DiagnosticScope, target: DiagnosticTarget, intent: string, key: string) => diagnosticPost<DiagnosticPlan>(diagnosticURL('/plans', scope), { target, intent, idempotency_key: key }),
  getDiagnosticPlan: (scope: DiagnosticScope, id: string) => get<DiagnosticPlan>(diagnosticURL('/plans/' + encodeURIComponent(id), scope)),
  executeDiagnosticPlan: (scope: DiagnosticScope, plan: DiagnosticPlan, key: string) => diagnosticPost<DiagnosticPlan>(diagnosticURL('/plans/' + encodeURIComponent(plan.id) + '/execute', scope), { expected_hash: plan.hash, expected_revision: plan.revision, idempotency_key: key }, 130_000),
  cancelDiagnosticPlan: (scope: DiagnosticScope, id: string) => diagnosticPost<DiagnosticPlan>(diagnosticURL('/plans/' + encodeURIComponent(id) + '/cancel', scope), {}),
  previewDiagnosticExport: (scope: DiagnosticScope, selection: DiagnosticExportSelection) => diagnosticPost<DiagnosticExportPreview>(diagnosticURL('/exports/preview', scope), selection),
  exportDiagnostics: (scope: DiagnosticScope, selection: DiagnosticExportSelection, preview: DiagnosticExportPreview) => diagnosticPost<Record<string, unknown>>(diagnosticURL('/exports', scope), { selection, expected_hash: preview.expected_hash, expected_generation: preview.scope_generation }),
  // Auth
  login: (username: string, password: string) =>
    publicPost<LoginResponse>('/api/auth/login', { username, password }),
  refreshToken: (refresh_token: string) =>
    publicPost<{ access_token: string }>('/api/auth/refresh', { refresh_token }),
  changePassword: (old_password: string, new_password: string) =>
    post<{ status: string }>('/api/auth/change-password', { old_password, new_password }),
  getMe: () => get<UserInfo>('/api/auth/me'),

  // System
  getSystem: () => get<SystemInfo>('/api/system'),
  getStats: (chatId?: string) => get<Stats>(`/api/stats${chatId ? `?chat_id=${chatId}` : ''}`),
  getChats: () => get<ChatInfo[]>('/api/chats'),
  getFacts: (params?: { chat_id?: string; user_id?: string; q?: string; limit?: number }) => {
    const p = new URLSearchParams()
    if (params?.chat_id) p.set('chat_id', params.chat_id)
    if (params?.user_id) p.set('user_id', params.user_id)
    if (params?.q) p.set('q', params.q)
    if (params?.limit) p.set('limit', String(params.limit))
    const qs = p.toString()
    return get<Fact[]>(`/api/facts${qs ? `?${qs}` : ''}`)
  },
  getInsights: (params?: { chat_id?: string; limit?: number }) => {
    const p = new URLSearchParams()
    if (params?.chat_id) p.set('chat_id', params.chat_id)
    if (params?.limit) p.set('limit', String(params.limit))
    const qs = p.toString()
    return get<Insight[]>(`/api/insights${qs ? `?${qs}` : ''}`)
  },
  getReminders: (chatId?: string) => get<Reminder[]>(`/api/reminders${chatId ? `?chat_id=${chatId}` : ''}`),
  getDirective: (chatId: string) => get<Directive | { directive: null }>(`/api/directives?chat_id=${chatId}`),
  getMessages: (chatId: string, params?: { limit?: number; before_id?: number }) => {
    const p = new URLSearchParams({ chat_id: chatId })
    if (params?.limit) p.set('limit', String(params.limit))
    if (params?.before_id) p.set('before_id', String(params.before_id))
    return get<Message[]>(`/api/messages?${p}`)
  },
  getSkills: () => get<SkillInfo[]>('/api/skills'),
  toggleSkill: (name: string, enabled: boolean) =>
    put<{ status: string; skill: string; enabled: boolean }>(`/api/skills/${name}/toggle`, { enabled }),
  getSkillConfig: (name: string) =>
    get<SkillConfigResponse>(`/api/skills/${name}/config`),
  setSkillConfig: (name: string, key: string, value: string) =>
    put<{ status: string; key: string }>(`/api/skills/${name}/config/${key}`, { value }),
  getTechFacts: (chatId?: string) => get<TechFactGroup>(`/api/techfacts${chatId ? `?chat_id=${chatId}` : ''}`),

  updateFact: (id: number, content: string) =>
    put<Fact>(`/api/facts/${id}`, { content }),
  deleteFact: (id: number) =>
    del<{ status: string }>(`/api/facts/${id}`),

  // Scheduler
  getSchedulers: () => get<JobInfo[]>('/api/schedulers'),
  triggerJob: (name: string) => post<{ status: string }>(`/api/schedulers/${name}/trigger`),

  // Tasks
  getTasks: (params?: { status?: string; type?: string; limit?: number }) => {
    const p = new URLSearchParams()
    if (params?.status) p.set('status', params.status)
    if (params?.type) p.set('type', params.type)
    if (params?.limit) p.set('limit', String(params.limit))
    const qs = p.toString()
    return get<Task[]>(`/api/tasks${qs ? `?${qs}` : ''}`)
  },
  getTaskCounts: () => get<TaskCounts>('/api/tasks/counts'),

  // HTTP artifacts (http_request downloads; owner-scoped)
  getHTTPArtifacts: () => get<HTTPArtifactView[]>('/api/http-artifacts'),
  deleteHTTPArtifact: (id: string) => del<{ status: string }>(`/api/http-artifacts/${id}`),
  issueArtifactTicket: (id: string) =>
    post<ArtifactTicketResponse>(`/api/http-artifacts/${id}/ticket`, {}),

  // Config (admin)
  getConfigDebug: () => get<ConfigDebugResponse>('/api/config/debug'),
  getConfig: () => get<ConfigListResponse>('/api/config/'),
  getConfigDecrypted: () => get<ConfigListResponse>('/api/config/decrypted'),
  getConfigSchema: () => get<ConfigSchemaResponse>('/api/config/schema'),
  getModels: (provider: string) => get<ModelsResponse>(`/api/config/models/${provider}`),
  setConfig: (key: string, value: string, encrypt: boolean) =>
    put<{ status: string; key: string; restart_required?: boolean }>(`/api/config/${key}`, { value, encrypt }),
  deleteConfig: (key: string) =>
    del<{ status: string; key: string }>(`/api/config/${key}`),

  // Users (admin)
  listUsers: () => get<UserInfo[]>('/api/users/'),
  getUser: (id: string) => get<UserInfo>(`/api/users/${id}`),
  createUser: (data: { username: string; password: string; role?: string; display_name?: string; timezone?: string }) =>
    post<UserInfo>('/api/users/', data),
  updateUser: (id: string, data: { username?: string; password?: string; role?: string; display_name?: string; timezone?: string }) =>
    put<UserInfo>(`/api/users/${id}`, data),
  deleteUser: (id: string) => del<{ status: string }>(`/api/users/${id}`),
  listUserChannels: (id: string) => get<UserChannel[]>(`/api/users/${id}/channels`),
  bindChannel: (id: string, data: { channel_type: string; channel_id: string; channel_user_id: string; channel_username?: string }) =>
    post<UserChannel>(`/api/users/${id}/channels`, data),
  unbindChannel: (userId: string, channelId: number) =>
    del<{ status: string }>(`/api/users/${userId}/channels/${channelId}`),

  // Channel instances (admin — communication bots/integrations)
  listChannelInstances: () => get<ChannelInstance[]>('/api/channels/'),
  getChannelInstance: (id: string) => get<ChannelInstance>(`/api/channels/${id}`),
  createChannelInstance: (data: { id: string; type: string; name: string; config?: string; credential_id?: number }) =>
    post<ChannelInstance>('/api/channels/', data),
  updateChannelInstance: (id: string, data: { name?: string; config?: string; enabled?: boolean; credential_id?: number }) =>
    put<ChannelInstance>(`/api/channels/${id}`, data),
  deleteChannelInstance: (id: string) => del<{ status: string }>(`/api/channels/${id}`),
  listChannelBindings: (id: string) => get<ChannelBinding[]>(`/api/channels/${id}/bindings`),
  setChannelPhoto: async (id: string, file: File | Blob) => {
    const form = new FormData()
    form.append('photo', file)
    const res = await fetch(`/api/channels/${id}/set-photo`, {
      method: 'POST',
      headers: authHeaders(),
      body: form,
    })
    try {
      return await handleResponse<{ ok: boolean }>(res)
    } catch (e: any) {
      if (e.message === 'TOKEN_REFRESHED') {
        const retry = await fetch(`/api/channels/${id}/set-photo`, {
          method: 'POST',
          headers: authHeaders(),
          body: form,
        })
        return handleResponse<{ ok: boolean }>(retry)
      }
      throw e
    }
  },

  // Agent jobs (admin)
  listAgentJobs: () => get<AgentJob[]>('/api/agent-jobs/'),
  getAgentJob: (id: number) => get<AgentJob>(`/api/agent-jobs/${id}`),
  createAgentJob: (data: { name: string; prompt: string; model?: string; profile_id?: string; wake_gate_prompt?: string; cron_expr?: string; interval?: string; delivery_chat_id?: string; enabled?: boolean }) =>
    post<AgentJob>('/api/agent-jobs/', data),
  updateAgentJob: (id: number, data: { name?: string; prompt?: string; model?: string | null; profile_id?: string | null; wake_gate_prompt?: string; cron_expr?: string; interval?: string; delivery_chat_id?: string; enabled?: boolean }) =>
    put<AgentJob>(`/api/agent-jobs/${id}`, data),
  deleteAgentJob: (id: number) => del<{ status: string }>(`/api/agent-jobs/${id}`),

  // Wizard (admin)
  getWizardStatus: () => get<WizardStatus>('/api/wizard/status'),
  getWizardSchema: () => get<WizardSchemaResponse>('/api/wizard/schema'),
  completeWizard: () => post<WizardCompleteResponse>('/api/wizard/complete', {}),
  importTOML: () => post<ImportTOMLResponse>('/api/wizard/import-toml', {}),

  // External skills (marketplace)
  listExternalSkills: () => get<InstalledSkill[]>('/api/skills/external/'),
  getExternalSkill: (slug: string) => get<InstalledSkill>(`/api/skills/external/${slug}`),
  getMarketplaceSkillDetail: (slug: string) => get<ExternalSkillDetail>(`/api/skills/external/marketplace/${slug}`),
  installExternalSkill: (ref: string, source?: string) =>
    post<{ skill: InstalledSkill; warnings: string[] }>('/api/skills/external/install', { source: source || 'clawhub', ref }),
  uninstallExternalSkill: (slug: string) =>
    del<{ status: string; slug: string }>(`/api/skills/external/${slug}`),
  searchExternalSkills: (query: string, source?: string, limit?: number) =>
    post<{ results: ExternalSkillResult[]; count: number }>('/api/skills/external/search', { source: source || 'clawhub', query, limit: limit || 20 }),
  enableExternalSkill: (slug: string) =>
    put<{ status: string; slug: string; enabled: boolean }>(`/api/skills/external/${slug}/enable`, {}),
  disableExternalSkill: (slug: string) =>
    put<{ status: string; slug: string; enabled: boolean }>(`/api/skills/external/${slug}/disable`, {}),
  updateExternalSkill: (slug: string) =>
    post<{ skill: InstalledSkill; warnings: string[] }>(`/api/skills/external/${slug}/update`),

  // Google
  getGoogleStatus: () => get<GoogleCredentialStatus>('/api/google/status'),
  uploadGoogleCredentials: async (file: File) => {
    const form = new FormData()
    form.append('file', file)
    const res = await fetch('/api/google/upload-credentials', {
      method: 'POST',
      headers: authHeaders(),
      body: form,
    })
    try {
      return await handleResponse<{ status: string; credential_type: string; file_path: string; filename: string }>(res)
    } catch (e: any) {
      if (e.message === 'TOKEN_REFRESHED') {
        const retry = await fetch('/api/google/upload-credentials', {
          method: 'POST',
          headers: authHeaders(),
          body: form,
        })
        return handleResponse<{ status: string; credential_type: string; file_path: string; filename: string }>(retry)
      }
      throw e
    }
  },
  getGoogleAuthURL: (accountAlias?: string) => {
    const p = new URLSearchParams()
    if (accountAlias) p.set('account_alias', accountAlias)
    const qs = p.toString()
    return get<{ url: string }>(`/api/google/auth${qs ? `?${qs}` : ''}`)
  },
  listGoogleAccounts: () => get<GoogleAccount[]>('/api/google/accounts'),
  deleteGoogleAccount: (id: number) => del<{ status: string }>(`/api/google/accounts/${id}`),
  updateGoogleAccount: (id: number, data: { account_alias?: string; is_default?: boolean }) =>
    put<{ status: string }>(`/api/google/accounts/${id}`, data),

  // Slack (personal user-token, owner-only)
  getSlackUserStatus: () => get<SlackUserStatus>('/api/slack/status'),
  getSlackUserAuthURL: () => get<{ url: string }>('/api/slack/auth'),
  disconnectSlackUser: () => del<{ status: string }>('/api/slack/account'),
  getSlackActivity: (limit?: number) =>
    get<SlackActivityEntry[]>(`/api/slack/activity${limit ? `?limit=${limit}` : ''}`),

  // Todo items (user-facing tasks)
  getTodoProviders: () => get<{ providers: TodoProvider[]; default_provider: string }>('/api/todos/providers'),
  getTodosToday: () => get<{ items: TodoItem[]; count: number }>('/api/todos/today'),
  getTodosOverdue: () => get<{ items: TodoItem[]; count: number }>('/api/todos/overdue'),
  getTodosUpcoming: (days?: number) => get<{ items: TodoItem[]; count: number }>(`/api/todos/upcoming${days ? `?days=${days}` : ''}`),
  getTodosAll: (limit?: number) => get<{ items: TodoItem[]; count: number }>(`/api/todos/all${limit ? `?limit=${limit}` : ''}`),
  getTodoCounts: () => get<TodoCountsResponse>('/api/todos/counts'),
  createTodo: (data: CreateTodoRequest) => post<TodoItem>('/api/todos/', data),
  completeTodo: (id: number) => post<{ status: string; id: number }>(`/api/todos/${id}/complete`),
  deleteTodo: (id: number) => del<{ status: string; id: number }>(`/api/todos/${id}`),
  triggerTodoSync: () => post<{ status: string }>('/api/todos/sync'),
  setDefaultTodoProvider: (provider: string) => put<{ status: string }>('/api/todos/default-provider', { provider }),

  // Token usage statistics
  getUsageSummary: (params?: { from?: string; to?: string; chat_id?: string; model?: string }) => {
    const p = new URLSearchParams()
    if (params?.from) p.set('from', params.from)
    if (params?.to) p.set('to', params.to)
    if (params?.chat_id) p.set('chat_id', params.chat_id)
    if (params?.model) p.set('model', params.model)
    const qs = p.toString()
    return get<UsageSummaryResponse>(`/api/usage/summary${qs ? `?${qs}` : ''}`)
  },
  getUsageByDay: (params?: { from?: string; to?: string; chat_id?: string; model?: string }) => {
    const p = new URLSearchParams()
    if (params?.from) p.set('from', params.from)
    if (params?.to) p.set('to', params.to)
    if (params?.chat_id) p.set('chat_id', params.chat_id)
    if (params?.model) p.set('model', params.model)
    const qs = p.toString()
    return get<UsageDailyResponse>(`/api/usage/daily${qs ? `?${qs}` : ''}`)
  },
  getUsageByModel: (params?: { from?: string; to?: string; chat_id?: string }) => {
    const p = new URLSearchParams()
    if (params?.from) p.set('from', params.from)
    if (params?.to) p.set('to', params.to)
    if (params?.chat_id) p.set('chat_id', params.chat_id)
    const qs = p.toString()
    return get<UsageByModelResponse>(`/api/usage/by-model${qs ? `?${qs}` : ''}`)
  },
  getSkillStats: (params?: { from?: string; to?: string; user_id?: string; origin?: string }) => {
    const p = new URLSearchParams()
    if (params?.from) p.set('from', params.from)
    if (params?.to) p.set('to', params.to)
    if (params?.user_id) p.set('user_id', params.user_id)
    if (params?.origin) p.set('origin', params.origin)
    const qs = p.toString()
    return get<SkillStatsResponse>(`/api/usage/skills${qs ? `?${qs}` : ''}`)
  },
  listSkillProposals: (status?: string) => {
    const qs = status ? `?status=${encodeURIComponent(status)}` : ''
    return get<SkillProposalsResponse>(`/api/skills/proposals${qs}`)
  },
  discardSkillProposal: (id: number) => del<{ status: string }>(`/api/skills/proposals/${id}`),
  installSkillProposal: (id: number) =>
    post<{ status: string; warnings: string[] }>(`/api/skills/proposals/${id}/install`, {}),

  // Credentials (admin)
  listCredentials: (params?: { scope?: string; type?: string; owner_id?: string }) => {
    const p = new URLSearchParams()
    if (params?.scope) p.set('scope', params.scope)
    if (params?.type) p.set('type', params.type)
    if (params?.owner_id) p.set('owner_id', params.owner_id)
    const qs = p.toString()
    return get<CredentialView[]>(`/api/credentials${qs ? `?${qs}` : ''}`)
  },
  getCredential: (id: number) => get<CredentialDetail>(`/api/credentials/${id}`),
  getHTTPGrants: (id: number) => get<HTTPGrantView[]>(`/api/credentials/${id}/http-grants`),
  createHTTPGrant: (id: number, data: Partial<HTTPGrantView>) =>
    post<HTTPGrantView>(`/api/credentials/${id}/http-grants`, data),
  deleteHTTPGrant: (gid: number) => del<{ status: string }>(`/api/credentials/http-grants/${gid}`),
  createCredential: (data: {
    name: string; type: string; scope: string; value: string;
    owner_id?: string; description?: string; tags?: string[]; expires_at?: string;
  }) => post<CredentialView>('/api/credentials/', data),
  updateCredential: (id: number, data: { value: string; description?: string; tags?: string[] }) =>
    put<void>(`/api/credentials/${id}`, data),
  deleteCredential: (id: number) => del<{ status: string }>(`/api/credentials/${id}`),
  rotateCredential: (id: number, newValue: string) =>
    post<void>(`/api/credentials/${id}/rotate`, { new_value: newValue }),
  listCredentialAudit: (id: number, limit?: number) =>
    get<CredentialAudit[]>(`/api/credentials/${id}/audit${limit ? `?limit=${limit}` : ''}`),
  bindCredential: (id: number, consumerType: string, consumerId: string) =>
    post<void>(`/api/credentials/${id}/bindings`, { consumer_type: consumerType, consumer_id: consumerId }),
  unbindCredential: (id: number, consumerType: string, consumerId: string) =>
    del<void>(`/api/credentials/${id}/bindings/${consumerType}/${consumerId}`),
  listCredentialsByConsumer: (consumerType: string, consumerId: string) =>
    get<CredentialBinding[]>(`/api/credentials/by-consumer/${consumerType}/${consumerId}`),

  // Claude export import (admin only)
  importClaudeExport: (
    file: File,
    importMemories: boolean,
    onProgress?: (pct: number) => void,
  ): Promise<ImportUploadResult> =>
    new Promise((resolve, reject) => {
      const form = new FormData()
      form.append('export', file)
      form.append('import_memories', importMemories ? 'true' : 'false')
      const xhr = new XMLHttpRequest()
      xhr.open('POST', '/api/import/claude-export')
      xhr.timeout = 30 * 60 * 1000 // 30min: large uploads over slow links
      const token = getAccessToken()
      if (token) xhr.setRequestHeader('Authorization', `Bearer ${token}`)
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable && onProgress) onProgress(Math.round((e.loaded / e.total) * 100))
      }
      xhr.onload = () => {
        let body: any = {}
        try {
          body = JSON.parse(xhr.responseText)
        } catch {
          /* non-JSON error body */
        }
        if (xhr.status >= 200 && xhr.status < 300) resolve(body as ImportUploadResult)
        else reject(new Error(body?.error || `upload failed (${xhr.status})`))
      }
      xhr.onerror = () => reject(new Error('upload failed'))
      xhr.ontimeout = () => reject(new Error('upload timed out'))
      xhr.send(form)
    }),
  getImportStatus: () => get<ImportRun[]>('/api/import/status'),
  reindexImport: () => post<{ status: string; job_id: string }>('/api/import/reindex'),
  cancelImport: (jobID: string) => del<{ status: string }>(`/api/import/${encodeURIComponent(jobID)}`),
  searchImported: (q: string, limit = 30) =>
    get<{ results: ImportSearchResult[]; vector_search: boolean }>(
      `/api/import/search?q=${encodeURIComponent(q)}&limit=${limit}`,
    ),
  listImportedConversations: (limit = 50, offset = 0) =>
    get<ImportedConversation[]>(`/api/import/conversations?limit=${limit}&offset=${offset}`),
  getImportedConversationMessages: (uuid: string) =>
    get<ImportedMessage[]>(`/api/import/conversations/${encodeURIComponent(uuid)}`),
}

// Owner-scoped MCP endpoints. No credential value is ever returned.
export const mcpAPI = {
 update: (id:string, body:unknown) => put<MCPConnection>(`/api/mcp/connections/${encodeURIComponent(id)}`,body),
 snapshot: () => get<MCPSnapshot>('/api/mcp'),
 connection: (id: string) => get<MCPConnection>(`/api/mcp/connections/${encodeURIComponent(id)}`),
 create: (draft: unknown) => post<MCPConnection>('/api/mcp/connections', draft),
 action: (id: string, action: string, revision: number) => post<MCPConnection>(`/api/mcp/connections/${encodeURIComponent(id)}/actions`, {action, revision}),
 credentials: (id: string, body: unknown) => post<void>(`/api/mcp/connections/${encodeURIComponent(id)}/credentials`, body),
 review: (id: string, body: unknown) => post<void>(`/api/mcp/connections/${encodeURIComponent(id)}/review`, body),
 plans: () => get<MCPPlan[]>('/api/mcp/plans'),
 prepare: (body: unknown) => post<MCPPlan>('/api/mcp/plans', body),
 decide: (p: MCPPlan, approved: boolean) => post(`/api/mcp/plans/${encodeURIComponent(p.id)}/decision`, { hash:p.hash, approved }),
 cancel: (id: string) => post(`/api/mcp/executions/${encodeURIComponent(id)}/cancel`),
 artifact: (id: string) => get<unknown>(`/api/mcp/artifacts/${encodeURIComponent(id)}`),
 enabled: (enabled: boolean) => post('/api/mcp/policy', {enabled}),
 oauth: (id: string, body: unknown) => post<{url:string}>(`/api/mcp/connections/${encodeURIComponent(id)}/oauth`, body),
}
