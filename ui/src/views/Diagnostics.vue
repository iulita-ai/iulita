<template>
  <n-space vertical :size="16">
    <n-page-header :title="t('nav.diagnostics')" />
    <n-alert type="info">{{ copy.notice }}</n-alert>
    <n-space>
      <n-input v-model:value="conversation" :placeholder="copy.conversation" clearable data-testid="conversation" />
      <n-select v-model:value="domain" :options="domains" style="width: 180px" />
      <n-input v-if="domain === 'secretary'" v-model:value="resource" :placeholder="copy.resource" data-testid="resource" />
      <n-button data-testid="refresh-records" :loading="loading" @click="load(false)">{{ copy.refresh }}</n-button>
    </n-space>
    <n-alert v-if="error" type="warning">{{ copy.unavailable }}</n-alert>
    <n-card :title="copy.controls" size="small">
      <n-space vertical>
        <n-text :depth="3">{{ copy.boundary }}</n-text>
        <n-alert v-if="availabilityNotice" type="info" data-testid="availability-notice">{{ availabilityNotice }}</n-alert>
        <n-space>
          <n-select v-model:value="resourceKind" :options="resourceKinds" style="width: 190px" />
          <n-input v-if="resourceKind !== 'journal'" v-model:value="resourceRef" :placeholder="copy.reference" data-testid="target-ref" />
          <n-button :loading="capLoading" @click="selectResource">{{ copy.inspect }}</n-button>
        </n-space>
        <n-text v-if="targetLabel">{{ copy.target }}: {{ targetLabel }}</n-text>
        <n-text v-for="check in capabilities?.runtime.checks || []" :key="check.id">
          {{ check.id }} · {{ check.supported ? copy.supported : copy.unsupported }}<span v-if="check.reason"> ({{ check.reason }})</span>
          · {{ copy.external }}: {{ check.external }} · {{ copy.repair }}: {{ check.repair }}
          · {{ copy.dispatchLimit }}: {{ check.max_dispatches }} · {{ copy.cost }}: {{ check.cost_known ? check.additional_cost_micros : copy.unknown }}
        </n-text>
        <n-space>
          <n-button data-testid="propose-inspect" :disabled="!capabilities?.runtime.active || busy || capLoading" @click="propose('inspect')">{{ copy.proposeInspect }}</n-button>
          <n-button data-testid="propose-verify" :disabled="!capabilities?.runtime.active || busy || capLoading" @click="propose('verify')">{{ copy.proposeVerify }}</n-button>
        </n-space>
      </n-space>
    </n-card>
    <n-card v-if="plan" :title="copy.plan" size="small" data-testid="plan">
      <n-space vertical>
        <n-text>{{ plan.state }} · {{ copy.expires }}: {{ new Date(plan.expires_at).toLocaleString() }}</n-text>
        <n-text :depth="3">{{ copy.cost }}: {{ plan.additional_budget_micros }} · {{ copy.hash }}: {{ plan.hash }} · {{ copy.revision }}: {{ plan.revision }}</n-text>
        <n-text v-for="step in plan.steps" :key="step.id">
          {{ step.definition_id }} · {{ step.state }} · {{ copy.external }}: {{ !!step.external }} · {{ copy.repair }}: {{ step.repair }}
          · {{ copy.dispatchLimit }}: {{ step.max_dispatches || 0 }} · {{ copy.costKnown }}: {{ !!step.cost_known }}
          <span v-if="step.result"> · {{ step.result.outcome }} / {{ step.result.verification }} / {{ step.result.effect_state }}</span>
        </n-text>
        <n-alert v-if="uncertain" type="warning">{{ copy.uncertain }}</n-alert>
        <n-checkbox v-model:checked="consented" :disabled="busy || !executable" data-testid="consent">{{ copy.consent }}</n-checkbox>
        <n-space>
          <n-button data-testid="execute-plan" :disabled="!consented || busy || !executable" @click="execute">{{ copy.execute }}</n-button>
          <n-button data-testid="refresh-plan" :disabled="busy && !executing" @click="refreshPlan">{{ copy.status }}</n-button>
          <n-button data-testid="cancel-plan" :disabled="(busy && !executing) || terminal" @click="cancelPlan">{{ copy.cancel }}</n-button>
        </n-space>
      </n-space>
    </n-card>
    <n-card v-if="capabilities?.tools.length" :title="copy.coverage" size="small">
      <n-space vertical>
        <details v-for="tool in capabilities.tools" :key="tool.tool">
          <summary>{{ tool.tool }} · {{ tool.state }} · {{ tool.descriptor.actions.length }} {{ copy.actions }}</summary>
          <n-space vertical style="margin-top: 8px">
          <n-button size="tiny" @click="selectTarget({ resource_kind: 'tool_binding', resource_ref: tool.tool }, tool.tool)">{{ copy.inspect }}</n-button>
          <n-text v-for="action in tool.descriptor.actions" :key="action.action" :depth="3">{{ action.action || 'invoke' }}: {{ action.coverage }}<span v-if="action.verification_scope"> ({{ action.verification_scope }})</span><span v-if="action.postcondition_limit"> · {{ action.postcondition_limit }}</span><span v-if="action.active_limit"> · {{ action.active_limit }}</span><span v-if="action.recovery_limit"> · {{ action.recovery_limit }}</span></n-text>
          </n-space>
        </details>
      </n-space>
    </n-card>
    <n-space>
      <n-button data-testid="preview-export" :disabled="busy || loading || !items.length" @click="previewExport">{{ copy.previewExport }}</n-button>
      <n-button v-if="exportPreview" data-testid="download-export" :disabled="busy" @click="downloadExport">{{ copy.download }}</n-button>
      <n-text v-if="exportPreview">{{ exportPreview.records }} {{ copy.records }} · {{ exportPreview.bytes }} bytes · {{ copy.metadataOnly }}</n-text>
    </n-space>
    <n-empty v-if="!loading && !items.length" :description="copy.empty" />
    <n-card v-for="item in items" :key="item.attempt_id" size="small" :title="`${item.family} · ${item.action}`">
      <n-space vertical>
        <n-text :depth="3">{{ new Date(item.observed_at).toLocaleString() }}</n-text>
        <n-text>{{ copy.outcome }}: {{ item.result.outcome }}</n-text>
        <n-text>{{ copy.dispatch }}: {{ item.result.dispatch_state }}</n-text>
        <n-text>{{ copy.effect }}: {{ item.result.effect_state }}</n-text>
        <n-text>{{ copy.verification }}: {{ item.result.verification }}<span v-if="item.result.verification_scope"> · {{ item.result.verification_scope }}</span></n-text>
        <n-text v-if="item.result.cause">{{ copy.cause }}: {{ item.result.cause.code }}<span v-if="item.result.cause.hop"> · {{ copy.hop }} {{ item.result.cause.hop }}</span></n-text>
        <n-text v-for="fact in item.result.facts || []" :key="fact.key">{{ fact.key }}: {{ fact.number ?? fact.bool ?? fact.code }}</n-text>
        <n-text :depth="3">{{ copy.reference }}: {{ item.attempt_id }}</n-text>
        <n-button size="small" @click="selectTarget({ operation_id: item.attempt_id }, item.attempt_id)">{{ copy.inspect }}</n-button>
      </n-space>
    </n-card>
    <n-button v-if="cursor" :loading="loading" @click="load(true)">{{ copy.more }}</n-button>
  </n-space>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { NSpace, NPageHeader, NAlert, NInput, NButton, NCard, NText, NEmpty, NSelect, NCheckbox } from 'naive-ui'
