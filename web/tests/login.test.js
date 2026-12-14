import { beforeEach, describe, expect, it } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";
import { loadConsole, mockFetch } from "./helpers";

let C;

beforeEach(async () => {
  C = await loadConsole();
  localStorage.clear();
});

async function fill(wrapper, selector, value) {
  const input = wrapper.find(selector);
  await input.setValue(value);
}

describe("LoginView", () => {
  it("首次启动进入管理员初始化流程", async () => {
    const store = C.createStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/setup/status", body: { initialized: false, allowRegistration: false, siteName: "SD-WAN 控制台" } },
      { method: "POST", path: "/api/v1/setup", status: 201, body: { token: "tok", expiresAt: 1, user: { id: 1, username: "admin", role: "admin" } } },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.LoginView, { props: { store, api } });
    await flushPromises();

    expect(wrapper.text()).toContain("初始化管理员");
    await fill(wrapper, "#auth-username", "admin");
    await fill(wrapper, "#auth-password", "admin-pass-1");
    await fill(wrapper, "#auth-confirm", "admin-pass-1");
    await fill(wrapper, "#auth-site", "测试站点");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    expect(store.user.username).toBe("admin");
    const call = fetchImpl.calls.find((c) => c.url === "/api/v1/setup");
    expect(JSON.parse(call.body)).toMatchObject({ username: "admin", siteName: "测试站点" });
  });

  it("两次密码不一致时不发请求", async () => {
    const store = C.createStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/setup/status", body: { initialized: false } },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.LoginView, { props: { store, api } });
    await flushPromises();

    await fill(wrapper, "#auth-username", "admin");
    await fill(wrapper, "#auth-password", "admin-pass-1");
    await fill(wrapper, "#auth-confirm", "different-pass");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    expect(wrapper.text()).toContain("两次输入的密码不一致");
    expect(fetchImpl.calls.some((c) => c.url === "/api/v1/setup")).toBe(false);
  });

  it("已初始化时展示登录并完成会话", async () => {
    const store = C.createStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/setup/status", body: { initialized: true, allowRegistration: true, siteName: "生产控制台" } },
      { method: "POST", path: "/api/v1/auth/login", body: { token: "tok-2", expiresAt: 1, user: { id: 2, username: "admin", role: "admin" } } },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.LoginView, { props: { store, api } });
    await flushPromises();

    expect(wrapper.text()).toContain("登录控制台");
    await fill(wrapper, "#auth-username", "admin");
    await fill(wrapper, "#auth-password", "admin-pass-1");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    expect(store.token).toBe("tok-2");
    expect(store.siteName).toBe("生产控制台");
  });

  it("登录失败展示统一错误消息", async () => {
    const store = C.createStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/setup/status", body: { initialized: true } },
      { method: "POST", path: "/api/v1/auth/login", status: 401, body: { error: { code: "invalid_credentials", message: "用户名或密码错误" } } },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.LoginView, { props: { store, api } });
    await flushPromises();

    await fill(wrapper, "#auth-username", "admin");
    await fill(wrapper, "#auth-password", "wrong");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    expect(wrapper.find('[role="alert"]').text()).toContain("用户名或密码错误");
  });
});

describe("密码找回", () => {
  it("申请重置并进入令牌输入页", async () => {
    const store = C.createStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/setup/status", body: { initialized: true } },
      { method: "POST", path: "/api/v1/auth/password/forgot", status: 204, body: null },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.LoginView, { props: { store, api } });
    await flushPromises();

    const forgot = wrapper.findAll("button").find((b) => b.text() === "忘记密码");
    await forgot.trigger("click");
    await wrapper.find("#forgot-identifier").setValue("admin@example.com");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    expect(wrapper.text()).toContain("重置令牌");
    const call = fetchImpl.calls.find((c) => c.url === "/api/v1/auth/password/forgot");
    expect(JSON.parse(call.body)).toEqual({ identifier: "admin@example.com" });
  });

  it("提交令牌与新密码", async () => {
    const store = C.createStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/setup/status", body: { initialized: true } },
      { method: "POST", path: "/api/v1/auth/password/reset", status: 204, body: null },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.LoginView, { props: { store, api } });
    await flushPromises();

    const forgot = wrapper.findAll("button").find((b) => b.text() === "忘记密码");
    await forgot.trigger("click");
    const existing = wrapper.findAll("button").find((b) => b.text() === "已有令牌");
    await existing.trigger("click");
    await wrapper.find("#reset-token").setValue("tok-reset");
    await wrapper.find("#reset-password").setValue("new-pass-123");
    await wrapper.find("#reset-confirm").setValue("new-pass-123");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    const call = fetchImpl.calls.find((c) => c.url === "/api/v1/auth/password/reset");
    expect(JSON.parse(call.body)).toEqual({ token: "tok-reset", newPassword: "new-pass-123" });
  });

  it("新密码不一致时不提交", async () => {
    const store = C.createStore();
    const fetchImpl = mockFetch([{ method: "GET", path: "/api/v1/setup/status", body: { initialized: true } }]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.LoginView, { props: { store, api } });
    await flushPromises();

    const forgot = wrapper.findAll("button").find((b) => b.text() === "忘记密码");
    await forgot.trigger("click");
    const existing = wrapper.findAll("button").find((b) => b.text() === "已有令牌");
    await existing.trigger("click");
    await wrapper.find("#reset-token").setValue("tok-reset");
    await wrapper.find("#reset-password").setValue("new-pass-123");
    await wrapper.find("#reset-confirm").setValue("different-123");
    await wrapper.find("button.btn-primary").trigger("click");
    await flushPromises();

    expect(wrapper.text()).toContain("两次输入的新密码不一致");
    expect(fetchImpl.calls.some((c) => c.url === "/api/v1/auth/password/reset")).toBe(false);
  });
});
