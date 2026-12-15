import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { NMention } from 'naive-ui'
import { workspaceAPI, type Conversation } from '../workspaceApi'
import WorkspaceChat from './WorkspaceChat.vue'

const warning = vi.hoisted(() => vi.fn())
vi.mock('naive-ui', async importOriginal => ({
  ...await importOriginal<typeof import('naive-ui')>(), useDialog: () => ({ warning }),
}))
vi.mock('../api', () => ({
  currentUser: () => ({ user_id: 'owner' }),
  ensureFreshAccessToken: async () => 'fixture',
  api: { getSystem: async () => ({ workspace_enabled: true }) },
}))
vi.mock('../workspaceStream', () => ({ watchWorkspace: () => ({ bind: vi.fn(), close: vi.fn() }) }))

const patch = vi.fn()
const chat = (ID: string, extra?: Partial<Conversation>): Conversation => ({
  ID, Title: ID, Generation: 1, Version: 2, Archived: false, UpdatedAt: '',
  Settings: { ProfileID: 'test-model', MemoryMode: 'isolated' }, ...extra,
})
const view = (conversation: Conversation) => ({
  conversation, live: { text: '', skill: '' }, messages: [], turns: [],
})
const toggle = 'button[role="switch"]'

async function open(path = '/chat/one') {
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { name: 'chat-new', path: '/chat/new', component: WorkspaceChat },
    { name: 'chat-history', path: '/chat/history', component: WorkspaceChat },
    { name: 'conversation', path: '/chat/:conversationId', component: WorkspaceChat },
  ] })
  await router.push(path)
  const wrapper = mount(WorkspaceChat, { global: { plugins: [router] } })
  await flushPromises()
  return { wrapper, router }
}

enableAutoUnmount(afterEach)
beforeEach(() => {
  sessionStorage.clear()
  localStorage.clear()
  warning.mockClear()
  vi.stubGlobal('fetch', patch.mockReset())
  vi.spyOn(workspaceAPI, 'list').mockResolvedValue({ conversations: [], next: '' })
  vi.spyOn(workspaceAPI, 'read').mockImplementation(async id => view(chat(id)))
  vi.spyOn(workspaceAPI, 'create').mockResolvedValue(chat('draft'))
  vi.spyOn(workspaceAPI, 'capabilities').mockResolvedValue({
    profiles: [{ ID:'test-model' }], default_profile: 'test-model', repositories: [],
    skills: [{ kind:'tool', id:'remote_exec', description:'', requires_full_access:true }],
  })
})
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals() })

describe('per-chat full access', () => {
  it('only enables after confirmation, then turns off directly and removes restricted tools', async () => {
    const { wrapper } = await open()
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('false')
    await wrapper.get('button[aria-expanded]').trigger('click')
    expect(wrapper.find('.skill-result').exists()).toBe(false)
    await wrapper.get(toggle).trigger('click')
    expect(patch).not.toHaveBeenCalled()
    const dialog = warning.mock.calls[0]![0]
    expect(dialog.content).toMatch(/SSH.*MCP.*delete/)
    patch.mockResolvedValueOnce(Response.json(chat('one', { Version:3, full_access:true })))
    await dialog.onPositiveClick()
    await flushPromises()
    expect(patch).toHaveBeenCalledWith('/api/workspace/v1/conversations/one', expect.objectContaining({
      method:'PATCH', body:JSON.stringify({ version:2, full_access:true }),
      headers:expect.objectContaining({ 'Idempotency-Key':expect.stringMatching(/^[0-9a-f-]{36}$/) }),
    }))
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('true')
    await wrapper.get('.skill-result').trigger('click')
    expect(wrapper.get('.skill-chips').text()).toContain('remote_exec')
    patch.mockResolvedValueOnce(Response.json(chat('one', { Version:4, full_access:false })))
    await wrapper.get(toggle).trigger('click')
    await flushPromises()
    expect(warning).toHaveBeenCalledTimes(1)
    expect(patch.mock.calls[1]![1].body).toBe(JSON.stringify({ version:3, full_access:false }))
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('false')
    expect(wrapper.find('.skill-chips').exists()).toBe(false)
  })

  it('binds a new draft to its own route with its text and chosen profile before enabling', async () => {
    const { wrapper, router } = await open('/chat/new')
    wrapper.getComponent(NMention).vm.$emit('update:value', 'Inspect logs')
    await flushPromises()
    await wrapper.get(toggle).trigger('click')
    expect(workspaceAPI.create).not.toHaveBeenCalled()
    patch.mockResolvedValueOnce(Response.json(chat('draft', { Version:3, full_access:true })))
    await warning.mock.calls[0]![0].onPositiveClick()
    await flushPromises()
    expect(workspaceAPI.create).toHaveBeenCalledWith('Inspect logs', 'isolated', 'test-model', expect.any(String))
    expect(patch.mock.calls[0]![0]).toBe('/api/workspace/v1/conversations/draft')
    expect(router.currentRoute.value.path).toBe('/chat/draft')
    expect(wrapper.get('textarea').element.value).toBe('Inspect logs')
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('true')
    await router.push('/chat/new')
    await flushPromises()
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('false')
    expect(wrapper.get('textarea').element.value).toBe('')
  })

  it('ignores a stale confirmation and an in-flight reply when changing chats', async () => {
    const { wrapper, router } = await open()
    await wrapper.get(toggle).trigger('click')
    await router.push('/chat/two')
    await flushPromises()
    await warning.mock.calls[0]![0].onPositiveClick()
    expect(patch).not.toHaveBeenCalled()

    let resolve!: (response: Response) => void
    patch.mockReturnValueOnce(new Promise<Response>(done => { resolve = done }))
    await wrapper.get(toggle).trigger('click')
    const saving = warning.mock.calls[1]![0].onPositiveClick()
    await flushPromises()
    expect(wrapper.get(toggle).attributes('disabled')).toBeDefined()
    await router.push('/chat/three')
    resolve(Response.json(chat('two', { Version:3, full_access:true })))
    await saving
    await flushPromises()
    expect(wrapper.get('h1').text()).toBe('three')
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('false')
  })

  it('re-reads after an uncertain write instead of claiming the requested setting was saved', async () => {
    const { wrapper } = await open()
    patch.mockRejectedValueOnce(new Error('timeout'))
    await wrapper.get(toggle).trigger('click')
    await warning.mock.calls[0]![0].onPositiveClick()
    await flushPromises()
    expect(workspaceAPI.read).toHaveBeenCalledTimes(2)
    expect(wrapper.get(toggle).attributes('aria-checked')).toBe('false')
    expect(wrapper.find('[role="alert"]').exists()).toBe(true)
  })

  it('does not expose access controls for archived conversations', async () => {
    vi.mocked(workspaceAPI.read).mockResolvedValueOnce(view(chat('one', { Archived:true })))
    const { wrapper } = await open()
    expect(wrapper.find(toggle).exists()).toBe(false)
  })
})
