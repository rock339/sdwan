import { beforeEach, describe, expect, it, vi } from "vitest";
import { errorResponse, jsonResponse, loadConsole, mockFetch } from "./helpers";

let C;

beforeEach(async () => {
  C = await loadConsole();
  localStorage.clear();
});

describe("createAPI", () => {
  it("登录后保存令牌，并在后续请求带 Bearer", async () => {
    const store = C.createStore();
    const fetchImpl = mockFetch([
      { method: "POST", path: "/api/v1/auth/login", body: { token: "tok-1", expiresAt: 123, user: { id: 1, username: "admin", role: "admin" } } },
      { method: "GET", path: "/api/v1/users", body: { items: [], page: 1, pageSize: 20, total: 0 } },
    ]);
    const api = C.createAPI(store, fetchImpl);

    await api.login("admin", "admin-pass-1");
    expect(store.token).toBe("tok-1");
    expect(store.user.username).toBe("admin");
    expect(localStorage.getItem("ds-token")).toBe("tok-1");

    await api.users({ page: 1 });
    const call = fetchImpl.calls.find((c) => c.url.startsWith("/api/v1/users"));
    expect(call.headers.Authorization).toBe("Bearer tok-1");
  });

  it("错误响应映射为统一错误码，401 会清理本地会话", async () => {
    const store = C.createStore();
    store.token = "stale";
    store.user = { id: 1, username: "admin" };
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/users", ...errorResponse("unauthorized", "未登录或会话已失效", 401) },
    ]);
    const api = C.createAPI(store, fetchImpl);

    await expect(api.users({})).rejects.toMatchObject({ status: 401, code: "unauthorized", message: "未登录或会话已失效" });
    expect(store.token).toBe("");
    expect(store.user).toBe(null);
  });

  it("变更请求携带 Idempotency-Key", async () => {
    const store = C.createStore();
    store.token = "tok";
    const fetchImpl = mockFetch([
      { method: "POST", path: "/api/v1/users", status: 201, body: { id: 2, username: "bob" } },
    ]);
    const api = C.createAPI(store, fetchImpl);

    await api.createUser({ username: "bob", password: "bob-pass-1", role: "user" }, "key-1");
    const call = fetchImpl.calls[0];
    expect(call.headers["Idempotency-Key"]).toBe("key-1");
    expect(JSON.parse(call.body)).toMatchObject({ username: "bob", role: "user" });
  });

  it("网络异常转成 network_error", async () => {
    const store = C.createStore();
    const api = C.createAPI(store, async () => { throw new Error("boom"); });
    await expect(api.setupStatus()).rejects.toMatchObject({ code: "network_error" });
  });

  it("logout 后清空令牌", async () => {
    const store = C.createStore();
    store.token = "tok";
    store.user = { id: 1, username: "admin" };
    const fetchImpl = mockFetch([{ method: "POST", path: "/api/v1/auth/logout", status: 204, body: null }]);
    const api = C.createAPI(store, fetchImpl);
    await api.logout();
    expect(store.token).toBe("");
    expect(store.user).toBe(null);
  });
});

describe("jsonResponse 帮助函数", () => {
  it("模拟响应可被解析", async () => {
    const resp = jsonResponse({ ok: true });
    expect(resp.ok).toBe(true);
    expect(JSON.parse(await resp.text())).toEqual({ ok: true });
  });
});