import { api } from '../api'
import type { DiagnosticObservation, DiagnosticCapabilities, DiagnosticPlan, DiagnosticTarget, DiagnosticExportPreview, DiagnosticExportSelection } from '../api'

const { t, locale } = useI18n()
const conversation = ref(''), domain = ref('personal'), resource = ref('')
const domains = [{ label: 'Chat', value: 'personal' }, { label: 'Mobile', value: 'mobile' }, { label: 'Secretary', value: 'secretary' }]
const resourceKind = ref('journal'), resourceRef = ref('')
const resourceKinds = ['journal', 'tool_binding', 'ssh_route', 'ssh_execution', 'mcp_connection', 'mcp_execution', 'model_profile', 'google_account', 'slack_account'].map(value => ({ label: value, value }))
const items = ref<DiagnosticObservation[]>([]), cursor = ref('')
const capabilities = ref<DiagnosticCapabilities | null>(null)
const target = ref<DiagnosticTarget>({}), targetLabel = ref('')
const plan = ref<DiagnosticPlan | null>(null), consented = ref(false), uncertain = ref(false)
const exportPreview = ref<DiagnosticExportPreview | null>(null)
const loading = ref(false), capLoading = ref(false), busy = ref(false), executing = ref(false), error = ref(false)
let generation = 0, historyRequest = 0, capabilityRequest = 0, planRequest = 0
let executeKey = '', exportSelection: DiagnosticExportSelection = {}
const scope = () => ({ conversation_id: conversation.value.trim(), domain: domain.value, ...(domain.value === 'secretary' ? { resource_id: resource.value.trim() } : {}) })
const terminal = computed(() => !!plan.value && ['completed', 'partial', 'failed', 'cancelled', 'expired', 'stale', 'interrupted'].includes(plan.value.state))
const executable = computed(() => !!plan.value && !terminal.value && !plan.value.run_id && new Date(plan.value.expires_at).getTime() > Date.now() && !plan.value.steps.some(step => step.external && !step.cost_known))
const copy = computed(() => locale.value.startsWith('ru') ? {
  notice: 'Показаны только доступные записи выбранного личного чата. История может быть неполной и не подтверждает текущее состояние сервисов. Обновление не запускает сетевые или платные проверки.',
  conversation: 'Чат (пусто — веб-чат)', resource: 'ID аккаунта Secretary', refresh: 'Обновить', unavailable: 'Диагностика отключена, данные изменились или действие недоступно. Обновите состояние.', empty: 'Нет доступных записей.',
  outcome: 'Результат', dispatch: 'Отправка запроса', effect: 'Внешний эффект', verification: 'Проверка', cause: 'Причина', hop: 'переход', reference: 'Запись / ссылка', more: 'Ещё',
  controls: 'Проверки и восстановление', boundary: 'Сервер выбирает шаги. Сначала создайте план и просмотрите границы. Завершение плана не подтверждает исходную задачу и не разрешает повтор неизвестного действия.', inspect: 'Доступные проверки', target: 'Цель', supported: 'доступно', unsupported: 'недоступно', external: 'Внешний запрос', repair: 'Восстановление', dispatchLimit: 'Лимит запросов', cost: 'Дополнительный лимит стоимости (микроединицы)', unknown: 'неизвестно', proposeInspect: 'План проверки состояния', proposeVerify: 'План проверки / восстановления', plan: 'Предпросмотр плана', expires: 'Истекает', hash: 'Хеш', revision: 'Ревизия', costKnown: 'Стоимость известна', consent: 'Подтверждаю показанные шаги, внешние запросы, восстановление и лимит стоимости для этой версии плана.', execute: 'Выполнить этот план', status: 'Обновить статус', cancel: 'Отменить план', uncertain: 'Ответ выполнения не получен. Показан запрошенный статус; повторный запуск автоматически не выполняется.', coverage: 'Охват инструментов', actions: 'действий', previewExport: 'Предпросмотр экспорта', download: 'Скачать подтверждённый экспорт', records: 'записей', metadataOnly: 'Только метаданные; оригиналы и исполняемые шаги не включены',
} : {
  notice: 'Only available records in the selected private conversation are shown. History may be incomplete and does not establish current service health. No new network or paid checks run on refresh.',
  conversation: 'Conversation (empty for web chat)', resource: 'Secretary account ID', refresh: 'Refresh', unavailable: 'Diagnostics are disabled, the data changed, or this action is unavailable. Refresh its state.', empty: 'No available records.',
  outcome: 'Outcome', dispatch: 'Dispatch', effect: 'Effect', verification: 'Verification', cause: 'Cause', hop: 'hop', reference: 'Record / reference', more: 'More',
  controls: 'Checks and recovery', boundary: 'The server selects steps. Create a plan and review its bounds first. Plan completion does not prove the original goal or authorize repeating an unknown action.', inspect: 'Available checks', target: 'Target', supported: 'supported', unsupported: 'unsupported', external: 'External request', repair: 'Repair', dispatchLimit: 'Request limit', cost: 'Additional cost ceiling (micro-units)', unknown: 'unknown', proposeInspect: 'Preview status plan', proposeVerify: 'Preview verification / recovery plan', plan: 'Plan preview', expires: 'Expires', hash: 'Hash', revision: 'Revision', costKnown: 'Cost known', consent: 'I authorize the displayed steps, external requests, repairs and cost ceiling for this exact plan version.', execute: 'Execute this plan', status: 'Refresh status', cancel: 'Cancel plan', uncertain: 'The execution response was unavailable. Status was requested; execution is never automatically repeated.', coverage: 'Tool coverage', actions: 'actions', previewExport: 'Preview export', download: 'Download reviewed export', records: 'records', metadataOnly: 'Metadata only; originals and executable steps are excluded',
})

