// 真实浏览器 E2E：验证「初始化 → 登录 → 建用户 → 改 ACL → 看审计」主链路，
// 以及错误密码、权限边界、账号锁定三类失败用例。
//
// 运行方式见 scripts/e2e-console.sh（会构建 control、起临时 SQLite、再跑本文件）。
import { expect, test } from "@playwright/test";

test.describe.configure({ mode: "serial" });

const ADMIN = {
  username: "e2e-admin",
  email: "e2e-admin@example.com",
  password: "e2e-admin-pass-1",
};
const USER = {
  username: "e2e-user",
  email: "e2e-user@example.com",
  password: "e2e-user-pass-1",
};
const LOCKED = {
  username: "e2e-lock",
  email: "e2e-lock@example.com",
  password: "e2e-lock-pass-1",
};

async function login(page, username, password) {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "登录控制台" })).toBeVisible();
  await page.locator("#auth-username").fill(username);
  await page.locator("#auth-password").fill(password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
}

async function createUser(page, user) {
  await page.getByRole("tab", { name: "用户" }).click();
  await page.getByRole("button", { name: "新建用户" }).click();
  const modal = page.locator(".modal");
  await modal.locator("input").nth(0).fill(user.username);
  await modal.locator("input").nth(1).fill(user.email);
  await modal.locator('input[type="password"]').fill(user.password);
  await modal.locator("select").selectOption("user");
  await modal.getByRole("button", { name: "创建", exact: true }).click();
  await expect(page.getByRole("cell", { name: user.username, exact: true })).toBeVisible();
}

test("主链路：初始化 → 登录 → 建用户 → 改 ACL → 看审计", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "初始化管理员" })).toBeVisible();

  await page.locator("#auth-username").fill(ADMIN.username);
  await page.locator("#auth-email").fill(ADMIN.email);
  await page.locator("#auth-password").fill(ADMIN.password);
  await page.locator("#auth-confirm").fill(ADMIN.password);
  await page.getByRole("button", { name: "创建管理员并登录" }).click();

  // 初始化成功后自动登录进入控制台（管理员能看到用户/设置/审计页签）。
  await expect(page.getByRole("tab", { name: "用户" })).toBeVisible();
  await expect(page.getByRole("tab", { name: "设置" })).toBeVisible();
  await expect(page.getByRole("tab", { name: "审计" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "网络概览" })).toBeVisible();

  await createUser(page, USER);
  await createUser(page, LOCKED);

  // 修改 ACL
  await page.getByRole("tab", { name: "ACL" }).click();
  const rules = [
    { Src: "10.0.0.0/24", Dst: "10.0.1.0/24", Proto: 6, Ports: [{ Lo: 80, Hi: 80 }] },
  ];
  await page.locator("textarea.editor").fill(JSON.stringify(rules, null, 2));
  await page.getByRole("button", { name: "下发规则" }).click();
  await expect(page.locator(".status")).toContainText("ACL 已下发");

  // 审计中能看到 ACL 变更与建用户记录
  await page.getByRole("tab", { name: "审计" }).click();
  await expect(page.getByRole("cell", { name: "acl_update", exact: true })).toBeVisible();
  await expect(page.getByRole("cell", { name: "user_create", exact: true }).first()).toBeVisible();
  await expect(page.getByRole("cell", { name: ADMIN.username, exact: true }).first()).toBeVisible();
});

test("失败：错误密码无法登录", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "登录控制台" })).toBeVisible();
  await page.locator("#auth-username").fill(ADMIN.username);
  await page.locator("#auth-password").fill("wrong-password-1");
  await page.getByRole("button", { name: "登录", exact: true }).click();

  await expect(page.locator('[role="alert"]')).toContainText("用户名或密码错误");
  await expect(page.getByRole("heading", { name: "登录控制台" })).toBeVisible();
});

test("失败：普通用户看不到管理页签，也无法进入用户页", async ({ page }) => {
  await login(page, USER.username, USER.password);
  await expect(page.getByRole("tab", { name: "账户" })).toBeVisible();

  await expect(page.getByRole("tab", { name: "用户" })).toHaveCount(0);
  await expect(page.getByRole("tab", { name: "设置" })).toHaveCount(0);
  await expect(page.getByRole("tab", { name: "审计" })).toHaveCount(0);

  // 普通用户仍可查看设备与 ACL（只读）。
  await page.getByRole("tab", { name: "ACL" }).click();
  await expect(page.locator("textarea.editor")).toHaveAttribute("readonly", "");
  await expect(page.getByRole("button", { name: "下发规则" })).toHaveCount(0);
});

test("失败：连续失败触发账号锁定并返回冷却提示", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "登录控制台" })).toBeVisible();
  await page.locator("#auth-username").fill(LOCKED.username);
  await page.locator("#auth-password").fill("bad-password-1");

  for (let i = 0; i < 5; i += 1) {
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await expect(page.locator('[role="alert"]')).toBeVisible();
  }
  await expect(page.locator('[role="alert"]')).toContainText("尝试次数过多");

  // 冷却期内正确密码也被拒绝。
  await page.locator("#auth-password").fill(LOCKED.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await expect(page.locator('[role="alert"]')).toContainText("尝试次数过多");
});
