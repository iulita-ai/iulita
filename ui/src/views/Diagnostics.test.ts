import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { NCheckbox, NInput, NSelect } from 'naive-ui'
import Diagnostics from './Diagnostics.vue'

const mocks = vi.hoisted(() => ({
  getDiagnostics: vi.fn(), getDiagnosticCapabilities: vi.fn(), proposeDiagnosticPlan: vi.fn(),
  getDiagnosticPlan: vi.fn(), executeDiagnosticPlan: vi.fn(), cancelDiagnosticPlan: vi.fn(),
  previewDiagnosticExport: vi.fn(), exportDiagnostics: vi.fn(),
}))
vi.mock('../api', () => ({ api: mocks }))
const record = (code: string) => ({ attempt_id: 'attempt-1', family: 'ssh', action: 'invoke', observed_at: '2026-12-03T10:00:00Z', result: { outcome: 'failed', dispatch_state: 'not_dispatched', effect_state: 'none', verification: 'unverified', cause: { code, hop: 2 } } })
const capabilities = () => ({ runtime: { active: true, recovery: true, target: {}, checks: [{ id: 'native_check', supported: true, external: true, repair: false, max_dispatches: 1, cost_known: true, additional_cost_micros: 0 }] }, tools: [] })
const plan = () => ({ id: 'plan-1', hash: 'reviewed-plan-hash', revision: 3, state: 'awaiting_authorization', expires_at: new Date(Date.now() + 60_000).toISOString(), additional_budget_micros: 0, reserved_cost_micros: 0, dispatches: 0, steps: [{ id: 'step-1', definition_id: 'native_check', repair: false, external: true, max_dispatches: 1, cost_known: true, state: 'not_started', dispatches: 0, reserved_cost_micros: 0 }] })
const preview = () => ({ expected_hash: 'export-hash', scope_generation: 7, records: 1, bytes: 100, preview: { originals_included: false, executable: false, observation_quality: 'partial' } })

beforeEach(() => {
  vi.clearAllMocks()
  mocks.getDiagnostics.mockResolvedValue({ items: [] })
  mocks.getDiagnosticCapabilities.mockResolvedValue(capabilities())
  mocks.proposeDiagnosticPlan.mockResolvedValue(plan())
  mocks.getDiagnosticPlan.mockResolvedValue(plan())
  mocks.executeDiagnosticPlan.mockResolvedValue({ ...plan(), state: 'completed', run_id: 'run-1' })
  mocks.cancelDiagnosticPlan.mockResolvedValue({ ...plan(), state: 'cancelled' })
  mocks.previewDiagnosticExport.mockResolvedValue(preview())
  mocks.exportDiagnostics.mockResolvedValue({ version: 1, originals_included: false })
})

async function consent(wrapper: ReturnType<typeof mount>) {
  wrapper.findComponent(NCheckbox).vm.$emit('update:checked', true)
  await flushPromises()
}