function clearPrivateState() {
  generation++; historyRequest++; capabilityRequest++; planRequest++
  items.value = []; cursor.value = ''; capabilities.value = null; target.value = {}; targetLabel.value = ''
  plan.value = null; consented.value = false; uncertain.value = false; executeKey = ''
  exportPreview.value = null; exportSelection = {}; resourceKind.value = 'journal'; resourceRef.value = ''
  error.value = false; loading.value = false; capLoading.value = false; busy.value = false; executing.value = false
}
const availabilityNotice = computed(() => {
 switch(capabilities.value?.unavailable_reason) {
  case 'encryption_unavailable': return locale.value.startsWith('ru') ? 'Сбор и объяснение ошибок работают. Для приватной истории и активных планов требуется настроенное шифрование.' : 'Observation and explanations work. Private history and active plans require configured encryption.'
  case 'disabled_by_configuration': return locale.value.startsWith('ru') ? 'Активные действия явно отключены в настройках.' : 'Active actions are explicitly disabled in configuration.'
  case 'runtime_unavailable': return locale.value.startsWith('ru') ? 'Контур активных действий пока недоступен.' : 'The active diagnostic runtime is unavailable.'
  default: return ''
 }
})

watch([conversation, domain, resource], clearPrivateState)
watch([resourceKind, resourceRef], () => { if (!busy.value) { plan.value = null; consented.value = false; executeKey = ''; capabilities.value = null; target.value = {}; targetLabel.value = ''; capabilityRequest++ } })
onBeforeUnmount(clearPrivateState)

