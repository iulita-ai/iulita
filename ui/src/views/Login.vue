<template>
  <n-config-provider :theme="dark ? darkTheme : null" :theme-overrides="themeOverrides">
    <n-message-provider>
      <div class="login-container" :class="{ 'is-dark': dark }">
        <n-card class="login-card">
          <template #header>
            <div class="login-brand"><img :src="logo" alt=""><span>Iulita.ai</span></div>
          </template>
          <n-form @submit.prevent="handleLogin">
            <n-form-item :label="t('login.username')">
              <n-input v-model:value="username" :placeholder="t('login.username')" :disabled="loading" @keydown.enter="handleLogin" />
            </n-form-item>
            <n-form-item :label="t('login.password')">
              <n-input v-model:value="password" type="password" :placeholder="t('login.password')" :disabled="loading" show-password-on="click" @keydown.enter="handleLogin" />
            </n-form-item>
            <n-button type="primary" block :loading="loading" @click="handleLogin">
              {{ $t('login.signIn') }}
            </n-button>
            <n-alert v-if="error" type="error" style="margin-top: 12px" :title="error" />
          </n-form>

          <template v-if="mustChangePassword">
            <n-divider />
            <n-text type="warning">{{ $t('login.mustChangePassword') }}</n-text>
            <n-form style="margin-top: 12px" @submit.prevent="handleChangePassword">
              <n-form-item :label="t('login.newPassword')">
                <n-input v-model:value="newPassword" type="password" :placeholder="t('login.newPasswordHint')" show-password-on="click" />
              </n-form-item>
              <n-form-item :label="t('login.confirmPassword')">
                <n-input v-model:value="confirmPassword" type="password" :placeholder="t('login.confirmPasswordHint')" show-password-on="click" @keydown.enter="handleChangePassword" />
              </n-form-item>
              <n-button type="warning" block :loading="changingPassword" @click="handleChangePassword">
                {{ $t('login.changePassword') }}
              </n-button>
              <n-alert v-if="changeError" type="error" style="margin-top: 12px" :title="changeError" />
            </n-form>
          </template>
        </n-card>
      </div>
    </n-message-provider>
  </n-config-provider>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { darkTheme, NConfigProvider, NMessageProvider, NCard, NForm, NFormItem, NInput, NButton, NAlert, NDivider, NText } from 'naive-ui'
import { api, setTokens, clearTokens, isAdmin } from '../api'
import { workspaceLogin, WorkspaceError } from '../workspaceApi'
import logo from '../assets/logo.svg'

const selectedTheme = localStorage.getItem('iulita.workspace.theme')
const dark = selectedTheme === 'dark' || selectedTheme === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches
const themeOverrides = { common: dark
  ? { primaryColor:'#c4afff',primaryColorHover:'#d3c4ff' }
  : { primaryColor:'#6542bd',primaryColorHover:'#5a38a6',primaryColorPressed:'#512e96' } }
const { t } = useI18n()
const router = useRouter()
const route = useRoute()

const username = ref('')
const password = ref('')
const loading = ref(false)
const error = ref('')
const mustChangePassword = ref(false)

const newPassword = ref('')
const confirmPassword = ref('')
const changingPassword = ref(false)
const changeError = ref('')

async function redirectAfterLogin() {
  const admin = isAdmin()
  if (admin) {
    const sys = await api.getSystem().catch(() => undefined)
    if (sys?.setup_mode || sys?.wizard_completed === false) {
      router.push('/setup')
      return
    }
  }
  const next = route?.query?.next
  const target = typeof next === 'string' && next.startsWith('/') && !next.startsWith('//') && !next.includes('\\')
    ? router.resolve(next) : undefined
  router.push(target?.name && target.name !== 'login' && (!target.meta.admin || admin) ? target.fullPath : '/')
}

async function login(username: string, password: string) {
  const supported = await api.getSystem().then(sys => sys.workspace_enabled === true).catch(() => false)
  return supported ? workspaceLogin(username, password) : api.login(username, password)
}

async function handleLogin() {
  if (loading.value) return
  if (!username.value || !password.value) {
    error.value = t('login.usernameRequired')
    return
  }
  loading.value = true
  error.value = ''
  try {
    const resp = await login(username.value, password.value)
    setTokens(resp.access_token, resp.refresh_token)
    if (resp.must_change_password) {
      mustChangePassword.value = true
    } else {
      await redirectAfterLogin()
    }
  } catch (e: any) {
    error.value = (e instanceof WorkspaceError && e.status === 401 || e.message?.includes('401')) ? t('login.invalidCredentials') : t('login.loginFailed')
    clearTokens()
  } finally {
    loading.value = false
  }
}

async function handleChangePassword() {
  if (newPassword.value.length < 6) {
    changeError.value = t('login.passwordTooShort')
    return
  }
  if (newPassword.value !== confirmPassword.value) {
    changeError.value = t('login.passwordMismatch')
    return
  }
  changingPassword.value = true
  changeError.value = ''
  try {
    await api.changePassword(password.value, newPassword.value)
    // Re-login with new password to get fresh tokens
    const resp = await login(username.value, newPassword.value)
    setTokens(resp.access_token, resp.refresh_token)
    await redirectAfterLogin()
  } catch (e: any) {
    changeError.value = t('login.changePasswordFailed')
  } finally {
    changingPassword.value = false
  }
}
</script>

<style scoped>
.login-container {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 100vh;
  min-height: 100dvh;
  box-sizing: border-box;
  background: #f6f4fa;
  padding: 16px;
}
.login-container.is-dark { background:#1e1a27; }
.login-card { width: min(100%, 380px); }
.login-brand { display:flex; align-items:center; gap:9px; font-size:26px; font-weight:700; letter-spacing:-.04em; }
.login-brand img { width:38px; height:38px; }
@media (max-width:760px) { .login-card :deep(input) { font-size:16px; } .login-card :deep(button) { min-height:44px; } }
</style>
