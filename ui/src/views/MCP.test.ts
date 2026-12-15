import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";
import MCP from "./MCP.vue";
import { NSelect } from "naive-ui";
import { mcpAPI } from "../api";
import router from "../router";
import i18n from "../i18n";
import type { MCPConnection } from "../mcp";
const { warning } = vi.hoisted(() => ({ warning: vi.fn() }));
vi.mock("naive-ui", async () => {
  const actual = await vi.importActual("naive-ui");
  return { ...actual, useDialog: () => ({ warning }) };
});
vi.mock("../api", () => ({
  ensureFreshAccessToken: vi.fn(async () => true),
  isAdmin: vi.fn(() => true),
  mcpAPI: {
    snapshot: vi.fn(),
    plans: vi.fn(),
    connection: vi.fn(),
    create: vi.fn(),
    action: vi.fn(),
    credentials: vi.fn(),
    review: vi.fn(),
    prepare: vi.fn(),
    decide: vi.fn(),
    cancel: vi.fn(),
    artifact: vi.fn(),
    enabled: vi.fn(),
    oauth: vi.fn(),
  },
}));
const connection: MCPConnection = {
  id: "c",
  label: "Private archive",
  data_domain: "personal",
  endpoint: "https://fixture.example/mcp",
  transport: "http",
  desired_state: "enabled",
  runtime_state: "ready",
  auth_mode: "bearer",
  auth_state: "valid",
  revision: 4,
  generation: 2,
  checked_at: "2026-10-23T10:00:00Z",
  result_mode: "private",
  items: [
    {
      id: "i",
      kind: "tool",
      name: "lookup",
      description: "<script>foreign descriptor</script>",
      revision: "hash",
      descriptor: { inputSchema: { type: "object" } },
      effect: "unknown",
      allowed: false,
    },
  ],
};
const button = (w: ReturnType<typeof mount>, text: string) =>
  w.findAll("button").find((b) => b.text() === text)!;
beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(mcpAPI.snapshot).mockResolvedValue({
    enabled: true,
    connections: [structuredClone(connection)],
    executions: [],
  });
  vi.mocked(mcpAPI.plans).mockResolvedValue([]);
  vi.mocked(mcpAPI.connection).mockResolvedValue(structuredClone(connection));
});
describe("MCP owner connection controls", () => {
  it.each([false, undefined])(
    "offers only remote transport when stdio capability is %s",
    async (stdio_enabled) => {
      vi.mocked(mcpAPI.snapshot).mockResolvedValue({
        enabled: true,
        stdio_enabled,
        connections: [structuredClone(connection)],
        executions: [],
      });
      const w = mount(MCP);
      await flushPromises();
      await button(w, "Add connection").trigger("click");
      await flushPromises();
      const transport = w
        .findAllComponents(NSelect)
        .find((select) =>
          select.props("options")?.some((option) => option.value === "http"),
        );
      expect(transport?.props("options")).toEqual([
        expect.objectContaining({ value: "http" }),
      ]);
      w.unmount();
    },
  );
  it("shows unreviewed descriptors as escaped text without executing or granting anything", async () => {
    const w = mount(MCP);
    await flushPromises();
    expect(w.text()).toContain("Review required");
    expect(w.text()).toContain("<script>foreign descriptor</script>");
    expect(w.find("script").exists()).toBe(false);
    expect(mcpAPI.review).not.toHaveBeenCalled();
    expect(mcpAPI.prepare).not.toHaveBeenCalled();
    w.unmount();
  });
  it("requires a concrete review before disconnecting", async () => {
    const w = mount(MCP);
    await flushPromises();
    await button(w, "Disconnect").trigger("click");
    expect(mcpAPI.action).not.toHaveBeenCalled();
    expect(warning).toHaveBeenCalled();
    await warning.mock.calls[0]![0].onPositiveClick();
    await flushPromises();
    expect(mcpAPI.action).toHaveBeenCalledWith("c", "disconnect", 4);
    w.unmount();
  });
  it("keeps all access controls in the regular settings view", async () => {
    const w = mount(MCP);
    await flushPromises();
    await w
      .findAll(".n-tabs-tab")
      .find((tab) => tab.text() === "Access")!
      .trigger("click");
    await flushPromises();
    expect(button(w, "Save access")).toBeDefined();
    expect(button(w, "Remove authorization")).toBeDefined();
    expect(button(w, "Delete connection")).toBeDefined();
    expect(w.get(".mcp-oauth details").attributes("open")).toBeUndefined();
    expect(button(w, "Sign in").attributes("disabled")).toBeUndefined();
    expect(w.find(".mcp-settings-link").exists()).toBe(false);
    w.unmount();
  });
  it.each(["unknown_outcome", "result_unavailable"])(
    "shows %s without a retry control",
    async (state) => {
      vi.mocked(mcpAPI.snapshot).mockResolvedValue({
        enabled: true,
        connections: [connection],
        executions: [
          {
            id: "x",
            connection_id: "c",
            item_id: "i",
            state,
            side_effect_state: "unknown",
            created_at: "2026-10-23T10:00:00Z",
          },
        ],
      });
      const w = mount(MCP);
      await flushPromises();
      expect(w.text()).toContain(
        state === "unknown_outcome"
          ? "Repeating it may perform the action again"
          : "the result could not be saved",
      );
      expect(
        w.findAll("button").some((b) => /retry|repeat/i.test(b.text())),
      ).toBe(false);
      w.unmount();
    },
  );
  it("keeps execution separate from preparing a plan", async () => {
    vi.mocked(mcpAPI.plans).mockResolvedValue([
      {
        id: "plan",
        hash: "bound-hash",
        preview: "Exact operation",
        expires_at: "2026-10-23T11:00:00Z",
        call: {
          connection_id: "c",
          item_id: "i",
          arguments: { value: "visible to owner" },
        },
      },
    ]);
    const w = mount(MCP);
    await flushPromises();
    expect(w.text()).toContain("visible to owner");
    expect(mcpAPI.decide).not.toHaveBeenCalled();
    await button(w, "Approve exact request").trigger("click");
    await flushPromises();
    expect(mcpAPI.decide).toHaveBeenCalledWith(
      expect.objectContaining({ id: "plan", hash: "bound-hash" }),
      true,
    );
    w.unmount();
  });
});

