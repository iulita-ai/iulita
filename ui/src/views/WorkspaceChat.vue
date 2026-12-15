<script setup lang="ts">
import { computed, defineAsyncComponent, h, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { NButton, NDropdown, NInput, NMention, NModal, NSelect, useDialog } from 'naive-ui'
import { ArchiveOutline, ArrowUpOutline, AtOutline, ChatbubbleOutline, CloseOutline, EllipsisHorizontal, SearchOutline, TimeOutline } from '@vicons/ionicons5'
import { api, currentUser } from '../api'
import { operationID, workspaceAPI, WorkspaceError } from '../workspaceApi'
import { watchWorkspace } from '../workspaceStream'
import type { Capability, Conversation, LiveProgress, Message, PrivateOutput, PrivateOutputMetadata, SkillRef, Turn, TurnInput, WorkspacePrompt, WorkspaceRepository } from '../workspaceApi'
import ChatMarkdown from '../components/ChatMarkdown.vue'
import CopyTextButton from '../components/CopyTextButton.vue'
import logo from '../assets/logo.svg'

const CodingSource = defineAsyncComponent(() => import('../components/CodingWorkspace.vue'))
const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const dialog = useDialog()
const owner = currentUser()?.user_id ?? ''
const draftPrefix = `iulita.workspace.draft.${owner}.`
const lastKey = `iulita.workspace.last.${owner}`
const routeID = computed(() => typeof route.params.conversationId === 'string' ? route.params.conversationId : '')
const index = computed(() => route.name === 'chats')
const previousChat = computed(() => route.name === 'chat-history')
const legacyPageSize = 50
const legacyLoading = ref(false)
const legacyLoadFailed = ref(false)
const importingLegacy = ref(false)
const draftKey = computed(() => draftPrefix + (routeID.value || 'new'))
const current = ref<Conversation>()
const conversations = ref<Conversation[]>([])
const searchResults = ref<Conversation[]>([])
const messages = ref<Message[]>([])
const turns = ref<Turn[]>([])
const prompt = ref<WorkspacePrompt>()
const promptText = ref('')
const answering = ref(false)
const answeredPrompt = ref('')
let promptSubmission: { key: string; payload: string } | undefined
watch(() => prompt.value?.id, () => {
  promptText.value = ''
  promptSubmission = undefined
  answering.value = false
})
const remembered = ref(new Set<string>())
const live = ref<LiveProgress>()
const listCursor = ref('')
const error = ref('')
const unavailableSkill = ref<SkillRef>()
const layoutError = ref('')
const query = ref('')
const archived = ref(false)
const loaded = ref(false)
const enabled = ref(false)
const sending = ref(false)
const loadingOlder = ref(false)
const older = ref(false)
const newMessages = ref(false)
const refreshInFlight = new Set<string>()
const catalog = ref<Capability[]>([])
const savingAccess = ref(false)
const fullAccess = computed(() => current.value?.full_access === true)
const accessDisabled = computed(() => savingAccess.value || (sending.value && !fullAccess.value) ||
  !!current.value?.Archived || (!current.value && (!!routeID.value || !profile.value)))
const capabilities = computed(() => catalog.value.filter(skill => fullAccess.value || !skill.requires_full_access))
const profiles = ref<{ label: string; value: string }[]>([])
const profile = ref('')
const memory = ref('isolated')
const skillPanel = ref(false)
const mentionMenu = ref(false)
const repositories = ref<WorkspaceRepository[]>([])
const sourceAvailable = computed(() => repositories.value.length > 0 && current.value?.ID === routeID.value &&
  !current.value?.Archived && current.value?.Settings.MemoryMode === 'account')
const selectedRepo = ref('')
const repoLabel = computed(() => repositories.value.find(repo => repo.id === selectedRepo.value)?.label)
const sourceOpen = ref(false)
const initialPatch = ref('')
const sourceTrigger = ref<HTMLButtonElement>()
const skillQuery = ref('')
const skillSearch = ref<InstanceType<typeof NInput>>()
const editor = ref<InstanceType<typeof NMention>>()
const history = ref<HTMLElement>()
const title = ref<HTMLElement>()
const draft = ref('')
const selected = ref<SkillRef[]>([])
const lastTurn = computed(() => turns.value[0])
const toolsByTurn = computed(() => new Map(turns.value.map(turn => [turn.ID, turn.BrowserSkills ?? []])))
const chatActions = computed(() => [
 { label: t('workspace.rename'), key: 'rename' },
 ...(privateAvailable.value && !current.value?.Archived ? [{ label:t('workspace.privateOutput'), key:'private', disabled:!viewProof.value }] : []),
 { label: t(current.value?.Archived ? 'workspace.restore' : 'workspace.archive'), key: 'archive', disabled: !!activeTurn.value },
])
function selectChatAction(key: string) {
  if (key === 'rename') rename()
  if (key === 'private') void openPrivatePanel()
  if (key === 'archive') void archive()
}
const activeTurn = computed(() => turns.value.find(turn => ['queued', 'accepted', 'running', 'awaiting_prompt'].includes(turn.State)))
const shown = computed(() => searchResults.value)
const recent = computed(() => conversations.value.filter(chat => !chat.Archived)
  .sort((a, b) => Date.parse(b.UpdatedAt) - Date.parse(a.UpdatedAt)).slice(0, 8))
const options = computed(() => capabilities.value.map(skill => ({
  value: skill.kind === 'instruction' && capabilities.value.some(other => other.kind === 'tool' && other.id === skill.id)
    ? skill.id + '-instruction' : skill.id,
  label: skill.kind === 'instruction' ? skillName(skill.id) + ' · ' + t('workspace.instruction') : skillName(skill.id),
  skill,
})))
const matching = computed(() => capabilities.value.filter(skill =>
  `${skillName(skill.id)} ${skill.id}`.toLocaleLowerCase().includes(skillQuery.value.toLocaleLowerCase().trim()),
))
let stopped = false
let timer: ReturnType<typeof setTimeout> | undefined
let streamConnected = false
let stream: ReturnType<typeof watchWorkspace> | undefined
const viewProof = ref('')
const privateAvailable = ref(false)
const privatePanel = ref(false)
const privateLoading = ref(false)
const privateItems = ref<PrivateOutputMetadata[]>([])
const privateOutput = ref<PrivateOutput>()
const privateError = ref('')
const privatePending = ref('')
const privateShown = ref<string[]>([])
let privateRequest = 0
let privateTimer: ReturnType<typeof setTimeout> | undefined

function clearPrivatePanel(open: boolean) {
  privatePanel.value = open
  if (open) return
  privateRequest++
  clearTimeout(privateTimer)
  privatePending.value = ''
  privateLoading.value = false
  privateItems.value = []
  privateOutput.value = undefined
  privateError.value = ''
}

async function openPrivatePanel() {
  const view = viewProof.value
  const chat = routeID.value
  if (!view || !chat || document.hidden) return
  const request = ++privateRequest
  clearPrivatePanel(true)
  privateLoading.value = true
  try {
    const items = await workspaceAPI.privateOutputs(chat)
    if (request === privateRequest && view === viewProof.value) privateItems.value = items
  } catch {
    if (request === privateRequest) privateError.value = t('workspace.privateUnavailable')
  } finally {
    if (request === privateRequest) privateLoading.value = false
  }
}

async function requestPrivateOutput(execution: string) {
  const view = viewProof.value
  const chat = routeID.value
  if (!view || !chat || !privatePanel.value || document.hidden || privatePending.value) return
  privateOutput.value = undefined
  privateError.value = ''
  privatePending.value = execution
  const request = ++privateRequest
  const failed = () => {
    if (request !== privateRequest || privatePending.value !== execution) return
    privatePending.value = ''
    privateError.value = t('workspace.privateUnavailable')
  }
  clearTimeout(privateTimer)
  privateTimer = setTimeout(failed, 10000)
  try {
    await workspaceAPI.deliverPrivateOutput(chat, execution, view)
  } catch {
    failed()
  }
}

function clearPrivateView() {
  clearPrivatePanel(false)
  viewProof.value = ''
  if (prompt.value?.kind === 'confirmation') prompt.value = undefined
  stream?.bind('', 0)
}
function receivePrivateOutput(output: PrivateOutput) {
  if (!privatePanel.value || document.hidden || output.proof !== viewProof.value ||
      output.conversation !== routeID.value || output.generation !== current.value?.Generation ||
      output.execution !== privatePending.value) return
  clearTimeout(privateTimer)
  privatePending.value = ''
  privateShown.value = [...privateShown.value, output.execution]
  privateOutput.value = output
}
let signalTimer: ReturnType<typeof setTimeout> | undefined
let listRefreshPending = false
let routeRevision = 0
let nextListRefresh = 0
let exploredPages = false

interface Draft { text: string; skills: SkillRef[]; creation?: { key: string; title: string; memory: string; profile: string; id?: string }; pending?: TurnInput }
let state: Draft = { text: '', skills: [] }
function readDraft(key: string): Draft {
  try {
    const value = JSON.parse(sessionStorage.getItem(key) || 'null')
    if (value && typeof value.text === 'string' && Array.isArray(value.skills)) return value
  } catch { /* malformed local draft */ }
  return { text: '', skills: [] }
}
function persist(key: string, value: Draft) {
  try {
    if (value.text || value.skills.length || value.pending || value.creation) sessionStorage.setItem(key, JSON.stringify(value))
    else sessionStorage.removeItem(key)
  } catch { /* private browsing can disable storage */ }
}
watch([draft, selected], ([text, skills]) => {
  state.text = text
  state.skills = skills
  persist(draftKey.value, state)
}, { flush: 'sync' })

function showError(reason: unknown) {
  const code = reason instanceof WorkspaceError ? reason.code : 'workspace_unavailable'
  unavailableSkill.value = reason instanceof WorkspaceError ? reason.skill : undefined
  if (unavailableSkill.value) {
    error.value = t('workspace.skillUnavailable', { name:skillName(unavailableSkill.value.id) })
    return
  }
  const translated = t(`workspace.errors.${code}`)
  error.value = translated.startsWith('workspace.errors.') ? t('workspace.errors.workspace_unavailable') : translated
}
function skillName(id: string) {
  const translated = t(`workspace.skills.${id}`)
  return translated.startsWith('workspace.skills.') ? id : translated
}
function checked(skill: SkillRef) { return selected.value.some(item => item.kind === skill.kind && item.id === skill.id) }
function toggleSkill(skill: SkillRef) {
  selected.value = checked(skill)
    ? selected.value.filter(item => item.kind !== skill.kind || item.id !== skill.id)
    : selected.value.length < 8 ? [...selected.value, { kind: skill.kind, id: skill.id }] : selected.value
}
function filterMention(pattern: string, option: { value?: string; label?: unknown }) {
  const needle = pattern.toLocaleLowerCase()
  return [option.value, option.label].some(item => typeof item === 'string' && item.toLocaleLowerCase().includes(needle))
}
function composeShortcut(event: KeyboardEvent) {
  if (event.isComposing || event.key !== 'Enter' || !(event.metaKey || event.ctrlKey) || mentionMenu.value) return
  event.preventDefault()
  void send()
}
function mention(option: { value?: string }) {
  if (!option.value) return
  const skill = options.value.find(item => item.value === option.value)?.skill
  if (skill && !checked(skill)) toggleSkill(skill)
  // Naive UI inserts the chosen string before emitting onSelect. Consume that
  // occurrence at the insertion position rather than stripping typed @text.
  nextTick().then(() => nextTick()).then(() => {
    const input = history.value?.parentElement?.querySelector<HTMLTextAreaElement>('textarea')
    const end = input?.selectionStart
    if (end === undefined || !input) return
    const token = '@' + option.value
    const before = draft.value.slice(0, end)
    const start = before.lastIndexOf(token)
    if (start >= 0 && before.slice(start + token.length).trim() === '') {
      draft.value = draft.value.slice(0, start) + draft.value.slice(end)
      nextTick(() => input.setSelectionRange(start, start))
    }
  })
}
function patchFrom(message: Message) {
  return message.Text.match(/^```(?:diff|patch) *\r?\n([\s\S]*?)^``` *$/mu)?.[1] ?? ''
}
function openPatch(raw: string) {
  if (!sourceAvailable.value) return
  initialPatch.value = raw
  sourceOpen.value = true
}
function closeSource() {
  sourceOpen.value = false
  initialPatch.value = ''
  nextTick(() => sourceTrigger.value?.focus())
}
function attachSource(text: string) {
  if (new TextEncoder().encode(draft.value + text).length > 32 * 1024) {
    showError(new WorkspaceError(400, 'message_too_large'))
    return
  }
  draft.value += text
  sourceOpen.value = false
  nextTick(() => editor.value?.focus())
}
function closeSkills() { skillPanel.value = false; nextTick(() => editor.value?.focus()) }
function openSkills() {
  if (skillPanel.value) { closeSkills(); return }
  skillQuery.value = ''
  provisionFromSkillPicker()
  skillPanel.value = true
  nextTick(() => skillSearch.value?.focus())
}
function moveDown() { if (history.value) history.value.scrollTop = history.value.scrollHeight; newMessages.value = false }
const catalogLifetime = new AbortController()
const abortCatalog = (event?: PageTransitionEvent) => {
  if (!event?.persisted) catalogLifetime.abort()
}
let catalogRevision = 0
let searchTimer: ReturnType<typeof setTimeout> | undefined
const loadingCatalog = ref(false)
async function list(more = false) {
  if (!more) {
    const page = await workspaceAPI.list('', '', false, 8, catalogLifetime.signal)
    if (!stopped) conversations.value = page.conversations
    if (!index.value || exploredPages) return
  }
  const revision = ++catalogRevision
  loadingCatalog.value = true
  try {
    const page = await workspaceAPI.list(more ? listCursor.value : '', query.value, archived.value, 50, catalogLifetime.signal)
    if (stopped || revision !== catalogRevision) return
    const loadedItems = more ? searchResults.value : []
    searchResults.value = [...new Map([...loadedItems, ...page.conversations].map(c => [c.ID,c])).values()]
    listCursor.value = page.next
    exploredPages = more
    if (error.value === t('workspace.errors.catalog_changed')) error.value = ''
  } catch (reason) {
    if (revision !== catalogRevision || stopped) return
    if (more && reason instanceof WorkspaceError && reason.code === 'catalog_changed') {
      listCursor.value = ''
      exploredPages = false
      await list()
      return
    }
    throw reason
  } finally { if (revision === catalogRevision) loadingCatalog.value = false }
}
watch([index,query,archived], () => {
  ++catalogRevision
  exploredPages = false
  listCursor.value = ''
  searchResults.value = []
  clearTimeout(searchTimer)
  if (index.value && enabled.value) searchTimer = setTimeout(() => { void list().catch(showError) }, 140)
})
function rememberChat(id: string) { try { localStorage.setItem(lastKey, id) } catch { /* optional preference */ } }
async function showChat(id: string) {
  if (!id || refreshInFlight.has(id)) return
  refreshInFlight.add(id)
  const revision = routeRevision
  try {
    const proof = viewProof.value
    const view = await workspaceAPI.read(id, undefined, proof)
    if (stopped || revision !== routeRevision || routeID.value !== id) return
    // A read already in flight must not roll back a newer access decision.
    if (current.value && view.conversation.Version < current.value.Version) return
    const final = view.messages ?? []
    const before = messages.value
    const incoming = final[final.length - 1]?.ID !== before[before.length - 1]?.ID || live.value?.text !== view.live?.text
    const atBottom = !history.value || history.value.scrollHeight - history.value.scrollTop - history.value.clientHeight <= 96
    const first = !current.value
    current.value = view.conversation
    if (!view.conversation.Archived) rememberChat(id)
    const prior = before.filter(m => final[0] && m.MessageSeq < final[0].MessageSeq)
    messages.value = [...prior, ...final]
    turns.value = view.turns ?? []
    const incomingPrompt = view.prompts?.find(item => item.id !== answeredPrompt.value)
    if (!incomingPrompt?.nonce || proof === viewProof.value && !document.hidden) prompt.value = incomingPrompt
    live.value = view.live
    if (first) older.value = (final[0]?.MessageSeq || 0) > 1
    if (state.pending && turns.value.some(turn => turn.ClientMessageID === state.pending?.client_message_id)) settleDraft(state.pending)
    if (first || incoming && atBottom) await nextTick(moveDown)
    else if (incoming) newMessages.value = true
  } catch (reason) {
    if (revision === routeRevision && !stopped) showError(reason)
  } finally { refreshInFlight.delete(id) }
}
async function answerPrompt(answer: { choice: string } | { text: string }) {
  const item = prompt.value
  const id = routeID.value
  if (answering.value || !id || !item) return
  const payload = JSON.stringify(answer)
  if (promptSubmission?.payload !== payload) promptSubmission = { key:operationID(), payload }
  answering.value = true
  try {
    await workspaceAPI.answerPrompt(id, item, answer, promptSubmission.key)
    if (id !== routeID.value) return
    answeredPrompt.value = item.id
    if (prompt.value?.id === item.id) prompt.value = undefined
    await showChat(id)
  } catch (reason) {
    if (id === routeID.value) {
      showError(reason)
      await showChat(id)
    }
  } finally { if (id === routeID.value) answering.value = false }
}
function confirmLegacyImport() {
  if (importingLegacy.value || !previousChat.value) return
  dialog.warning({
    title: t('workspace.legacyImport'),
    content: t('workspace.legacyImportDescription'),
    positiveText: t('workspace.legacyImport'),
    negativeText: t('workspace.close'),
    onPositiveClick: async () => {
      if (!previousChat.value || stopped) return
      importingLegacy.value = true
      try {
        const chat = await workspaceAPI.importLegacy(t('workspace.mainChat'))
        if (!stopped && previousChat.value) await router.push({ name:'conversation', params:{ conversationId:chat.ID } })
      } catch (reason) { showError(reason) }
      finally { importingLegacy.value = false }
    },
  })
}
async function decidePrompt(decision: 'approve' | 'deny' | 'reissue') {
  const item = prompt.value
  const id = routeID.value
  const proof = viewProof.value
  if (answering.value || !id || !item || !proof || item.kind !== 'confirmation') return
  const payload = JSON.stringify([item.id,item.nonce,decision])
  if (promptSubmission?.payload !== payload) promptSubmission = { key:operationID(), payload }
  answering.value = true
  try {
    await workspaceAPI.decidePrompt(id, item, decision, promptSubmission.key, proof)
    if (id !== routeID.value) return
    if (decision !== 'reissue') {
      answeredPrompt.value = item.id
      prompt.value = undefined
    }
    await showChat(id)
  } catch (reason) {
    if (id === routeID.value) {
      showError(reason)
      await showChat(id)
    }
  } finally { if (id === routeID.value) answering.value = false }
}
async function loadLegacy(more = false) {
  if (legacyLoading.value) return
  const revision = routeRevision
  const before = more ? messages.value[0]?.MessageSeq : undefined
  if (more && !before) return
  legacyLoading.value = true
  legacyLoadFailed.value = false
  try {
    const page = await api.getMessages('web:' + owner, { limit:legacyPageSize, before_id:before }) ?? []
    if (stopped || revision !== routeRevision) return
    const el = history.value
    const offset = el ? el.scrollHeight - el.scrollTop : 0
    const items: Message[] = page.map(message => ({
      ID: String(message.ID), MessageSeq: message.ID, Role: message.Role === 'user' ? 'user' : 'assistant',
      Text: message.Content, CreatedAt: message.CreatedAt,
    }))
    messages.value = more ? [...items, ...messages.value] : items
    older.value = page.length === legacyPageSize
    await nextTick()
    if (!el || revision !== routeRevision) return
    if (more) el.scrollTop = el.scrollHeight - offset
    else moveDown()
  } catch {
    if (!stopped && revision === routeRevision) legacyLoadFailed.value = true
  } finally {
    if (!stopped && revision === routeRevision) legacyLoading.value = false
  }
}
async function earlier() {
  const id = routeID.value
  const first = messages.value[0]?.MessageSeq
  if (loadingOlder.value || !id || !first || !older.value) return
  loadingOlder.value = true
  try {
    const delta = await workspaceAPI.read(id, first)
    if (id !== routeID.value || stopped) return
    const el = history.value
    const height = el?.scrollHeight ?? 0
    const items = (delta.messages ?? []).filter(message => message.MessageSeq < (messages.value[0]?.MessageSeq ?? first))
    older.value = (items[0]?.MessageSeq || 0) > 1
    messages.value = [...items, ...messages.value]
    await nextTick()
    if (el) el.scrollTop += el.scrollHeight - height
  } catch (reason) { showError(reason) }
  finally { loadingOlder.value = false }
}
function settleDraft(input: TurnInput) {
  if (state.pending?.client_message_id !== input.client_message_id) return
  const unchanged = draft.value.trim() === input.text
    && JSON.stringify(selected.value) === JSON.stringify(input.skill_refs)
  state.pending = undefined
  state.creation = undefined
  if (unchanged) {
    draft.value = ''
    selected.value = []
  }
  persist(draftKey.value, state)
}
const provisioning = new WeakMap<Draft, Promise<Conversation>>()
function ensureDraft(title: string, value: Draft, key: string): Promise<Conversation> {
  const running = provisioning.get(value)
  if (running) return running
  const creation = value.creation ?? { key:operationID(), title, memory:memory.value, profile:profile.value }
  value.creation = creation
  persist(key, value)
  const pending = (async () => {
    try {
      const chat = creation.id
        ? (await workspaceAPI.read(creation.id)).conversation
        : await workspaceAPI.create(creation.title, creation.memory, creation.profile, creation.key)
      creation.id = chat.ID
      persist(key, value)
      return chat
    } catch (reason) {
      if (reason instanceof WorkspaceError && [404, 410].includes(reason.status)) {
        value.creation = undefined
        persist(key, value)
        throw new WorkspaceError(410, 'draft_expired')
      }
      throw reason
    } finally { provisioning.delete(value) }
  })()
  provisioning.set(value, pending)
  return pending
}
function provisionFromSkillPicker() {
  if (routeID.value || !profile.value || index.value || previousChat.value || state.creation?.id) return
  const value = state
  const key = draftKey.value
  const title = Array.from(draft.value.trim().replace(/\s+/gu, ' ')).slice(0, 76).join('') || t('workspace.newChat')
  void ensureDraft(title, value, key).catch(reason => {
    if (!stopped && value === state) showError(reason)
  })
}
// Only a server-issued conversation can carry full access. Move an unnamed
// draft to its own route first, so /chat/new never inherits the grant.
async function reserveChat() {
  const value = state
  const key = draftKey.value
  const name = Array.from(value.text.trim().replace(/\s+/gu, ' ')).slice(0, 76).join('') || t('workspace.newChat')
  const chat = await ensureDraft(name, value, key)
  if (stopped || value !== state) return
  const saved = { text:value.text, skills:value.skills, pending:value.pending }
  persist(draftPrefix + chat.ID, saved)
  await router.replace({ name:'conversation', params:{ conversationId:chat.ID } })
  if (stopped || routeID.value !== chat.ID) return
  persist(key, { text:'', skills:[] })
  // Preserve the draft in private browsing even when storage is disabled.
  if (!draft.value) draft.value = saved.text
  if (!selected.value.length) selected.value = saved.skills
  return chat
}

function toggleFullAccess() {
  if (accessDisabled.value) return
  const requested = !fullAccess.value
  const chat = current.value
  const revision = routeRevision
  const save = async () => {
    if (stopped || revision !== routeRevision || accessDisabled.value) return
    let targetRevision = revision
    savingAccess.value = true
    error.value = ''
    try {
      const target = chat ?? await reserveChat()
      if (!target || target.ID !== routeID.value) return
      targetRevision = routeRevision
      const updated = await workspaceAPI.update(target, { full_access:requested })
      if (stopped || targetRevision !== routeRevision || updated.ID !== routeID.value) return
      if (!current.value || updated.Version >= current.value.Version) current.value = updated
    } catch (reason) {
      if (stopped || targetRevision !== routeRevision) return
      showError(reason)
      // A timeout may happen after the server committed the change.
      if (routeID.value) await showChat(routeID.value)
    } finally { savingAccess.value = false }
  }
  if (!requested) { void save(); return }
  dialog.warning({
    title: t('workspace.fullAccessTitle'),
    content: t('workspace.fullAccessWarning'),
    positiveText: t('workspace.fullAccessEnable'),
    negativeText: t('common.cancel'),
    onPositiveClick: save,
  })
}

watch([current, catalog], ([chat, tools]) => {
  if (!chat || chat.full_access || !selected.value.length) return
  const kept = selected.value.filter(item => !tools.some(tool =>
    tool.requires_full_access && tool.kind === item.kind && tool.id === item.id))
  if (kept.length === selected.value.length) return
  selected.value = kept
  error.value = t('workspace.accessSkillsRemoved')
})

function nameNewChat() {
  if (!profile.value) return
  const name = ref('')
  const key = operationID()
  const value = state
  const storage = draftKey.value
  dialog.info({
    title: t('workspace.nameNewChat'),
    positiveText: t('workspace.save'),
    negativeText: t('workspace.close'),
    content: () => h(NInput, { value:name.value, maxlength:200, inputProps:{ 'aria-label':t('workspace.nameNewChat') }, 'onUpdate:value':(text:string)=>{ name.value=text } }),
    onPositiveClick: async () => {
      if (state !== value || !name.value.trim()) return false
      try {
        const created = await ensureDraft(name.value.trim(), value, storage)
        const chat = await workspaceAPI.update(created, { title:name.value.trim(), publish_draft:true }, key)
        if (state !== value) return
        persist(draftPrefix + chat.ID, { text:value.text, skills:value.skills })
        sessionStorage.removeItem(storage)
        await router.push({ name:'conversation', params:{conversationId:chat.ID} })
        await list()
      } catch (reason) { if (state === value) showError(reason); return false }
    },
  })
}
async function send() {
  if (sending.value || savingAccess.value || activeTurn.value || current.value?.Archived) return
  if (!draft.value.trim() && !state.pending) return
  sending.value = true
  error.value = ''
  unavailableSkill.value = undefined
  const turnState = state
  const key = draftKey.value
  try {
    let chat = current.value
    if (!chat) {
      if (routeID.value) return
      const title = Array.from(draft.value.trim().replace(/\s+/gu, ' ')).slice(0, 76).join('')
      chat = await ensureDraft(title, turnState, key)
    }
    if (stopped || state !== turnState) return
    const input = turnState.pending ?? {
      client_message_id: operationID(), text: draft.value.trim(), expected_generation: chat.Generation, skill_refs: [...selected.value],
    }
    const reconcile = !!turnState.pending
    turnState.pending = input
    persist(key, turnState)
    let accepted: Turn | undefined
    if (reconcile) {
      try { accepted = await workspaceAPI.findTurn(chat.ID, input.client_message_id) }
      catch (reason) { if (!(reason instanceof WorkspaceError) || reason.status !== 404) throw reason }
    }
    accepted ??= await workspaceAPI.send(chat.ID, input, viewProof.value)
    if (stopped || state !== turnState) return
    settleDraft(input)
    if (chat.ID !== routeID.value) await router.replace({ name: 'conversation', params: { conversationId: chat.ID } })
    else {
      turns.value = [accepted, ...turns.value.filter(turn => turn.ID !== accepted.ID)]
      await showChat(chat.ID)
    }
    if (!exploredPages) await list()
  } catch (reason) {
    if (stopped || state !== turnState) return
    if (reason instanceof WorkspaceError && [400, 409, 410, 429].includes(reason.status)) {
      if (reason.status === 410 || reason.code === 'model_unavailable') turnState.creation = undefined
      turnState.pending = undefined
      persist(key, turnState)
    }
    showError(reason)
  } finally { sending.value = false }
}
async function stop() {
  if (!current.value || !activeTurn.value) return
  const id = current.value.ID
  try { await workspaceAPI.cancel(current.value, activeTurn.value); await showChat(id) }
  catch (reason) { if (id === routeID.value) showError(reason) }
}
function remember(message: Message) {
  const id = current.value?.ID
  if (!id || remembered.value.has(message.ID)) return
  dialog.info({
    title: t('workspace.remember'), content: t('workspace.rememberConfirm'),
    positiveText: t('workspace.save'), negativeText: t('workspace.close'),
    onPositiveClick: async () => {
      try {
        await workspaceAPI.remember(id, message.ID)
        remembered.value.add(message.ID)
      } catch (reason) { if (routeID.value === id) showError(reason); return false }
    },
  })
}
function rename() {
  const chat = current.value
  if (!chat) return
  const value = ref(chat.Title)
  dialog.info({
    title: t('workspace.rename'), positiveText: t('workspace.save'), negativeText: t('workspace.close'),
    content: () => h(NInput, { value:value.value, maxlength:200, inputProps:{ 'aria-label':t('workspace.rename') }, 'onUpdate:value':(name:string)=>{value.value=name} }),
    onPositiveClick: async () => {
      if (!value.value.trim()) return false
      try {
        const updated = await workspaceAPI.update(chat, { title:value.value.trim() })
        if (routeID.value === chat.ID) current.value = updated
        conversations.value = conversations.value.map(x => x.ID === updated.ID ? updated : x)
      } catch (reason) { showError(reason); return false }
    },
  })
}
async function archive() {
  const chat = current.value
  if (!chat || activeTurn.value) return
  try {
    const updated = await workspaceAPI.update(chat, { archived:!chat.Archived })
    if (routeID.value === updated.ID) current.value = updated
    conversations.value = conversations.value.map(x => x.ID === updated.ID ? updated : x)
    if (updated.Archived && routeID.value === updated.ID) await router.replace({ name:'chats' })
  } catch (reason) { showError(reason) }
}
function time(value: string) {
  return new Intl.DateTimeFormat(locale.value, { hour:'numeric',minute:'2-digit' }).format(new Date(value))
}
watch(() => route.fullPath, () => {
  ++routeRevision
  const stored = readDraft(draftKey.value)
  state = { ...stored }
  draft.value = stored.text
  selected.value = stored.skills
  skillPanel.value = false
  sourceOpen.value = false
  initialPatch.value = ''
  error.value = ''
  unavailableSkill.value = undefined
  current.value = undefined
  messages.value = []
  turns.value = []
  prompt.value = undefined
  answeredPrompt.value = ''
  live.value = undefined
  older.value = false
  newMessages.value = false
  legacyLoading.value = false
  legacyLoadFailed.value = false
  if (previousChat.value && owner) void loadLegacy()
  if (enabled.value && routeID.value) void showChat(routeID.value)
  nextTick(() => title.value?.focus({ preventScroll:true }))
},{ immediate: true })
async function poll() {
  if (stopped) return
  if (enabled.value && !document.hidden) {
    if (routeID.value) await showChat(routeID.value)
    if (Date.now() >= nextListRefresh) {
      nextListRefresh = Date.now() + 12000
      try { await list() } catch { /* the visible conversation still has a separate recovery path */ }
    }
  }
  timer = setTimeout(poll, streamConnected ? 12000 : activeTurn.value ? 950 : 3200)
}
function receiveSignal(resynchronizing: boolean) {
  if (stopped || document.hidden) return
  listRefreshPending ||= resynchronizing || Date.now() >= nextListRefresh
  if (signalTimer) return
  signalTimer = setTimeout(async () => {
    signalTimer = undefined
    if (stopped || document.hidden) return
    const id = routeID.value
    if (id && refreshInFlight.has(id)) {
      receiveSignal(false)
      return
    }
    if (listRefreshPending) {
      listRefreshPending = false
      nextListRefresh = Date.now() + 1800
      void list().catch(() => undefined)
    }
    if (id) await showChat(id)
  }, 50)
}
watch([routeID, () => current.value?.Generation], ([id, generation]) => {
  viewProof.value = ''
  clearPrivatePanel(false)
  selectedRepo.value = ''
  stream?.bind(document.hidden ? '' : id, generation ?? 0)
}, { flush:'post' })
const visibility = () => {
  if (document.hidden) clearPrivateView()
  else {
    stream?.bind(routeID.value, current.value?.Generation ?? 0)
    if (enabled.value && routeID.value) void showChat(routeID.value)
  }
}
onMounted(async () => {
  document.addEventListener('visibilitychange', visibility)
  window.addEventListener('pagehide', abortCatalog)
  window.addEventListener('pagehide', clearPrivateView)
  window.addEventListener('pageshow', visibility)
  try {
    const sys = await api.getSystem()
    if (stopped) return
    enabled.value = sys.workspace_enabled === true
    if (!enabled.value) return
    await list()
    const result = await workspaceAPI.capabilities()
    if (stopped) return
    catalog.value = result.skills
    repositories.value = result.repositories ?? []
    privateAvailable.value = result.private_output_available === true
    profiles.value = result.profiles.map(p => ({ label:p.ID,value:p.ID }))
    profile.value = result.default_profile
    if (route.name === 'chat') {
      const last = localStorage.getItem(lastKey)
      if (last) {
        try {
          const chat = await workspaceAPI.read(last)
          if (!chat.conversation.Archived && route.name === 'chat') {
            await router.replace({ name:'conversation',params:{ conversationId:last } })
          }
        } catch { /* show the empty composer if the former chat is unavailable */ }
      }
      if (!stopped && route.name === 'chat') {
        const main = await workspaceAPI.mainChat().catch(() => undefined)
        if (main && !main.Archived && route.name === 'chat') {
          await router.replace({ name:'conversation', params:{ conversationId:main.ID } })
        }
      }
    }
    if (!stopped) {
      stream = watchWorkspace(receiveSignal, connected => {
        streamConnected = connected
        if (!connected) receiveSignal(true)
      }, proof => {
        viewProof.value = proof
        if (!proof) {
          clearPrivatePanel(false)
          privateShown.value = []
          if (prompt.value?.kind === 'confirmation') prompt.value = undefined
        }
        if (proof) receiveSignal(false)
      }, receivePrivateOutput)
      stream.bind(document.hidden ? '' : routeID.value, current.value?.Generation ?? 0)
      void poll()
    }
  } catch (reason) { showError(reason); layoutError.value = error.value }
  finally { loaded.value = true }
})
onUnmounted(() => {
  stopped = true
  clearPrivatePanel(false)
  abortCatalog()
  window.removeEventListener('pagehide', abortCatalog)
  window.removeEventListener('pagehide', clearPrivateView)
  window.removeEventListener('pageshow', visibility)
  stream?.close()
  clearTimeout(timer)
  clearTimeout(signalTimer)
  clearTimeout(searchTimer)
  document.removeEventListener('visibilitychange', visibility)
})
</script>

<template>
  <Teleport to="#workspace-conversations" defer>
    <section class="sidebar-recents">
      <template v-if="enabled && recent.length">
        <h2>{{ t('workspace.recentChats') }}</h2>
        <router-link v-for="chat in recent" :key="chat.ID" :to="{ name:'conversation', params:{ conversationId:chat.ID } }"
          class="sidebar-link" :title="chat.Title">
          <ChatbubbleOutline aria-hidden="true" /><span dir="auto">{{ chat.Title }}</span>
        </router-link>
      </template>
      <router-link class="sidebar-link" :to="{ name:'chat-history' }">
        <TimeOutline aria-hidden="true" />{{ t('workspace.legacyHistory') }}
      </router-link>
    </section>
  </Teleport>
  <div class="chat-layout" :class="{ 'has-source': sourceOpen && sourceAvailable }">
  <section class="conversation-workspace" :aria-label="t('workspace.chats')">
    <div v-if="!loaded && !previousChat" class="conversation-empty" role="status">{{ t('workspace.loading') }}</div>
    <div v-else-if="!previousChat && (layoutError || !enabled)" class="conversation-empty">
      <img :src="logo" alt="">
      <h1>Iulita</h1>
      <p v-if="layoutError" role="alert">{{ layoutError }}</p>
      <router-link v-if="layoutError" :to="{ name:'login', query:{ next:route.fullPath } }">{{ t('models.signIn') }}</router-link>
      <RouterLink :to="{ name:'chat-legacy' }">{{ t('workspace.openMainChat') }}</RouterLink>
    </div>
    <template v-else-if="index">
      <header class="conversation-top"><div class="conversation-width"><h1 ref="title" tabindex="-1">{{ t(archived ? 'workspace.archived' : 'workspace.chats') }}</h1></div></header>
      <div class="conversation-history">
        <div class="conversation-width">
          <router-link class="sidebar-link" :to="{ name:'chat-history' }">
            <TimeOutline aria-hidden="true" />{{ t('workspace.legacyHistory') }}
          </router-link>
          <label class="chat-search"><SearchOutline aria-hidden="true" /><input v-model="query" type="search" :placeholder="t('workspace.search')" :aria-label="t('workspace.search')"></label>
          <button type="button" class="subtle-action" :aria-pressed="archived" @click="archived = !archived">{{ t('workspace.archived') }}</button>
          <p v-if="!shown.length">{{ t(loadingCatalog ? 'workspace.loading' : 'workspace.emptyList') }}</p>
          <router-link v-for="chat in shown" :key="chat.ID" :to="{ name:'conversation',params:{conversationId:chat.ID} }" class="sidebar-link">{{ chat.Title }}</router-link>
          <NButton v-if="listCursor" :loading="loadingCatalog" @click="list(true).catch(showError)">{{ t('workspace.moreChats') }}</NButton>
          <p v-if="error" class="workspace-error" role="alert">{{ error }}</p>
        </div>
      </div>
    </template>
    <template v-else>
      <header class="conversation-top">
        <div class="conversation-width chat-title-row">
          <div>
            <h1 ref="title" tabindex="-1" dir="auto">{{ previousChat ? t('workspace.legacyHistory') : current?.Title || t('workspace.newChat') }}</h1>
            <div v-if="current" class="conversation-meta">{{ t(current.Settings.MemoryMode === 'account' ? 'workspace.accountMemory' : 'workspace.isolated') }} · <bdi>{{ current.Settings.ProfileID }}</bdi><template v-if="repoLabel"> · <bdi>{{ repoLabel }}</bdi></template></div>
          </div>
          <div v-if="previousChat" class="legacy-actions">
            <NButton v-if="enabled && messages.length" :loading="importingLegacy" @click="confirmLegacyImport">{{ t('workspace.legacyImport') }}</NButton>
            <router-link class="sidebar-link legacy-continue" :to="{ name:'chat-legacy' }">{{ t('workspace.legacyContinue') }}</router-link>
          </div>
          <NButton v-else-if="!routeID && profile" text :disabled="savingAccess" @click="nameNewChat">{{ t('workspace.nameNewChat') }}</NButton>
          <NDropdown v-else-if="current" :options="chatActions" trigger="click" placement="bottom-end" @select="selectChatAction">
            <button type="button" class="icon-action chat-actions" :aria-label="t('workspace.chatActions')" aria-haspopup="menu"><EllipsisHorizontal aria-hidden="true" /></button>
          </NDropdown>
        </div>
      </header>
      <div class="conversation-history" ref="history">
        <div class="conversation-width conversation-content">
          <template v-if="previousChat">
            <p v-if="error" class="workspace-error" role="alert">{{ error }}</p>
            <p v-if="legacyLoading && !messages.length" role="status">{{ t('workspace.legacyLoading') }}</p>
            <div v-else-if="legacyLoadFailed" class="workspace-error">
              <p role="alert">{{ t('workspace.legacyError') }}</p>
              <NButton size="small" @click="loadLegacy(messages.length > 0)">{{ t('workspace.legacyRetry') }}</NButton>
            </div>
            <p v-else-if="!messages.length">{{ t('workspace.legacyEmpty') }}</p>
          </template>
          <div v-else-if="!routeID && !messages.length" class="conversation-welcome">
            <img :src="logo" alt=""><h2>{{ t('workspace.welcome') }}</h2>
          </div>
          <NButton v-if="older && !legacyLoadFailed" :loading="previousChat ? legacyLoading : loadingOlder" size="small"
            @click="previousChat ? loadLegacy(true) : earlier()">{{ t('workspace.olderMessages') }}</NButton>
          <article v-for="message in messages" :key="message.ID" class="message" :class="message.Role">
            <header v-if="message.Role === 'assistant'"><img :src="logo" alt=""><strong>Iulita</strong> <time :datetime="message.CreatedAt">{{ time(message.CreatedAt) }}</time></header>
            <ChatMarkdown v-if="message.Role === 'assistant'" :text="message.Text" />
            <p v-else dir="auto">{{ message.Text }}</p>
            <footer v-if="message.Role === 'assistant'"><CopyTextButton :text="message.Text" /><NButton v-if="!previousChat" text :disabled="remembered.has(message.ID)" @click="remember(message)">{{ t(remembered.has(message.ID) ? 'workspace.remembered' : 'workspace.remember') }}</NButton><NButton v-if="!previousChat && sourceAvailable && patchFrom(message)" text @click="openPatch(patchFrom(message))">{{ t('workspace.patchOpen') }}</NButton></footer>
            <time v-else :datetime="message.CreatedAt">{{ time(message.CreatedAt) }}</time>
            <ul v-if="message.Role === 'user' && message.TurnID && toolsByTurn.get(message.TurnID)?.length" class="turn-skills">
              <li v-for="item in toolsByTurn.get(message.TurnID)" :key="item.kind+item.id">
                {{ skillName(item.id) }} · {{ t('workspace.skillState.' + item.state) }}
              </li>
            </ul>
          </article>
          <article v-if="activeTurn && live?.text" class="message assistant">
            <header><img :src="logo" alt=""><strong>Iulita</strong></header>
            <div class="partial-text" dir="auto">{{ live.text }}</div>
          </article>
          <form v-if="prompt?.kind === 'choice'" class="turn-prompt" :aria-label="t('workspace.promptTitle')"
            @submit.prevent="promptText.trim() && answerPrompt({ text:promptText.trim() })">
            <p role="status">{{ prompt.question }}</p>
            <div v-if="prompt.choices?.length" class="prompt-choices">
              <NButton v-for="choice in prompt.choices" :key="choice.ID" :disabled="answering"
                @click="answerPrompt({ choice:choice.ID })">{{ choice.Label }}</NButton>
            </div>
            <div v-if="prompt.allow_text" class="prompt-reply">
              <NInput v-model:value="promptText" class="prompt-input" :maxlength="1000" :input-props="{ 'aria-label':t('workspace.promptAnswer') }" :placeholder="t('workspace.promptAnswer')" />
              <NButton attr-type="submit" :disabled="answering || !promptText.trim()">{{ t('chat.send') }}</NButton>
            </div>
          </form>
          <section v-else-if="prompt?.kind === 'confirmation'" class="turn-prompt" :aria-label="t('workspace.consentTitle')">
            <template v-if="prompt.nonce && viewProof">
              <p role="status">{{ prompt.question }}</p>
              <pre dir="auto" tabindex="0">{{ prompt.preview }}</pre>
              <div class="prompt-choices">
                <NButton type="primary" :disabled="answering" @click="decidePrompt('approve')">{{ t('workspace.consentApprove') }}</NButton>
                <NButton :disabled="answering" @click="decidePrompt('deny')">{{ t('workspace.consentReject') }}</NButton>
              </div>
            </template>
            <template v-else>
              <p role="status">{{ t('workspace.consentWaiting') }}</p>
              <NButton v-if="prompt.can_reissue && viewProof" :disabled="answering" @click="decidePrompt('reissue')">{{ t('workspace.consentReissue') }}</NButton>
            </template>
          </section>
          <p v-if="activeTurn && live?.skill" class="turn-state" role="status">{{ skillName(live.skill) }}</p>
          <p v-else-if="activeTurn && !prompt" class="turn-state" role="status">{{ t(activeTurn.CancellationRequested ? 'workspace.stopping' : 'workspace.processing') }}</p>
          <p v-else-if="!activeTurn && lastTurn && lastTurn.State !== 'completed'" class="turn-state" role="status">{{ t(lastTurn.State === 'cancelled' ? 'workspace.stopped' : 'workspace.turnFailed') }}</p>
        </div>
      </div>
      <div v-if="!previousChat && !current?.Archived && (!routeID || current)" class="conversation-width composer-area">
        <button v-if="newMessages" type="button" class="subtle-action" @click="moveDown">{{ t('workspace.jump') }}</button>
        <p v-if="error" class="workspace-error" role="alert">{{ error }}</p>
        <div v-if="skillPanel" class="skills-panel" @keydown.esc.stop="closeSkills">
          <div class="skills-header"><strong>{{ t('workspace.skillPicker') }}</strong><button class="icon-action" type="button" :aria-label="t('workspace.close')" @click="closeSkills"><CloseOutline aria-hidden="true" /></button></div>
          <NInput ref="skillSearch" v-model:value="skillQuery" :placeholder="t('workspace.skillSearch')" :input-props="{ 'aria-label':t('workspace.skillSearch') }" />
          <div class="skills-results">
            <button type="button" v-for="skill in matching" :key="skill.kind+skill.id" :aria-pressed="checked(skill)" class="skill-result" @click="toggleSkill(skill)">
              <span><strong>{{ skillName(skill.id) }}</strong><small>@{{ skill.id }}<template v-if="skill.kind === 'instruction'"> · {{ t('workspace.instruction') }}</template></small></span><span v-if="checked(skill)" aria-hidden="true">✓</span>
            </button>
            <p v-if="!matching.length">{{ t('workspace.noSkills') }}</p>
          </div>
        </div>
        <form class="composer" @submit.prevent="send" @keydown="composeShortcut">
          <div v-if="selected.length" class="skill-chips">
            <button type="button" v-for="skill in selected" :key="skill.kind + skill.id" :class="{ 'skill-unavailable': unavailableSkill?.id === skill.id && unavailableSkill?.kind === skill.kind }" :aria-label="t('workspace.removeSkill',{ name:skill.id })" @click="toggleSkill(skill)">@{{ skill.id }} <span aria-hidden="true">×</span></button>
          </div>
          <NMention ref="editor" v-model:value="draft" type="textarea" :options="options"
            placement="top-start" :bordered="false" :filter="filterMention" @update:show="mentionMenu = $event; if ($event) provisionFromSkillPicker()"
            :placeholder="t('chat.placeholder')" :input-props="{ 'aria-label':t('workspace.message'),dir:'auto',rows:2 }" @select="mention" />
          <div class="composer-toolbar">
            <button type="button" class="subtle-action skill-picker" :aria-label="t('workspace.skillPicker')" :aria-expanded="skillPanel" @click="openSkills"><AtOutline aria-hidden="true" /><span>{{ t('workspace.skillPicker') }}</span></button>
            <button v-if="sourceAvailable" ref="sourceTrigger" type="button" class="subtle-action" :aria-expanded="sourceOpen" @click="sourceOpen ? closeSource() : sourceOpen = true">{{ t('workspace.code') }}</button>
            <button type="button" class="access-switch" role="switch" :aria-checked="fullAccess"
              :aria-busy="savingAccess" :disabled="accessDisabled" @click="toggleFullAccess">
              <span class="access-track" aria-hidden="true"></span>{{ t('workspace.fullAccess') }}
            </button>
            <template v-if="!routeID && !state.creation">
              <select v-model="memory" :aria-label="t('workspace.memory')">
                <option value="isolated">{{ t('workspace.isolated') }}</option><option value="account">{{ t('workspace.accountMemory') }}</option>
              </select>
              <NSelect v-if="profiles.length > 1" v-model:value="profile" :options="profiles" size="small" :aria-label="t('nav.models')" class="model-choice" />
            </template>
            <button v-if="activeTurn" type="button" class="subtle-action stop-turn" :disabled="activeTurn.CancellationRequested" @click="stop">{{ t('workspace.stop') }}</button>
            <button v-else type="submit" class="send-icon" :aria-label="t('chat.send')" :disabled="sending || savingAccess || !(draft.trim() || state.pending) || !profile && !current">
              <ArrowUpOutline aria-hidden="true" />
            </button>
          </div>
        </form>
        <p v-if="!current && !profiles.length" class="workspace-error">{{ t('workspace.errors.model_unavailable') }}</p>
      </div>
      <p v-else-if="!previousChat && error" class="workspace-error conversation-width" role="alert">{{ error }}</p>
    </template>
  </section>
  <NModal :show="privatePanel" preset="card" class="private-output-dialog" :title="t('workspace.privateOutput')" @update:show="clearPrivatePanel">
    <p>{{ t('workspace.privateNotice') }}</p>
    <p v-if="privateError" role="alert">{{ privateError }}</p>
    <p v-if="privateLoading" role="status">{{ t('workspace.privateLoading') }}</p>
    <p v-else-if="!privateItems.length && !privateError">{{ t('workspace.privateEmpty') }}</p>
    <ul v-if="privateItems.length" class="private-output-list">
      <li v-for="item in privateItems" :key="item.id">
        <div class="private-item">
          <time :datetime="item.finished_at">{{ new Date(item.finished_at).toLocaleString(locale) }}</time>
          <bdi>{{ item.id.slice(0, 8) }}</bdi>
        </div>
        <NButton :loading="privatePending === item.id" :disabled="!!privatePending || privateShown.includes(item.id)"
          @click="requestPrivateOutput(item.id)">{{ t(privateShown.includes(item.id) ? 'workspace.privateShown' : 'workspace.privateShow') }}</NButton>
      </li>
    </ul>
    <section v-if="privateOutput" class="private-result" aria-live="polite">
      <p v-if="privateOutput.truncated">{{ t('workspace.privateTruncated') }}</p>
      <template v-if="privateOutput.stdout"><h3>stdout</h3><pre tabindex="0">{{ privateOutput.stdout }}</pre></template>
      <template v-if="privateOutput.stderr"><h3>stderr</h3><pre tabindex="0">{{ privateOutput.stderr }}</pre></template>
    </section>
  </NModal>
  <CodingSource v-if="sourceOpen && sourceAvailable" class="source-sidebar" :key="routeID + initialPatch" :initial-patch="initialPatch" :conversation="routeID" :repositories="repositories" :view-proof="viewProof" :owner="owner" @selected="selectedRepo = $event" @close="closeSource" @attach="attachSource" />
  </div>
</template>

<style scoped>
:global(.private-output-dialog) { width:min(580px, calc(100vw - 24px)); }
.private-item { display:grid; gap:2px; min-width:0; }
.private-item bdi { color:var(--n-text-color,var(--ws-secondary)); font:12px ui-monospace, monospace; }
.private-output-list { padding:0; max-height: min(230px, 30dvh); overflow:auto; list-style:none; }
.private-output-list li { display:flex; align-items:center; justify-content:space-between; gap:12px; padding:6px 0; }
.private-output-list button { min-height:44px; }
.private-result pre { max-height:24dvh; overflow:auto; white-space:pre-wrap; overflow-wrap:anywhere; direction:ltr; padding:10px; border:1px solid currentColor; border-radius:8px; }
/* Keep the chat row within the viewport when the history has a large intrinsic height. */
.chat-layout { display:grid; height:100%; grid-template-columns:minmax(0,1fr); grid-template-rows:minmax(0,1fr); min-width:0; min-height:0; }
.chat-layout.has-source { grid-template-columns:minmax(0,1fr) minmax(260px,310px); }
.source-sidebar { border-inline-start:1px solid var(--ws-divider); }
@media (max-width:980px) {
  .chat-layout.has-source { grid-template-columns:minmax(0,1fr); }
  .has-source .conversation-workspace { display:none; }
  .source-sidebar { border:0; }
}

.conversation-workspace { display:grid; grid-template-rows:auto minmax(0,1fr) auto; min-width:0; min-height:0; }
.conversation-width { width:100%; max-width:824px; box-sizing:border-box; margin-inline:auto; padding-inline:clamp(16px,4vw,48px); }
.conversation-top { border-block-end:1px solid var(--ws-divider); padding-block:24px 18px; }
.chat-title-row { display:flex; justify-content:space-between; gap:12px; align-items:start; }
.conversation-top h1 { margin:0; font-size:clamp(24px,3vw,36px); letter-spacing:-.034em; overflow-wrap:anywhere; }
.conversation-meta { color:var(--ws-secondary); margin-top:4px; font-size:13px; overflow-wrap:anywhere; }
.chat-actions { flex:none; border-radius:8px; }
.chat-actions:hover { background:var(--ws-panel); }
.legacy-actions { flex-shrink: 0; max-width: 48%; display: grid; gap: 5px; }
.legacy-actions :deep(button) { height: auto; min-height: 36px; }
.legacy-actions :deep(.n-button__content) { white-space: normal; }
.legacy-continue { color: var(--ws-accent-text); font-size: 13px; }
.chat-title-row > div { min-width:0; }
.conversation-history { min-height:0; overflow:auto; overscroll-behavior:contain; }
.conversation-content { padding-block:18px; }
.conversation-empty,.conversation-welcome { text-align:center; padding:24px 20px; align-self:center; justify-self:center; grid-row:1 / -1; }
.conversation-welcome { grid-row:auto; margin:clamp(8px,11vh,120px) auto 0; }
.conversation-empty img,.conversation-welcome img { width:52px; height:52px; }
.conversation-empty a { color:var(--ws-accent-text); }
.message { margin-block:12px 24px; overflow-wrap:anywhere; font-size:16px; line-height:1.55; }
.message.user { width:fit-content; max-width:88%; margin-inline-start:auto; padding:10px 15px; border-radius:14px; background:var(--ws-message); }
.message.user p { margin:0; white-space:pre-wrap; }
.message header { display:flex; gap:7px; align-items:center; margin-bottom:8px; }
.message header img { width:26px; height:26px; }
.message time { color:var(--ws-secondary); font-size:12px; }
.message.user time { display:block; text-align:end; }
.message footer { margin-block-start:10px; display:flex; align-items:center; gap:10px; flex-wrap:wrap; }
.message footer button { min-height:44px; }
.turn-prompt { margin-block: 14px; padding: 14px; border: 1px solid var(--ws-divider); border-radius: 12px; background: var(--ws-panel); }
.turn-prompt > pre { max-height: 28dvh; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; }
.turn-prompt > p { margin: 0 0 10px; white-space: pre-wrap; overflow-wrap: anywhere; }
.prompt-choices,.prompt-reply { display: flex; flex-wrap: wrap; gap: 8px; }
.prompt-choices :deep(button) { height: auto; min-height: 44px; max-width: 100%; }
.prompt-choices :deep(.n-button__content) { white-space: normal; overflow-wrap: anywhere; }
.prompt-reply { margin-top: 8px; }
.prompt-reply .prompt-input { flex: 1 1 150px; }
.prompt-reply :deep(button) { min-height: 44px; }
.skill-chips .skill-unavailable { border-color: var(--ws-error-text); color: var(--ws-error-text); }
.composer :deep(textarea) { field-sizing: content; min-block-size: 36px; max-block-size: min(10em, 32dvh); }
.turn-skills { margin: 8px 0 0; padding: 0; list-style: none; font-size: 13px; color: var(--ws-secondary); }
.turn-state { color:var(--ws-secondary); }
.partial-text { white-space: pre-wrap; }
.composer-area { padding-block:8px max(16px,env(safe-area-inset-bottom)); background:var(--ws-bg); position:relative; }
.composer,.skills-panel { border:1px solid var(--ws-control); border-radius:13px; background:var(--ws-bg); }
.composer { padding:8px; }
.composer :deep(textarea) { font-size:16px; line-height:1.5; }
.composer-toolbar,.skills-header { display:flex; gap:8px; align-items:center; flex-wrap:wrap; }
.composer-toolbar select { border:1px solid var(--ws-control); border-radius:7px; background:var(--ws-bg); color:var(--ws-ink); padding:5px; font:inherit; }
.model-choice { max-width:156px; }
.subtle-action { color:var(--ws-accent-text); background:transparent; min-height:44px; padding:0 6px; border:0; font:inherit; cursor:pointer; display:inline-flex; gap:6px; align-items:center; }
.subtle-action svg { width:17px; height:17px; }
.access-switch { display:inline-flex; align-items:center; gap:7px; min-height:44px; padding:0 6px; border:0; border-radius:8px; background:transparent; color:var(--ws-secondary); cursor:pointer; font:inherit; }
.access-switch:hover { background:var(--ws-panel); }
@media (max-width:400px) {
  .composer-toolbar { gap:4px; font-size:13px; }
  .skill-picker { min-width:44px; justify-content:center; }
  .skill-picker span { display:none; }
}
.access-switch:disabled { opacity:.65; cursor:default; }
.access-switch[aria-checked="true"] { background:var(--ws-diff-remove); color:var(--ws-error-text); font-weight:600; }
.access-track { display:flex; flex:none; width:30px; border-radius:10px; padding:3px; background:currentColor; box-sizing:border-box; }
.access-track::before { content:''; width:12px; height:12px; border-radius:50%; background:var(--ws-bg); }
.access-switch[aria-checked="true"] .access-track { justify-content:flex-end; }
.send-icon,.stop-turn { margin-inline-start:auto; }
.send-icon { padding:0; width:44px; height:44px; border:0; border-radius:9px; background:var(--ws-primary); color:var(--ws-on-primary); cursor:pointer; display:grid; place-items:center; }
.send-icon svg { width:20px; height:20px; }
.send-icon:disabled { opacity:.5; cursor:default; }
.skill-chips { display:flex; gap:5px; flex-wrap:wrap; }
.skill-chips button { min-height:30px; border:0; background:var(--ws-selected); color:var(--ws-accent-text); border-radius:6px; cursor:pointer; padding:4px 8px; }
.skills-panel { box-shadow:0 5px 16px #21153518; padding:8px 10px; margin-block-end:8px; }
.skills-header { justify-content:space-between; }
.skills-results { max-height:min(28dvh,200px); overflow:auto; }
.skill-result { min-height:46px; color:inherit; background:none; border:0; width:100%; display:flex; justify-content:space-between; align-items:center; text-align:start; cursor:pointer; }
.skill-result strong,.skill-result small { display:block; overflow-wrap:anywhere; }
.skill-result small { color:var(--ws-secondary); }
.skill-result:hover, .skill-result[aria-pressed="true"] { background:var(--ws-panel); }
.workspace-error { color:var(--ws-error-text); margin-block:4px; }
.chat-search { display:flex; align-items:center; gap:5px; padding:6px; color:var(--ws-secondary); }
.chat-search svg { width:17px; height:17px; flex:none; }
.chat-search input { width:100%; min-width:0; min-height:34px; background:var(--ws-bg); color:var(--ws-ink); padding:4px 6px; font:inherit; border:1px solid var(--ws-control); border-radius:6px; }
@media (max-width:760px) {
  .conversation-top { padding-block:10px; }
  .chat-title-row { gap:8px; }
  .chat-title-row h1 { font-size:24px; }
  .skill-chips button,.composer-toolbar select { min-height:44px; }
  .skills-results { max-height: min(17dvh,138px); }
  .skills-header .icon-action { min-height:44px; }
}
</style>
