let csrf = "";
let permissions = {};

const $ = (id) => document.getElementById(id);
const show = (id, visible) => $(id).classList.toggle("hidden", !visible);

async function api(path, options = {}) {
  const headers = Object.assign({ "Content-Type": "application/json" }, options.headers || {});
  if (options.method && options.method !== "GET" && csrf) headers["X-CSRF-Token"] = csrf;
  const response = await fetch(path, Object.assign({}, options, { headers, credentials: "same-origin" }));
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data.error || `Request failed (${response.status})`);
  return data;
}

async function checkLogin() {
  try {
    const me = await api("/api/v1/me");
    csrf = me.csrf_token || "";
    permissions = me.permissions || {};
    show("login-view", false);
    show("app-view", true);
    show("logout", true);
    await loadOverview();
  } catch (_) {
    show("login-view", true);
    show("app-view", false);
    show("logout", false);
  }
}

async function loadOverview() {
  const data = await api("/api/v1/overview");
  const cards = [
    ["Links", data.links],
    ["Active links", data.active_links],
    ["Users", data.users],
    ["Active streams", data.active_streams],
    ["Bytes today", data.bytes_today],
    ["Bytes served", data.bytes_served],
  ];
  $("overview-cards").innerHTML = cards.map(([label, value]) =>
    `<div class="card"><span>${label}</span><strong>${value ?? 0}</strong></div>`).join("");
}

function textCell(content) {
  const td = document.createElement("td");
  td.textContent = content;
  return td;
}

function actionButton(label, onClick) {
  const td = document.createElement("td");
  const button = document.createElement("button");
  button.textContent = label;
  button.addEventListener("click", onClick);
  td.appendChild(button);
  return td;
}

async function loadLinks() {
  const params = new URLSearchParams();
  const search = $("link-search").value.trim();
  const status = $("link-status").value;
  if (search) params.set("search", search);
  if (status) params.set("status", status);
  const data = await api(`/api/v1/links?${params.toString()}`);
  const body = $("links-body");
  body.innerHTML = "";
  for (const link of data.links || []) {
    const row = document.createElement("tr");
    row.appendChild(textCell(link.id));
    row.appendChild(textCell(link.file_name || `message ${link.message_id}`));
    row.appendChild(textCell(link.owner_id));
    row.appendChild(textCell(link.status));
    row.appendChild(textCell(`${link.download_count}/${link.max_downloads || "∞"}`));
    row.appendChild(textCell(link.bytes_served));
    row.appendChild(actionButton(link.status === "revoked" ? "Revoked" : "Revoke", async () => {
      if (link.status === "revoked") return;
      if (!confirm(`Revoke link ${link.id}?`)) return;
      try {
        await api(`/api/v1/links/${link.id}/revoke`, { method: "POST" });
        await loadLinks();
      } catch (err) { $("app-error").textContent = err.message; }
    }));
    body.appendChild(row);
  }
}

async function loadUsers() {
  const data = await api("/api/v1/users");
  const body = $("users-body");
  body.innerHTML = "";
  for (const user of data.users || []) {
    const row = document.createElement("tr");
    row.appendChild(textCell(user.telegram_id));
    row.appendChild(textCell(user.username || "-"));
    row.appendChild(textCell(user.role));
    row.appendChild(textCell(user.blocked ? "yes" : "no"));
    row.appendChild(textCell(`${user.links_created_today}/${user.daily_link_limit || "∞"}`));
    row.appendChild(textCell(`${user.bytes_served_today}/${user.daily_byte_limit || "∞"}`));
    const td = document.createElement("td");
    if (permissions.manage_users) {
      const blockButton = document.createElement("button");
      blockButton.textContent = user.blocked ? "Unblock" : "Block";
      blockButton.addEventListener("click", async () => {
        try {
          await api(`/api/v1/users/${user.telegram_id}`, {
            method: "PATCH",
            body: JSON.stringify({ blocked: !user.blocked }),
          });
          await loadUsers();
        } catch (err) { $("app-error").textContent = err.message; }
      });
      td.appendChild(blockButton);
    }
    row.appendChild(td);
    body.appendChild(row);
  }
}

async function showPage(page) {
  for (const name of ["overview", "links", "users"]) {
    show(`${name}-page`, name === page);
  }
  $("app-error").textContent = "";
  try {
    if (page === "overview") await loadOverview();
    if (page === "links") await loadLinks();
    if (page === "users") await loadUsers();
  } catch (err) { $("app-error").textContent = err.message; }
}

$("login-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  $("login-error").textContent = "";
  try {
    await api("/api/v1/login", {
      method: "POST",
      body: JSON.stringify({ code: $("login-code").value.trim() }),
    });
    $("login-code").value = "";
    await checkLogin();
  } catch (err) {
    $("login-error").textContent = err.message;
  }
});

$("logout").addEventListener("click", async () => {
  try { await api("/api/v1/logout", { method: "POST" }); } catch (_) {}
  csrf = "";
  await checkLogin();
});

document.querySelectorAll("nav button").forEach((button) => {
  button.addEventListener("click", () => showPage(button.dataset.page));
});
$("link-refresh").addEventListener("click", () => showPage("links"));

checkLogin();
