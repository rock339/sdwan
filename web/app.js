/* sdwan 控制台：Vue 3（本地 vendor）+ 原生 JS，无构建步骤。
 * 所有样式走 --ds-* 设计变量；禁止玻璃拟态/装饰性渐变/3D。
 *
 * 结构：
 *   store（reactive）→ api（fetch 封装）→ 页面组件；
 *   测试通过 globalThis.SdwanConsole 拿到 createStore/createAPI/组件，不触发自动挂载。
 */
(function () {
  var VueLib = (typeof globalThis !== "undefined" && globalThis.Vue) || (typeof Vue !== "undefined" ? Vue : null);
  if (!VueLib) {
    var mount = typeof document !== "undefined" ? document.getElementById("app") : null;
    if (mount) {
      mount.innerHTML = '<div class="main"><p class="hint">Vue 3 未能加载（缺少 vendor/vue.global.prod.js）。</p></div>';
    }
    return;
  }

  var reactive = VueLib.reactive;
  var computed = VueLib.computed;
  var onMounted = VueLib.onMounted;
  var API = "/api/v1";

  function createStore() {
    return reactive({
      token: "",
      user: null,
      initialized: false,
      allowRegistration: false,
      siteName: "SD-WAN 控制台",
      toast: "",
      toastKind: "info",
      busy: false,
    });
  }

  function createAPI(store, fetchImpl) {
    var doFetch = fetchImpl || function (url, opts) { return fetch(url, opts); };

    function say(message, kind) {
      store.toast = message;
      store.toastKind = kind || "info";
    }

    function setSession(out) {
      store.token = out.token;
      store.user = out.user;
      try { localStorage.setItem("ds-token", out.token); } catch (e) { /* 隐私模式 */ }
    }

    function clearSession() {
      store.token = "";
      store.user = null;
      try { localStorage.removeItem("ds-token"); } catch (e) { /* ignore */ }
    }

    async function request(path, opts) {
      opts = opts || {};
      var headers = Object.assign({}, opts.headers);
      if (opts.body !== undefined) headers["Content-Type"] = "application/json";
      if (store.token) headers["Authorization"] = "Bearer " + store.token;
      if (opts.idempotencyKey) headers["Idempotency-Key"] = opts.idempotencyKey;

      var resp;
      try {
        resp = await doFetch(path, {
          method: opts.method || "GET",
          headers: headers,
          body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
        });
      } catch (err) {
        var netErr = new Error("网络不可达：" + err.message);
        netErr.code = "network_error";
        throw netErr;
      }

      var text = "";
      try { text = await resp.text(); } catch (e) { text = ""; }
      var data = null;
      if (text) {
        try { data = JSON.parse(text); } catch (e) { data = null; }
      }
      if (!resp.ok) {
        var err = new Error((data && data.error && data.error.message) || ("HTTP " + resp.status));
        err.status = resp.status;
        err.code = data && data.error ? data.error.code : "http_error";
        if (resp.status === 401 && !path.endsWith("/auth/login")) {
          clearSession();
        }
        throw err;
      }
      return data;
    }

    function qs(params) {
      var parts = [];
      Object.keys(params || {}).forEach(function (k) {
        var v = params[k];
        if (v !== "" && v !== null && v !== undefined) parts.push(encodeURIComponent(k) + "=" + encodeURIComponent(v));
      });
      return parts.length ? "?" + parts.join("&") : "";
    }

    var api = {
      store: store,
      request: request,
      clearSession: clearSession,
      say: say,

      setupStatus: function () { return request(API + "/setup/status"); },
      setup: async function (payload) {
        var out = await request(API + "/setup", { method: "POST", body: payload });
        setSession(out);
        return out;
      },
      login: async function (username, password) {
        var out = await request(API + "/auth/login", { method: "POST", body: { username: username, password: password } });
        setSession(out);
        return out;
      },
      register: async function (username, password) {
        var out = await request(API + "/auth/register", { method: "POST", body: { username: username, password: password } });
        setSession(out);
        return out;
      },
      logout: async function () {
        try { await request(API + "/auth/logout", { method: "POST" }); } catch (e) { /* 本地照样清理 */ }
        clearSession();
      },
      me: function () { return request(API + "/auth/me"); },
      changePassword: function (oldPassword, newPassword) {
        return request(API + "/auth/password", { method: "POST", body: { oldPassword: oldPassword, newPassword: newPassword } });
      },
      forgotPassword: function (identifier) {
        return request(API + "/auth/password/forgot", { method: "POST", body: { identifier: identifier } });
      },
      resetPassword: function (token, newPassword) {
        return request(API + "/auth/password/reset", { method: "POST", body: { token: token, newPassword: newPassword } });
      },
      sessions: function () { return request(API + "/auth/sessions"); },
      revokeSession: function (id) { return request(API + "/auth/sessions/" + encodeURIComponent(id), { method: "DELETE" }); },

      users: function (params) { return request(API + "/users" + qs(params)); },
      createUser: function (body, key) { return request(API + "/users", { method: "POST", body: body, idempotencyKey: key }); },
      patchUser: function (id, body, key) {
        return request(API + "/users/" + id, { method: "PATCH", body: body, idempotencyKey: key });
      },
      deleteUser: function (id, key) {
        return request(API + "/users/" + id, { method: "DELETE", idempotencyKey: key });
      },
      revokeUserSessions: function (id) { return request(API + "/users/" + id + "/revoke-sessions", { method: "POST" }); },

      settings: function () { return request(API + "/settings"); },
      saveSettings: function (body, key) { return request(API + "/settings", { method: "PUT", body: body, idempotencyKey: key }); },
      audit: function (params) { return request(API + "/audit" + qs(params)); },
      overview: function () { return request(API + "/overview"); },

      devices: function () { return request("/devices?net=1"); },
      relayRegions: function () { return request("/relay-regions"); },
      saveRelayRegion: function (body) { return request("/relay-regions", { method: "PUT", body: body }); },
      acl: function () { return request("/acl?net=1"); },
      saveACL: function (rules) { return request("/acl", { method: "PUT", body: { netId: 1, rules: rules } }); },
      dns: function () { return request("/dns?net=1"); },
      saveDNS: function (records) { return request("/dns", { method: "PUT", body: { netId: 1, records: records } }); },
    };
    return api;
  }

  var KIND = { 0: "直连", 1: "对等中继", 2: "区域中继" };
  function kindLabel(k) { return KIND[k] || "—"; }
  function ts(unix) {
    if (!unix) return "—";
    var d = new Date(unix * 1000);
    return d.toLocaleString();
  }

  // ---------------- 登录 / 初始化 ----------------
  var LoginView = {
    props: ["store", "api"],
    data: function () {
      return {
        mode: "login",
        username: "",
        email: "",
        password: "",
        confirm: "",
        siteName: "",
        identifier: "",
        resetToken: "",
        notice: "",
        error: "",
        busy: false,
      };
    },
    computed: {
      isSetup: function () { return this.mode === "setup"; },
      title: function () {
        if (this.mode === "setup") return "初始化管理员";
        if (this.mode === "forgot") return "找回密码";
        if (this.mode === "reset") return "重置密码";
        return "登录控制台";
      },
    },
    mounted: async function () {
      try {
        var st = await this.api.setupStatus();
        this.store.initialized = st.initialized;
        this.store.allowRegistration = st.allowRegistration;
        if (st.siteName) this.store.siteName = st.siteName;
        if (!st.initialized) this.mode = "setup";
      } catch (e) {
        this.error = e.message;
      }
    },
    methods: {
      switchMode: function (mode) {
        this.mode = mode;
        this.error = "";
        this.notice = "";
      },
      submit: async function () {
        this.error = "";
        if (this.mode === "setup") {
          if (this.password !== this.confirm) { this.error = "两次输入的密码不一致"; return; }
          if (this.password.length < 8) { this.error = "密码至少 8 位"; return; }
          this.busy = true;
          try {
            await this.api.setup({ username: this.username, email: this.email, password: this.password, siteName: this.siteName });
            this.api.say("初始化完成", "info");
          } catch (e) { this.error = e.message; } finally { this.busy = false; }
          return;
        }
        this.busy = true;
        try {
          await this.api.login(this.username, this.password);
          this.api.say("已登录", "info");
        } catch (e) { this.error = e.message; } finally { this.busy = false; }
      },
      register: async function () {
        this.error = "";
        this.busy = true;
        try {
          await this.api.register(this.username, this.password);
          this.api.say("注册成功", "info");
        } catch (e) { this.error = e.message; } finally { this.busy = false; }
      },
      sendReset: async function () {
        this.error = "";
        this.notice = "";
        if (!this.identifier) { this.error = "请输入用户名或邮箱"; return; }
        this.busy = true;
        try {
          await this.api.forgotPassword(this.identifier);
          this.notice = "如果账户存在且已绑定邮箱，重置令牌已发送。请查收邮件后在此输入令牌。";
          this.mode = "reset";
        } catch (e) { this.error = e.message; } finally { this.busy = false; }
      },
      doReset: async function () {
        this.error = "";
        if (this.password !== this.confirm) { this.error = "两次输入的新密码不一致"; return; }
        this.busy = true;
        try {
          await this.api.resetPassword(this.resetToken, this.password);
          this.mode = "login";
          this.password = "";
          this.confirm = "";
          this.resetToken = "";
          this.notice = "";
          this.api.say("密码已重置，请使用新密码登录", "info");
        } catch (e) { this.error = e.message; } finally { this.busy = false; }
      },
    },
    template: `
<div class="auth-wrap">
  <div class="auth-card">
    <div class="auth-brand">
      <span class="brand">sdwan</span>
      <span class="badge" data-state="online">控制台</span>
    </div>
    <h1 class="auth-title">{{ title }}</h1>

    <template v-if="mode === 'forgot'">
      <p class="hint">输入用户名或已绑定邮箱，系统会发送一次性重置令牌（默认写入服务日志/SMTP）。</p>
      <label class="form-label" for="forgot-identifier">用户名或邮箱</label>
      <input id="forgot-identifier" class="field" v-model="identifier" autocomplete="username" />
      <p v-if="error" class="form-error" role="alert">{{ error }}</p>
      <button class="btn btn-primary btn-block" :disabled="busy" @click="sendReset">
        {{ busy ? '发送中…' : '发送重置令牌' }}
      </button>
      <div class="auth-foot">
        <button class="link-btn" @click="switchMode('login')">返回登录</button>
        <button class="link-btn" @click="switchMode('reset')">已有令牌</button>
      </div>
    </template>

    <template v-else-if="mode === 'reset'">
      <p class="hint" v-if="notice">{{ notice }}</p>
      <label class="form-label" for="reset-token">重置令牌</label>
      <input id="reset-token" class="field mono" v-model="resetToken" autocomplete="one-time-code" />
      <label class="form-label" for="reset-password">新密码</label>
      <input id="reset-password" class="field" type="password" v-model="password" autocomplete="new-password" placeholder="至少 8 位" />
      <label class="form-label" for="reset-confirm">确认新密码</label>
      <input id="reset-confirm" class="field" type="password" v-model="confirm" autocomplete="new-password" />
      <p v-if="error" class="form-error" role="alert">{{ error }}</p>
      <button class="btn btn-primary btn-block" :disabled="busy" @click="doReset">
        {{ busy ? '提交中…' : '重置密码' }}
      </button>
      <div class="auth-foot">
        <button class="link-btn" @click="switchMode('login')">返回登录</button>
        <button class="link-btn" @click="switchMode('forgot')">重新申请</button>
      </div>
    </template>

    <template v-else>
      <p class="hint" v-if="isSetup">首次启动需要创建管理员账户；凭据只保存在本机 SQLite（Argon2id 哈希）。</p>
      <p class="hint" v-else>使用管理员为你创建的账户登录。</p>

      <label class="form-label" for="auth-username">用户名</label>
      <input id="auth-username" class="field" v-model="username" autocomplete="username" placeholder="admin" />

      <template v-if="isSetup">
        <label class="form-label" for="auth-email">邮箱（可选，用于找回密码）</label>
        <input id="auth-email" class="field" type="email" v-model="email" autocomplete="email" />
      </template>

      <label class="form-label" for="auth-password">密码</label>
      <input id="auth-password" class="field" type="password" v-model="password"
        :autocomplete="isSetup ? 'new-password' : 'current-password'" placeholder="至少 8 位" />

      <template v-if="isSetup">
        <label class="form-label" for="auth-confirm">确认密码</label>
        <input id="auth-confirm" class="field" type="password" v-model="confirm" autocomplete="new-password" />
        <label class="form-label" for="auth-site">站点名称（可选）</label>
        <input id="auth-site" class="field" v-model="siteName" placeholder="SD-WAN 控制台" />
      </template>

      <p v-if="error" class="form-error" role="alert">{{ error }}</p>
      <button class="btn btn-primary btn-block" :disabled="busy" @click="submit">
        {{ busy ? '请稍候…' : (isSetup ? '创建管理员并登录' : '登录') }}
      </button>

      <div class="auth-foot">
        <button v-if="!isSetup" class="link-btn" @click="switchMode('forgot')">忘记密码</button>
        <button v-if="store.allowRegistration && !isSetup" class="link-btn" @click="register">注册新账户</button>
      </div>
    </template>
  </div>
</div>`,
  };

  // ---------------- 概览 ----------------
  var OverviewPage = {
    props: ["store", "api"],
    data: function () { return { data: {}, regions: [], error: "", regionForm: { id: "", name: "", hosts: "" }, saving: false }; },
    mounted: function () { this.load(); },
    methods: {
      load: async function () {
        this.error = "";
        try {
          var out = await Promise.all([this.api.overview(), this.api.relayRegions()]);
          this.data = out[0] || {};
          this.regions = out[1] || [];
        } catch (e) { this.error = e.message; }
      },
      saveRegion: async function () {
        var id = parseInt(this.regionForm.id, 10);
        if (!id || !this.regionForm.name) { this.error = "区域 ID 与名称必填"; return; }
        this.saving = true;
        try {
          await this.api.saveRelayRegion({
            id: id, name: this.regionForm.name,
            hosts: this.regionForm.hosts.split(",").map(function (s) { return s.trim(); }).filter(Boolean),
          });
          this.regionForm = { id: "", name: "", hosts: "" };
          this.api.say("中继区域已保存", "info");
          await this.load();
        } catch (e) { this.error = e.message; } finally { this.saving = false; }
      },
    },
    template: `
<section class="module">
  <div class="metrics">
    <div class="metric-card-support"><article class="metric-card">
      <span class="metric-label">设备总数</span><span class="metric-value">{{ data.devices || 0 }}</span>
    </article></div>
    <div class="metric-card-support"><article class="metric-card">
      <span class="metric-label">在线设备</span><span class="metric-value">{{ data.online || 0 }}</span>
    </article></div>
    <div class="metric-card-support"><article class="metric-card">
      <span class="metric-label">中继区域</span><span class="metric-value">{{ data.relayRegions || 0 }}</span>
    </article></div>
    <div class="metric-card-support"><article class="metric-card">
      <span class="metric-label">账户数</span><span class="metric-value">{{ data.users || 0 }}</span>
    </article></div>
    <div class="metric-card-support"><article class="metric-card">
      <span class="metric-label">策略条目（ACL / DNS）</span><span class="metric-value">{{ data.aclRules || 0 }} / {{ data.dnsRecords || 0 }}</span>
    </article></div>
  </div>

  <div class="card section-gap">
    <h2 class="section-title">中继区域</h2>
    <table class="data">
      <thead><tr><th class="num">区域</th><th>名称</th><th>中继地址</th></tr></thead>
      <tbody>
        <tr v-for="r in regions" :key="r.ID">
          <td class="num">{{ r.ID }}</td><td>{{ r.Name }}</td>
          <td class="mono">{{ (r.Hosts || []).join('，') || '—' }}</td>
        </tr>
        <tr v-if="!regions.length"><td colspan="3" class="hint">暂无区域</td></tr>
      </tbody>
    </table>
    <div v-if="store.user.role === 'admin'" class="form-row section-gap">
      <input class="field field-sm mono" v-model="regionForm.id" placeholder="ID" aria-label="区域 ID" />
      <input class="field field-sm" v-model="regionForm.name" placeholder="名称" aria-label="区域名称" />
      <input class="field" v-model="regionForm.hosts" placeholder="relay1:443, relay2:443" aria-label="中继地址" />
      <button class="btn" :disabled="saving" @click="saveRegion">保存区域</button>
    </div>
    <p v-if="error" class="form-error">{{ error }}</p>
  </div>
</section>`,
  };

  // ---------------- 设备 ----------------
  var DevicesPage = {
    props: ["store", "api"],
    data: function () { return { devices: [], error: "", loading: false }; },
    mounted: function () { this.load(); },
    methods: {
      kind: kindLabel,
      load: async function () {
        this.loading = true; this.error = "";
        try { this.devices = (await this.api.devices()) || []; }
        catch (e) { this.error = e.message; }
        finally { this.loading = false; }
      },
    },
    template: `
<section class="module card">
  <div class="row-between">
    <h2 class="section-title">设备列表</h2>
    <button class="btn" :disabled="loading" @click="load">刷新</button>
  </div>
  <p v-if="error" class="form-error">{{ error }}</p>
  <table class="data">
    <thead><tr><th>节点公钥</th><th>虚拟地址</th><th>状态</th><th>路径</th><th class="num">RTT</th><th>最近切换原因</th></tr></thead>
    <tbody>
      <tr v-for="d in devices" :key="d.id">
        <td class="mono">{{ d.key }}…</td>
        <td class="mono">{{ (d.addrs || []).join('，') || '—' }}</td>
        <td><span class="badge" :data-state="d.online ? 'online' : 'offline'">{{ d.online ? '在线' : '离线' }}</span></td>
        <td>{{ kind(d.pathKind) }}</td>
        <td class="num">{{ d.pathRttMs ? d.pathRttMs + ' ms' : '—' }}</td>
        <td class="hint">{{ d.pathReason || '—' }}</td>
      </tr>
      <tr v-if="!devices.length"><td colspan="6" class="hint">暂无设备</td></tr>
    </tbody>
  </table>
</section>`,
  };

  // ---------------- ACL ----------------
  var AclPage = {
    props: ["store", "api"],
    computed: {
      isAdmin: function () { return this.store.user && this.store.user.role === "admin"; },
    },
    data: function () { return { text: "[]", count: 0, error: "", busy: false }; },
    mounted: function () { this.load(); },
    methods: {
      load: async function () {
        this.error = "";
        try {
          var out = await this.api.acl();
          this.text = JSON.stringify((out && out.rules) || [], null, 2);
          this.count = (out && out.rules ? out.rules.length : 0);
        } catch (e) { this.error = e.message; }
      },
      save: async function () {
        this.error = "";
        var rules;
        try {
          rules = JSON.parse(this.text || "[]");
          if (!Array.isArray(rules)) throw new Error("ACL 需为数组");
        } catch (e) { this.error = "JSON 解析失败：" + e.message; return; }
        this.busy = true;
        try {
          await this.api.saveACL(rules);
          this.count = rules.length;
          this.api.say("ACL 已下发（" + rules.length + " 条）", "info");
        } catch (e) { this.error = e.message; } finally { this.busy = false; }
      },
    },
    template: `
<section class="module card">
  <div class="row-between">
    <h2 class="section-title">ACL 规则（默认拒绝）</h2>
    <span class="hint">当前 {{ count }} 条</span>
  </div>
  <textarea class="editor" v-model="text" :readonly="!isAdmin" spellcheck="false"
    placeholder='[{"Src":"10.0.0.0/24","Dst":"10.0.0.2/32","Proto":17,"Ports":[{"Lo":53,"Hi":53}]}]'></textarea>
  <div class="form-row section-gap">
    <button v-if="isAdmin" class="btn btn-primary" :disabled="busy" @click="save">下发规则</button>
    <button class="btn" @click="load">重新加载</button>
    <span class="hint">Src/Dst 为虚拟网段；Proto 0 表示任意；Ports 为空表示任意端口</span>
  </div>
  <p v-if="error" class="form-error">{{ error }}</p>
</section>`,
  };

  // ---------------- DNS ----------------
  var DnsPage = {
    props: ["store", "api"],
    computed: {
      isAdmin: function () { return this.store.user && this.store.user.role === "admin"; },
    },
    data: function () { return { rows: [], error: "", busy: false }; },
    mounted: function () { this.load(); },
    methods: {
      load: async function () {
        this.error = "";
        try {
          var out = await this.api.dns();
          this.rows = ((out && out.records) || []).map(function (r) {
            return { name: r.Name, addrs: (r.Addrs || []).join(", ") };
          });
        } catch (e) { this.error = e.message; }
      },
      addRow: function () { this.rows.push({ name: "", addrs: "" }); },
      removeRow: function (i) { this.rows.splice(i, 1); },
      save: async function () {
        this.error = "";
        var records = [];
        this.rows.forEach(function (row) {
          var name = (row.name || "").trim();
          var addrs = (row.addrs || "").split(",").map(function (s) { return s.trim(); }).filter(Boolean);
          if (name && addrs.length) records.push({ Name: name, Addrs: addrs });
        });
        this.busy = true;
        try {
          await this.api.saveDNS(records);
          this.api.say("DNS 记录已下发（" + records.length + " 条）", "info");
        } catch (e) { this.error = e.message; } finally { this.busy = false; }
      },
    },
    template: `
<section class="module card">
  <h2 class="section-title">虚拟域名记录（A / AAAA）</h2>
  <div class="form-row" v-for="(row, i) in rows" :key="i">
    <input class="field" v-model="row.name" :readonly="!isAdmin" placeholder="nas.sdwan" aria-label="域名" />
    <input class="field" v-model="row.addrs" :readonly="!isAdmin" placeholder="10.0.0.2, fd00::2" aria-label="地址列表" />
    <button v-if="isAdmin" class="btn" @click="removeRow(i)" aria-label="删除该行">删除</button>
  </div>
  <div class="form-row section-gap">
    <button v-if="isAdmin" class="btn" @click="addRow">新增记录</button>
    <button v-if="isAdmin" class="btn btn-primary" :disabled="busy" @click="save">下发记录</button>
    <button class="btn" @click="load">重新加载</button>
  </div>
  <p class="hint">agent 可用 -dns-hosts 把记录写成 hosts 片段，交给 systemd-resolved 或 dnsmasq。</p>
  <p v-if="error" class="form-error">{{ error }}</p>
</section>`,
  };

  // ---------------- 用户管理 ----------------
  var UsersPage = {
    props: ["store", "api"],
    data: function () {
      return {
        items: [], total: 0, page: 1, pageSize: 20, q: "", status: "", role: "",
        error: "", showCreate: false, form: { username: "", password: "", role: "user" },
        resetTarget: null, resetPassword: "", busy: false,
      };
    },
    computed: {
      pages: function () { return Math.max(1, Math.ceil(this.total / this.pageSize)); },
    },
    mounted: function () { this.load(); },
    methods: {
      isSelf: function (u) { return this.store.user && u.id === this.store.user.id; },
      load: async function () {
        this.error = "";
        try {
          var out = await this.api.users({ page: this.page, pageSize: this.pageSize, q: this.q, status: this.status, role: this.role });
          this.items = out.items || [];
          this.total = out.total || 0;
        } catch (e) { this.error = e.message; }
      },
      search: function () { this.page = 1; this.load(); },
      prev: function () { if (this.page > 1) { this.page--; this.load(); } },
      next: function () { if (this.page < this.pages) { this.page++; this.load(); } },
      create: async function () {
        this.error = "";
        if (this.form.password.length < 8) { this.error = "密码至少 8 位"; return; }
        this.busy = true;
        try {
          var key = "user-" + Date.now() + "-" + Math.random().toString(36).slice(2, 8);
          await this.api.createUser({
            username: this.form.username, email: this.form.email,
            password: this.form.password, role: this.form.role,
          }, key);
          this.showCreate = false;
          this.form = { username: "", email: "", password: "", role: "user" };
          this.api.say("用户已创建", "info");
          await this.load();
        } catch (e) { this.error = e.message; } finally { this.busy = false; }
      },
      toggleStatus: async function (u) {
        var next = u.status === "active" ? "disabled" : "active";
        if (!window.confirm("确认将 " + u.username + " 设为 " + (next === "active" ? "启用" : "停用") + "？")) return;
        try {
          await this.api.patchUser(u.id, { status: next }, "status-" + u.id + "-" + next);
          this.api.say("状态已更新", "info");
          await this.load();
        } catch (e) { this.error = e.message; }
      },
      openReset: function (u) { this.resetTarget = u; this.resetPassword = ""; },
      openEmail: function (u) { this.emailTarget = u; this.emailValue = u.email || ""; },
      saveEmail: async function () {
        this.error = "";
        try {
          await this.api.patchUser(this.emailTarget.id, { email: this.emailValue }, "email-" + this.emailTarget.id + "-" + Date.now());
          this.api.say("邮箱已更新", "info");
          this.emailTarget = null;
          await this.load();
        } catch (e) { this.error = e.message; }
      },
      doReset: async function () {
        if (this.resetPassword.length < 8) { this.error = "密码至少 8 位"; return; }
        try {
          await this.api.patchUser(this.resetTarget.id, { password: this.resetPassword }, "reset-" + this.resetTarget.id + "-" + Date.now());
          this.api.say("密码已重置，该用户会话已失效", "info");
          this.resetTarget = null;
          this.resetPassword = "";
        } catch (e) { this.error = e.message; }
      },
      revokeSessions: async function (u) {
        try {
          await this.api.revokeUserSessions(u.id);
          this.api.say("已吊销 " + u.username + " 的全部会话", "info");
        } catch (e) { this.error = e.message; }
      },
      remove: async function (u) {
        if (!window.confirm("确认删除用户 " + u.username + "？该操作不可恢复。")) return;
        try {
          await this.api.deleteUser(u.id, "del-" + u.id + "-" + Date.now());
          this.api.say("用户已删除", "info");
          await this.load();
        } catch (e) { this.error = e.message; }
      },
      fmtTs: ts,
    },
    template: `
<section class="module card">
  <div class="row-between">
    <h2 class="section-title">用户管理</h2>
    <button class="btn btn-primary" @click="showCreate = true">新建用户</button>
  </div>

  <div class="form-row section-gap">
    <input class="field" v-model="q" placeholder="搜索用户名" aria-label="搜索用户名" @keyup.enter="search" />
    <select class="field field-sm" v-model="status" aria-label="按状态筛选" @change="search">
      <option value="">全部状态</option><option value="active">启用</option><option value="disabled">停用</option>
    </select>
    <select class="field field-sm" v-model="role" aria-label="按角色筛选" @change="search">
      <option value="">全部角色</option><option value="admin">管理员</option><option value="user">普通用户</option>
    </select>
    <button class="btn" @click="search">查询</button>
  </div>

  <p v-if="error" class="form-error">{{ error }}</p>
  <table class="data">
    <thead><tr><th>ID</th><th>用户名</th><th>邮箱</th><th>角色</th><th>状态</th><th>最后登录</th><th>操作</th></tr></thead>
    <tbody>
      <tr v-for="u in items" :key="u.id">
        <td class="num">{{ u.id }}</td>
        <td>{{ u.username }} <span v-if="isSelf(u)" class="hint">（当前）</span></td>
        <td class="hint">{{ u.email || '—' }}</td>
        <td>{{ u.role === 'admin' ? '管理员' : '普通用户' }}</td>
        <td><span class="badge" :data-state="u.status === 'active' ? 'online' : 'offline'">{{ u.status === 'active' ? '启用' : '停用' }}</span></td>
        <td class="hint">{{ fmtTs(u.lastLoginAt) }}</td>
        <td class="actions">
          <button class="link-btn" @click="toggleStatus(u)" :disabled="isSelf(u)">{{ u.status === 'active' ? '停用' : '启用' }}</button>
          <button class="link-btn" @click="openReset(u)">重置密码</button>
          <button class="link-btn" @click="openEmail(u)">邮箱</button>
          <button class="link-btn" @click="revokeSessions(u)">吊销会话</button>
          <button class="link-btn danger" @click="remove(u)" :disabled="isSelf(u)">删除</button>
        </td>
      </tr>
      <tr v-if="!items.length"><td colspan="7" class="hint">没有匹配的用户</td></tr>
    </tbody>
  </table>

  <div class="pager">
    <button class="btn" :disabled="page <= 1" @click="prev">上一页</button>
    <span class="hint">第 {{ page }} / {{ pages }} 页，共 {{ total }} 条</span>
    <button class="btn" :disabled="page >= pages" @click="next">下一页</button>
  </div>

  <div v-if="showCreate" class="modal-mask" @click.self="showCreate = false">
    <div class="modal" role="dialog" aria-label="新建用户">
      <h3 class="section-title">新建用户</h3>
      <label class="form-label">用户名</label>
      <input class="field" v-model="form.username" placeholder="3-32 位字母数字" />
      <label class="form-label">邮箱（可选，用于找回密码）</label>
      <input class="field" type="email" v-model="form.email" placeholder="user@example.com" />
      <label class="form-label">初始密码</label>
      <input class="field" type="password" v-model="form.password" placeholder="至少 8 位" />
      <label class="form-label">角色</label>
      <select class="field" v-model="form.role">
        <option value="user">普通用户</option><option value="admin">管理员</option>
      </select>
      <div class="form-row section-gap">
        <button class="btn btn-primary" :disabled="busy" @click="create">创建</button>
        <button class="btn" @click="showCreate = false">取消</button>
      </div>
    </div>
  </div>

  <div v-if="emailTarget" class="modal-mask" @click.self="emailTarget = null">
    <div class="modal" role="dialog" aria-label="修改邮箱">
      <h3 class="section-title">修改邮箱：{{ emailTarget.username }}</h3>
      <input class="field" type="email" v-model="emailValue" placeholder="user@example.com" />
      <div class="form-row section-gap">
        <button class="btn btn-primary" @click="saveEmail">保存</button>
        <button class="btn" @click="emailTarget = null">取消</button>
      </div>
    </div>
  </div>

  <div v-if="resetTarget" class="modal-mask" @click.self="resetTarget = null">
    <div class="modal" role="dialog" aria-label="重置密码">
      <h3 class="section-title">重置密码：{{ resetTarget.username }}</h3>
      <input class="field" type="password" v-model="resetPassword" placeholder="至少 8 位" />
      <div class="form-row section-gap">
        <button class="btn btn-primary" @click="doReset">确认重置</button>
        <button class="btn" @click="resetTarget = null">取消</button>
      </div>
    </div>
  </div>
</section>`,
  };

  // ---------------- 系统设置 ----------------
  var SettingsPage = {
    props: ["store", "api"],
    data: function () { return { form: { siteName: "", allowRegistration: false, sessionTTLHours: 24 }, error: "", busy: false, loaded: false }; },
    mounted: function () { this.load(); },
    methods: {
      load: async function () {
        try {
          var out = await this.api.settings();
          this.form = {
            siteName: out.siteName, allowRegistration: out.allowRegistration, sessionTTLHours: out.sessionTTLHours,
            loginMaxFailures: out.loginMaxFailures, loginIPMaxFailures: out.loginIPMaxFailures,
            loginWindowMinutes: out.loginWindowMinutes, loginLockMinutes: out.loginLockMinutes,
            passwordResetTTLMinutes: out.passwordResetTTLMinutes,
          };
          this.store.siteName = out.siteName;
          this.loaded = true;
        } catch (e) { this.error = e.message; }
      },
      save: async function () {
        this.error = "";
        this.busy = true;
        try {
          var out = await this.api.saveSettings(this.form, "settings-" + Date.now());
          this.form = {
            siteName: out.siteName, allowRegistration: out.allowRegistration, sessionTTLHours: out.sessionTTLHours,
            loginMaxFailures: out.loginMaxFailures, loginIPMaxFailures: out.loginIPMaxFailures,
            loginWindowMinutes: out.loginWindowMinutes, loginLockMinutes: out.loginLockMinutes,
            passwordResetTTLMinutes: out.passwordResetTTLMinutes,
          };
          this.store.siteName = out.siteName;
          this.api.say("设置已保存", "info");
        } catch (e) { this.error = e.message; } finally { this.busy = false; }
      },
    },
    template: `
<section class="module card">
  <h2 class="section-title">系统设置</h2>
  <p v-if="error" class="form-error">{{ error }}</p>
  <template v-if="loaded">
    <label class="form-label">站点名称</label>
    <input class="field" v-model="form.siteName" maxlength="64" />
    <label class="form-label">会话有效期（小时，1-720）</label>
    <input class="field field-sm mono" type="number" min="1" max="720" v-model.number="form.sessionTTLHours" />
    <label class="check-row">
      <input type="checkbox" v-model="form.allowRegistration" />
      <span>允许自助注册（注册账户默认角色为普通用户）</span>
    </label>
    <h3 class="section-title section-gap">登录保护</h3>
    <div class="form-grid">
      <div>
        <label class="form-label">账号失败阈值（次）</label>
        <input class="field mono" type="number" min="1" max="100" v-model.number="form.loginMaxFailures" />
      </div>
      <div>
        <label class="form-label">IP 失败阈值（次）</label>
        <input class="field mono" type="number" min="1" max="1000" v-model.number="form.loginIPMaxFailures" />
      </div>
      <div>
        <label class="form-label">统计窗口（分钟）</label>
        <input class="field mono" type="number" min="1" max="1440" v-model.number="form.loginWindowMinutes" />
      </div>
      <div>
        <label class="form-label">冷却时长（分钟）</label>
        <input class="field mono" type="number" min="1" max="1440" v-model.number="form.loginLockMinutes" />
      </div>
      <div>
        <label class="form-label">重置令牌有效期（分钟）</label>
        <input class="field mono" type="number" min="5" max="1440" v-model.number="form.passwordResetTTLMinutes" />
      </div>
    </div>
    <div class="form-row section-gap">
      <button class="btn btn-primary" :disabled="busy" @click="save">保存设置</button>
    </div>
    <p class="hint section-gap">会话时长在下一次登录时生效；已有会话保留原到期时间。</p>
  </template>
</section>`,
  };

  // ---------------- 审计 ----------------
  var AuditPage = {
    props: ["store", "api"],
    data: function () {
      return { items: [], total: 0, page: 1, pageSize: 20, action: "", error: "" };
    },
    computed: {
      pages: function () { return Math.max(1, Math.ceil(this.total / this.pageSize)); },
    },
    mounted: function () { this.load(); },
    methods: {
      load: async function () {
        this.error = "";
        try {
          var out = await this.api.audit({ page: this.page, pageSize: this.pageSize, action: this.action });
          this.items = out.items || [];
          this.total = out.total || 0;
        } catch (e) { this.error = e.message; }
      },
      filter: function () { this.page = 1; this.load(); },
      prev: function () { if (this.page > 1) { this.page--; this.load(); } },
      next: function () { if (this.page < this.pages) { this.page++; this.load(); } },
      fmtTs: ts,
    },
    template: `
<section class="module card">
  <div class="row-between">
    <h2 class="section-title">操作审计</h2>
    <select class="field field-sm" v-model="action" @change="filter" aria-label="按动作筛选">
      <option value="">全部动作</option>
      <option value="login">登录</option>
      <option value="login_failed">登录失败</option>
      <option value="logout">登出</option>
      <option value="setup">初始化</option>
      <option value="user_create">创建用户</option>
      <option value="user_update">更新用户</option>
      <option value="user_disable">停用用户</option>
      <option value="user_enable">启用用户</option>
      <option value="user_delete">删除用户</option>
      <option value="password_change">修改密码</option>
      <option value="session_revoke">吊销会话</option>
      <option value="sessions_revoke">批量吊销会话</option>
      <option value="settings_update">更新设置</option>
    </select>
  </div>
  <p v-if="error" class="form-error">{{ error }}</p>
  <table class="data">
    <thead><tr><th>时间</th><th>用户</th><th>动作</th><th>对象</th><th>详情</th><th>结果</th><th>IP</th></tr></thead>
    <tbody>
      <tr v-for="e in items" :key="e.id">
        <td class="hint">{{ fmtTs(e.at) }}</td>
        <td>{{ e.username || '—' }}</td>
        <td class="mono">{{ e.action }}</td>
        <td>{{ e.target || '—' }}</td>
        <td class="hint">{{ e.detail || '—' }}</td>
        <td><span class="badge" :data-state="e.result === 'ok' ? 'online' : 'offline'">{{ e.result === 'ok' ? '成功' : '拒绝' }}</span></td>
        <td class="mono">{{ e.ip || '—' }}</td>
      </tr>
      <tr v-if="!items.length"><td colspan="7" class="hint">暂无记录</td></tr>
    </tbody>
  </table>
  <div class="pager">
    <button class="btn" :disabled="page <= 1" @click="prev">上一页</button>
    <span class="hint">第 {{ page }} / {{ pages }} 页，共 {{ total }} 条</span>
    <button class="btn" :disabled="page >= pages" @click="next">下一页</button>
  </div>
</section>`,
  };

  // ---------------- 账户（改密 + 会话） ----------------
  var AccountPage = {
    props: ["store", "api"],
    data: function () { return { oldPassword: "", newPassword: "", confirm: "", sessions: [], error: "", notice: "" }; },
    mounted: function () { this.loadSessions(); },
    methods: {
      loadSessions: async function () {
        try { this.sessions = (await this.api.sessions()).items || []; }
        catch (e) { this.error = e.message; }
      },
      changePassword: async function () {
        this.error = ""; this.notice = "";
        if (this.newPassword !== this.confirm) { this.error = "两次输入的新密码不一致"; return; }
        try {
          await this.api.changePassword(this.oldPassword, this.newPassword);
          this.oldPassword = ""; this.newPassword = ""; this.confirm = "";
          this.notice = "密码已更新，其它会话已失效";
          await this.loadSessions();
        } catch (e) { this.error = e.message; }
      },
      revoke: async function (s) {
        if (s.current) { this.error = "不能在这里吊销当前会话，请使用退出登录"; return; }
        try {
          await this.api.revokeSession(s.id);
          await this.loadSessions();
        } catch (e) { this.error = e.message; }
      },
      fmtTs: ts,
    },
    template: `
<section class="module">
  <div class="card">
    <h2 class="section-title">修改密码</h2>
    <label class="form-label">当前密码</label>
    <input class="field" type="password" v-model="oldPassword" autocomplete="current-password" />
    <label class="form-label">新密码</label>
    <input class="field" type="password" v-model="newPassword" autocomplete="new-password" placeholder="至少 8 位" />
    <label class="form-label">确认新密码</label>
    <input class="field" type="password" v-model="confirm" autocomplete="new-password" />
    <div class="form-row section-gap">
      <button class="btn btn-primary" @click="changePassword">更新密码</button>
    </div>
    <p v-if="notice" class="form-success">{{ notice }}</p>
    <p v-if="error" class="form-error">{{ error }}</p>
  </div>

  <div class="card section-gap">
    <div class="row-between">
      <h2 class="section-title">登录会话</h2>
      <button class="btn" @click="loadSessions">刷新</button>
    </div>
    <table class="data">
      <thead><tr><th>创建时间</th><th>最近活跃</th><th>到期时间</th><th>IP</th><th>客户端</th><th>操作</th></tr></thead>
      <tbody>
        <tr v-for="s in sessions" :key="s.id">
          <td class="hint">{{ fmtTs(s.createdAt) }}</td>
          <td class="hint">{{ fmtTs(s.lastSeenAt) }}</td>
          <td class="hint">{{ fmtTs(s.expiresAt) }}</td>
          <td class="mono">{{ s.ip || '—' }}</td>
          <td class="hint">{{ s.userAgent || '—' }}</td>
          <td>
            <span v-if="s.current" class="badge" data-state="online">当前会话</span>
            <button v-else class="link-btn danger" @click="revoke(s)">吊销</button>
          </td>
        </tr>
        <tr v-if="!sessions.length"><td colspan="6" class="hint">暂无会话</td></tr>
      </tbody>
    </table>
  </div>
</section>`,
  };

  // ---------------- Shell ----------------
  var Shell = {
    props: ["store", "api"],
    components: {
      OverviewPage: OverviewPage, DevicesPage: DevicesPage, AclPage: AclPage, DnsPage: DnsPage,
      UsersPage: UsersPage, SettingsPage: SettingsPage, AuditPage: AuditPage, AccountPage: AccountPage,
    },
    data: function () { return { tab: "overview" }; },
    computed: {
      isAdmin: function () { return this.store.user && this.store.user.role === "admin"; },
      tabs: function () {
        var list = [["overview", "概览"], ["devices", "设备"], ["acl", "ACL"], ["dns", "DNS"]];
        if (this.isAdmin) list.push(["users", "用户"], ["settings", "设置"], ["audit", "审计"]);
        list.push(["account", "账户"]);
        return list;
      },
    },
    methods: {
      logout: async function () { await this.api.logout(); },
      setTheme: function () {
        var next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
        document.documentElement.dataset.theme = next;
        try { localStorage.setItem("ds-theme", next); } catch (e) { /* ignore */ }
      },
    },
    template: `
<div class="app">
  <header class="topbar">
    <span class="brand">{{ store.siteName }}</span>
    <nav class="tabs" role="tablist">
      <button v-for="[id, label] in tabs" :key="id" class="tab" role="tab"
        :aria-selected="tab === id" @click="tab = id">{{ label }}</button>
    </nav>
    <span class="spacer"></span>
    <span v-if="store.user" class="hint user-chip">{{ store.user.username }}<template v-if="isAdmin"> · 管理员</template></span>
    <button class="icon-btn" aria-label="切换主题" @click="setTheme">主题</button>
    <button class="btn" @click="logout">退出</button>
  </header>

  <main class="main">
    <h1 class="page-title">{{ ({overview:'网络概览',devices:'设备列表',acl:'ACL 规则',dns:'DNS 记录',users:'用户管理',settings:'系统设置',audit:'操作审计',account:'我的账户'})[tab] }}</h1>
    <overview-page v-if="tab === 'overview'" :store="store" :api="api" />
    <devices-page v-else-if="tab === 'devices'" :store="store" :api="api" />
    <acl-page v-else-if="tab === 'acl'" :store="store" :api="api" />
    <dns-page v-else-if="tab === 'dns'" :store="store" :api="api" />
    <users-page v-else-if="tab === 'users' && isAdmin" :store="store" :api="api" />
    <settings-page v-else-if="tab === 'settings' && isAdmin" :store="store" :api="api" />
    <audit-page v-else-if="tab === 'audit' && isAdmin" :store="store" :api="api" />
    <account-page v-else-if="tab === 'account'" :store="store" :api="api" />
    <p v-if="store.toast" class="status" :data-kind="store.toastKind" role="status">{{ store.toast }}</p>
  </main>
</div>`,
  };

  var RootApp = {
    props: ["store", "api"],
    components: { LoginView: LoginView, Shell: Shell },
    template: `<login-view v-if="!store.user" :store="store" :api="api" /><shell v-else :store="store" :api="api" />`,
  };

  function boot() {
    var el = typeof document !== "undefined" ? document.getElementById("app") : null;
    if (!el) return null;
    var store = createStore();
    try { store.token = localStorage.getItem("ds-token") || ""; } catch (e) { /* ignore */ }
    try { document.documentElement.dataset.theme = localStorage.getItem("ds-theme") || "light"; } catch (e) { /* ignore */ }
    var api = createAPI(store);
    var app = VueLib.createApp({
      components: { RootApp: RootApp },
      data: function () { return { store: store, api: api }; },
      mounted: async function () {
        if (store.token) {
          try {
            var out = await api.me();
            store.user = out.user;
          } catch (e) { api.clearSession(); }
        }
        try {
          var st = await api.setupStatus();
          store.initialized = st.initialized;
          store.allowRegistration = st.allowRegistration;
          if (st.siteName) store.siteName = st.siteName;
        } catch (e) { /* 登录页会再次尝试 */ }
      },
      template: `<root-app :store="store" :api="api" />`,
    });
    app.mount(el);
    return app;
  }

  globalThis.SdwanConsole = {
    createStore: createStore,
    createAPI: createAPI,
    components: {
      LoginView: LoginView, Shell: Shell, OverviewPage: OverviewPage, DevicesPage: DevicesPage,
      AclPage: AclPage, DnsPage: DnsPage, UsersPage: UsersPage, SettingsPage: SettingsPage,
      AuditPage: AuditPage, AccountPage: AccountPage, RootApp: RootApp,
    },
    boot: boot,
  };

  if (typeof document !== "undefined" && document.getElementById("app")) {
    boot();
  }
})();
