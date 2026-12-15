<template>
  <n-space vertical :size="20" class="mcp-page">
    <header class="mcp-header">
      <div>
        <h1>{{ t("mcp.title") }}</h1>
        <p>{{ t("mcp.subtitle") }}</p>
      </div>
      <n-space>
        <n-button :loading="loading" @click="load()">{{
          t("mcp.refresh")
        }}</n-button>
        <n-button v-if="!oauthLink" type="primary" @click="newDraft">{{
          t("mcp.add")
        }}</n-button>
        <a v-else-if="!selected" href="/mcp" class="mcp-settings-link">{{
          t("mcp.allSettings")
        }}</a>
      </n-space>
    </header>
    <n-alert v-if="error" type="error" role="alert">{{ error }}</n-alert>
    <n-alert v-if="loaded && !snapshot.enabled" type="warning">{{
      t("mcp.disabledHint")
    }}</n-alert>
    <n-space v-if="!oauthLink && isAdmin()" align="center"
      ><n-switch
        :value="snapshot.enabled"
        :disabled="busy || !loaded"
        :aria-label="t('mcp.globalEnabled')"
        @update:value="setEnabled"
      /><span>{{ t("mcp.globalEnabled") }}</span></n-space
    >
    <n-alert
      v-if="(oauthLink || oauthCallback) && loaded && !selected && !selecting"
      :type="authorize === 'select' && connections.length ? 'info' : 'warning'"
      role="status"
      >{{ oauthNotice }}</n-alert
    >
    <n-empty
      v-else-if="loaded && !snapshot.connections.length"
      :description="t('mcp.empty')"
    />
    <div class="mcp-workspace">
      <nav
        v-if="connections.length"
        class="mcp-connections"
        :aria-label="t('mcp.title')"
      >
        <button
          v-for="c in connections"
          :key="c.id"
          class="mcp-row"
          :class="{ selected: selected?.id === c.id }"
          :aria-current="selected?.id === c.id ? 'true' : undefined"
          :disabled="busy"
          @click="select(c.id)"
        >
          <strong>{{ c.label }}</strong><span>{{
            t(`mcp.domain.${c.data_domain}`)
          }}</span>
          <span>{{ status(c) }}</span>
        </button>
      </nav>
      <section
        v-if="selected"
        ref="connectionPanel"
        class="mcp-details"
        :aria-label="selected.label"
      >
        <n-space vertical :size="16">
          <div v-if="!oauthLink">
            <h2>{{ selected.label }}</h2>
            <n-text depth="3">{{
              selected.transport === "stdio"
                ? selected.profile
                : selected.endpoint
            }}</n-text>
          </div>
          <n-space v-if="!oauthLink"
            ><n-tag
              :type="
                snapshot.enabled &&
                selected.desired_state === 'enabled' &&
                selected.runtime_state === 'ready'
                  ? 'success'
                  : 'default'
              "
              >{{ status(selected) }}</n-tag
            ><n-tag>{{ t(`mcp.domain.${selected.data_domain}`) }}</n-tag
            ><n-text depth="3">{{
              t(`mcp.auth.${selected.auth_mode}`, selected.auth_mode)
            }}</n-text></n-space
          >
          <n-alert
            v-if="
              selected.error_code !== 'auth_required' &&
              ['expired', 'refresh_failed', 'revoked'].includes(
                selected.auth_state,
              )
            "
            type="warning"
            >{{ t("mcp.authAttention") }}</n-alert
          >
          <n-alert v-if="!oauthLink && selected.error_code" type="warning">
            <n-space vertical align="start">
              {{ connectionError }}
              <n-button
                v-if="
                  selected.error_code === 'auth_required' ||
                  (selected.error_code === 'discovery_failed' &&
                    selected.auth_mode === 'none')
                "
                @click="showAccess"
                >{{ t("mcp.setupAccess") }}</n-button
              >
            </n-space>
          </n-alert>
          <n-alert
            v-else-if="readyToConnect"
            type="success"
            role="status"
            class="mcp-oauth-confirm"
          >
            <n-space vertical align="start">
              {{ t("mcp.oauthAuthorized") }}
              <n-button
                type="primary"
                :disabled="busy"
                @click="act('connect')"
                >{{ t("mcp.connect") }}</n-button
              >
            </n-space>
          </n-alert>
          <n-space v-if="!oauthLink">
            <n-button :disabled="busy" @click="edit">{{
              t("mcp.edit")
            }}</n-button>
            <n-button
              :disabled="busy || !snapshot.enabled"
              @click="act('check')"
              >{{ t("mcp.check") }}</n-button
            >
            <n-button
              v-if="!readyToConnect && !fastmailReady"
              type="primary"
              :disabled="busy || !snapshot.enabled || originBlocked"
              @click="
                act(
                  selected.desired_state === 'enabled'
                    ? 'reconnect'
                    : 'connect',
                )
              "
              >{{
                t(
                  selected.desired_state === "enabled"
                    ? "mcp.reconnect"
                    : "mcp.connect",
                )
              }}</n-button
            >
            <n-button
              :disabled="busy || selected.desired_state !== 'enabled'"
              @click="act('disconnect')"
              >{{ t("mcp.disconnect") }}</n-button
            >
          </n-space>
          <n-tabs v-model:value="activeTab" type="line">
            <n-tab-pane
              v-for="kind in oauthLink ? [] : ['tool', 'resource', 'prompt']"
              :key="kind"
              :name="kind"
              :tab="t(`mcp.kind.${kind}`)"
            >
              <n-space vertical>
                <n-alert type="info">{{ t("mcp.permissionsHint") }}</n-alert>
                <n-empty
                  v-if="!items(kind).length"
                  :description="t('mcp.catalogEmpty')"
                />
                <article
                  v-for="item in items(kind)"
                  :key="item.id"
                  class="mcp-item"
                >
                  <n-space justify="space-between" align="center"
                    ><strong>{{ item.title || item.name }}</strong
                    ><n-tag :type="item.allowed ? 'success' : 'warning'">{{
                      t(item.allowed ? "mcp.allowed" : "mcp.reviewRequired")
                    }}</n-tag></n-space
                  >
                  <p>{{ item.description }}</p>
                  <n-alert v-if="item.error_code" type="warning"
                    >{{ t("mcp.unsupported") }} ({{ item.error_code }})</n-alert
                  >
                  <details>
                    <summary>{{ t("mcp.descriptor") }}</summary>
                    <pre>{{ JSON.stringify(item.descriptor, null, 2) }}</pre>
                  </details>
                  <n-space align="center">
                    <n-select
                      :value="item.effect"
                      :options="effectOptions"
                      style="width: 160px"
                      :aria-label="t('mcp.effect')"
                      :disabled="busy"
                      @update:value="
                        (value) => review(item, item.allowed, value)
                      "
                    />
                    <n-button
                      :disabled="busy || !!item.error_code"
                      @click="review(item, !item.allowed, item.effect)"
                      >{{
                        t(item.allowed ? "mcp.forbid" : "mcp.allow")
                      }}</n-button
                    >
                    <n-button
                      :disabled="
                        busy ||
                        !item.allowed ||
                        selected.desired_state !== 'enabled' ||
                        selected.runtime_state !== 'ready' ||
                        !snapshot.enabled
                      "
                      @click="openCall(item)"
                      >{{ t("mcp.run") }}</n-button
                    >
                  </n-space>
                </article>
              </n-space>
            </n-tab-pane>
            <n-tab-pane name="auth" :tab="t('mcp.access')">
              <n-space vertical>
                <section
                  v-if="selected.transport === 'http'"
                  ref="oauthPanel"
                  class="mcp-oauth"
                >
                  <h2 v-if="oauthLink">{{ selected.label }}</h2>
                  <h3 v-if="!fastmail">OAuth</h3>
                  <div class="mcp-oauth-target">
                    <n-text depth="3">{{ selected.endpoint }}</n-text>
                  </div>
                  <n-alert v-if="originBlocked" type="warning">{{
                    t("mcp.oauthBlocked")
                  }}</n-alert>
                  <n-alert v-else-if="!snapshot.enabled" type="warning">{{
                    t("mcp.disabledHint")
                  }}</n-alert>
                  <form
                    v-if="fastmail"
                    class="mcp-form mcp-fastmail"
                    autocomplete="off"
                    @submit.prevent="saveFastmail"
                  >
                    <n-alert
                      v-if="fastmailReady"
                      class="mcp-fastmail-confirm"
                      type="success"
                      role="status"
                    >
                      <n-space vertical align="start">
                        {{ t("mcp.fastmailSaved") }}
                        <n-button
                          attr-type="button"
                          type="primary"
                          :disabled="busy"
                          @click="act('connect')"
                          >{{ t("mcp.connect") }}</n-button
                        >
                      </n-space>
                    </n-alert>
                    <n-alert
                      v-else-if="oauthLink && fastmailConnected"
                      type="success"
                      role="status"
                      >{{ t("mcp.fastmailConnected") }}</n-alert
                    >
                    <n-alert
                      v-else-if="
                        oauthLink &&
                        selected.auth_mode === 'bearer' &&
                        selected.error_code
                      "
                      type="warning"
                    >
                      {{ connectionError }}
                    </n-alert>
                    <div class="mcp-fastmail-help">
                      <a
                        href="https://www.fastmail.help/hc/en-us/articles/5254602856719-API-tokens"
                        target="_blank"
                        rel="noreferrer noopener"
                        >{{ t("mcp.fastmailHelp") }}</a
                      >
                      <span lang="en" dir="ltr"
                        >Settings → Privacy &amp; Security → Manage API tokens →
                        New API token → Type MCP</span
                      >
                    </div>
                    <label>
                      {{ t("mcp.fastmailToken") }}
                      <n-input
                        v-model:value="fastmailToken"
                        type="password"
                        :input-props="{
                          autocomplete: 'off',
                          autocapitalize: 'none',
                          autocorrect: 'off',
                          spellcheck: false,
                          'aria-label': t('mcp.fastmailToken'),
                        }"
                        :disabled="busy || !accessAllowed"
                        :placeholder="t('mcp.fastmailToken')"
                      />
                      <n-text depth="3">{{ t("mcp.fastmailHint") }}</n-text>
                    </label>
                    <n-alert v-if="fastmailError" type="error" role="alert">{{
                      t(fastmailError)
                    }}</n-alert>
                    <n-button
                      attr-type="submit"
                      type="primary"
                      :disabled="!canSaveFastmail"
                      >{{ t("mcp.saveAccess") }}</n-button
                    >
                  </form>
                  <form
                    class="mcp-form"
                    autocomplete="off"
                    @submit.prevent="startOAuth"
                  >
                    <span v-if="accessAllowed && !manualOAuth && !fastmail">{{
                      t("mcp.oauthHint")
                    }}</span>
                    <n-alert v-if="oauthFailed" type="error" role="alert">{{
                      t("mcp.oauthFailed")
                    }}</n-alert>
                    <details :open="manualOAuth">
                      <summary @click.prevent="toggleOAuth">
                        {{
                          t(
                            fastmail
                              ? "mcp.fastmailRegistered"
                              : "mcp.oauthManual",
                          )
                        }}
                      </summary>
                      <div class="mcp-form">
                        <n-alert
                          v-if="manualRequired"
                          type="info"
                          role="status"
                          >{{ t("mcp.oauthManualRequired") }}</n-alert
                        >
                        <span v-if="fastmail"
                          >{{ t("mcp.issuer") }} · {{ fastmailIssuer }}</span
                        >
                        <label v-else
                          >{{ t("mcp.issuer")
                          }}<n-input
                            v-model:value="issuer"
                            :aria-label="t('mcp.issuer')"
                            :placeholder="t('mcp.issuer')" /></label
                        ><label
                          >Client ID<n-input
                            v-model:value="clientID"
                            placeholder="Client ID"
                            aria-label="Client ID"
                        /></label>
                        <span v-if="fastmail"
                          >{{ t("mcp.scopes") }} · {{ fastmailScope }}</span
                        >
                        <label v-else
                          >{{ t("mcp.scopes")
                          }}<n-input
                            v-model:value="scopes"
                            :aria-label="t('mcp.scopes')"
                            :placeholder="t('mcp.scopes')"
                        /></label>
                      </div>
                    </details>
                    <n-button
                      v-if="!fastmail || manualOAuth"
                      attr-type="submit"
                      type="primary"
                      :disabled="!canSignIn"
                      >{{ t("mcp.signIn") }}</n-button
                    >
                  </form>
                </section>
                <n-alert v-if="!oauthLink && !fastmail" type="info">{{
                  t("mcp.secretHint")
                }}</n-alert>
                <form
                  v-if="!oauthLink && !fastmail"
                  @submit.prevent="saveCredential"
                  class="mcp-form"
                  autocomplete="off"
                >
                  <label
                    >{{ t("mcp.authMode")
                    }}<n-select
                      v-model:value="authMode"
                      :options="authOptions"
                      :aria-label="t('mcp.authMode')"
                      :placeholder="t('mcp.authMode')"
                  /></label>
                  <label v-if="authMode === 'bearer'"
                    >{{ t("mcp.token")
                    }}<n-input
                      v-model:value="token"
                      type="password"
                      autocomplete="new-password"
                      :aria-label="t('mcp.token')"
                      :placeholder="t('mcp.token')"
                  /></label>
                  <label v-if="authMode === 'headers'"
                    >{{ t("mcp.headers")
                    }}<n-input
                      v-model:value="headers"
                      type="textarea"
                      :aria-label="t('mcp.headers')"
                      :placeholder="t('mcp.headers')"
                  /></label>
                  <n-button attr-type="submit" :loading="busy">{{
                    t("mcp.saveAccess")
                  }}</n-button>
                </form>
                <a v-if="oauthLink" href="/mcp" class="mcp-settings-link">{{
                  t("mcp.allSettings")
                }}</a>
                <n-space v-else
                  ><n-button :disabled="busy" @click="danger('revoke_auth')">{{
                    t("mcp.revoke")
                  }}</n-button
                  ><n-button
                    type="error"
                    :disabled="busy"
                    @click="danger('delete')"
                    >{{ t("mcp.delete") }}</n-button
                  ></n-space
                >
              </n-space>
            </n-tab-pane>
          </n-tabs>
        </n-space>
      </section>
    </div>
    <section v-if="!oauthLink && plans.length" :aria-label="t('mcp.approvals')">
      <h2>{{ t("mcp.approvals") }}</h2>
      <n-space vertical
        ><n-card v-for="p in plans" :key="p.id" size="small">
          <pre>{{ p.preview }}</pre>
          <details open>
            <summary>{{ t("mcp.arguments") }}</summary>
            <pre>{{ JSON.stringify(p.call.arguments, null, 2) }}</pre>
          </details>
          <n-text depth="3"
            >{{ t("mcp.expires") }}
            {{ new Date(p.expires_at).toLocaleString(locale) }}</n-text
          ><n-space
            ><n-button :disabled="busy" @click="decision(p, false)">{{
              t("mcp.reject")
            }}</n-button
            ><n-button
              type="primary"
              :disabled="busy || !snapshot.enabled"
              @click="decision(p, true)"
              >{{ t("mcp.approve") }}</n-button
            ></n-space
          ></n-card
        ></n-space
      >
    </section>
    <section v-if="!oauthLink && snapshot.executions.length">
      <h2>{{ t("mcp.history") }}</h2>
      <article v-for="x in snapshot.executions" :key="x.id" class="mcp-item">
        <n-space justify="space-between"
          ><strong>{{ connectionLabel(x.connection_id) }}</strong
          ><n-tag>{{ t(`mcp.execution.${x.state}`, x.state) }}</n-tag></n-space
        ><small>{{ new Date(x.created_at).toLocaleString(locale) }}</small
        ><n-alert v-if="x.state === 'unknown_outcome'" type="warning">{{
          t("mcp.unknown")
        }}</n-alert
        ><n-alert v-if="x.state === 'result_unavailable'" type="warning">{{
          t("mcp.resultUnavailable")
        }}</n-alert
        ><n-space
          ><n-button
            v-if="
              ['running', 'dispatching', 'cancel_requested'].includes(x.state)
            "
            :disabled="busy"
            @click="cancel(x.id)"
            >{{ t("mcp.cancelOperation") }}</n-button
          ><n-button
            v-if="x.artifact_id"
            :disabled="busy"
            @click="output(x.artifact_id)"
            >{{ t("mcp.output") }}</n-button
          ></n-space
        >
      </article>
    </section>
    <n-modal
      v-model:show="showCreate"
      preset="card"
      :title="t(editing ? 'mcp.edit' : 'mcp.add')"
      class="mcp-modal"
    >
      <form @submit.prevent="create" class="mcp-form">
        <n-alert v-if="error" type="error" role="alert">{{ error }}</n-alert>
        <label
          >{{ t("mcp.name")
          }}<n-input
            v-model:value="draft.label"
            maxlength="120"
            :aria-label="t('mcp.name')"
            :placeholder="t('mcp.name')"
        /></label>
        <label
          >{{ t("mcp.transport")
          }}<n-select
            v-model:value="draft.transport"
            :options="transportOptions"
            :aria-label="t('mcp.transport')"
            :placeholder="t('mcp.transport')"
        /></label>
        <label v-if="draft.transport === 'stdio'"
          >{{ t("mcp.profile")
          }}<n-input
            v-model:value="draft.profile"
            :aria-label="t('mcp.profile')"
            :placeholder="t('mcp.profile')"
        /></label>
        <label v-else
          >{{ t("mcp.endpoint")
          }}<n-input
            v-model:value="draft.endpoint"
            placeholder="https://example.org/mcp"
            :aria-label="t('mcp.endpoint')"
        /></label>
        <label
          >{{ t("mcp.dataDomain")
          }}<n-select
            v-model:value="draft.data_domain"
            :options="domainOptions"
            :aria-label="t('mcp.dataDomain')"
            :placeholder="t('mcp.dataDomain')"
        /></label>
        <label
          >{{ t("mcp.results")
          }}<n-select
            v-model:value="draft.result_mode"
            :options="resultOptions"
            :aria-label="t('mcp.results')"
            :placeholder="t('mcp.results')"
        /></label>
        <n-alert type="info">{{
          t(editing ? "mcp.editHint" : "mcp.draftHint")
        }}</n-alert>
        <n-button
          type="primary"
          attr-type="submit"
          :loading="busy"
          :disabled="
            !draft.label ||
            (draft.transport === 'http' ? !draft.endpoint : !draft.profile) ||
            !draft.data_domain
          "
          >{{ t(editing ? "mcp.save" : "mcp.saveDraft") }}</n-button
        >
      </form>
    </n-modal>
    <n-modal
      v-model:show="showCall"
      preset="card"
      :title="t('mcp.reviewCall')"
      class="mcp-modal"
      ><form class="mcp-form" @submit.prevent="prepare">
        <n-alert v-if="error" type="error" role="alert">{{ error }}</n-alert>
        <p>{{ callItem?.title || callItem?.name }}</p>
        <label
          >{{ t("mcp.arguments")
          }}<n-input
            v-model:value="argumentsJSON"
            type="textarea"
            :autosize="{ minRows: 6, maxRows: 18 }"
            :aria-label="t('mcp.arguments')"
            :placeholder="t('mcp.arguments')" /></label
        ><n-alert type="info">{{ t("mcp.prepareHint") }}</n-alert
        ><n-button attr-type="submit" type="primary" :loading="busy">{{
          t("mcp.prepare")
        }}</n-button>
      </form></n-modal
    >
    <n-modal
      v-model:show="showOutput"
      preset="card"
      :title="t('mcp.output')"
      class="mcp-modal"
    >
      <pre>{{ resultOutput }}</pre>
    </n-modal>
  </n-space>
