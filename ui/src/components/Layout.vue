<template>
  <n-config-provider :theme="dark ? darkTheme : null" :theme-overrides="themeOverrides">
    <n-message-provider>
      <n-dialog-provider>
        <div class="workspace-shell" :class="{ 'is-dark': dark, 'sidebar-collapsed': collapsed }" :dir="direction">
          <a class="skip-main" href="#main-content" :inert="menuOpen">{{ t('workspace.skipMain') }}</a>
          <header class="mobile-bar" :inert="menuOpen">
            <button type="button" class="icon-action" ref="menuButton" aria-controls="workspace-sidebar" :aria-expanded="menuOpen" :aria-label="t('workspace.navigation')" @click="openMenu">
              <MenuOutline aria-hidden="true" />
            </button>
            <router-link :to="{ name: 'chat' }" class="brand">
              <img :src="logoUrl" alt=""> <span>Iulita<span class="brand-dot">.ai</span></span>
            </router-link>
            <router-link v-if="!adminArea" :to="{ name: 'chat-new' }" class="icon-action" :aria-label="t('workspace.newChat')"><CreateOutline aria-hidden="true" /></router-link>
            <span v-else class="icon-action"></span>
          </header>
          <div v-if="menuOpen" class="menu-scrim" aria-hidden="true" @click="closeMenu()"></div>
          <aside id="workspace-sidebar" ref="sidebar" class="workspace-sidebar" :class="{ 'menu-open': menuOpen }"
            :role="compact ? 'dialog' : undefined" :aria-modal="menuOpen || undefined"
            :aria-label="adminArea ? t('workspace.administration') : t('workspace.cabinet')" @keydown="wrapDrawerFocus">
            <div class="sidebar-heading">
              <router-link :to="{ name:'chat' }" class="brand sidebar-brand" aria-label="Iulita.ai">
                <img :src="logoUrl" alt=""> <span class="sidebar-text">Iulita<span class="brand-dot">.ai</span></span>
              </router-link>
              <button ref="mobileClose" type="button" class="icon-action sidebar-close" :aria-label="t('workspace.closeNavigation')" @click="closeMenu()">
                <CloseOutline aria-hidden="true" />
              </button>
              <button type="button" class="icon-action sidebar-toggle" aria-controls="workspace-sidebar" :aria-expanded="!collapsed"
                :aria-label="t(collapsed ? 'workspace.expandNavigation' : 'workspace.collapseNavigation')"
                :title="t(collapsed ? 'workspace.expandNavigation' : 'workspace.collapseNavigation')" @click="collapsed = !collapsed">
                <component :is="collapsed ? ChevronForwardOutline : ChevronBackOutline" aria-hidden="true" />
              </button>
            </div>
            <div class="sidebar-nav" :class="{ 'can-scroll-down': canScrollDown }">
              <NScrollbar class="sidebar-scroll" trigger="none" :size="6" :y-placement="direction === 'rtl' ? 'left' : 'right'"
                :theme-overrides="{ color: 'var(--ws-scroll-thumb)', colorHover: 'var(--ws-control)' }">
                <nav class="sidebar-links" :aria-label="adminArea ? t('workspace.administration') : t('workspace.cabinet')">
                  <div v-if="adminArea" class="sidebar-primary">
                    <router-link class="sidebar-link" :to="{ name:'chat' }" :aria-label="t('workspace.cabinet')" :title="collapsedTitle('workspace.cabinet')">
                      <ArrowUndoOutline aria-hidden="true" /><span class="sidebar-text">{{ t('workspace.cabinet') }}</span>
                    </router-link>
                  </div>
                  <template v-else>
                    <div class="sidebar-primary">
                      <router-link class="new-chat" :to="{ name:'chat-new' }" :aria-label="t('workspace.newChat')" :title="collapsedTitle('workspace.newChat')">
                        <AddOutline aria-hidden="true" /><span class="sidebar-text">{{ t('workspace.newChat') }}</span>
                      </router-link>
                      <router-link class="sidebar-link" :to="{ name:'chats' }" :aria-label="t('workspace.chats')" :title="collapsedTitle('workspace.chats')">
                        <ChatbubblesOutline aria-hidden="true" /><span class="sidebar-text">{{ t('workspace.chats') }}</span>
                      </router-link>
                    </div>
                    <div id="workspace-conversations"></div>
                  </template>
                  <section class="sidebar-group" v-for="group in groups" :key="group.label">
                    <h2 class="sidebar-text">{{ t(group.label) }}</h2>
                    <router-link v-for="item in group.items" :key="item[0]" :to="{ name:item[0] }" class="sidebar-link"
                      :aria-label="t(item[1])" :title="collapsedTitle(item[1])">
                      <component :is="item[2]" aria-hidden="true" /><span class="sidebar-text">{{ t(item[1]) }}</span>
                    </router-link>
                  </section>
                  <router-link v-if="admin && !adminArea" :to="{ name:'models' }" class="sidebar-link administration-link"
                    :aria-label="t('workspace.administration')" :title="collapsedTitle('workspace.administration')">
                    <OptionsOutline aria-hidden="true" /><span class="sidebar-text">{{ t('workspace.administration') }}</span>
                  </router-link>
                  <div ref="sidebarEnd" class="sidebar-end" aria-hidden="true"></div>
                </nav>
              </NScrollbar>
            </div>
            <div class="sidebar-profile">
              <NPopover v-model:show="profileOpen" :placement="direction === 'rtl' ? 'top-end' : 'top-start'"
                :show-arrow="false" :to="false" trigger="click" content-class="account-menu-content">
                <template #trigger>
                  <button ref="profileTrigger" type="button" class="profile-button" :aria-expanded="profileOpen"
                    :aria-controls="profileOpen ? 'workspace-account-menu' : undefined" :aria-label="t('workspace.accountMenu', { name:user?.username ?? '' })" :title="collapsedTitle('workspace.profileMenu')">
                    <span class="avatar" aria-hidden="true">{{ initials }}</span>
                    <strong class="sidebar-text" dir="auto">{{ user?.username }}</strong>
                    <ChevronUpOutline class="sidebar-text profile-chevron" aria-hidden="true" />
                  </button>
                </template>
                <div id="workspace-account-menu" class="account-menu" :aria-label="t('workspace.profileMenu')" role="group">
                  <router-link :to="{ name:'profile' }" class="sidebar-link account-action" @click="profileOpen = false">
                    <PersonOutline aria-hidden="true" />{{ t('nav.profile') }}
                  </router-link>
                  <div class="account-preferences">
                    <div class="account-field">
                      <label for="workspace-theme">{{ t('workspace.theme') }}</label>
                      <span class="account-select">
                        <select id="workspace-theme" v-model="theme">
                          <option v-for="value in themes" :key="value" :value="value">{{ t('workspace.' + value) }}</option>
                        </select>
                        <ChevronDownOutline aria-hidden="true" />
                      </span>
                    </div>
                    <div class="account-field">
                      <label for="workspace-language">{{ t('locale.label') }}</label>
                      <span class="account-select">
                        <select id="workspace-language" :value="locale" @change="changeLocale">
                          <option v-for="value in languages" :key="value" :value="value">{{ t('locale.' + value) }}</option>
                        </select>
                        <ChevronDownOutline aria-hidden="true" />
                      </span>
                    </div>
                  </div>
                  <button type="button" class="sidebar-link account-action" @click="handleLogout">
                    <LogOutOutline aria-hidden="true" />{{ t('nav.logout') }}
                  </button>
                </div>
              </NPopover>
            </div>
          </aside>
          <main id="main-content" class="workspace-main" :class="{ 'chat-main': chatArea }" :inert="menuOpen" tabindex="-1">
            <slot />
          </main>
        </div>
      </n-dialog-provider>
    </n-message-provider>
  </n-config-provider>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { darkTheme, NConfigProvider, NMessageProvider, NDialogProvider, NPopover, NScrollbar } from 'naive-ui'
