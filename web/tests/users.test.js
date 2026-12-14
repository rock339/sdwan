import { beforeEach, describe, expect, it, vi } from "vitest";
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

const twoUsers = {
  items: [
    { id: 1, username: "admin", role: "admin", status: "active", lastLoginAt: 1700000000 },
    { id: 2, username: "alice", role: "user", status: "active", lastLoginAt: 0 },
  ],
  page: 1,
  pageSize: 20,
  total: 2,
};

describe("UsersPage", () => {
  it("渲染用户列表与角色/状态", async () => {
    const store = adminStore();
    const fetchImpl = mockFetch([{ method: "GET", path: "/api/v1/users", body: twoUsers }]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.UsersPage, { props: { store, api } });
    await flushPromises();

    expect(wrapper.text()).toContain("alice");
    expect(wrapper.text()).toContain("管理员");
    expect(wrapper.text()).toContain("普通用户");
    expect(wrapper.text()).toContain("第 1 / 1 页");
  });

  it("新建用户通过 Idempotency-Key 提交并刷新列表", async () => {
    const store = adminStore();
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/users", body: twoUsers },
      { method: "POST", path: "/api/v1/users", status: 201, body: { id: 3, username: "bob" } },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.UsersPage, { props: { store, api } });
    await flushPromises();

    await wrapper.find("button.btn-primary").trigger("click");
    const fields = wrapper.findAll(".modal .field");
    await fields[0].setValue("bob");
    await fields[1].setValue("bob@example.com");
    await fields[2].setValue("bob-pass-1");
    await fields[3].setValue("user");
    const createBtn = wrapper.findAll(".modal button").find((b) => b.text() === "创建");
    await createBtn.trigger("click");
    await flushPromises();

    const post = fetchImpl.calls.find((c) => c.method === "POST");
    expect(post.headers["Idempotency-Key"]).toBeTruthy();
    expect(JSON.parse(post.body)).toMatchObject({ username: "bob", email: "bob@example.com", role: "user" });
    expect(fetchImpl.calls.filter((c) => c.method === "GET").length).toBeGreaterThanOrEqual(2);
  });

  it("分页参数随翻页变化", async () => {
    const store = adminStore();
    const many = {
      items: [{ id: 1, username: "admin", role: "admin", status: "active" }],
      page: 1,
      pageSize: 20,
      total: 25,
    };
    const fetchImpl = mockFetch([{ method: "GET", path: "/api/v1/users", body: many }]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.UsersPage, { props: { store, api } });
    await flushPromises();

    const next = wrapper.findAll(".pager button").find((b) => b.text() === "下一页");
    await next.trigger("click");
    await flushPromises();

    const last = fetchImpl.calls.filter((c) => c.method === "GET").pop();
    expect(last.url).toContain("page=2");
  });

  it("停用用户时发送 PATCH 并带幂等键", async () => {
    const store = adminStore();
    vi.spyOn(window, "confirm").mockReturnValue(true);
    const fetchImpl = mockFetch([
      { method: "GET", path: "/api/v1/users", body: twoUsers },
      { method: "PATCH", path: "/api/v1/users/2", body: { id: 2, status: "disabled" } },
    ]);
    const api = C.createAPI(store, fetchImpl);
    const wrapper = mount(C.components.UsersPage, { props: { store, api } });
    await flushPromises();

    const row = wrapper.findAll("tbody tr")[1];
    const disable = row.findAll("button").find((b) => b.text() === "停用");
    await disable.trigger("click");
    await flushPromises();

    const patch = fetchImpl.calls.find((c) => c.method === "PATCH");
    expect(patch.url).toContain("/api/v1/users/2");
    expect(JSON.parse(patch.body)).toEqual({ status: "disabled" });
    expect(patch.headers["Idempotency-Key"]).toBeTruthy();
  });
});
