<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { NButton, NInput, useDialog } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import { operationID, workspaceAPI, WorkspaceError } from '../workspaceApi'
import type { CodingRevision, SourceTree } from '../workspaceApi'

const props = defineProps<{ initialPatch?: string; conversation: string; repository: string; viewProof?: string; owner: string }>()
const emit = defineEmits<{ attach: [text: string] }>()
const { t } = useI18n()
const dialog = useDialog()
const revision = ref<CodingRevision>()
const revising = ref(false)
const codingError = ref('')
let prepareAttempt: { patch: string; base: string; key: string } | undefined
let testAttempt: { revision: string; key: string } | undefined
let refresh: ReturnType<typeof setTimeout> | undefined
let inactive = false
const codingKey = `iulita.workspace.draft.${props.owner}.coding.${props.conversation}.${props.repository}`
const decisionMade = computed(() => ['accepted','rejected'].includes(revision.value?.decision ?? ''))
function reportCodingError(reason: unknown) {
  const code = reason instanceof WorkspaceError ? reason.code : 'coding_unavailable'
  const translated = t('workspace.errors.' + code)
  codingError.value = translated.startsWith('workspace.errors.') ? t('workspace.errors.coding_unavailable') : translated
}
function scheduleRefresh() {
  clearTimeout(refresh)
  const id = revision.value?.id
  if (inactive || !id || revision.value?.test !== 'running') return
  refresh = setTimeout(async () => {
    try {
      const updated = await workspaceAPI.readCoding(props.conversation, props.repository, id)
      if (!inactive && revision.value?.id === id) revision.value = updated
    } catch (reason) { reportCodingError(reason) }
    scheduleRefresh()
  }, 900)
}
async function prepareCoding() {
  if (!tree.value || !props.conversation || !patch.value.trim() || revising.value) return
  revising.value = true
  codingError.value = ''
  const base = tree.value.commit
  const proposed = patch.value
  if (prepareAttempt?.base !== base || prepareAttempt.patch !== proposed) {
    prepareAttempt = { patch:proposed, base, key:operationID() }
  }
  try {
    const created = await workspaceAPI.prepareCoding(props.conversation, props.repository, base, proposed, prepareAttempt.key)
    if (inactive) return
    revision.value = created
    sessionStorage.setItem(codingKey, created.id)
    scheduleRefresh()
  } catch (reason) { reportCodingError(reason) }
  finally { revising.value = false }
}
async function testCoding() {
  const current = revision.value
  if (!current || !props.conversation || revising.value) return
  revising.value = true
  codingError.value = ''
  if (testAttempt?.revision !== current.id) testAttempt = { revision:current.id, key:operationID() }
  try {
    revision.value = await workspaceAPI.testCoding(props.conversation, props.repository, current, testAttempt.key)
    testAttempt = undefined
    scheduleRefresh()
  } catch (reason) { reportCodingError(reason) }
  finally { revising.value = false }
}
async function cancelCoding() {
  if (!revision.value || !props.conversation) return
  try { revision.value = await workspaceAPI.cancelCoding(props.conversation, props.repository, revision.value); scheduleRefresh() }
  catch (reason) { reportCodingError(reason) }
}
function decideCoding(decision: 'accepted' | 'rejected') {
  const current = revision.value
  const chat = props.conversation
  if (!current || !chat || revising.value || (decision === 'accepted' && !props.viewProof)) return
  const proof = props.viewProof ?? ''
  dialog.warning({
    title: t(decision === 'accepted' ? 'workspace.codingAccept' : 'workspace.codingReject'),
    content: t(decision === 'accepted' ? 'workspace.codingAcceptConfirm' : 'workspace.codingRejectConfirm', {
      base:current.base.slice(0,12), digest:current.digest.slice(0,12), results:t('workspace.codingTest.' + current.test),
    }),
    positiveText: t(decision === 'accepted' ? 'workspace.codingAccept' : 'workspace.codingReject'),
    negativeText: t('workspace.close'),
    onPositiveClick: async () => {
      if (inactive || revision.value?.id !== current.id) return
      if (decision === 'accepted' && proof !== props.viewProof) {
        codingError.value = t('workspace.errors.workspace_view_required')
        return
      }
      revising.value = true
      codingError.value = ''
      try { revision.value = await workspaceAPI.decideCoding(chat, props.repository, current, decision, proof) }
      catch (reason) { reportCodingError(reason) }
      finally { revising.value = false }
    },
  })
}
const tree = ref<SourceTree>()
const path = ref('')
const contents = ref<string>()
const query = ref('')
const loading = ref(false)
const error = ref('')
const patch = ref(props.initialPatch ?? '')
const checked = ref<{ patch: string; paths: string[]; commit: string }>()
const checking = ref(false)
const patchError = ref('')
const canExport = computed(() => checked.value?.patch === patch.value && checked.value?.commit === tree.value?.commit)
async function checkPatch() {
  if (!tree.value || !patch.value.trim() || checking.value) return
  const tested = patch.value
  const base = tree.value.commit
  checking.value = true
  checked.value = undefined
  patchError.value = ''
  try {
    const result = await workspaceAPI.checkPatch(props.conversation, props.repository, base, tested)
    if (patch.value === tested && tree.value?.commit === base) checked.value = { ...result, patch: tested }
  } catch (reason) {
    patchError.value = t(reason instanceof WorkspaceError && reason.code === 'source_not_found' ? 'workspace.errors.source_not_found' : 'workspace.errors.patch_rejected')
  } finally { checking.value = false }
}
function exportPatch() {
  if (!canExport.value) return
  const url = URL.createObjectURL(new Blob([patch.value], { type: 'text/x-diff' }))
  const link = document.createElement('a')
  link.href = url
  link.download = 'iulita-proposed.patch'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
const matches = computed(() => tree.value?.paths.filter(file => file.toLocaleLowerCase().includes(query.value.toLocaleLowerCase())) ?? [])
let requestID = 0

async function load() {
  error.value = ''
  loading.value = true
  const id = ++requestID
  try {
    const source = await workspaceAPI.source(props.conversation, props.repository)
    if (id !== requestID) return
    tree.value = source
    path.value = ''
    contents.value = undefined
  } catch {
    if (id === requestID) error.value = t('workspace.errors.source_not_found')
  } finally { if (id === requestID) loading.value = false }
}

async function open(file: string) {
  if (!tree.value) return
  const id = ++requestID
  path.value = file
  contents.value = undefined
  error.value = ''
  loading.value = true
  try {
    const result = await workspaceAPI.sourceFile(props.conversation, props.repository, tree.value.commit, file)
    if (id === requestID) contents.value = result.text
  } catch (reason) {
    if (id === requestID) error.value = t(reason instanceof WorkspaceError && reason.status === 422 ? 'workspace.errors.source_unsupported' : 'workspace.errors.source_not_found')
  } finally { if (id === requestID) loading.value = false }
}

function attach() {
  if (contents.value === undefined || !tree.value) return
  const longest = Math.max(2, ...Array.from(contents.value.matchAll(/`+/g), match => match[0].length))
  const fence = '`'.repeat(longest + 1)
  emit('attach', `\n\n${t('workspace.sourceContext')} ${path.value} (${tree.value.commit.slice(0,12)})\n${fence}\n${contents.value}\n${fence}\n`)
}

onMounted(() => {
  void load()
  const id = sessionStorage.getItem(codingKey)
  if (id && props.conversation) void workspaceAPI.readCoding(props.conversation, props.repository, id).then(saved => {
    if (!inactive) { revision.value = saved; scheduleRefresh() }
  }).catch(reportCodingError)
})
onUnmounted(() => { requestID++; inactive = true; clearTimeout(refresh) })
</script>

<template>
  <div class="coding-content">
    <p v-if="tree" class="repo-info">{{ t('workspace.codingBase') }} <bdi>{{ tree.commit.slice(0,12) }}</bdi></p>
    <template v-if="tree">
      <NInput v-model:value="query" :placeholder="t('workspace.sourceSearch')" :input-props="{ 'aria-label': t('workspace.sourceSearch') }" />
      <div class="source-files">
        <button v-for="file in matches.slice(0,100)" :key="file" type="button" class="source-file" :aria-pressed="file === path" @click="open(file)"><bdi>{{ file }}</bdi></button>
        <p v-if="matches.length > 100">{{ t('workspace.sourceNarrow') }}</p>
      </div>
    </template>
    <p v-if="loading" role="status">{{ t('workspace.loading') }}</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <NButton v-if="error" @click="load">{{ t('workspace.sourceReload') }}</NButton>
    <template v-if="contents !== undefined">
      <h3 dir="auto">{{ path }}</h3>
      <pre dir="ltr">{{ contents }}</pre>
      <NButton type="primary" @click="attach">{{ t('workspace.sourceAttach') }}</NButton>
    </template>
      <section v-if="tree" class="patch-check">
      <h3>{{ t('workspace.patchTitle') }}</h3>
      <NInput v-model:value="patch" :placeholder="t('workspace.patchPlaceholder')" type="textarea" :input-props="{ rows: 5, 'aria-label': t('workspace.patchTitle'), dir:'ltr', spellcheck:false }" />
      <NButton :disabled="!patch.trim()" :loading="checking" @click="checkPatch">{{ t('workspace.patchCheck') }}</NButton>
      <NButton :disabled="!patch.trim()" :loading="revising" @click="prepareCoding">{{ t('workspace.codingPrepare') }}</NButton>
      <p v-if="codingError" role="alert">{{ codingError }}</p>
      <template v-if="revision">
        <h3>{{ t('workspace.codingReview') }}</h3>
        <p>{{ t('workspace.codingTarget', { base:revision.base.slice(0,12), digest:revision.digest.slice(0,12) }) }}</p>
        <ul><li v-for="file in revision.paths" :key="file"><bdi>{{ file }}</bdi></li></ul>
        <pre class="review-diff" dir="ltr" tabindex="0"><code>{{ revision.diff }}</code></pre>
        <p role="status">{{ t('workspace.codingTest.' + revision.test) }}</p>
        <pre v-if="revision.output" dir="ltr" tabindex="0">{{ revision.output }}</pre>
        <p v-if="revision.decision" role="status">{{ t('workspace.codingDecision.' + revision.decision, { commit:revision.commit?.slice(0,12) }) }}</p>
        <p v-if="!viewProof && !decisionMade">{{ t('workspace.errors.workspace_view_required') }}</p>
        <div v-if="!decisionMade" class="coding-actions">
          <NButton v-if="revision.test === 'running'" @click="cancelCoding">{{ t('workspace.stop') }}</NButton>
          <template v-else>
            <NButton v-if="!revision.decision" :disabled="revising" @click="testCoding">{{ t('workspace.codingRunTest') }}</NButton>
            <NButton type="primary" :disabled="revising || !viewProof" @click="decideCoding('accepted')">{{ t('workspace.codingAccept') }}</NButton>
            <NButton v-if="!revision.decision" :disabled="revising" @click="decideCoding('rejected')">{{ t('workspace.codingReject') }}</NButton>
          </template>
        </div>
      </template>
      <p v-if="patchError" role="alert">{{ patchError }}</p>
      <template v-if="canExport">
        <p role="status">{{ t('workspace.patchVerified', { commit:checked?.commit.slice(0,12) }) }}</p>
        <ul><li v-for="file in checked?.paths" :key="file"><bdi>{{ file }}</bdi></li></ul>
        <NButton @click="exportPatch">{{ t('workspace.patchExport') }}</NButton>
      </template>
    </section>
  </div>
</template>

<style scoped>
.source-file { min-height:44px; }
.coding-content p { color:var(--ws-secondary); }
.coding-content h3 { font-size:14px; }
.repo-info bdi { font:inherit; font-family:ui-monospace, monospace; }
.source-files { max-height:190px; overflow:auto; margin-block:8px; }
.source-file { display:block; width:100%; text-align:start; border:0; background:transparent; color:inherit; cursor:pointer; padding:6px; overflow-wrap:anywhere; }
.source-file[aria-pressed=true],.source-file:hover { background:var(--ws-selected); color:var(--ws-accent-text); }
.patch-check { margin-block-start:18px; border-block-start:1px solid var(--ws-divider); }
.coding-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.review-diff { max-height: 44dvh; }
.patch-check button { margin-block-start:8px; min-height:44px; }
.coding-content pre { font-family:ui-monospace, monospace; white-space:pre; text-align:left; overflow:auto; max-height:28dvh; padding:8px; background:var(--ws-bg); border:1px solid var(--ws-divider); border-radius:8px; }
</style>