import type { Component } from 'vue'
import {
  AddOutline, AnalyticsOutline, ArrowUndoOutline, CalendarOutline, ChatbubblesOutline,
  CheckboxOutline, ChevronBackOutline, ChevronDownOutline, ChevronForwardOutline, ChevronUpOutline, CloseOutline, CloudUploadOutline,
  CodeSlashOutline, ConstructOutline, CreateOutline, DocumentsOutline, ExtensionPuzzleOutline,
  FolderOutline, GridOutline, HardwareChipOutline, KeyOutline, LogOutOutline, MailOutline,
  MenuOutline, OptionsOutline, PersonOutline, PeopleOutline, PulseOutline, RadioOutline, ServerOutline, SettingsOutline,
} from '@vicons/ionicons5'
import { api, currentUser, clearTokens, clearWorkspaceDrafts } from '../api'
import { useLocale } from '../composables/useLocale'
import { useSkillStatus } from '../composables/useSkillStatus'
import { workspaceAPI } from '../workspaceApi'
import logoUrl from '../assets/logo.svg'
import '../workspace.css'

const { t } = useI18n()
const { direction, locale, setLocale } = useLocale()
const route = useRoute()
const router = useRouter()
const initialOwner = currentUser()?.user_id
const user = computed(() => currentUser())
const admin = computed(() => user.value?.role === 'admin')
const adminArea = computed(() => route.meta.admin)
const chatArea = computed(() => route.meta.chat === true)
const initials = computed(() => user.value?.username?.slice(0, 2).toUpperCase() || 'I')
const sidebarKey = 'iulita.workspace.sidebarCollapsed'
const collapsed = ref(localStorage.getItem(sidebarKey) === 'true')
watch(collapsed, value => localStorage.setItem(sidebarKey, String(value)))
const themeKey = 'iulita.workspace.theme'
const savedTheme = localStorage.getItem(themeKey)
const themes = ['light', 'dark', 'system'] as const
const theme = ref<(typeof themes)[number]>(savedTheme === 'dark' || savedTheme === 'system' ? savedTheme : 'light')
const colorQuery = window.matchMedia('(prefers-color-scheme: dark)')
const compactQuery = window.matchMedia('(max-width: 760px)')
const systemDark = ref(colorQuery.matches)
const compact = ref(compactQuery.matches)
const dark = computed(() => theme.value === 'dark' || (theme.value === 'system' && systemDark.value))
const themeOverrides = computed(() => ({ common: dark.value
  ? { primaryColor: '#c4afff', primaryColorHover: '#d3c4ff', primaryColorPressed: '#af95ed', textColorBase: '#f1ecf8', bodyColor: '#1e1a27' }
  : { primaryColor: '#6542bd', primaryColorHover: '#5a38a6', primaryColorPressed: '#512e96', textColorBase: '#272333', bodyColor: '#ffffff' } }))