</template>

<script setup lang="ts">
import { ref, computed, nextTick, onMounted, onUnmounted, watch } from "vue";
import type { LocationQueryValue } from "vue-router";
import { useI18n } from "vue-i18n";
import {
  NAlert,
  NButton,
  NCard,
  NEmpty,
  NInput,
  NModal,
  NSelect,
  NSpace,
  NSwitch,
  NTabPane,
  NTabs,
  NTag,
  NText,
  useDialog,
  useThemeVars,
} from "naive-ui";
import { isAdmin, mcpAPI } from "../api";
import type { MCPConnection, MCPItem, MCPPlan, MCPSnapshot } from "../mcp";
const props = defineProps<{
  authorize?: LocationQueryValue | LocationQueryValue[];
  authorized?: LocationQueryValue | LocationQueryValue[];
}>();
const oauthLink = computed(() => props.authorize !== undefined);
const oauthCallback = computed(
  () => !oauthLink.value && props.authorized !== undefined,
);
const activeTab = ref("tool");
const connectionPanel = ref<HTMLElement | null>(null);
const oauthPanel = ref<HTMLElement | null>(null);
const manualOAuth = ref(false);
const manualRequired = ref(false);
const oauthFailed = ref(false);
const { t, locale } = useI18n();
const dialog = useDialog();
const theme = useThemeVars();
const snapshot = ref<MCPSnapshot>({
  enabled: false,
  connections: [],
  executions: [],
});
const selected = ref<MCPConnection | null>(null),
  plans = ref<MCPPlan[]>([]);
