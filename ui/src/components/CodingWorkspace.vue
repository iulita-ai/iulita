<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { NButton, NSelect } from 'naive-ui'
import { useI18n } from 'vue-i18n'
import CodingSource from './CodingSource.vue'
import { workspaceAPI } from '../workspaceApi'
import type { WorkspaceRepository } from '../workspaceApi'

const props = defineProps<{ initialPatch?: string; conversation: string; repositories: WorkspaceRepository[]; viewProof?: string; owner: string }>()
const emit = defineEmits<{ close: []; attach: [text: string]; selected: [id: string] }>()
const { t } = useI18n()
const repository = ref('')
const title = ref<HTMLElement>()
const busy = ref(false)
const failed = ref(false)
const initialPatch = ref(props.initialPatch ?? '')
const options = computed(() => props.repositories.map(item => ({ label:item.label, value:item.id })))
let active = true

async function loadSelection() {
  busy.value = true
  failed.value = false
  try {
    const { repository: id } = await workspaceAPI.codingSelection(props.conversation)
    if (!active) return
    repository.value = id
    emit('selected', id)
  } catch {
    if (active) failed.value = true
  } finally { if (active) busy.value = false }
}
async function select(id: string) {
  if (busy.value || id === repository.value) return
  const previous = repository.value
  repository.value = ''
  busy.value = true
  failed.value = false
  try {
    const { repository: selected } = await workspaceAPI.selectCoding(props.conversation, id)
    if (!active) return
    if (previous) initialPatch.value = ''
    repository.value = selected
    emit('selected', selected)
  } catch {
    if (active) {
      failed.value = true
      emit('selected', '')
    }
  } finally { if (active) busy.value = false }
}
onMounted(() => {
  title.value?.focus({ preventScroll:true })
  void loadSelection()
})
onUnmounted(() => { active = false })
</script>

<template>
  <section class="coding-workspace" :aria-label="t('workspace.code')">
    <div class="coding-head">
      <h2 ref="title" tabindex="-1">{{ t('workspace.code') }}</h2>
      <NButton text @click="emit('close')">{{ t('workspace.close') }}</NButton>
    </div>
    <NSelect class="repository-select" :value="repository || null" :options="options" :disabled="busy" :loading="busy"
      :aria-label="t('workspace.repository')" :placeholder="t('workspace.repository')" @update:value="select" />
    <p v-if="failed" role="alert">{{ t('workspace.repositoryUnavailable') }}</p>
    <NButton v-if="failed" @click="loadSelection">{{ t('workspace.sourceReload') }}</NButton>
    <CodingSource v-if="repository" :key="repository" :initial-patch="initialPatch" :conversation="conversation"
      :repository="repository" :view-proof="viewProof" :owner="owner" @attach="emit('attach', $event)" />
  </section>
</template>

<style scoped>
.coding-workspace { min-width:0; min-height:0; background:var(--ws-panel); padding:16px; overflow:auto; overflow-wrap:anywhere; }
.coding-head { display:flex; align-items:center; justify-content:space-between; gap:8px; margin-bottom:8px; }
.coding-head h2 { margin:0; font-size:19px; }
.coding-head button, .repository-select :deep(.n-base-selection) { min-height:44px; }
</style>