it("keeps a confirmation bound to the connection that opened it", async () => {
  const other = {
    ...structuredClone(connection),
    id: "other",
    label: "Work tracker",
    revision: 9,
  };
  vi.mocked(mcpAPI.snapshot).mockResolvedValue({
    enabled: true,
    connections: [connection, other],
    executions: [],
  });
  vi.mocked(mcpAPI.connection).mockImplementation(async (id) =>
    structuredClone(id === "c" ? connection : other),
  );
  const w = mount(MCP);
  await flushPromises();
  await button(w, "Disconnect").trigger("click");
  const confirmation = warning.mock.calls[0]![0];
  await w.findAll(".mcp-row")[1]!.trigger("click");
  await flushPromises();
  expect(w.find("h2").text()).toBe("Work tracker");
  await confirmation.onPositiveClick();
  await flushPromises();
  expect(mcpAPI.action).toHaveBeenCalledWith("c", "disconnect", 4);
  w.unmount();
});

it("ignores a late connection response after selecting a newer target", async () => {
  const other = {
    ...structuredClone(connection),
    id: "other",
    label: "Work tracker",
  };
  vi.mocked(mcpAPI.snapshot).mockResolvedValue({
    enabled: true,
    connections: [connection, other],
    executions: [],
  });
  const w = mount(MCP);
  await flushPromises();
  let resolveFirst!: (c: MCPConnection) => void;
  vi.mocked(mcpAPI.connection).mockImplementation((id) =>
    id === "c"
      ? new Promise((resolve) => {
          resolveFirst = resolve;
        })
      : Promise.resolve(structuredClone(other)),
  );
  await w.findAll(".mcp-row")[0]!.trigger("click");
  await w.findAll(".mcp-row")[1]!.trigger("click");
  await flushPromises();
  resolveFirst(structuredClone(connection));
  await flushPromises();
  expect(w.find("h2").text()).toBe("Work tracker");
  expect(w.findAll(".mcp-row")[1]!.attributes("aria-current")).toBe("true");
  w.unmount();
});