const fastmailIssuer = "https://api.fastmail.com";
const fastmailScope = "https://www.fastmail.com/dev/mcp";
function isFastmail(c: MCPConnection | null) {
  return (
    c?.transport === "http" && c.endpoint === "https://api.fastmail.com/mcp"
  );
}
const fastmail = computed(() => isFastmail(selected.value));
const connectionError = computed(() => {
  if (selected.value?.error_code !== "auth_required")
    return t("mcp.connectionFailed");
  return t(
    fastmail.value && selected.value.auth_mode === "bearer"
      ? "mcp.fastmailRejected"
      : "mcp.authRequired",
  );
});
const fastmailToken = ref("");
const fastmailError = ref("");
const connections = computed(() =>
  oauthLink.value
    ? snapshot.value.connections.filter((c) => c.transport === "http")
    : snapshot.value.connections,
);
const oauthNotice = computed(() => {
  if (oauthCallback.value) return t("mcp.oauthUnverified");
  if (!connections.value.length) return t("mcp.oauthEmpty");
  return t(
    props.authorize === "select" ? "mcp.oauthSelect" : "mcp.oauthUnavailable",
  );
});
const error = ref(""),
  loading = ref(false),
  selecting = ref(false),
  loaded = ref(false),
  busy = ref(false);