watch(theme, value => localStorage.setItem(themeKey, value))
const menuOpen = ref(false)
const sidebar = ref<HTMLElement>()
const menuButton = ref<HTMLButtonElement>()
const sidebarEnd = ref<HTMLElement>()
const canScrollDown = ref(false)
let scrollObserver: IntersectionObserver | undefined
const mobileClose = ref<HTMLButtonElement>()
const profileOpen = ref(false)
const profileTrigger = ref<HTMLButtonElement>()
const languages = ['en', 'ru', 'zh', 'es', 'fr', 'he'] as const
function changeLocale(event: Event) {
  void setLocale((event.target as HTMLSelectElement).value)
}
function collapsedTitle(key: string) {
  return collapsed.value && !compact.value ? t(key) : undefined
}
const changeColor = (e: MediaQueryListEvent) => { systemDark.value = e.matches }
function changeWidth(e: MediaQueryListEvent) {
  compact.value = e.matches
  if (!e.matches) closeMenu(false)
}
function closeMenu(restoreFocus = true) {
  profileOpen.value = false
  menuOpen.value = false
  if (restoreFocus) nextTick(() => menuButton.value?.focus())
}
function openMenu() {
  menuOpen.value = true
  nextTick(() => mobileClose.value?.focus())
}
function wrapDrawerFocus(event: KeyboardEvent) {
  if (!menuOpen.value || event.key !== 'Tab' || event.defaultPrevented) return
  const items = sidebar.value?.querySelectorAll<HTMLElement>('a[href], button:not([disabled]), select:not([disabled]), [tabindex="0"]')
  const visible = Array.from(items ?? []).filter(item => item.getClientRects().length > 0)
  const first = visible[0]
  const last = visible[visible.length - 1]
  if (event.shiftKey && document.activeElement === first && last) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && document.activeElement === last && first) {
    event.preventDefault()
    first.focus()
  }
}
function resizeViewport() {
  const visual = window.visualViewport
  const height = compact.value && visual && visual.scale === 1 ? Math.min(window.innerHeight, visual.height) : null
  if (height) document.documentElement.style.setProperty('--workspace-height', `${height}px`)
  else document.documentElement.style.removeProperty('--workspace-height')
}
function syncIdentity(event: StorageEvent) {
  if (event.key !== 'iulita_access_token' && event.key !== null) return
  const active = currentUser()?.user_id
  if (active === initialOwner) return
  clearWorkspaceDrafts()
  window.location.replace(active ? '/chat' : '/login')
}
function handleKeys(event: KeyboardEvent) {
  if (event.key !== 'Escape' || event.defaultPrevented) return
  if (profileOpen.value) {
    profileOpen.value = false
    nextTick(() => profileTrigger.value?.focus())
    return
  }
  if (menuOpen.value) closeMenu()
}
watch(() => route.fullPath, () => {
  profileOpen.value = false
  if (menuOpen.value) {
    closeMenu(false)
    nextTick(() => document.getElementById('main-content')?.focus())
  }
})
onMounted(() => {
  colorQuery.addEventListener('change', changeColor)
  compactQuery.addEventListener('change', changeWidth)
  window.visualViewport?.addEventListener('resize', resizeViewport)
  window.addEventListener('resize', resizeViewport)
  resizeViewport()
  if (sidebarEnd.value && 'IntersectionObserver' in window) {
    scrollObserver = new IntersectionObserver(([entry]) => { canScrollDown.value = !entry.isIntersecting })
    scrollObserver.observe(sidebarEnd.value)
  }
  document.addEventListener('keydown', handleKeys)
  window.addEventListener('storage', syncIdentity)
})
onUnmounted(() => {
  scrollObserver?.disconnect()
  colorQuery.removeEventListener('change', changeColor)
  compactQuery.removeEventListener('change', changeWidth)
  window.visualViewport?.removeEventListener('resize', resizeViewport)
  window.removeEventListener('resize', resizeViewport)
  document.documentElement.style.removeProperty('--workspace-height')
  document.removeEventListener('keydown', handleKeys)
  window.removeEventListener('storage', syncIdentity)
})
const { isSkillEnabled } = useSkillStatus()
type NavGroup = { label: string; items: readonly (readonly [string, string, Component])[] }
const groups = computed<NavGroup[]>(() => adminArea.value ? [
  { label: 'workspace.configure', items: [
    ['models', 'nav.models', HardwareChipOutline], ['channels', 'nav.channels', RadioOutline],
    ['skills', 'nav.skills', ExtensionPuzzleOutline], ['skill-proposals', 'nav.skillProposals', DocumentsOutline],
    ['setup', 'workspace.setup', ConstructOutline], ['import', 'nav.import', CloudUploadOutline],
  ] },
  { label: 'workspace.operations', items: [
    ['usage', 'nav.usage', AnalyticsOutline], ['skill-stats', 'nav.skillStats', PulseOutline],
    ['agent-jobs', 'nav.agentJobs', CheckboxOutline], ['slack-activity', 'nav.slackActivity', ChatbubblesOutline],
    ['config-debug', 'workspace.configDebug', CodeSlashOutline],
  ] },
  { label: 'workspace.access', items: [
    ['users', 'nav.users', PeopleOutline], ['credentials', 'nav.credentials', KeyOutline],
    ['remote-access', 'nav.remoteAccess', ServerOutline],
  ] },
] : [
  { label: 'workspace.cabinet', items: [
    ['dashboard', 'nav.dashboard', GridOutline], ['facts', 'nav.facts', DocumentsOutline],
    ['insights', 'nav.insights', AnalyticsOutline], ['files', 'nav.files', FolderOutline],
    ['reminders', 'nav.reminders', CalendarOutline],
    ...(isSkillEnabled('tasks') ? [['tasks', 'nav.tasks', CheckboxOutline] as const] : []),
  ] },
  { label: 'workspace.tools', items: [
    ['mcp', 'nav.mcp', ExtensionPuzzleOutline], ['secretary', 'nav.secretary', MailOutline],
    ['diagnostics', 'nav.diagnostics', PulseOutline], ['settings', 'nav.settings', SettingsOutline],
  ] },
])
async function handleLogout() {
  try {
    const system = await api.getSystem()
    if (system.workspace_enabled) await workspaceAPI.logout()
  } catch { /* local sign-out remains available when the server is unreachable */ }
  clearTokens()
  router.push({ name:'login' })
}
</script>
