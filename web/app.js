/* 最小控制台：Vue3 + 原生 JS，无构建步骤；所有样式走 --ds-* 变量。 */
(function () {
  if (typeof Vue === "undefined") {
    document.getElementById("app").innerHTML =
      '<div class="main"><p class="hint">Vue 3 未能加载（离线或 CDN 不可达）。请将 vue.global.prod.js 放到 web/ 目录并改用本地引用。</p></div>';
    return;
  }

  const API = "";
  const NET = 1;
  const { createApp, ref, computed, onMounted } = Vue;

  async function api(path, options) {
    const opts = Object.assign({}, options);
    const token = localStorage.getItem("ds-token") || "";
    if (token) {
      opts.headers = Object.assign({}, opts.headers, { Authorization: "Bearer " + token });
    }
    const resp = await fetch(API + path, opts);
    if (resp.status === 401) throw new Error("未授权：请填写管理令牌");
    if (!resp.ok) throw new Error(path + " -> HTTP " + resp.status);
    const type = resp.headers.get("content-type") || "";
    return type.includes("application/json") ? resp.json() : null;
  }

  createApp({
    setup() {
      const tab = ref("overview");
      const theme = ref(localStorage.getItem("ds-theme") || "light");
      const devices = ref([]);
      const regions = ref([]);
      const aclCount = ref(0);
      const dnsCount = ref(0);
      const aclText = ref("[]");
      const dnsRows = ref([]);
      const status = ref("");
      const token = ref(localStorage.getItem("ds-token") || "");
      const KIND = { 0: "直连", 1: "对等中继", 2: "区域中继" };
      const kindLabel = (k) => KIND[k] || "—";
      const statusKind = ref("info");

      const online = computed(() => devices.value.filter((d) => d.online).length);
      const directCount = computed(() => devices.value.filter((d) => d.online && d.pathKind === 0).length);
      const relayCount = computed(() => devices.value.filter((d) => d.online && d.pathKind > 0).length);
      const tabs = [
        ["overview", "概览"],
        ["devices", "设备"],
        ["acl", "ACL"],
        ["dns", "DNS"],
      ];

      function saveToken() {
        localStorage.setItem("ds-token", token.value);
        say("令牌已保存");
        loadAll();
      }

      function setTheme(next) {
        theme.value = next;
        document.documentElement.dataset.theme = next;
        localStorage.setItem("ds-theme", next);
      }

      function say(msg, kind) {
        status.value = msg;
        statusKind.value = kind || "info";
      }

      async function loadAll() {
        try {
          const [dev, reg, acl, dns] = await Promise.all([
            api("/devices?net=" + NET),
            api("/relay-regions"),
            api("/acl?net=" + NET),
            api("/dns?net=" + NET),
          ]);
          devices.value = dev || [];
          regions.value = reg || [];
          aclCount.value = (acl && acl.rules ? acl.rules.length : 0);
          aclText.value = JSON.stringify((acl && acl.rules) || [], null, 2);
          const records = (dns && dns.records) || [];
          dnsCount.value = records.length;
          dnsRows.value = records.map((r) => ({ name: r.Name, addrs: (r.Addrs || []).join(", ") }));
          say("已刷新 " + new Date().toLocaleTimeString());
        } catch (err) {
          say(String(err), "error");
        }
      }

      async function saveACL() {
        let rules;
        try {
          rules = JSON.parse(aclText.value || "[]");
          if (!Array.isArray(rules)) throw new Error("ACL 需为数组");
        } catch (err) {
          say("JSON 解析失败: " + err.message, "error");
          return;
        }
        try {
          await api("/acl", {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ netId: NET, rules: rules }),
          });
          say("ACL 已下发（" + rules.length + " 条）");
          aclCount.value = rules.length;
        } catch (err) {
          say(String(err), "error");
        }
      }

      async function saveDNS() {
        const records = [];
        for (const row of dnsRows.value) {
          const name = (row.name || "").trim();
          const addrs = (row.addrs || "")
            .split(",")
            .map((s) => s.trim())
            .filter(Boolean);
          if (name && addrs.length) records.push({ Name: name, Addrs: addrs });
        }
        try {
          await api("/dns", {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ netId: NET, records: records }),
          });
          say("DNS 记录已下发（" + records.length + " 条）");
          dnsCount.value = records.length;
        } catch (err) {
          say(String(err), "error");
        }
      }

      function addRow() {
        dnsRows.value.push({ name: "", addrs: "" });
      }

      function removeRow(i) {
        dnsRows.value.splice(i, 1);
      }

      onMounted(() => {
        document.documentElement.dataset.theme = theme.value;
        loadAll();
      });

      return {
        tab, tabs, theme, setTheme, devices, regions, aclCount, dnsCount,
        aclText, dnsRows, status, statusKind, online, token, saveToken,
        directCount, relayCount, kindLabel,
        loadAll, saveACL, saveDNS, addRow, removeRow,
      };
    },
    template: `
<div class="app">
  <header class="topbar" data-topbar-state="top">
    <span class="brand">sdwan 控制台</span>
    <nav class="tabs" role="tablist">
      <button v-for="[id, label] in tabs" :key="id" class="tab" role="tab"
        :aria-selected="tab === id" @click="tab = id">{{ label }}</button>
    </nav>
    <span class="spacer"></span>
    <input class="field token-field" v-model="token" placeholder="管理令牌" aria-label="管理令牌" />
    <button class="btn" @click="saveToken">保存令牌</button>
    <button class="icon-btn" :aria-label="theme === 'dark' ? '切换到浅色' : '切换到深色'"
      @click="setTheme(theme === 'dark' ? 'light' : 'dark')">{{ theme === 'dark' ? '浅色' : '深色' }}</button>
    <button class="btn" @click="loadAll">刷新</button>
  </header>

  <main class="main">
    <h1 class="page-title">{{ {overview: '网络概览', devices: '设备列表', acl: 'ACL 规则', dns: 'DNS 记录'}[tab] }}</h1>

    <section v-if="tab === 'overview'" class="module">
      <div class="metrics">
        <div class="metric-card-support"><article class="metric-card">
          <span class="metric-label">节点总数</span>
          <span class="metric-value">{{ devices.length }}</span>
        </article></div>
        <div class="metric-card-support"><article class="metric-card">
          <span class="metric-label">在线节点</span>
          <span class="metric-value">{{ online }}</span>
        </article></div>
        <div class="metric-card-support"><article class="metric-card">
          <span class="metric-label">中继区域</span>
          <span class="metric-value">{{ regions.length }}</span>
        </article></div>
        <div class="metric-card-support"><article class="metric-card">
          <span class="metric-label">路径分布（直连 / 中继）</span>
          <span class="metric-value">{{ directCount }} / {{ relayCount }}</span>
        </article></div>
        <div class="metric-card-support"><article class="metric-card">
          <span class="metric-label">策略条目（ACL / DNS）</span>
          <span class="metric-value">{{ aclCount }} / {{ dnsCount }}</span>
        </article></div>
      </div>

      <div class="card" style="margin-top: var(--ds-space-6)">
        <h2 class="section-title">中继区域</h2>
        <table class="data">
          <thead><tr><th class="num">区域</th><th>名称</th><th>中继地址</th></tr></thead>
          <tbody>
            <tr v-for="r in regions" :key="r.ID">
              <td class="num">{{ r.ID }}</td>
              <td>{{ r.Name }}</td>
              <td class="mono">{{ (r.Hosts || []).join('，') }}</td>
            </tr>
            <tr v-if="!regions.length"><td colspan="3" class="hint">暂无区域，请通过 REST 写入</td></tr>
          </tbody>
        </table>
        <p class="hint" style="margin-top: var(--ds-space-3)">
          路径类型由 agent 每 5 秒上报（直连/对等中继/区域中继），含 RTT 与最近切换原因。
        </p>
      </div>
    </section>

    <section v-if="tab === 'devices'" class="module card">
      <table class="data">
        <thead><tr><th>节点公钥</th><th>虚拟地址</th><th>状态</th><th>路径</th><th class="num">RTT</th><th>最近切换原因</th></tr></thead>
        <tbody>
          <tr v-for="d in devices" :key="d.id">
            <td class="mono">{{ d.key }}…</td>
            <td class="mono">{{ (d.addrs || []).join('，') || '—' }}</td>
            <td><span class="badge" :data-state="d.online ? 'online' : 'offline'">{{ d.online ? '在线' : '离线' }}</span></td>
            <td>{{ kindLabel(d.pathKind) }}</td>
            <td class="num">{{ d.pathRttMs ? d.pathRttMs + ' ms' : '—' }}</td>
            <td class="hint">{{ d.pathReason || '—' }}</td>
          </tr>
          <tr v-if="!devices.length"><td colspan="6" class="hint">暂无设备</td></tr>
        </tbody>
      </table>
    </section>

    <section v-if="tab === 'acl'" class="module card">
      <h2 class="section-title">ACL 规则（JSON，默认拒绝）</h2>
      <textarea class="editor" v-model="aclText" spellcheck="false"
        placeholder='[{"Src":"10.0.0.0/24","Dst":"10.0.0.2/32","Proto":17,"Ports":[{"Lo":53,"Hi":53}]}]'></textarea>
      <div class="row" style="margin-top: var(--ds-space-3)">
        <button class="btn" @click="saveACL">下发规则</button>
        <button class="btn" @click="loadAll">重新加载</button>
        <span class="hint">Src/Dst 为节点虚拟网段；Proto 0 表示任意；Ports 为空表示任意端口</span>
      </div>
    </section>

    <section v-if="tab === 'dns'" class="module card">
      <h2 class="section-title">虚拟域名记录（A / AAAA）</h2>
      <div class="row" v-for="(row, i) in dnsRows" :key="i">
        <input class="field" v-model="row.name" placeholder="nas.sdwan" aria-label="域名" />
        <input class="field" v-model="row.addrs" placeholder="10.0.0.2, fd00::2" aria-label="地址列表" />
        <button class="btn" @click="removeRow(i)" aria-label="删除该行">删除</button>
      </div>
      <div class="row" style="margin-top: var(--ds-space-3)">
        <button class="btn" @click="addRow">新增记录</button>
        <button class="btn" @click="saveDNS">下发记录</button>
        <button class="btn" @click="loadAll">重新加载</button>
      </div>
      <p class="hint" style="margin-top: var(--ds-space-3)">agent 可用 -dns-hosts 将记录写成 hosts 片段，交给 systemd-resolved 或 dnsmasq。</p>
    </section>

    <p class="status" :data-kind="statusKind">{{ status }}</p>
  </main>
</div>`,
  }).mount("#app");
})();