const showCreate = ref(false),
  showCall = ref(false),
  showOutput = ref(false),
  callItem = ref<MCPItem | null>(null);
const argumentsJSON = ref("{}"),
  resultOutput = ref(""),
  token = ref(""),
  headers = ref("{}"),
  authMode = ref("none"),
  issuer = ref(""),
  clientID = ref(""),
  scopes = ref("");
const originBlocked = computed(
  () =>
    selected.value?.origin_blocked ||
    connections.value.some(
      (c) => c.id === selected.value?.id && c.origin_blocked,
    ),
);
function validOAuth(c: MCPConnection) {
  return (
    c.transport === "http" &&
    c.auth_mode === "oauth" &&
    c.auth_state === "valid"
  );
}
const readyToConnect = computed(
  () =>
    oauthCallback.value &&
    selected.value &&
    selected.value.id === props.authorized &&
    validOAuth(selected.value) &&
    !selected.value.error_code &&
    selected.value.desired_state === "disabled" &&
    !originBlocked.value &&
    snapshot.value.enabled,
);
const accessAllowed = computed(
  () =>
    snapshot.value.enabled &&
    selected.value?.transport === "http" &&
    !originBlocked.value,
);
const canSaveFastmail = computed(
  () =>
    fastmail.value &&
    activeTab.value === "auth" &&
    accessAllowed.value &&
    !busy.value &&
    !loading.value &&
    /^[!-~]{1,16384}$/.test(fastmailToken.value.trim()),
);
const fastmailAuthenticated = computed(
  () =>
    fastmail.value &&
    accessAllowed.value &&
    selected.value?.auth_mode === "bearer" &&
    selected.value.auth_state === "valid" &&
    !selected.value.error_code,
);
const fastmailReady = computed(
  () =>
    fastmailAuthenticated.value &&
    activeTab.value === "auth" &&
    selected.value?.desired_state === "disabled" &&
    !fastmailError.value &&
    !fastmailToken.value,
);
const fastmailConnected = computed(
  () =>
    fastmailAuthenticated.value &&
    selected.value?.desired_state === "enabled" &&
    selected.value.runtime_state === "ready",
);
const canSignIn = computed(
  () =>
    !busy.value &&
    accessAllowed.value &&
    (fastmail.value
      ? manualOAuth.value && !!clientID.value.trim()
      : !manualOAuth.value ||
        (!!issuer.value.trim() && !!clientID.value.trim())),
);
watch([activeTab, accessAllowed], () => {
  if (activeTab.value !== "auth" || !accessAllowed.value)
    fastmailToken.value = "";
});
const callConnection = ref<MCPConnection | null>(null);
let selectionVersion = 0;
let loadVersion = 0;
let disposed = false;
const editing = ref<string | null>(null);
const editRevision = ref(0);
const draft = ref({
  label: "",
  endpoint: "",
  data_domain: null as string | null,
  result_mode: "private",
  transport: "http",
  profile: "",
});
const transportOptions = computed(() => [
  { value: "http", label: t("mcp.remote") },
  ...(snapshot.value.stdio_enabled
    ? [{ value: "stdio", label: t("mcp.local") }]
    : []),
]);
function newDraft() {
  error.value = "";
  editing.value = null;
  draft.value = {
    label: "",
    endpoint: "",
    data_domain: null,
    result_mode: "private",
    transport: "http",
    profile: "",
  };
  showCreate.value = true;
}
function edit() {
  const c = selected.value!;
  editing.value = c.id;
  editRevision.value = c.revision;
  draft.value = {
    label: c.label,
    endpoint: c.endpoint || "",
    data_domain: c.data_domain,
    result_mode: c.result_mode,
    transport: c.transport,
    profile: c.profile || "",
  };
  showCreate.value = true;
}
const domainOptions = computed(() =>
  ["personal", "work", "other"].map((value) => ({
    value,
    label: t(`mcp.domain.${value}`),
  })),
);
const resultOptions = computed(() =>
  ["private", "model"].map((value) => ({
    value,
    label: t(`mcp.result.${value}`),
  })),
);
const effectOptions = computed(() =>
  ["read", "write", "unknown"].map((value) => ({
    value,
    label: t(`mcp.effects.${value}`),
  })),
);
const authOptions = computed(() =>
  (selected.value?.transport === "stdio"
    ? ["none", "bearer"]
    : ["none", "bearer", "headers"]
  ).map((value) => ({
    value,
    label: t(`mcp.auth.${value}`),
  })),
);
function status(c: MCPConnection) {
  if (!snapshot.value.enabled && c.desired_state === "enabled")
    return t("mcp.blocked");
  return c.desired_state === "enabled"
    ? t(`mcp.runtime.${c.runtime_state}`, c.runtime_state)
    : t(`mcp.desired.${c.desired_state}`, c.desired_state);
}
function items(kind: string) {
  return (
    selected.value?.items?.filter(
      (i) =>
        i.kind === kind ||
        (kind === "resource" && i.kind === "resource_template"),
    ) || []
  );
}
function connectionLabel(id: string) {
  return snapshot.value.connections.find((c) => c.id === id)?.label || id;
}
function setConnection(c: MCPConnection | null) {
  fastmailToken.value = "";
  fastmailError.value = "";
  token.value = "";
  headers.value = "{}";
  authMode.value = c && c.auth_mode !== "oauth" ? c.auth_mode : "none";
  // Only authenticated, owner-scoped details supply OAuth form values.
  const setup = isFastmail(c) ? undefined : c?.oauth_setup;
  manualOAuth.value = false;
  manualRequired.value = false;
  oauthFailed.value = false;
  issuer.value = setup?.issuer ?? "";
  clientID.value = setup?.client_id ?? "";
  scopes.value = setup?.scopes ?? "";
  selected.value = c;
}
async function load(silent = false, routeChanged = false) {
  if (disposed || (!routeChanged && (loading.value || selecting.value))) return;
  const request = ++loadVersion;
  const version = selectionVersion;
  loading.value = true;
  if (!silent) error.value = "";
  try {
    const [s, p] = await Promise.all([
      mcpAPI.snapshot(),
      oauthLink.value ? [] : mcpAPI.plans(),
    ]);
    if (disposed || request !== loadVersion) return;
    const firstLoad = !loaded.value;
    snapshot.value = s;
    plans.value = p;
    loaded.value = true;
    if (version !== selectionVersion) return;
    const current = connections.value.find((c) => c.id === selected.value?.id);
    if (current && selected.value) {
      if (
        current.revision === selected.value.revision &&
        !!current.origin_blocked === !!selected.value.origin_blocked
      )
        return;
      const next = await mcpAPI.connection(current.id);
      if (disposed || version !== selectionVersion) return;
      if (
        next.id !== current.id ||
        (oauthLink.value && next.transport !== "http")
      )
        setConnection(null);
      else setConnection(next);
    } else if (oauthLink.value || oauthCallback.value) {
      // An expired or foreign link must never select a different connection.
      setConnection(null);
      const id = oauthCallback.value ? props.authorized : props.authorize;
      if (
        firstLoad &&
        !(oauthLink.value && props.authorized !== undefined) &&
        typeof id === "string" &&
        /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(id) &&
        connections.value.some(
          (c) => c.id === id && (!oauthCallback.value || validOAuth(c)),
        )
      )
        await select(id, oauthCallback.value);
    } else if (s.connections.length) await select(s.connections[0]!.id);
    else setConnection(null);
  } catch (e) {
    if (!disposed && version === selectionVersion)
      error.value = e instanceof Error ? e.message : t("mcp.loadFailed");
  } finally {
    if (request === loadVersion) loading.value = false;
  }
}
async function showAccess() {
  activeTab.value = "auth";
  await nextTick();
  oauthPanel.value?.scrollIntoView?.({ block: "start" });
}
async function select(id: string, fromCallback = false) {
  const version = ++selectionVersion;
  selecting.value = true;
  error.value = "";
  setConnection(null);
  showCall.value = false;
  callConnection.value = null;
  try {
    const next = await mcpAPI.connection(id);
    if (disposed || version !== selectionVersion) return;
    if (next.id !== id || (oauthLink.value && next.transport !== "http")) {
      error.value = t("mcp.loadFailed");
      return;
    }
    if (fromCallback && !validOAuth(next)) return;
    activeTab.value = "tool";
    setConnection(next);
    if (oauthLink.value) await showAccess();
    else if (fromCallback) {
      await nextTick();
      if (!disposed && version === selectionVersion)
        connectionPanel.value?.scrollIntoView?.({ block: "start" });
    }
  } catch (e) {
    if (!disposed && version === selectionVersion) error.value = String(e);
  } finally {
    if (version === selectionVersion) selecting.value = false;
  }
}
async function work(fn: () => Promise<unknown>) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  try {
    await fn();
    await load();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}
