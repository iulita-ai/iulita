import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { NInput } from 'naive-ui'
import Diagnostics from './Diagnostics.vue'

const { getDiagnostics } = vi.hoisted(() => ({ getDiagnostics: vi.fn() }))
vi.mock('../api', () => ({ api: { getDiagnostics } }))
const record = (code: string) => ({ attempt_id: 'attempt-1', family: 'ssh', action: 'invoke', observed_at: '2026-12-03T10:00:00Z', result: { outcome: 'failed', dispatch_state: 'not_dispatched', effect_state: 'none', verification: 'unverified', cause: { code, hop: 2 } } })

beforeEach(() => { vi.clearAllMocks(); getDiagnostics.mockResolvedValue({ items: [] }) })

describe('Private diagnostics', () => {
  it('escapes evidence and distinguishes effect, dispatch and verification without running checks', async () => {
    getDiagnostics.mockResolvedValue({ items: [record('<img src=x onerror=alert(1)>')] })
    const wrapper = mount(Diagnostics); await flushPromises()
    expect(getDiagnostics).toHaveBeenCalledExactlyOnceWith('', '', 'personal')
    expect(wrapper.text()).toContain('not_dispatched')
    expect(wrapper.text()).toContain('unverified')
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.text()).toContain('No new network or paid checks')
    wrapper.unmount()
  })

  it('clears evidence immediately and ignores a response for the previous conversation', async () => {
    let finish!: (value: unknown) => void
    getDiagnostics.mockReturnValue(new Promise(resolve => { finish = resolve }))
    const wrapper = mount(Diagnostics)
    wrapper.findComponent(NInput).vm.$emit('update:value', 'different-private-topic')
    await flushPromises()
    finish({ items: [record('STALE-PRIVATE-RESULT')] })
    await flushPromises()
    expect(wrapper.text()).not.toContain('STALE-PRIVATE-RESULT')
    expect(getDiagnostics).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})
