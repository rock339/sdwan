// 测试辅助：加载全局构建的 app.js，并提供 fetch / Response 假实现。
import * as Vue from "vue";

let loaded = false;

export async function loadConsole() {
  if (!loaded) {
    globalThis.Vue = Vue;
    await import("../app.js");
    loaded = true;
  }
  if (!globalThis.SdwanConsole) {
    throw new Error("app.js 未导出 SdwanConsole");
  }
  return globalThis.SdwanConsole;
}

export function jsonResponse(body, status = 200, headers = {}) {
  return {
    ok: status >= 200 && status < 300,
    status,
    headers: {
      get(name) {
        if (name.toLowerCase() === "content-type") return "application/json";
        return headers[name.toLowerCase()] || null;
      },
    },
    async text() {
      return body === undefined ? "" : JSON.stringify(body);
    },
  };
}

/**
 * 按路由返回响应的 fetch 假实现。
 * routes: [{ method, path, status?, body? }]，path 可用前缀匹配。
 */
export function mockFetch(routes) {
  const calls = [];
  const impl = async (url, opts = {}) => {
    const method = opts.method || "GET";
    const hit = routes.find(
      (r) => (r.method || "GET") === method && url.startsWith(r.path),
    );
    calls.push({ url, method, headers: opts.headers || {}, body: opts.body });
    if (!hit) {
      return jsonResponse({ error: { code: "not_found", message: "no route " + url } }, 404);
    }
    return jsonResponse(hit.body === undefined ? null : hit.body, hit.status || 200, hit.headers);
  };
  impl.calls = calls;
  return impl;
}

export function errorResponse(code, message, status) {
  return { status, body: { error: { code, message } } };
}