async function create() {
  const version = selectionVersion;
  await work(async () => {
    const d = {
      ...draft.value,
      endpoint: draft.value.transport === "stdio" ? "" : draft.value.endpoint,
    };
    const c = editing.value
      ? await mcpAPI.update(editing.value, {
          revision: editRevision.value,
          draft: d,
        })
      : await mcpAPI.create(d);
    if (disposed || version !== selectionVersion) return;
    showCreate.value = false;
    setConnection(c);
    draft.value = {
      label: "",
      endpoint: "",
      data_domain: null,
      result_mode: "private",
      transport: "http",
      profile: "",
    };
  });
}
async function act(action: string) {
  const c = selected.value;
  if (!c) return;
  if (action === "disconnect" || action === "reconnect") {
    dialog.warning({
      title: t(action === "disconnect" ? "mcp.disconnect" : "mcp.reconnect"),
      content: t(
        action === "disconnect" ? "mcp.disconnectHint" : "mcp.reconnectHint",
      ),
      positiveText: t(
        action === "disconnect" ? "mcp.disconnect" : "mcp.reconnect",
      ),
      negativeText: t("mcp.keep"),
      onPositiveClick: () =>
        work(() => mcpAPI.action(c.id, action, c.revision)),
    });
    return;
  }
  await work(() => mcpAPI.action(c.id, action, c.revision));
}
async function review(item: MCPItem, allowed: boolean, effect: string) {
  const c = selected.value;
  if (!c) return;
  dialog.warning({
    title: t("mcp.reviewAccess"),
    content: t("mcp.reviewAccessHint", {
      name: item.name,
      effect: t(`mcp.effects.${effect}`),
    }),
    positiveText: t("mcp.save"),
    negativeText: t("mcp.keep"),
    onPositiveClick: () =>
      work(() =>
        mcpAPI.review(c.id, {
          revision: c.revision,
          review: {
            item_id: item.id,
            revision: item.revision,
            allowed,
            effect,
          },
        }),
      ),
  });
}
function parseObject(text: string, header = false): Record<string, unknown> {
  let parsed;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new Error(t("mcp.invalidJSON"));
  }
  if (
    !parsed ||
    typeof parsed !== "object" ||
    Array.isArray(parsed) ||
    (header && Object.values(parsed).some((v) => typeof v !== "string"))
  )
    throw new Error(t(header ? "mcp.invalidHeaders" : "mcp.invalidJSON"));
  return parsed;
}
async function saveCredential() {
  if (fastmail.value) return;
  await work(async () => {
    await mcpAPI.credentials(selected.value!.id, {
      revision: selected.value!.revision,
      mode: authMode.value,
      token: token.value,
      headers:
        authMode.value === "headers" ? parseObject(headers.value, true) : null,
    });
    token.value = "";
    headers.value = "{}";
  });
}
async function saveFastmail() {
  const c = selected.value;
  if (!c || !canSaveFastmail.value) return;
  const version = selectionVersion;
  const current = () =>
    !disposed &&
    selectionVersion === version &&
    selected.value?.id === c.id &&
    fastmail.value;
  busy.value = true;
  fastmailError.value = "";
  error.value = "";
  const value = fastmailToken.value.trim();
  fastmailToken.value = "";
  try {
    await mcpAPI.credentials(c.id, {
      revision: c.revision,
      mode: "fastmail_mcp",
      token: value,
    });
    if (!current()) return;
    await load();
    if (!current()) return;
    if (
      selected.value!.revision <= c.revision ||
      !fastmailAuthenticated.value
    ) {
      fastmailError.value = "mcp.fastmailRefresh";
    }
  } catch {
    // Never render a credential error body. It may echo the submitted token.
    if (current()) fastmailError.value = "mcp.fastmailFailed";
  } finally {
    busy.value = false;
  }
}
function toggleOAuth() {
  fastmailToken.value = "";
  manualOAuth.value = !manualOAuth.value;
}
async function startOAuth() {
  const c = selected.value;
  if (!c || !canSignIn.value) return;
  const version = selectionVersion;
  const current = () =>
    !disposed && version === selectionVersion && selected.value === c;
  const registration = fastmail.value
    ? {
        issuer: fastmailIssuer,
        client_id: clientID.value.trim(),
        scopes: fastmailScope,
      }
    : manualOAuth.value
      ? {
          issuer: issuer.value.trim(),
          client_id: clientID.value.trim(),
          scopes: scopes.value.trim(),
        }
      : c.oauth_setup;
  const request = registration
    ? {
        revision: c.revision,
        issuer: registration.issuer,
        client_id: registration.client_id,
        scopes: registration.scopes,
      }
    : { revision: c.revision, automatic: true };
  busy.value = true;
  oauthFailed.value = false;
  error.value = "";
  try {
    const v = await mcpAPI.oauth(c.id, request);
    if (!current() || !snapshot.value.enabled || originBlocked.value) return;
    const url = new URL(v.url);
    if (url.protocol !== "https:") throw new Error(t("mcp.invalidURL"));
    window.location.assign(url.href);
  } catch (e) {
    if (!current()) return;
    if (
      !fastmail.value &&
      e &&
      typeof e === "object" &&
      "status" in e &&
      e.status === 422
    ) {
      manualRequired.value = manualOAuth.value = true;
      await showAccess();
    } else oauthFailed.value = true;
  } finally {
    busy.value = false;
  }
}
function danger(action: string) {
  const c = selected.value;
  if (!c) return;
  dialog.warning({
    title: t(action === "delete" ? "mcp.delete" : "mcp.revoke"),
    content: t("mcp.deleteHint") + " " + c.label,
    positiveText: t(action === "delete" ? "mcp.delete" : "mcp.revoke"),
    negativeText: t("mcp.keep"),
    onPositiveClick: () => work(() => mcpAPI.action(c.id, action, c.revision)),
  });
}
function setEnabled(value: boolean) {
  dialog.warning({
    title: t("mcp.globalEnabled"),
    content: t(value ? "mcp.enableHint" : "mcp.disableGlobalHint"),
    positiveText: t("mcp.confirm"),
    negativeText: t("mcp.keep"),
    onPositiveClick: () => work(() => mcpAPI.enabled(value)),
  });
}
function openCall(item: MCPItem) {
  error.value = "";
  callConnection.value = selected.value;
  callItem.value = item;
  argumentsJSON.value = "{}";
  showCall.value = true;
}
async function prepare() {
  await work(async () => {
    await mcpAPI.prepare({
      connection_id: callConnection.value!.id,
      item_id: callItem.value!.id,
      descriptor_revision: callItem.value!.revision,
      arguments: parseObject(argumentsJSON.value),
    });
    showCall.value = false;
  });
}
async function decision(p: MCPPlan, approved: boolean) {
  await work(() => mcpAPI.decide(p, approved));
}
async function cancel(id: string) {
  await work(() => mcpAPI.cancel(id));
}
async function output(id: string) {
  await work(async () => {
    resultOutput.value = JSON.stringify(await mcpAPI.artifact(id), null, 2);
    showOutput.value = true;
  });
}
let poller: ReturnType<typeof setInterval> | undefined;
watch([() => props.authorize, () => props.authorized], () => {
  selectionVersion++;
  selecting.value = false;
  loaded.value = false;
  setConnection(null);
  showCreate.value = showCall.value = showOutput.value = false;
  callConnection.value = null;
  void load(false, true);
});
onMounted(() => {
  void load();
  poller = setInterval(() => {
    if (!busy.value && !loading.value && document.visibilityState !== "hidden")
      void load(true);
  }, 5000);
});
onUnmounted(() => {
  disposed = true;
  setConnection(null);
  resultOutput.value = "";
  if (poller) clearInterval(poller);
});
</script>