async function load(more: boolean) {
  const version = generation, request = ++historyRequest, currentScope = scope()
  if (!more) { items.value = []; cursor.value = ''; exportPreview.value = null }
  loading.value = true; error.value = false
  try {
    const page = await api.getDiagnostics(currentScope.conversation_id, more ? cursor.value : '', currentScope.domain, currentScope.resource_id || '')
    if (version !== generation || request !== historyRequest) return
    items.value = more ? [...items.value, ...page.items] : page.items; cursor.value = page.next_cursor || ''
  } catch { if (version === generation && request === historyRequest) { items.value = []; cursor.value = ''; exportPreview.value = null; error.value = true } }
  finally { if (version === generation && request === historyRequest) loading.value = false }
  if (!more && version === generation) await loadCapabilities()
}
async function loadCapabilities() {
  const version = generation, request = ++capabilityRequest, currentTarget = { ...target.value }
  capLoading.value = true
  try {
    const result = await api.getDiagnosticCapabilities(scope(), currentTarget)
    if (version === generation && request === capabilityRequest) capabilities.value = result
  } catch { if (version === generation && request === capabilityRequest) { capabilities.value = null; error.value = true } }
  finally { if (version === generation && request === capabilityRequest) capLoading.value = false }
}
async function selectTarget(next: DiagnosticTarget, label: string) {
  if (busy.value) return
  target.value = next; targetLabel.value = label; plan.value = null; consented.value = false; executeKey = ''; uncertain.value = false
  await loadCapabilities()
}
async function selectResource() {
  if (resourceKind.value !== 'journal' && !resourceRef.value.trim()) return
  await selectTarget(resourceKind.value === 'journal' ? {} : { resource_kind: resourceKind.value, resource_ref: resourceRef.value.trim() }, resourceKind.value === 'journal' ? 'journal' : resourceRef.value.trim())
}
function acceptPlan(value: DiagnosticPlan) {
  if (!plan.value || plan.value.hash !== value.hash || plan.value.revision !== value.revision) consented.value = false
  plan.value = value
}
async function propose(intent: string) {
  if (busy.value || !capabilities.value?.runtime.active) return
  const version = generation, request = ++planRequest, currentScope = scope(), currentTarget = { ...target.value }
  busy.value = true; error.value = false; plan.value = null; consented.value = false; uncertain.value = false
  executeKey = crypto.randomUUID()
  try { const result = await api.proposeDiagnosticPlan(currentScope, currentTarget, intent, crypto.randomUUID()); if (version === generation && request === planRequest) acceptPlan(result) }
  catch { if (version === generation && request === planRequest) error.value = true }
  finally { if (version === generation && request === planRequest) busy.value = false }
}
async function execute() {
  if (!plan.value || busy.value || !consented.value || !executable.value) return
  const version = generation, request = ++planRequest, currentScope = scope(), expected = { ...plan.value }, key = executeKey
  busy.value = true; executing.value = true; consented.value = false; error.value = false; uncertain.value = false
  try { const result = await api.executeDiagnosticPlan(currentScope, expected, key); if (version === generation && request === planRequest) acceptPlan(result) }
  catch {
    if (version !== generation || request !== planRequest) return
    uncertain.value = true
    try { const result = await api.getDiagnosticPlan(currentScope, expected.id); if (version === generation && request === planRequest) acceptPlan(result) }
    catch { if (version === generation && request === planRequest) { error.value = true; plan.value = null } }
  } finally { if (version === generation && request === planRequest) { busy.value = false; executing.value = false } }
}
async function refreshPlan() {
  if (!plan.value || (busy.value && !executing.value)) return
  const version = generation, request = ++planRequest, id = plan.value.id, currentScope = scope()
  busy.value = true; executing.value = false; consented.value = false
  try { const result = await api.getDiagnosticPlan(currentScope, id); if (version === generation && request === planRequest) acceptPlan(result) }
  catch { if (version === generation && request === planRequest) { error.value = true; plan.value = null } }
  finally { if (version === generation && request === planRequest) busy.value = false }
}
async function cancelPlan() {
  if (!plan.value || (busy.value && !executing.value) || terminal.value) return
  const version = generation, request = ++planRequest, id = plan.value.id, currentScope = scope()
  busy.value = true; executing.value = false; consented.value = false
  try { const result = await api.cancelDiagnosticPlan(currentScope, id); if (version === generation && request === planRequest) acceptPlan(result) }
  catch {
    if (version !== generation || request !== planRequest) return
    uncertain.value = true
    try { const result = await api.getDiagnosticPlan(currentScope, id); if (version === generation && request === planRequest) acceptPlan(result) }
    catch { if (version === generation && request === planRequest) { error.value = true; plan.value = null } }
  } finally { if (version === generation && request === planRequest) busy.value = false }
}
async function previewExport() {
  if (busy.value || !items.value.length) return
  const version = generation, currentScope = scope(), selection: DiagnosticExportSelection = { limit: 20 }
  busy.value = true; exportPreview.value = null
  try { const result = await api.previewDiagnosticExport(currentScope, selection); if (version === generation) { exportSelection = selection; exportPreview.value = result } }
  catch { if (version === generation) error.value = true }
  finally { if (version === generation) busy.value = false }
}
async function downloadExport() {
  if (busy.value || !exportPreview.value) return
  const version = generation, currentScope = scope(), preview = exportPreview.value, selection = { ...exportSelection }
  busy.value = true; exportPreview.value = null
  try {
    const bundle = await api.exportDiagnostics(currentScope, selection, preview)
    if (version !== generation) return
    const url = URL.createObjectURL(new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' }))
    const anchor = document.createElement('a'); anchor.href = url; anchor.download = 'iulita-diagnostic.json'; anchor.click(); URL.revokeObjectURL(url)
  } catch { if (version === generation) error.value = true }
  finally { if (version === generation) busy.value = false }
}
onMounted(() => load(false))
</script>