describe('Private diagnostics', () => {
  it('escapes evidence and reads capabilities without creating a plan or running checks', async () => {
    mocks.getDiagnostics.mockResolvedValue({ items: [record('<img src=x onerror=alert(1)>')] })
    const wrapper = mount(Diagnostics); await flushPromises()
    expect(mocks.getDiagnostics).toHaveBeenCalledExactlyOnceWith('', '', 'personal', '')
    expect(mocks.getDiagnosticCapabilities).toHaveBeenCalledExactlyOnceWith({ conversation_id: '', domain: 'personal' }, {})
    expect(mocks.proposeDiagnosticPlan).not.toHaveBeenCalled()
    expect(mocks.executeDiagnosticPlan).not.toHaveBeenCalled()
    expect(mocks.previewDiagnosticExport).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('not_dispatched')
    expect(wrapper.text()).toContain('unverified')
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.text()).toContain('No new network or paid checks')
    wrapper.unmount()
  })

  it('explains unavailable encryption while passive diagnosis remains enabled', async () => {
    const current = capabilities()
    mocks.getDiagnosticCapabilities.mockResolvedValue({ ...current, unavailable_reason: 'encryption_unavailable', runtime: { ...current.runtime, active: false, recovery: false } })
    const wrapper = mount(Diagnostics); await flushPromises()
    expect(wrapper.get('[data-testid="availability-notice"]').text()).toContain('Observation and explanations work')
    expect(wrapper.get('[data-testid="propose-inspect"]').attributes('disabled')).toBeDefined()
    expect(mocks.proposeDiagnosticPlan).not.toHaveBeenCalled()
    expect(mocks.executeDiagnosticPlan).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('clears evidence immediately and ignores a response for the previous conversation', async () => {
    let finish!: (value: unknown) => void
    mocks.getDiagnostics.mockReturnValue(new Promise(resolve => { finish = resolve }))
    const wrapper = mount(Diagnostics)
    wrapper.findComponent(NInput).vm.$emit('update:value', 'different-private-topic')
    await flushPromises()
    finish({ items: [record('STALE-PRIVATE-RESULT')] }); await flushPromises()
    expect(wrapper.text()).not.toContain('STALE-PRIVATE-RESULT')
    expect(mocks.getDiagnostics).toHaveBeenCalledTimes(1)
    expect(mocks.getDiagnosticCapabilities).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('requires explicit exact-plan consent and reconciles a timeout with GET using one stable execution key', async () => {
    mocks.executeDiagnosticPlan.mockRejectedValue(new Error('timeout'))
    const wrapper = mount(Diagnostics); await flushPromises()
    await wrapper.get('[data-testid="propose-verify"]').trigger('click'); await flushPromises()
    expect(mocks.proposeDiagnosticPlan).toHaveBeenCalledExactlyOnceWith({ conversation_id: '', domain: 'personal' }, {}, 'verify', expect.stringMatching(/^[0-9a-f-]{36}$/))
    expect(wrapper.get('[data-testid="execute-plan"]').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('Request limit: 1')
    expect(mocks.executeDiagnosticPlan).not.toHaveBeenCalled()
    await consent(wrapper)
    await wrapper.get('[data-testid="execute-plan"]').trigger('click'); await flushPromises()
    expect(mocks.executeDiagnosticPlan).toHaveBeenCalledTimes(1)
    const [scope, expected, key] = mocks.executeDiagnosticPlan.mock.calls[0]
    expect(scope).toEqual({ conversation_id: '', domain: 'personal' })
    expect(expected).toMatchObject({ id: 'plan-1', hash: 'reviewed-plan-hash', revision: 3 })
    expect(key).toMatch(/^[0-9a-f-]{36}$/)
    expect(mocks.getDiagnosticPlan).toHaveBeenCalledExactlyOnceWith(scope, 'plan-1')
    expect(wrapper.text()).toContain('execution is never automatically repeated')
    expect(wrapper.get('[data-testid="execute-plan"]').attributes('disabled')).toBeDefined()
    await consent(wrapper)
    await wrapper.get('[data-testid="execute-plan"]').trigger('click'); await flushPromises()
    expect(mocks.executeDiagnosticPlan.mock.calls[1][2]).toBe(key)
    wrapper.unmount()
  })

  it('cancels an in-flight execution and ignores its later response', async () => {
    let finish!: (value: unknown) => void
    mocks.executeDiagnosticPlan.mockReturnValue(new Promise(resolve => { finish = resolve }))
    const wrapper = mount(Diagnostics); await flushPromises()
    await wrapper.get('[data-testid="propose-inspect"]').trigger('click'); await flushPromises()
    await consent(wrapper)
    await wrapper.get('[data-testid="execute-plan"]').trigger('click'); await flushPromises()
    expect(wrapper.get('[data-testid="cancel-plan"]').attributes('disabled')).toBeUndefined()
    await wrapper.get('[data-testid="cancel-plan"]').trigger('click'); await flushPromises()
    expect(mocks.cancelDiagnosticPlan).toHaveBeenCalledExactlyOnceWith({ conversation_id: '', domain: 'personal' }, 'plan-1')
    finish({ ...plan(), state: 'completed', hash: 'STALE-EXECUTION' }); await flushPromises()
    expect(wrapper.get('[data-testid="plan"]').text()).toContain('cancelled')
    expect(wrapper.text()).not.toContain('STALE-EXECUTION')
    wrapper.unmount()
  })

  it('discards late plans and export previews after scope changes', async () => {
    let finishPlan!: (value: unknown) => void
    mocks.proposeDiagnosticPlan.mockReturnValue(new Promise(resolve => { finishPlan = resolve }))
    const wrapper = mount(Diagnostics); await flushPromises()
    await wrapper.get('[data-testid="propose-inspect"]').trigger('click')
    wrapper.findComponent(NInput).vm.$emit('update:value', 'next-private-topic'); await flushPromises()
    finishPlan({ ...plan(), hash: 'STALE-PRIVATE-PLAN' }); await flushPromises()
    expect(wrapper.find('[data-testid="plan"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('STALE-PRIVATE-PLAN')
    expect(mocks.executeDiagnosticPlan).not.toHaveBeenCalled()
    wrapper.unmount()

    mocks.getDiagnostics.mockResolvedValue({ items: [record('timeout')] })
    let finishExport!: (value: unknown) => void
    mocks.previewDiagnosticExport.mockReturnValue(new Promise(resolve => { finishExport = resolve }))
    const next = mount(Diagnostics); await flushPromises()
    await next.get('[data-testid="preview-export"]').trigger('click')
    next.findComponent(NInput).vm.$emit('update:value', 'another-private-topic'); await flushPromises()
    finishExport(preview()); await flushPromises()
    expect(next.find('[data-testid="download-export"]').exists()).toBe(false)
    expect(mocks.exportDiagnostics).not.toHaveBeenCalled()
    next.unmount()
  })

  it('downloads only the explicitly reviewed export hash and generation and clears stale exports', async () => {
    mocks.getDiagnostics.mockResolvedValue({ items: [record('timeout')] })
    mocks.exportDiagnostics.mockRejectedValue(new Error('changed export'))
    const wrapper = mount(Diagnostics); await flushPromises()
    await wrapper.get('[data-testid="preview-export"]').trigger('click'); await flushPromises()
    expect(mocks.exportDiagnostics).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="download-export"]').trigger('click'); await flushPromises()
    expect(mocks.exportDiagnostics).toHaveBeenCalledExactlyOnceWith({ conversation_id: '', domain: 'personal' }, { limit: 20 }, expect.objectContaining({ expected_hash: 'export-hash', scope_generation: 7 }))
    expect(wrapper.find('[data-testid="download-export"]').exists()).toBe(false)
    expect(mocks.exportDiagnostics).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('binds Secretary reads to the selected account resource and never reuses a previous plan', async () => {
    const wrapper = mount(Diagnostics); await flushPromises()
    await wrapper.get('[data-testid="propose-inspect"]').trigger('click'); await flushPromises()
    wrapper.findComponent(NSelect).vm.$emit('update:value', 'secretary'); await flushPromises()
    expect(wrapper.find('[data-testid="plan"]').exists()).toBe(false)
    wrapper.findAllComponents(NInput)[1].vm.$emit('update:value', 'owned-account'); await flushPromises()
    await wrapper.get('[data-testid="refresh-records"]').trigger('click'); await flushPromises()
    expect(mocks.getDiagnostics).toHaveBeenLastCalledWith('', '', 'secretary', 'owned-account')
    expect(mocks.getDiagnosticCapabilities).toHaveBeenLastCalledWith({ conversation_id: '', domain: 'secretary', resource_id: 'owned-account' }, {})
    expect(mocks.executeDiagnosticPlan).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('refuses a plan with unknown external cost and clears consent when its revision changes', async () => {
    mocks.proposeDiagnosticPlan.mockResolvedValue({ ...plan(), steps: [{ ...plan().steps[0], cost_known: false }] })
    const wrapper = mount(Diagnostics); await flushPromises()
    await wrapper.get('[data-testid="propose-inspect"]').trigger('click'); await flushPromises()
    await consent(wrapper)
    expect(wrapper.get('[data-testid="execute-plan"]').attributes('disabled')).toBeDefined()
    expect(mocks.executeDiagnosticPlan).not.toHaveBeenCalled()
    mocks.getDiagnosticPlan.mockResolvedValue({ ...plan(), hash: 'new-hash', revision: 4 })
    await wrapper.get('[data-testid="refresh-plan"]').trigger('click'); await flushPromises()
    expect(wrapper.get('[data-testid="execute-plan"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
})
