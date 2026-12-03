import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from './api'

const scope = { conversation_id: 'private:topic', domain: 'secretary', resource_id: 'owned-account' }
const plan = { id: 'opaque-plan', hash: 'reviewed-hash', revision: 4, state: 'ready', expires_at: '2099-01-01T00:00:00Z', additional_budget_micros: 0, reserved_cost_micros: 0, dispatches: 0, steps: [] }
afterEach(() => vi.unstubAllGlobals())

describe('Diagnostic API boundaries', () => {
  it('scopes every mutation and sends only the reviewed plan hash/revision and stable key', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(plan)))
    vi.stubGlobal('fetch', fetch)
    await api.executeDiagnosticPlan(scope, plan, 'stable-execute-key')
    expect(fetch).toHaveBeenCalledExactlyOnceWith('/api/diagnostics/plans/opaque-plan/execute?domain=secretary&conversation_id=private%3Atopic&resource_id=owned-account', expect.objectContaining({ method: 'POST', body: JSON.stringify({ expected_hash: 'reviewed-hash', expected_revision: 4, idempotency_key: 'stable-execute-key' }) }))
  })

  it('never retries a mutation after an unknown transport outcome', async () => {
    const fetch = vi.fn().mockRejectedValue(new Error('timeout'))
    vi.stubGlobal('fetch', fetch)
    await expect(api.executeDiagnosticPlan(scope, plan, 'same-key')).rejects.toThrow('timeout')
    expect(fetch).toHaveBeenCalledTimes(1)
  })

  it('binds export download to the separately reviewed hash and scope generation', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response('{}'))
    vi.stubGlobal('fetch', fetch)
    await api.exportDiagnostics(scope, { limit: 20 }, { expected_hash: 'export-hash', scope_generation: 9, records: 1, bytes: 42, preview: { originals_included: false, executable: false, observation_quality: 'partial' } })
    expect(fetch).toHaveBeenCalledWith(expect.stringContaining('/exports?'), expect.objectContaining({ method: 'POST', body: JSON.stringify({ selection: { limit: 20 }, expected_hash: 'export-hash', expected_generation: 9 }) }))
  })
})