describe("Fastmail MCP access", () => {
  const account = {
    ...connection,
    id: "0473f306-9879-455e-96a1-88c39ec39db9",
    label: "Private inbox",
    endpoint: "https://api.fastmail.com/mcp",
    auth_mode: "none",
    auth_state: "none",
    desired_state: "draft",
    runtime_state: "stopped",
    error_code: "auth_required",
  };
  const other = {
    ...connection,
    id: "864678f4-4f75-4421-9d25-9ae96afecf32",
    label: "Fastmail",
  };
  const fixture = "fixture-MCP-credential";
  function serve(c: MCPConnection, enabled = true) {
    vi.mocked(mcpAPI.snapshot).mockResolvedValue({
      enabled,
      connections: [c, other],
      executions: [],
    });
    vi.mocked(mcpAPI.connection).mockImplementation(async (id) =>
      id === c.id ? c : other,
    );
  }
  async function open() {
    const w = mount(MCP, { props: { authorize: account.id } });
    await flushPromises();
    return w;
  }
  beforeEach(() => {
    serve(account);
    vi.mocked(mcpAPI.credentials).mockResolvedValue(undefined);
  });
  afterEach(() => {
    i18n.global.locale.value = "en";
    vi.restoreAllMocks();
  });

  it.each(["en", "ru"] as const)(
    "saves a dedicated password once and waits for Connect (%s)",
    async (lang) => {
      i18n.global.locale.value = lang;
      const w = await open();
      const input = w.get(".mcp-fastmail input");
      expect(input.attributes("type")).toBe("password");
      expect(input.attributes("autocomplete")).toBe("off");
      expect(input.attributes("aria-label")).toBe(
        lang === "ru" ? "MCP-токен Fastmail" : "Fastmail MCP token",
      );
      const help = w.get(".mcp-fastmail-help a");
      expect(help.attributes("href")).toBe(
        "https://www.fastmail.help/hc/en-us/articles/5254602856719-API-tokens",
      );
      expect(help.attributes("rel")).toBe("noreferrer noopener");
      expect(w.text()).toContain("New API token → Type MCP");
      expect(mcpAPI.credentials).not.toHaveBeenCalled();
      const submit = w.get(".mcp-fastmail button[type='submit']");
      expect(submit.attributes("disabled")).toBeDefined();
      for (const invalid of ["  ", "Bearer " + fixture, "two parts", "☃"]) {
        await input.setValue(invalid);
        await w.get(".mcp-fastmail").trigger("submit");
      }
      expect(mcpAPI.credentials).not.toHaveBeenCalled();
      await input.setValue(" " + fixture + " ");
      expect(submit.attributes("disabled")).toBeUndefined();
      const saved = {
        ...account,
        auth_mode: "bearer",
        auth_state: "valid",
        desired_state: "disabled",
        revision: account.revision + 1,
        error_code: "",
      };
      serve(saved);
      const form = w.get(".mcp-fastmail");
      await Promise.all([form.trigger("submit"), form.trigger("submit")]);
      await flushPromises();
      expect(mcpAPI.credentials).toHaveBeenCalledTimes(1);
      expect(mcpAPI.credentials).toHaveBeenCalledWith(account.id, {
        revision: account.revision,
        mode: "fastmail_mcp",
        token: fixture,
      });
      expect((input.element as HTMLInputElement).value).toBe("");
      expect(w.html()).not.toContain(fixture);
      expect(mcpAPI.oauth).not.toHaveBeenCalled();
      expect(mcpAPI.action).not.toHaveBeenCalled();
      const connect = w.get(".mcp-fastmail-confirm button");
      expect(connect.text()).toBe(lang === "ru" ? "Подключить" : "Connect");
      await connect.trigger("click");
      await flushPromises();
      expect(mcpAPI.action).toHaveBeenCalledWith(
        account.id,
        "connect",
        saved.revision,
      );
      w.unmount();
    },
  );

  it("uses the same single token form on the normal Access tab, even for an existing bearer", async () => {
    serve({ ...account, auth_mode: "bearer" });
    const w = mount(MCP);
    await flushPromises();
    expect(w.text()).toContain("Fastmail rejected the token");
    await button(w, "Set up access").trigger("click");
    await flushPromises();
    expect(w.findAll('input[type="password"]')).toHaveLength(1);
    expect(w.findComponent(NSelect).exists()).toBe(false);
    expect(
      w.findAll("button").filter((el) => el.text() === "Save access"),
    ).toHaveLength(1);
    await w.get(".mcp-fastmail input").setValue(fixture);
    await w.findAll(".n-tabs-tab")[0]!.trigger("click");
    await flushPromises();
    await button(w, "Set up access").trigger("click");
    await flushPromises();
    expect(
      (w.get(".mcp-fastmail input").element as HTMLInputElement).value,
    ).toBe("");
    w.unmount();
  });

  it.each([
    "https://api.fastmail.com/mcp/",
    "https://api.fastmail.com/mcp?token=other",
    "https://api.fastmail.com.evil.invalid/mcp",
    "https://api.fastmail.com:443/mcp",
    "https://API.fastmail.com/mcp",
    "https://api.fastmail.com/mcp#fragment",
  ])(
    "ignores the label and rejects the URL variant %s for the dedicated form",
    async (endpoint) => {
      serve({ ...account, endpoint, label: "Fastmail" });
      const w = await open();
      expect(w.find(".mcp-fastmail").exists()).toBe(false);
      expect(w.find(".mcp-fastmail-help").exists()).toBe(false);
      expect(button(w, "Sign in")).toBeDefined();
      w.unmount();
    },
  );

  it("explains an authentication rejection for a stored token on a direct link", async () => {
    i18n.global.locale.value = "ru";
    serve({
      ...account,
      auth_mode: "bearer",
      auth_state: "valid",
      desired_state: "enabled",
    });
    const w = await open();
    expect(w.text()).toContain(
      "Fastmail не принял токен. Проверьте, что его тип — MCP, и сохраните новый токен.",
    );
    expect(w.find(".mcp-fastmail-confirm").exists()).toBe(false);
    expect(mcpAPI.action).not.toHaveBeenCalled();
    w.unmount();
  });

  it("never treats stdio as Fastmail", async () => {
    serve({ ...account, transport: "stdio" });
    const w = await open();
    expect(w.find(".mcp-fastmail").exists()).toBe(false);
    expect(mcpAPI.connection).not.toHaveBeenCalled();
    w.unmount();
  });

  it("only starts manual OAuth with the fixed Fastmail issuer and scope", async () => {
    serve({
      ...account,
      oauth_setup: {
        issuer: "https://other.invalid",
        client_id: "prior",
        scopes: "other",
      },
    });
    const assign = vi
      .spyOn(window.location, "assign")
      .mockImplementation(() => {});
    vi.mocked(mcpAPI.oauth).mockResolvedValue({
      url: "https://id.fixture.example/authorize",
    });
    const w = await open();
    const oauth = w.get(".mcp-oauth form:not(.mcp-fastmail)");
    expect(button(w, "Sign in")).toBeUndefined();
    await oauth.trigger("submit");
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    await w.get(".mcp-fastmail input").setValue(fixture);
    await oauth.get("summary").trigger("click");
    expect(
      (w.get(".mcp-fastmail input").element as HTMLInputElement).value,
    ).toBe("");
    expect(oauth.findAll("input")).toHaveLength(1);
    expect((oauth.get("input").element as HTMLInputElement).value).toBe("");
    await oauth.trigger("submit");
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    await oauth.get("input").setValue(" fastmail-client ");
    await oauth.trigger("submit");
    await flushPromises();
    expect(mcpAPI.oauth).toHaveBeenCalledWith(account.id, {
      revision: account.revision,
      issuer: "https://api.fastmail.com",
      client_id: "fastmail-client",
      scopes: "https://www.fastmail.com/dev/mcp",
    });
    expect(mcpAPI.credentials).not.toHaveBeenCalled();
    expect(assign).toHaveBeenCalledOnce();
    w.unmount();
  });

  it.each([true, false])(
    "blocks token and OAuth for disallowed Fastmail (policy enabled %s)",
    async (enabled) => {
      serve({ ...account, origin_blocked: enabled }, enabled);
      const w = await open();
      expect(w.get(".mcp-fastmail input").attributes("disabled")).toBeDefined();
      await w.get(".mcp-fastmail").trigger("submit");
      await w.get(".mcp-oauth summary").trigger("click");
      await w.get(".mcp-oauth details input").setValue("client");
      await w.get(".mcp-oauth form:not(.mcp-fastmail)").trigger("submit");
      expect(mcpAPI.credentials).not.toHaveBeenCalled();
      expect(mcpAPI.oauth).not.toHaveBeenCalled();
      w.unmount();
    },
  );

  it("clears the token and replaces an echoed save error with local copy", async () => {
    vi.mocked(mcpAPI.credentials).mockRejectedValueOnce(
      new Error("bad " + fixture),
    );
    const w = await open();
    await w.get(".mcp-fastmail input").setValue(fixture);
    await w.get(".mcp-fastmail").trigger("submit");
    await flushPromises();
    expect(w.text()).toContain("Could not save access");
    expect(w.html()).not.toContain(fixture);
    expect(
      (w.get(".mcp-fastmail input").element as HTMLInputElement).value,
    ).toBe("");
    await w.get(".mcp-fastmail").trigger("submit");
    expect(mcpAPI.credentials).toHaveBeenCalledTimes(1);
    expect(mcpAPI.action).not.toHaveBeenCalled();
    w.unmount();
  });

  it("clears credentials when switching and ignores a late successful save for another selection", async () => {
    let finish!: () => void;
    vi.mocked(mcpAPI.credentials).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const w = await open();
    await w.get(".mcp-fastmail input").setValue(fixture);
    await w.setProps({ authorize: other.id });
    await flushPromises();
    expect(w.find(".mcp-fastmail").exists()).toBe(false);
    await w.setProps({ authorize: account.id });
    await flushPromises();
    expect(
      (w.get(".mcp-fastmail input").element as HTMLInputElement).value,
    ).toBe("");
    await w.get(".mcp-fastmail input").setValue(fixture);
    await w.get(".mcp-fastmail").trigger("submit");
    await w.setProps({ authorize: other.id });
    await flushPromises();
    finish();
    await flushPromises();
    expect(w.get(".mcp-details h2").text()).toBe(other.label);
    expect(w.find(".mcp-fastmail-confirm").exists()).toBe(false);
    expect(mcpAPI.action).not.toHaveBeenCalled();
    expect(w.html()).not.toContain(fixture);
    w.unmount();
  });
});

