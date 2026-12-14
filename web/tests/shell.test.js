import { beforeEach, describe, expect, it } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";
import { loadConsole } from "./helpers";

let C;

beforeEach(async () => {
  C = await loadConsole();
  localStorage.clear();
});

function storeWithRole(role) {
  const store = C.createStore();
  store.token = "tok";
  store.user = { id: 1, username: "admin", role };
  store.siteName = "测试站点";
  return store;
}

const stubs = {
  OverviewPage: { template: "<div class='page-stub overview' />" },
  DevicesPage: { template: "<div class='page-stub devices' />" },
  AclPage: { template: "<div class='page-stub acl' />" },
  DnsPage: { template: "<div class='page-stub dns' />" },
  UsersPage: { template: "<div class='page-stub users' />" },
  SettingsPage: { template: "<div class='page-stub settings' />" },
  AuditPage: { template: "<div class='page-stub audit' />" },
  AccountPage: { template: "<div class='page-stub account' />" },
};

describe("Shell", () => {
  it("管理员看到用户/设置/审计页签", () => {
    const store = storeWithRole("admin");
    const api = C.createAPI(store, async () => ({ ok: true, status: 200, async text() { return ""; } }));
    const wrapper = mount(C.components.Shell, {
      props: { store, api },
      global: { stubs },
    });

    const text = wrapper.text();
    expect(text).toContain("用户");
    expect(text).toContain("设置");
    expect(text).toContain("审计");
    expect(text).toContain("测试站点");
  });

  it("普通用户看不到管理页签", () => {
    const store = storeWithRole("user");
    const api = C.createAPI(store, async () => ({ ok: true, status: 200, async text() { return ""; } }));
    const wrapper = mount(C.components.Shell, {
      props: { store, api },
      global: { stubs },
    });

    const tabs = wrapper.findAll(".tab").map((t) => t.text());
    expect(tabs).toContain("概览");
    expect(tabs).toContain("账户");
    expect(tabs).not.toContain("用户");
    expect(tabs).not.toContain("设置");
    expect(tabs).not.toContain("审计");
  });

  it("默认停在概览页", () => {
    const store = storeWithRole("admin");
    const api = C.createAPI(store, async () => ({ ok: true, status: 200, async text() { return ""; } }));
    const wrapper = mount(C.components.Shell, { props: { store, api }, global: { stubs } });
    expect(wrapper.find(".page-stub.overview").exists()).toBe(true);
  });

  it("退出登录会清空会话", async () => {
    const store = storeWithRole("admin");
    const calls = [];
    const api = C.createAPI(store, async (url, opts) => {
      calls.push({ url, opts });
      return { ok: true, status: 204, async text() { return ""; } };
    });
    const wrapper = mount(C.components.Shell, { props: { store, api }, global: { stubs } });

    const logout = wrapper.findAll("button").find((b) => b.text() === "退出");
    await logout.trigger("click");
    await flushPromises();

    expect(store.user).toBe(null);
    expect(store.token).toBe("");
    expect(calls.some((c) => c.url === "/api/v1/auth/logout")).toBe(true);
  });
});

describe("RootApp", () => {
  it("未登录渲染登录页，登录后渲染主界面", async () => {
    const store = C.createStore();
    const api = C.createAPI(store, async () => ({ ok: true, status: 200, async text() { return ""; } }));
    const wrapper = mount(C.components.RootApp, {
      props: { store, api },
      global: {
        stubs: {
          LoginView: { template: "<div class='login-stub' />" },
          Shell: { template: "<div class='shell-stub' />" },
        },
      },
    });

    expect(wrapper.find(".login-stub").exists()).toBe(true);
    store.user = { id: 1, username: "admin", role: "admin" };
    await flushPromises();
    expect(wrapper.find(".shell-stub").exists()).toBe(true);
  });
});
