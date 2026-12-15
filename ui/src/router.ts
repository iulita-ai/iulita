import { createRouter, createWebHistory } from 'vue-router'
import { ensureFreshAccessToken, isAdmin } from './api'

const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/diagnostics', name: 'diagnostics', component: () => import('./views/Diagnostics.vue') },
    {
      path: '/login',
      name: 'login',
      component: () => import('./views/Login.vue'),
      meta: { public: true },
    },
    {
      path: '/overview',
      name: 'dashboard',
      component: () => import('./views/Dashboard.vue'),
    },
    {
      path: '/mcp',
      name: 'mcp',
      component: () => import('./views/MCP.vue'),
      props: route => ({ authorize: route.query.authorize, authorized: route.query.authorized }),
    },
 {
 path: '/facts',
      name: 'facts',
      component: () => import('./views/Facts.vue'),
    },
    {
      path: '/insights',
      name: 'insights',
      component: () => import('./views/Insights.vue'),
    },
    {
      path: '/reminders',
      name: 'reminders',
      component: () => import('./views/Reminders.vue'),
    },
    {
      path: '/profile',
      name: 'profile',
      component: () => import('./views/TechFacts.vue'),
    },
    {
      path: '/admin/usage', alias: '/usage',
      name: 'usage',
      component: () => import('./views/Usage.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/skill-stats', alias: '/skill-stats',
      name: 'skill-stats',
      component: () => import('./views/SkillStats.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/skill-proposals', alias: '/skill-proposals',
      name: 'skill-proposals',
      component: () => import('./views/SkillProposals.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/models', alias: '/models',
      name: 'models',
      component: () => import('./views/Models.vue'),
      meta: { admin: true },
    },
    {
      path: '/settings',
      name: 'settings',
      component: () => import('./views/Settings.vue'),
    },
    {
      path: '/admin/users', alias: '/users',
      name: 'users',
      component: () => import('./views/Users.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/channels', alias: '/channels',
      name: 'channels',
      component: () => import('./views/Channels.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/remote-access', alias: '/remote-access',
      name: 'remote-access',
      component: () => import('./views/RemoteAccess.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/credentials', alias: '/credentials',
      name: 'credentials',
      component: () => import('./views/Credentials.vue'),
      meta: { admin: true },
    },
    {
      path: '/secretary',
      name: 'secretary',
      component: () => import('./views/Secretary.vue'),
      // Every authenticated owner sees only their own Business connections.
    },
    {
      path: '/files',
      name: 'files',
      component: () => import('./views/Files.vue'),
      // Available to every authenticated user: artifacts are owner-scoped.
    },
    {
      path: '/admin/agent-jobs', alias: '/agent-jobs',
      name: 'agent-jobs',
      component: () => import('./views/AgentJobs.vue'),
      meta: { admin: true },
    },
    { path: '/', redirect: { name: 'chat' } },
    { path: '/chat', name: 'chat', meta: { chat: true }, component: () => import('./views/WorkspaceChat.vue') },
    { path: '/chats', name: 'chats', meta: { chat: true }, component: () => import('./views/WorkspaceChat.vue') },
    { path: '/chat/new', name: 'chat-new', meta: { chat: true }, component: () => import('./views/WorkspaceChat.vue') },
    { path: '/chat/history', name: 'chat-history', meta: { chat: true }, component: () => import('./views/WorkspaceChat.vue') },
    { path: '/chat/legacy', name: 'chat-legacy', component: () => import('./views/Chat.vue') },
    { path: '/chat/:conversationId', name: 'conversation', meta: { chat: true }, component: () => import('./views/WorkspaceChat.vue') },
    {
      path: '/tasks',
      name: 'tasks',
      component: () => import('./views/Tasks.vue'),
    },
    {
      path: '/setup',
      name: 'setup',
      component: () => import('./views/Setup.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/skills', alias: '/skills',
      name: 'skills',
      component: () => import('./views/ExternalSkills.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/config-debug', alias: '/config-debug',
      name: 'config-debug',
      component: () => import('./views/ConfigDebug.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/import', alias: '/import',
      name: 'import',
      component: () => import('./views/Import.vue'),
      meta: { admin: true },
    },
    {
      path: '/admin/slack-activity', alias: '/slack-activity',
      name: 'slack-activity',
      component: () => import('./views/SlackActivity.vue'),
      meta: { admin: true },
    },
  ],
})

router.beforeEach(async (to, _from, next) => {
  if (to.meta.public) {
    next()
    return
  }
  if (!await ensureFreshAccessToken()) {
    next({ name: 'login', query: { next: to.fullPath } })
    return
  }
  if (to.meta.admin && !isAdmin()) {
    next({ name: 'dashboard' })
    return
  }
  next()
})

export default router
