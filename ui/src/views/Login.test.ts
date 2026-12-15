import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory } from 'vue-router'
import Login from './Login.vue'

// Mock api module
vi.mock('../api', () => ({
  api: {
    login: vi.fn(),
    changePassword: vi.fn(),
    getSystem: vi.fn(),
  },
  setTokens: vi.fn(),
  clearTokens: vi.fn(),
  isAdmin: vi.fn(),
}))

vi.mock('../workspaceApi', async (importOriginal) => ({
  ...await importOriginal<typeof import('../workspaceApi')>(),
  workspaceLogin: vi.fn(),
}))

import { api, setTokens, clearTokens, isAdmin } from '../api'
import { workspaceLogin } from '../workspaceApi'

function createTestRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/login', name: 'login', component: { template: '<div />' } },
      { path: '/', redirect: '/chat' },
      { path: '/chat', name: 'chat', component: { template: '<div />' } },
      { path: '/chat/:id', name: 'conversation', component: { template: '<div />' } },
      { path: '/mcp', name: 'mcp', component: { template: '<div />' } },
      { path: '/setup', name: 'setup', component: { template: '<div />' }, meta: { admin: true } },
    ],
  })
}

async function mountLogin(path = '/login') {
  const router = createTestRouter()
  await router.push(path)

  const wrapper = mount(Login, {
    global: {
      plugins: [router],
    },
  })
  return { wrapper, router }
}

