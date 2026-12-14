import { beforeEach, describe, expect, it } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";
import { loadConsole, mockFetch } from "./helpers";

let C;

beforeEach(async () => {
  C = await loadConsole();
  localStorage.clear();
});

function adminStore() {
  const store = C.createStore();
  store.token = "tok-admin";
  store.user = { id: 1, username: "admin", role: "admin" };
  return store;
}

describe("SettingsPage", () => {
  it("加载设置并保存修改", async () => {
    const store = adminStore();
    const fetchImpl = mockFetch([
      {
        method: "GET",
        path: "/api/v1/settings",
        body: {
          siteName: "旧站点", allowRegistration: false, sessionTTLHours: 24,
          loginMaxFailures: 5, loginIPMaxFailures: 20, loginWindowMinutes: 15,
          loginLockMinutes: 15, passwordResetTTLMinutes: 30,
        },
      },
      {
        method: "PUT",
        path: "/api/v1/settings",
        body: {
          siteName: "新站点", allowRegistration: true, sessionTTLHours: 12,
          loginMaxFailures: 3, loginIPMaxFailures: 10, loginWindowMinutes: 5,
          loginLockMinutes: 2, passwordResetTTLMinutes: 15,
        },
      },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.SettingsPage, { props: { store, api } });
    await flushPromises();

    const text = wrapper.find("input.field");
    expect(text.element.value).toBe("旧站点");

    await text.setValue("新站点");
    const numbers = wrapper.findAll('input[type="number"]');
    await numbers[0].setValue("12"); // 会话时长
    await numbers[1].setValue("3"); // 账号失败阈值
    await numbers[2].setValue("10"); // IP 阈值
    await numbers[3].setValue("5"); // 统计窗口
    await numbers[4].setValue("2"); // 冷却时长
    await numbers[5].setValue("15"); // 重置令牌有效期
    await wrapper.find('input[type="checkbox"]').setValue(true);
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    const put = fetchImpl.calls.find((c) => c.method === "PUT");
    expect(JSON.parse(put.body)).toMatchObject({
      siteName: "新站点", allowRegistration: true, sessionTTLHours: 12,
      loginMaxFailures: 3, loginIPMaxFailures: 10, loginWindowMinutes: 5,
      loginLockMinutes: 2, passwordResetTTLMinutes: 15,
    });
    expect(store.siteName).toBe("新站点");
    expect(store.toast).toContain("设置已保存");
  });
});

describe("AccountPage", () => {
  it("修改密码后提示并刷新会话", async () => {
    const store = adminStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/auth/sessions", body: { items: [{ id: "s1", current: true, createdAt: 1, lastSeenAt: 2, expiresAt: 3, ip: "127.0.0.1" }] } },
      { method: "POST", path: "/api/v1/auth/password", status: 204, body: null },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.AccountPage, { props: { store, api } });
    await flushPromises();

    const inputs = wrapper.findAll('input[type="password"]');
    await inputs[0].setValue("old-pass-1");
    await inputs[1].setValue("new-pass-12");
    await inputs[2].setValue("new-pass-12");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    expect(wrapper.text()).toContain("密码已更新");
    expect(fetchImpl.calls.some((c) => c.method === "POST" && c.url.endsWith("/auth/password"))).toBe(true);
  });

  it("当前会话不可在列表内吊销", async () => {
    const store = adminStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/auth/sessions", body: { items: [{ id: "s1", current: true, createdAt: 1, lastSeenAt: 2, expiresAt: 3 }] } },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.AccountPage, { props: { store, api } });
    await flushPromises();

    expect(wrapper.text()).toContain("当前会话");
  });
});

describe("AuditPage", () => {
  it("渲染审计记录并支持分页", async () => {
    const store = adminStore();
    const fetchImpl = mockFetch([
      {
        method: "GET",
        path: "/api/v1/audit",
        body: {
          items: [{ id: 1, at: 1700000000, username: "admin", action: "login", target: "", detail: "", result: "ok", ip: "127.0.0.1" }],
          page: 1,
          pageSize: 20,
          total: 1,
        },
      },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.AuditPage, { props: { store, api } });
    await flushPromises();

    expect(wrapper.text()).toContain("login");
    expect(wrapper.text()).toContain("成功");
  });
});