describe("MCP OAuth links", () => {
  const first = {
    ...connection,
    id: "6585d77b-ad22-41c4-b01e-7dc7bbf74996",
  };
  const target = {
    ...connection,
    id: "495e3480-933b-4dcf-aa2f-ffed91f3dbe5",
    label: "Mail account",
    auth_mode: "oauth",
    revision: 12,
  };
  const local = {
    ...connection,
    id: "4135b45d-5e7a-4812-9706-0e07994e1a56",
    transport: "stdio",
  };
  const setup = {
    issuer: "https://id.fixture.example",
    client_id: "registered-client",
    scopes: "mail.read",
  };
  beforeEach(() => {
    vi.mocked(mcpAPI.snapshot).mockResolvedValue({
      enabled: true,
      connections: [first, target, local],
      executions: [],
    });
    vi.mocked(mcpAPI.connection).mockImplementation(async (id) =>
      id === target.id ? { ...target, oauth_setup: setup } : first,
    );
  });

  it("opens the right OAuth panel and waits for sign-in before starting OAuth", async () => {
    await router.push(
      `/mcp?authorize=${target.id}&client_id=untrusted&issuer=https://other.invalid&scopes=admin`,
    );
    const route = router.currentRoute.value;
    const routeProps = route.matched[0]!.props.default;
    if (typeof routeProps !== "function")
      throw new Error("Missing MCP route props");
    const props = routeProps(route);
    expect(props).toEqual({ authorize: target.id });
    const scroll = vi.spyOn(HTMLElement.prototype, "scrollIntoView");
    const w = mount(MCP, { props });
    await flushPromises();
    expect(mcpAPI.connection).toHaveBeenCalledTimes(1);
    expect(mcpAPI.connection).toHaveBeenCalledWith(target.id);
    expect(w.get(".mcp-details h2").text()).toBe(target.label);
    expect(w.get(".mcp-oauth details").attributes("open")).toBeUndefined();
    expect(scroll.mock.instances).toContain(w.get(".mcp-oauth").element);
    scroll.mockRestore();
    expect(w.get(".mcp-oauth-target").text()).toContain(target.endpoint);
    expect(w.findAll(".n-tabs-tab").map((tab) => tab.text())).toEqual([
      "Access",
    ]);
    expect(w.findAll(".mcp-oauth input")[1]!.attributes("placeholder")).toBe(
      "Client ID",
    );
    expect(w.get('a[href="/mcp"]').text()).toBe("All MCP settings");
    expect(button(w, "Save access")).toBeUndefined();
    expect(button(w, "Remove authorization")).toBeUndefined();
    expect(button(w, "Delete connection")).toBeUndefined();
    expect(mcpAPI.plans).not.toHaveBeenCalled();
    expect(
      w
        .findAll(".mcp-oauth input")
        .map((el) => (el.element as HTMLInputElement).value),
    ).toEqual([setup.issuer, setup.client_id, setup.scopes]);
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    expect(mcpAPI.credentials).not.toHaveBeenCalled();
    expect(mcpAPI.action).not.toHaveBeenCalled();
    const assign = vi
      .spyOn(window.location, "assign")
      .mockImplementation(() => {});
    vi.mocked(mcpAPI.oauth).mockResolvedValue({
      url: "https://id.fixture.example/authorize",
    });
    await w.get(".mcp-oauth form").trigger("submit");
    await flushPromises();
    expect(mcpAPI.oauth).toHaveBeenCalledWith(target.id, {
      ...setup,
      revision: target.revision,
    });
    expect(assign).toHaveBeenCalledWith("https://id.fixture.example/authorize");
    assign.mockRestore();
    w.unmount();
  });

  afterEach(() => {
    i18n.global.locale.value = "en";
    vi.restoreAllMocks();
  });

  it.each(["en", "ru"] as const)(
    "starts only after clicking and offers manual setup for 422 (%s)",
    async (lang) => {
      i18n.global.locale.value = lang;
      vi.mocked(mcpAPI.connection).mockResolvedValue({
        ...first,
        error_code: "discovery_failed",
      });
      vi.mocked(mcpAPI.oauth)
        .mockRejectedValueOnce(
          Object.assign(new Error("server reply"), { status: 422 }),
        )
        .mockResolvedValueOnce({ url: "https://id.fixture.example/authorize" });
      const assign = vi
        .spyOn(window.location, "assign")
        .mockImplementation(() => {});
      const w = mount(MCP, { props: { authorize: first.id } });
      await flushPromises();
      expect(w.text()).not.toContain("discovery_failed");
      const signIn = lang === "ru" ? "Войти" : "Sign in";
      expect(button(w, signIn).attributes("disabled")).toBeUndefined();
      expect(w.get(".mcp-oauth details").attributes("open")).toBeUndefined();
      expect(mcpAPI.oauth).not.toHaveBeenCalled();
      await w.get(".mcp-oauth form").trigger("submit");
      await flushPromises();
      expect(mcpAPI.oauth).toHaveBeenCalledTimes(1);
      expect(mcpAPI.oauth).toHaveBeenCalledWith(first.id, {
        revision: first.revision,
        automatic: true,
      });
      expect(assign).not.toHaveBeenCalled();
      expect(w.get(".mcp-oauth details").attributes("open")).toBeDefined();
      expect(w.text()).toContain(
        lang === "ru"
          ? "Автоматическая настройка недоступна"
          : "Automatic setup is unavailable",
      );
      expect(w.text()).not.toContain("server reply");
      expect(button(w, signIn).attributes("disabled")).toBeDefined();
      const fields = w.findAll(".mcp-oauth input");
      await fields[0]!.setValue(setup.issuer);
      await fields[1]!.setValue(setup.client_id);
      await fields[2]!.setValue(setup.scopes);
      await w.get(".mcp-oauth form").trigger("submit");
      await flushPromises();
      expect(mcpAPI.oauth).toHaveBeenLastCalledWith(first.id, {
        revision: first.revision,
        ...setup,
      });
      expect(assign).toHaveBeenCalledWith(
        "https://id.fixture.example/authorize",
      );
      w.unmount();
    },
  );

  it.each(["en", "ru"] as const)(
    "offers access settings for a previous discovery failure without assuming the cause (%s)",
    async (lang) => {
      i18n.global.locale.value = lang;
      vi.mocked(mcpAPI.connection).mockResolvedValue({
        ...first,
        auth_mode: "none",
        error_code: "discovery_failed",
      });
      const w = mount(MCP);
      await flushPromises();
      expect(w.text()).toContain(
        lang === "ru"
          ? "Не удалось загрузить каталог MCP"
          : "Could not load the MCP catalog",
      );
      expect(w.text()).not.toContain("discovery_failed");
      await button(
        w,
        lang === "ru" ? "Настроить доступ" : "Set up access",
      ).trigger("click");
      await flushPromises();
      expect(w.get(".mcp-oauth-target").text()).toContain(first.endpoint);
      expect(mcpAPI.oauth).not.toHaveBeenCalled();
      w.unmount();
    },
  );

  it("allows automatic sign-in from normal access settings and offers other methods", async () => {
    vi.mocked(mcpAPI.connection).mockResolvedValue({
      ...first,
      error_code: "auth_required",
    });
    vi.mocked(mcpAPI.oauth).mockResolvedValue({
      url: "https://id.fixture.example/authorize",
    });
    const assign = vi
      .spyOn(window.location, "assign")
      .mockImplementation(() => {});
    const w = mount(MCP);
    await flushPromises();
    expect(w.text()).toContain("This server requires authentication");
    expect(w.text()).not.toContain("Could not load the MCP catalog");
    expect(w.text()).not.toContain("auth_required");
    await button(w, "Set up access").trigger("click");
    await flushPromises();
    expect(w.get(".n-tabs-tab--active").text()).toBe("Access");
    expect(button(w, "Save access")).toBeDefined();
    expect(button(w, "Sign in").attributes("disabled")).toBeUndefined();
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    await w.get(".mcp-oauth form").trigger("submit");
    await flushPromises();
    expect(mcpAPI.oauth).toHaveBeenCalledWith(first.id, {
      revision: first.revision,
      automatic: true,
    });
    expect(assign).toHaveBeenCalledOnce();
    w.unmount();
  });

  it("does not submit automatic or manual sign-in when MCP is disabled", async () => {
    vi.mocked(mcpAPI.snapshot).mockResolvedValue({
      enabled: false,
      connections: [target],
      executions: [],
    });
    const w = mount(MCP, { props: { authorize: target.id } });
    await flushPromises();
    expect(button(w, "Sign in").attributes("disabled")).toBeDefined();
    await w.get(".mcp-oauth form").trigger("submit");
    await w.get(".mcp-oauth summary").trigger("click");
    await w.get(".mcp-oauth form").trigger("submit");
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    w.unmount();
  });

  it("checks the callback against owner data and requires Connect before performing a server action", async () => {
    const valid = {
      ...target,
      desired_state: "disabled",
      runtime_state: "stopped",
    };
    vi.mocked(mcpAPI.snapshot).mockResolvedValue({
      enabled: true,
      connections: [first, valid],
      executions: [],
    });
    vi.mocked(mcpAPI.connection).mockResolvedValue(valid);
    await router.push("/mcp?authorized=" + target.id);
    const route = router.currentRoute.value;
    const routeProps = route.matched[0]!.props.default;
    if (typeof routeProps !== "function")
      throw new Error("Missing MCP route props");
    const w = mount(MCP, { props: routeProps(route) });
    await flushPromises();
    expect(w.get(".mcp-details h2").text()).toBe(target.label);
    expect(w.get(".mcp-oauth-confirm").text()).toContain(
      "Authorization succeeded",
    );
    expect(mcpAPI.action).not.toHaveBeenCalled();
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    await w.get(".mcp-oauth-confirm button").trigger("click");
    await flushPromises();
    expect(mcpAPI.action).toHaveBeenCalledWith(
      target.id,
      "connect",
      target.revision,
    );
    w.unmount();
  });

  it.each(
    [
      null,
      first.id,
      local.id,
      [target.id, target.id],
      "10786ac4-a582-4449-af48-4a2dead9a9ef",
    ].map((authorized) => ({ authorized })),
  )(
    "does not claim success or pick another connection for an unverified callback ($authorized)",
    async ({ authorized }) => {
      const w = mount(MCP, { props: { authorized } });
      await flushPromises();
      expect(w.text()).toContain("Could not verify authorization");
      expect(w.find(".mcp-details").exists()).toBe(false);
      expect(mcpAPI.connection).not.toHaveBeenCalled();
      expect(mcpAPI.action).not.toHaveBeenCalled();
      w.unmount();
    },
  );

  it("ignores expired OAuth detail even when the summary was valid", async () => {
    vi.mocked(mcpAPI.connection).mockResolvedValue({
      ...target,
      auth_state: "expired",
    });
    const w = mount(MCP, { props: { authorized: target.id } });
    await flushPromises();
    expect(w.text()).toContain("Could not verify authorization");
    expect(w.find(".mcp-oauth-confirm").exists()).toBe(false);
    w.unmount();
  });

  it("blocks sign-in when the connection policy changes without a new revision", async () => {
    const w = mount(MCP, { props: { authorize: target.id } });
    await flushPromises();
    expect(button(w, "Sign in").attributes("disabled")).toBeUndefined();
    const blocked = { ...target, origin_blocked: true };
    vi.mocked(mcpAPI.snapshot).mockResolvedValue({
      enabled: true,
      connections: [blocked],
      executions: [],
    });
    vi.mocked(mcpAPI.connection).mockResolvedValue(blocked);
    await button(w, "Refresh").trigger("click");
    await flushPromises();
    expect(w.text()).toContain("MCP policy blocks this server");
    expect(
      w
        .findAll(".mcp-oauth input")
        .every((el) => !(el.element as HTMLInputElement).value),
    ).toBe(true);
    const fields = w.findAll(".mcp-oauth input");
    await fields[0]!.setValue(setup.issuer);
    await fields[1]!.setValue(setup.client_id);
    expect(button(w, "Sign in").attributes("disabled")).toBeDefined();
    await w.get(".mcp-oauth form").trigger("submit");
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    w.unmount();
  });

  it.each([
    { authorize: "select", hint: "Choose the MCP connection" },
    { authorize: "10786ac4-a582-4449-af48-4a2dead9a9ef", hint: "unavailable" },
    { authorize: local.id, hint: "unavailable" },
    { authorize: ["select", first.id], hint: "unavailable" },
    { authorize: null, hint: "unavailable" },
    { authorize: "https://example.invalid", hint: "unavailable" },
  ])(
    "leaves a choice for $authorize without loading a default",
    async ({ authorize, hint }) => {
      const w = mount(MCP, { props: { authorize } });
      await flushPromises();
      expect(mcpAPI.connection).not.toHaveBeenCalled();
      expect(w.text()).toContain(hint);
      expect(w.get('a[href="/mcp"]').text()).toBe("All MCP settings");
      expect(w.find(".mcp-details").exists()).toBe(false);
      expect(w.findAll(".mcp-row")).toHaveLength(2);
      await w.findAll(".mcp-row")[1]!.trigger("click");
      await flushPromises();
      expect(mcpAPI.connection).toHaveBeenCalledWith(target.id);
      expect(w.get(".mcp-oauth details").attributes("open")).toBeUndefined();
      expect(mcpAPI.oauth).not.toHaveBeenCalled();
      w.unmount();
    },
  );

  it("resets all OAuth values when switching and never fills in a removed link from polling", async () => {
    const w = mount(MCP, { props: { authorize: target.id } });
    await flushPromises();
    await w.findAll(".mcp-row")[0]!.trigger("click");
    await flushPromises();
    expect(w.get(".mcp-details h2").text()).toBe(first.label);
    expect(
      w
        .findAll(".mcp-oauth input")
        .map((el) => (el.element as HTMLInputElement).value),
    ).toEqual(["", "", ""]);
    expect(button(w, "Sign in").attributes("disabled")).toBeUndefined();
    await w.get(".mcp-oauth summary").trigger("click");
    expect(button(w, "Sign in").attributes("disabled")).toBeDefined();
    await w.get(".mcp-oauth form").trigger("submit");
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    vi.mocked(mcpAPI.snapshot).mockResolvedValue({
      enabled: true,
      connections: [target],
      executions: [],
    });
    await button(w, "Refresh").trigger("click");
    await flushPromises();
    expect(w.find(".mcp-details").exists()).toBe(false);
    expect(w.text()).toContain("unavailable");
    expect(mcpAPI.connection).toHaveBeenCalledTimes(2);
    w.unmount();
  });

  it("ignores a stale response if another OAuth link replaces the current one", async () => {
    let finish!: (c: MCPConnection) => void;
    vi.mocked(mcpAPI.connection).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const w = mount(MCP, { props: { authorize: target.id } });
    await flushPromises();
    await w.setProps({ authorize: first.id });
    await flushPromises();
    finish({ ...target, oauth_setup: setup });
    await flushPromises();
    expect(w.get(".mcp-details h2").text()).toBe(first.label);
    expect(w.get(".mcp-oauth details").attributes("open")).toBeUndefined();
    expect(
      w
        .findAll(".mcp-oauth input")
        .every((el) => !(el.element as HTMLInputElement).value),
    ).toBe(true);
    expect(mcpAPI.oauth).not.toHaveBeenCalled();
    w.unmount();
  });

  it("does not redirect a replaced connection to the previous provider", async () => {
    let finish!: (v: { url: string }) => void;
    vi.mocked(mcpAPI.oauth).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    const assign = vi
      .spyOn(window.location, "assign")
      .mockImplementation(() => {});
    const w = mount(MCP, { props: { authorize: target.id } });
    await flushPromises();
    await w.get(".mcp-oauth form").trigger("submit");
    await w.setProps({ authorize: first.id });
    await flushPromises();
    finish({ url: "https://id.fixture.example/authorize" });
    await flushPromises();
    expect(assign).not.toHaveBeenCalled();
    expect(w.get(".mcp-details h2").text()).toBe(first.label);
    assign.mockRestore();
    w.unmount();
  });
});
