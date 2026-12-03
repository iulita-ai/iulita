<template>
  <n-space vertical :size="16">
    <n-page-header :title="t('nav.diagnostics')" />
    <n-alert type="info">{{ copy.notice }}</n-alert>
    <n-space>
      <n-input v-model:value="conversation" :placeholder="copy.conversation" clearable />
      <n-select v-model:value="domain" :options="domains" style="width: 180px" />
      <n-button :loading="loading" @click="load(false)">{{ copy.refresh }}</n-button>
    </n-space>
    <n-alert v-if="error" type="warning">{{ copy.unavailable }}</n-alert>
    <n-empty v-else-if="!loading && !items.length" :description="copy.empty" />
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
      </n-space>
    </n-card>
    <n-button v-if="cursor" :loading="loading" @click="load(true)">{{ copy.more }}</n-button>
  </n-space>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { NSpace, NPageHeader, NAlert, NInput, NButton, NCard, NText, NEmpty, NSelect } from 'naive-ui'
import { api } from '../api'
import type { DiagnosticObservation } from '../api'

const { t, locale } = useI18n()
const conversation = ref('')
const domain = ref('personal')
const domains = [{ label: 'Chat', value: 'personal' }, { label: 'Mobile', value: 'mobile' }]
const items = ref<DiagnosticObservation[]>([])
const cursor = ref('')
const loading = ref(false)
const error = ref(false)
let generation = 0
const copy = computed(() => locale.value.startsWith('ru') ? {
  notice: 'Показаны только доступные записи выбранного личного чата. История может быть неполной и не подтверждает текущее состояние сервисов. Новых сетевых или платных проверок нет.',
  conversation: 'Чат (пусто — веб-чат)', refresh: 'Обновить', unavailable: 'Диагностика отключена или история этого чата недоступна.', empty: 'Нет доступных записей.',
  outcome: 'Результат', dispatch: 'Отправка запроса', effect: 'Внешний эффект', verification: 'Проверка', cause: 'Причина', hop: 'переход', reference: 'Запись', more: 'Ещё',
} : {
  notice: 'Only available records in the selected private conversation are shown. History may be incomplete and does not establish current service health. No new network or paid checks are performed.',
  conversation: 'Conversation (empty for web chat)', refresh: 'Refresh', unavailable: 'Diagnostics are disabled or this conversation history is unavailable.', empty: 'No available records.',
  outcome: 'Outcome', dispatch: 'Dispatch', effect: 'Effect', verification: 'Verification', cause: 'Cause', hop: 'hop', reference: 'Record', more: 'More',
})
watch([conversation, domain], () => { generation++; items.value = []; cursor.value = ''; error.value = false; loading.value = false })
async function load(more: boolean) {
  const request = ++generation
  if (!more) { items.value = []; cursor.value = '' }
  loading.value = true
  error.value = false
  try {
    const page = await api.getDiagnostics(conversation.value.trim(), more ? cursor.value : '', domain.value)
    if (request !== generation) return
    items.value = more ? [...items.value, ...page.items] : page.items
    cursor.value = page.next_cursor || ''
  } catch {
    if (request === generation) { items.value = []; cursor.value = ''; error.value = true }
  } finally { if (request === generation) loading.value = false }
}
onMounted(() => load(false))
</script>