describe('Login.vue', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(isAdmin).mockReturnValue(false)
    // Default: system is normal (not setup mode)
    vi.mocked(api.getSystem).mockResolvedValue({
      app: 'iulita',
      version: '1.0.0',
      uptime: '1h',
      uptime_sec: 3600,
      go_version: 'go1.22',
      started_at: new Date().toISOString(),
      setup_mode: false,
      wizard_completed: true,
    })
  })

  it('renders login form', async () => {
    const { wrapper } = await mountLogin()
    expect(wrapper.text()).toContain('Iulita')
    expect(wrapper.text()).toContain('Sign In')
  })

  it('shows error when submitting empty form', async () => {
    const { wrapper } = await mountLogin()

    // Click Sign In button
    const buttons = wrapper.findAll('button')
    const signInBtn = buttons.find(b => b.text().includes('Sign In'))
    await signInBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('Username and password required')
    expect(api.login).not.toHaveBeenCalled()
  })

  it('calls login API and redirects to the default route on success', async () => {
    vi.mocked(api.login).mockResolvedValue({
      access_token: 'at',
      refresh_token: 'rt',
      must_change_password: false,
    })

    const { wrapper, router } = await mountLogin()
    const pushSpy = vi.spyOn(router, 'push')

    // Set form values via vm
    const vm = wrapper.vm as any
    vm.username = 'admin'
    vm.password = 'pass123'

    // Trigger login
    const buttons = wrapper.findAll('button')
    const signInBtn = buttons.find(b => b.text().includes('Sign In'))
    await signInBtn!.trigger('click')
    await flushPromises()

    expect(api.login).toHaveBeenCalledWith('admin', 'pass123')
    expect(setTokens).toHaveBeenCalledWith('at', 'rt')
    expect(pushSpy).toHaveBeenCalledWith('/')
  })

  it('shows must_change_password form when required', async () => {
    vi.mocked(api.login).mockResolvedValue({
      access_token: 'at',
      refresh_token: 'rt',
      must_change_password: true,
    })

    const { wrapper } = await mountLogin()
    const vm = wrapper.vm as any
    vm.username = 'admin'
    vm.password = 'admin'

    const buttons = wrapper.findAll('button')
    const signInBtn = buttons.find(b => b.text().includes('Sign In'))
    await signInBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('You must change your password')
    expect(wrapper.text()).toContain('Change Password')
  })

  it('shows error on invalid credentials', async () => {
    vi.mocked(api.login).mockRejectedValue(new Error('API error 401: unauthorized'))

    const { wrapper } = await mountLogin()
    const vm = wrapper.vm as any
    vm.username = 'admin'
    vm.password = 'wrong'

    const buttons = wrapper.findAll('button')
    const signInBtn = buttons.find(b => b.text().includes('Sign In'))
    await signInBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('Invalid credentials')
    expect(clearTokens).toHaveBeenCalled()
  })

  it.each([
    ['/login', '/chat'],
    ['/login?next=/setup', '/chat'],
    ['/login?next=/chat/42', '/chat/42'],
    ['/login?next=%2Fmcp%3Fauthorize%3D78aa0bf3-8de6-4a14-9de6-f37091ac370f', '/mcp?authorize=78aa0bf3-8de6-4a14-9de6-f37091ac370f'],
    ['/login?next=%2Fmcp%3Fauthorized%3D78aa0bf3-8de6-4a14-9de6-f37091ac370f', '/mcp?authorized=78aa0bf3-8de6-4a14-9de6-f37091ac370f'],
  ])('routes a workspace user from %s to %s on a configured server with an incomplete wizard', async (path, target) => {
    const system = await api.getSystem()
    vi.mocked(api.getSystem).mockResolvedValue({ ...system, workspace_enabled: true, wizard_completed: false })
    vi.mocked(workspaceLogin).mockResolvedValue({
      access_token: 'at',
      refresh_token: 'rt',
      must_change_password: false,
    })

    const { wrapper, router } = await mountLogin(path)
    await wrapper.get('input[type="text"]').setValue('alice')
    await wrapper.get('input[type="password"]').setValue('pass123')
    await wrapper.get('button').trigger('click')
    await flushPromises()

    expect(workspaceLogin).toHaveBeenCalledWith('alice', 'pass123')
    expect(setTokens).toHaveBeenCalledWith('at', 'rt')
    expect(router.currentRoute.value.fullPath).toBe(target)
  })

  it('redirects administrators to /setup when in setup mode', async () => {
    vi.mocked(isAdmin).mockReturnValue(true)
    vi.mocked(api.login).mockResolvedValue({
      access_token: 'at',
      refresh_token: 'rt',
      must_change_password: false,
    })
    vi.mocked(api.getSystem).mockResolvedValue({
      app: 'iulita',
      version: '1.0.0',
      uptime: '1m',
      uptime_sec: 60,
      go_version: 'go1.22',
      started_at: new Date().toISOString(),
      setup_mode: true,
      wizard_completed: false,
    })

    const { wrapper, router } = await mountLogin()
    const pushSpy = vi.spyOn(router, 'push')
    const vm = wrapper.vm as any
    vm.username = 'admin'
    vm.password = 'pass'

    const buttons = wrapper.findAll('button')
    const signInBtn = buttons.find(b => b.text().includes('Sign In'))
    await signInBtn!.trigger('click')
    await flushPromises()

    expect(pushSpy).toHaveBeenCalledWith('/setup')
  })

  it('password change validation - too short', async () => {
    vi.mocked(api.login).mockResolvedValue({
      access_token: 'at',
      refresh_token: 'rt',
      must_change_password: true,
    })

    const { wrapper } = await mountLogin()
    const vm = wrapper.vm as any
    vm.username = 'admin'
    vm.password = 'admin'

    // Trigger login to show password change
    const buttons = wrapper.findAll('button')
    const signInBtn = buttons.find(b => b.text().includes('Sign In'))
    await signInBtn!.trigger('click')
    await flushPromises()

    // Try short password
    vm.newPassword = '12345'
    vm.confirmPassword = '12345'

    await wrapper.vm.$nextTick()
    const allButtons = wrapper.findAll('button')
    const changeBtn = allButtons.find(b => b.text().includes('Change Password'))
    await changeBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('Password must be at least 6 characters')
    expect(api.changePassword).not.toHaveBeenCalled()
  })

  it('password change validation - mismatch', async () => {
    vi.mocked(api.login).mockResolvedValue({
      access_token: 'at',
      refresh_token: 'rt',
      must_change_password: true,
    })

    const { wrapper } = await mountLogin()
    const vm = wrapper.vm as any
    vm.username = 'admin'
    vm.password = 'admin'

    const buttons = wrapper.findAll('button')
    const signInBtn = buttons.find(b => b.text().includes('Sign In'))
    await signInBtn!.trigger('click')
    await flushPromises()

    vm.newPassword = 'newpass123'
    vm.confirmPassword = 'different'

    await wrapper.vm.$nextTick()
    const allButtons = wrapper.findAll('button')
    const changeBtn = allButtons.find(b => b.text().includes('Change Password'))
    await changeBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('Passwords do not match')
  })
})