<style scoped>
.mcp-page {
  --mcp-border: v-bind("theme.borderColor");
  --mcp-accent: v-bind("theme.primaryColor");
  max-width: 1280px;
  overflow-wrap: anywhere;
  margin: 0 auto;
}
.mcp-header {
  display: flex;
  justify-content: space-between;
  align-items: flex-start;
  gap: 20px;
}
.mcp-header > div:first-child {
  min-width: 0;
}
.mcp-header h1 {
  margin: 0;
  font-size: 22px;
  line-height: 1.4;
}
.mcp-header p {
  margin: 8px 0 0;
  max-width: 65ch;
  opacity: 0.75;
}
.mcp-workspace {
  display: grid;
  grid-template-columns: minmax(200px, 280px) minmax(0, 1fr);
  gap: 24px;
}
.mcp-connections {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.mcp-row {
  display: flex;
  flex-direction: column;
  gap: 5px;
  text-align: start;
  padding: 16px;
  background: transparent;
  color: inherit;
  border: 1px solid var(--mcp-border);
  border-radius: 6px;
  cursor: pointer;
  min-height: 44px;
}
.mcp-row.selected {
  border-color: var(--mcp-accent);
  box-shadow: inset 3px 0 var(--mcp-accent);
}
.mcp-row span {
  font-size: 13px;
  opacity: 0.8;
}
.mcp-details {
  min-width: 0;
}
.mcp-details h2 {
  margin: 0 0 8px;
}
.mcp-item {
  padding: 16px 0;
  border-bottom: 1px solid var(--mcp-border);
}
.mcp-item p {
  max-width: 75ch;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.mcp-modal {
  width: min(720px, calc(100vw - 32px));
  max-height: 90vh;
  overflow: auto;
}
.mcp-form {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.mcp-form label {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.mcp-details,
.mcp-oauth {
  scroll-margin-block-start: 72px;
}
.mcp-oauth-target {
  display: grid;
  gap: 6px;
  overflow-wrap: anywhere;
  margin-bottom: 16px;
}
.mcp-fastmail-help {
  display: grid;
  gap: 4px;
  overflow-wrap: anywhere;
}
.mcp-fastmail-help a {
  color: var(--mcp-accent);
}
.mcp-oauth h3 {
  margin: 0 0 8px;
}
.mcp-oauth summary {
  color: var(--mcp-accent);
}
.mcp-settings-link {
  display: inline-flex;
  align-items: center;
  min-height: 44px;
  color: var(--mcp-accent);
}
pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 400px;
  overflow: auto;
}
summary {
  cursor: pointer;
  padding: 10px 0;
  min-height: 24px;
}
button:focus-visible,
summary:focus-visible {
  outline: 2px solid currentColor;
  outline-offset: 3px;
}
@media (max-width: 700px) {
  .mcp-header {
    flex-direction: column;
  }
  .mcp-page :deep(.n-button) {
    min-height: 44px;
  }
  .mcp-workspace {
    grid-template-columns: 1fr;
  }
  .mcp-connections {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  }
}
</style>
