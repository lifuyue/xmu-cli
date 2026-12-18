"use strict";

const el = (id) => document.getElementById(id);
const text = (id, s) => {
  el(id).textContent = s;
};
const show = (id, visible = true) => {
  el(id).hidden = !visible;
};
const encode = (b) =>
  btoa(String.fromCharCode(...new Uint8Array(b)))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replaceAll("=", "");
const decode = (s) =>
  Uint8Array.from(atob(s.replaceAll("-", "+").replaceAll("_", "/")), (c) => c.charCodeAt(0));
const bytes = (s) => new TextEncoder().encode(s);
const modes = { number: "数字签到", radar: "雷达签到", qr: "扫码签到" };
let id,
  ticket,
  key,
  deadline,
  timer,
  target,
  input = {},
  sent = false,
  stopped = false,
  stream;

async function crypt(kind, data) {
  const encrypt = kind === "input";
  const blob = encrypt ? null : decode(data);
  const iv = encrypt ? crypto.getRandomValues(new Uint8Array(12)) : blob.slice(0, 12);
  const options = { name: "AES-GCM", iv, additionalData: bytes("xmucli:v1:" + id + ":" + kind) };
  if (encrypt) {
    const cipher = await crypto.subtle.encrypt(options, key, bytes(JSON.stringify(data)));
    return encode([...iv, ...new Uint8Array(cipher)]);
  }
  const raw = await crypto.subtle.decrypt(options, key, blob.slice(12));
  return JSON.parse(new TextDecoder().decode(raw));
}
async function call(action, payload = null) {
  if (paired) return api("room/" + id + "/" + action, payload);
  const res = await fetch("/v1/" + id + "/" + action, {
    method: "POST",
    cache: "no-store",
    redirect: "error",
    credentials: "omit",
    headers: { "Content-Type": "application/json", Authorization: "Bearer " + ticket },
    body: JSON.stringify(payload),
    signal: AbortSignal.timeout(8000),
  });
  if (!res.ok) throw new Error([403, 404, 409, 410].includes(res.status) ? "closed" : "network");
  return res.json();
}
async function api(path, body) {
  const res = await fetch("/api/" + path, {
    method: body === undefined ? "GET" : "POST",
    credentials: "same-origin",
    cache: "no-store",
    redirect: "error",
    signal: AbortSignal.timeout(12000),
    headers: { "Content-Type": "application/json", "X-Xmucli": "device" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) {
    const name = {
      401: "unpaired",
      403: "closed",
      404: "closed",
      409: "closed",
      410: "closed",
      429: "limited",
      503: "offline",
    }[res.status];
    throw new Error(name || "network");
  }
  return res.json();
}

// Keep the image decoder off the hot path for paired home and numeric sessions.
let loadingDecoder;
function scannerReady() {
  if (typeof window.jsQR === "function") return Promise.resolve();
  if (!loadingDecoder) {
    loadingDecoder = new Promise((resolve, reject) => {
      const script = document.createElement("script");
      script.src = "/jsQR.min.js";
      script.onload = () => (typeof window.jsQR === "function" ? resolve() : reject(new Error("scanner")));
      script.onerror = () => reject(new Error("scanner"));
      document.head.append(script);
    }).catch((error) => {
      loadingDecoder = undefined;
      throw error;
    });
  }
  return loadingDecoder;
}
function scan(source, w, h) {
  if (!w || !h) return null;
  const scale = Math.min(1, 1200 / Math.max(w, h));
  const canvas = document.createElement("canvas");
  canvas.width = Math.round(w * scale);
  canvas.height = Math.round(h * scale);
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  ctx.drawImage(source, 0, 0, canvas.width, canvas.height);
  const img = ctx.getImageData(0, 0, canvas.width, canvas.height);
  return jsQR(img.data, img.width, img.height)?.data;
}

const $ = el;
const zones = ["loading", "dashboard", "home", "invite", "entry", "history", "settings", "outcome"];
const roomPages = Object.keys(modes);
const delay = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const now = () => Date.now() + delta;
let paired = false,
  delta = 0,
  snapshot,
  loading = false,
  refreshing = false,
  sequence = 0;
let toastTimer,
  scanEpoch = 0;
const page = () => document.body.dataset.page;
const front = () => ["dashboard", "history", "settings"].includes(page());
const validTicket = (s) => typeof s === "string" && /^[\w-]{43}\.\d{13}\.[\w-]{43}$/.test(s);
const fmt = (stamp, full = false) => {
  const options = { timeZone: "Asia/Shanghai", hour: "2-digit", minute: "2-digit", hourCycle: "h23" };
  if (full) Object.assign(options, { month: "2-digit", day: "2-digit" });
  return new Intl.DateTimeFormat("zh-CN", options).format(new Date(stamp));
};
function node(tag, value, css) {
  const n = document.createElement(tag);
  if (value != null) n.textContent = value;
  if (css) n.className = css;
  return n;
}
function theme() {
  const accent = ["number", "radar"].includes(page());
  const bg = getComputedStyle(document.body).getPropertyValue("--nav").trim();
  $("theme").content = accent ? "#00b5bf" : page() === "qr" ? "#141518" : bg;
}
matchMedia("(prefers-color-scheme: light)").addEventListener("change", theme);
if (/MicroMessenger|wxwork/i.test(navigator.userAgent)) document.body.classList.add("embedded");
function showPage(name, heading = "签到") {
  const entry = roomPages.includes(name);
  if ($("sheet").open) $("sheet").close();
  for (const zone of zones) show(zone, zone === (entry ? "entry" : name));
  for (const mode of roomPages) show(mode, mode === name);
  show("back", name === "history" || name === "settings" || (paired && entry));
  show("device", name === "dashboard");
  show("refresh", name === "dashboard");
  show("share", entry && paired);
  show("toast", false);
  document.body.dataset.page = name;
  document.title = heading;
  text("nav-title", heading);
  theme();
  window.scrollTo(0, 0);
}
function toast(message, ms = 2200) {
  clearTimeout(toastTimer);
  text("toast", message);
  show("toast", !!message);
  if (message) toastTimer = setTimeout(() => show("toast", false), ms);
}
function openSheet(name, heading = "") {
  for (const k of ["menu", "logout-confirm", "share-options"]) show(k, k === name);
  text("sheet-title", heading);
  $("sheet").showModal();
}
$("sheet").addEventListener("click", (e) => {
  if (e.target === $("sheet") && e.clientY < $("sheet").getBoundingClientRect().top) $("sheet").close();
});
$("sheet").addEventListener("close", () => {
  $("share-link").value = "";
  show("share-link", false);
});
$("stay").onclick = () => $("sheet").close();
$("device").onclick = () => openSheet("menu");
$("history-btn").onclick = $("show-history").onclick = () => {
  showPage("history", "历史记录");
  drawHistory(snapshot.results);
};
$("settings-btn").onclick = () => showPage("settings", "设备管理");
$("back").onclick = () => {
  if (roomPages.includes(page())) {
    clearForm();
    key = ticket = id = target = undefined;
  }
  if (snapshot) {
    showPage("dashboard");
    draw(snapshot);
    loadHome();
  } else location.replace("/");
};
$("logout").onclick = () => openSheet("logout-confirm", "解除本机配对？");
$("leave").onclick = async () => {
  $("leave").disabled = true;
  try {
    await api("logout", {});
    unpaired(true);
  } catch (e) {
    if (e.message === "unpaired") unpaired(true);
    else {
      $("sheet").close();
      toast("解除失败，请稍后再试");
    }
  } finally {
    $("leave").disabled = false;
  }
};
$("copy-command").onclick = async () => {
  try {
    await navigator.clipboard.writeText("xmucli sign pair");
    toast("命令已复制");
  } catch {
    toast("请长按命令复制");
  }
};
function unpaired(expired) {
  sequence++;
  paired = false;
  snapshot = undefined;
  clearForm();
  key = ticket = id = target = undefined;
  for (const k of ["rooms", "receipts", "device-name", "validity", "last-check", "course", "scope"])
    $(k).replaceChildren();
  text("home-title", expired ? "此设备已解除配对" : "请先配对手机");
  text(
    "home-hint",
    expired ? "如需继续使用，请在电脑上重新配对。" : "在电脑上运行以下命令，用手机扫码配对。",
  );
  showPage("home");
}
function invite(code) {
  showPage("invite", "设备配对");
  $("pair").onclick = async () => {
    if ($("pair").disabled) return;
    $("pair").disabled = true;
    try {
      await api("pair", { code });
      code = "";
      location.replace("/");
    } catch (e) {
      if (e.message === "closed") {
        code = "";
        outcome("邀请已使用或过期", "请在电脑上重新运行 xmucli sign pair。", "warning");
      } else {
        $("pair").disabled = false;
        toast(e.message === "limited" ? "请稍后再试" : "未能完成配对，请检查网络");
      }
    }
  };
}
$("cancel-pair").onclick = () => location.replace("/");

function drawHistory(rows) {
  const items = $("receipts");
  const active = new Set([...items.querySelectorAll("details[open]")].map((item) => item.dataset.id));
  items.replaceChildren();
  show("history-empty", !rows.length);
  for (const r of rows) {
    const details = node("details"),
      summary = node("summary"),
      desc = node("span", null, "desc");
    details.dataset.id = r.id + "-" + r.at;
    details.open = active.has(details.dataset.id);
    desc.append(
      node("b", r.course || "课堂签到"),
      node("small", fmt(r.at, true) + " · " + (modes[r.type] || "签到")),
    );
    const status = r.failed
      ? r.confirmed + " 人成功 · " + r.failed + " 人未确认"
      : "已签到" + (r.confirmed > 1 ? " · " + r.confirmed + " 人" : "");
    summary.append(desc, node("span", status, r.failed ? "caution" : "positive"));
    details.append(summary);
    for (const m of r.people) {
      const note =
        {
          verified: "已核实",
          unverified: "等待核实",
          auth_required: "需重新登录",
          rejected: "学校未接受",
          rate_limited: "请求受限",
          invalid: "输入无效",
          location_missing: "未提供位置",
          not_active: "已结束",
        }[m.status] || "未确认";
      const row = node("div", null, "receipt-person");
      row.append(
        node("span", m.label),
        node("span", note, m.status === "verified" ? "positive" : "caution"),
      );
      details.append(row);
    }
    items.append(details);
  }
}
function draw(data) {
  paired = true;
  snapshot = data;
  text("device-name", data.name);
  text(
    "validity",
    new Intl.DateTimeFormat("zh-CN", {
      timeZone: "Asia/Shanghai",
      year: "numeric",
      month: "long",
      day: "numeric",
    }).format(data.expires),
  );
  text("last-check", data.checked ? fmt(data.checked, true) : "尚未检查");
  if (page() === "history") {
    drawHistory(data.results);
    return;
  }
  if (page() === "settings") return;
  const n = data.rooms.length;
  if (page() !== "dashboard") showPage("dashboard");
  const hasConfig = data.count > 0;
  const noAccess = hasConfig && data.attention >= data.count;
  text("empty-title", !hasConfig ? "尚未添加账号" : noAccess ? "无法查询签到" : "当前暂无签到");
  text(
    "empty-hint",
    !hasConfig
      ? "请先在电脑上运行 xmucli sign add"
      : noAccess
        ? "请在电脑上检查账号状态，再下拉刷新。"
        : "找不到签到？试试下拉刷新。",
  );
  show("attention", data.attention > 0 && (!noAccess || n > 0));
  text("attention", data.attention + " 个账号暂时无法查询");
  show("rooms", n > 0);
  show("empty", !n);
  show("show-history", n > 0);
  const list = $("rooms");
  // Keep the existing nodes during background polls to preserve focus.
  const signature = data.rooms
    .map((r) => [r.key, r.pending, r.type, r.course, r.already, r.started].join("/"))
    .join("|");
  if (list.dataset.signature !== signature) {
    list.replaceChildren();
    list.dataset.signature = signature;
    for (const r of data.rooms) {
      const item = node("button", null, "room"),
        label = node("span", null, "desc");
      const sameName = data.rooms.filter((other) => other.course === r.course && other.type === r.type);
      const qualifier = sameName.length > 1 ? " · #" + r.id : "";
      const time = r.started ? fmt(r.started) + " · " : "";
      label.append(
        node("b", (r.course || "课堂签到") + qualifier),
        node(
          "small",
          time +
            modes[r.type] +
            " · " +
            r.pending +
            " 人待签" +
            (r.already ? " · " + r.already + " 人已签" : ""),
        ),
      );
      item.append(label, node("span", "去签到", "go"));
      item.onclick = () => choose(r.key);
      list.append(item);
    }
  }
}
async function readHome() {
  const data = await api("home");
  delta = data.now - Date.now();
  return data;
}
async function loadHome() {
  if (loading || refreshing || (!front() && page() !== "loading")) return;
  loading = true;
  const seq = ++sequence;
  try {
    const data = await readHome();
    if (seq === sequence) draw(data);
  } catch (e) {
    if (seq !== sequence) return;
    if (e.message === "unpaired") return unpaired(paired);
    if (front() && snapshot) {
      show("attention");
      text("attention", "暂时无法连接，请下拉刷新。");
      return;
    }
    outcome(
      "暂时无法连接",
      e.message === "limited" ? "操作过于频繁，请稍后再试。" : "请检查网络或签到服务。",
      "retry",
    );
  } finally {
    loading = false;
  }
}
$("retry").onclick = () => {
  showPage("loading");
  loadHome();
};
function pulling(px) {
  $("dashboard").style.setProperty("--pull", px + "px");
  text("pull-label", refreshing ? "正在刷新…" : px >= 60 ? "松开刷新" : "下拉刷新");
}
async function refresh() {
  if (refreshing || page() !== "dashboard") return;
  refreshing = true;
  const seq = ++sequence;
  $("refresh").setAttribute("aria-busy", "true");
  $("dashboard").classList.add("checking");
  pulling(44);
  try {
    const req = await api("refresh", {});
    for (let n = 0; n < 18; n++) {
      await delay(n < 6 ? 750 : 1700);
      if (seq !== sequence || !front()) return;
      const data = await readHome();
      if (seq !== sequence || !front()) return;
      if (data.refreshed >= req.requested) {
        draw(data);
        toast("已刷新", 950);
        return;
      }
    }
    toast("仍在检查，请稍后再看");
  } catch (e) {
    if (seq !== sequence) return;
    if (e.message === "unpaired") unpaired(true);
    else toast("刷新失败，请稍后再试");
  } finally {
    refreshing = false;
    $("refresh").setAttribute("aria-busy", "false");
    $("dashboard").classList.remove("checking");
    pulling(0);
  }
}
$("refresh").onclick = $("empty-refresh").onclick = refresh;
let startY = null,
  startX = 0,
  pull = 0;
const panel = $("dashboard");
panel.addEventListener(
  "touchstart",
  (e) => {
    startY = null;
    if (e.touches.length === 1 && scrollY <= 0 && !refreshing) {
      startY = e.touches[0].clientY;
      startX = e.touches[0].clientX;
    }
  },
  { passive: true },
);
panel.addEventListener(
  "touchmove",
  (e) => {
    if (startY === null || e.touches.length !== 1) return;
    const dy = e.touches[0].clientY - startY;
    if (scrollY > 0 || dy < 0 || Math.abs(e.touches[0].clientX - startX) > dy) {
      endPull(false);
      return;
    }
    if (e.cancelable) e.preventDefault();
    panel.classList.add("pulling");
    pull = Math.min(88, dy * 0.58);
    pulling(pull);
  },
  { passive: false },
);
function endPull(released) {
  const trigger = released && pull >= 60;
  startY = null;
  pull = 0;
  panel.classList.remove("pulling");
  if (trigger) refresh();
  else if (!refreshing) pulling(0);
}
panel.addEventListener("touchend", () => endPull(true));
panel.addEventListener("touchcancel", () => endPull(false));
setInterval(() => {
  if (!document.hidden && front()) loadHome();
}, 15000);
document.addEventListener("visibilitychange", () => {
  if (document.hidden) {
    stopCamera();
    return;
  }
  if (front()) loadHome();
  else if (roomPages.includes(page())) clock();
});
window.addEventListener("pageshow", (e) => {
  if (e.persisted && paired) location.replace("/");
});
window.addEventListener("pagehide", stopCamera);
window.addEventListener("hashchange", () => {
  if (location.hash) {
    stopCamera();
    location.reload();
  }
});

function clearForm() {
  clearInterval(timer);
  stopCamera();
  stopped = true;
  input = {};
  for (const k of ["code", "paste", "photo", "share-link"]) $(k).value = "";
  for (const k of ["locate", "locate-again", "submit", "coordinates", "paste", "rescan", "share-link"])
    show(k, false);
  $("submit").disabled = true;
  $("locate").disabled = false;
  $("scan-btn").disabled = false;
  show("scan-btn");
  drawCode();
}
function outcome(title, hint = "", kind = "success") {
  clearForm();
  $("outcome").dataset.kind = kind;
  showPage("outcome", kind === "retry" ? "签到" : "签到结果");
  text("title", title);
  text("hint", hint);
  show("retry", kind === "retry");
  show("return", kind !== "pending" && kind !== "retry");
  text("return", kind === "warning" && paired ? "返回签到" : "完成");
  if (kind !== "pending") key = ticket = target = id = undefined;
}
$("return").onclick = () => location.replace("/");
function problem(err) {
  if (err.message === "unpaired") return unpaired(true);
  if (err.message === "closed" || err.name === "OperationError") {
    outcome(
      "链接已失效",
      paired ? "场次或参与人数可能已变化，请返回刷新。" : "请重新打开最新的完整链接。",
      "warning",
    );
  } else outcome("暂时无法连接", "请检查网络后重新打开链接。", "warning");
}
function ready(value) {
  if (sent || stopped) return;
  input = value ?? {};
  $("submit").disabled = value == null;
}
function clock() {
  const remaining = Math.max(0, Math.ceil((deadline - now()) / 1000));
  text(
    "left",
    [Math.floor(remaining / 60), remaining % 60].map((x) => String(x).padStart(2, "0")).join(":"),
  );
  $("timer").classList.toggle("urgent", remaining <= 20);
  if (!remaining && !sent)
    outcome("链接已过期", paired ? "请返回刷新。" : "请向发起人获取新链接。", "warning");
}
async function waitForReceipt() {
  const end = Date.now() + 55000;
  let errors = 0;
  while (Date.now() < end) {
    await delay(1000);
    try {
      const state = await call("view");
      if (state.state === "done") {
        const result = await crypt("receipt", state.box);
        const title = result.ok ? (target.demo ? "演练完成" : "签到成功") : "签到未完全确认";
        outcome(title, result.message, result.ok ? "success" : "warning");
        return;
      }
      if (state.state === "open") break;
      errors = 0;
    } catch (e) {
      if (e.message === "unpaired") return unpaired(true);
      if (e.message === "closed" || ++errors > 3) break;
    }
  }
  outcome("尚未收到回执", "请先核对签到记录，避免重复提交。", "warning");
}
$("submit").onclick = async () => {
  if (sent || stopped || $("submit").disabled) return;
  if (now() >= deadline) {
    clock();
    return;
  }
  sent = true;
  const value = input;
  outcome("正在核实签到结果", "", "pending");
  try {
    const box = await crypt("input", value);
    await call("send", { box });
  } catch (e) {
    if (e.message === "unpaired") return unpaired(true);
    if (e.message === "closed") return outcome("链接已使用或过期", "请先核对签到记录。", "warning");
  }
  await waitForReceipt();
};
$("share").onclick = async () => {
  if (!paired || sent || stopped) return;
  const selected = id;
  const copy = $("copy-link");
  copy.disabled = true;
  openSheet("share-options", "分享本场签到");
  try {
    const result = await api("share", { id: selected });
    if (!$("sheet").open || $("share-options").hidden || selected !== id || sent || stopped) return;
    const url = new URL(result.url);
    if (result.expires <= now() || url.origin !== location.origin || !validTicket(url.hash.slice(1)))
      throw Error("closed");
    $("share-link").value = result.url;
    copy.disabled = false;
  } catch (e) {
    if (selected !== id) return;
    $("sheet").close();
    if (e.message === "unpaired") return unpaired(true);
    toast("暂时无法分享，请返回刷新");
  }
};
$("copy-link").onclick = async () => {
  const url = $("share-link").value;
  if (!url || stopped || sent || now() >= deadline) return;
  try {
    await navigator.clipboard.writeText(url);
    $("sheet").close();
    toast("本场链接已复制");
  } catch {
    show("share-link");
    $("share-link").select();
  }
};

function drawCode() {
  const field = $("code"),
    value = field.value;
  const count = Math.max(4, Math.min(6, value.length));
  $("digits").classList.toggle("long", value.length > 6);
  const cells = $("cells");
  if (cells.childElementCount !== count)
    cells.replaceChildren(...Array.from({ length: count }, () => node("span")));
  const pos = Math.min(count - 1, field.selectionStart ?? value.length);
  Array.from(cells.children).forEach((cell, i) => {
    cell.textContent = value[i] ?? "";
    cell.classList.toggle("current", i === pos);
  });
}
$("code").addEventListener("input", (e) => {
  const field = e.currentTarget;
  const clean = field.value.replace(/[^0-9]/g, "");
  if (clean !== field.value) {
    field.value = clean;
    toast("请输入数字");
  }
  drawCode();
  ready(clean ? { code: clean } : null);
});
$("code").addEventListener("focus", drawCode);
$("code").addEventListener("keyup", drawCode);
$("code").addEventListener("click", (e) => {
  const field = e.currentTarget;
  if (field.value.length <= 6) {
    const box = field.getBoundingClientRect();
    const pos = Math.min(
      field.value.length,
      Math.max(0, Math.floor(((e.clientX - box.left) * $("cells").childElementCount) / box.width)),
    );
    field.setSelectionRange(pos, pos);
    drawCode();
  }
});
$("code").addEventListener("keydown", (e) => {
  if (e.key === "Enter") $("submit").click();
});

function locate() {
  if (stopped || sent || page() !== "radar") return;
  ready(null);
  show("submit", false);
  show("locate-again", false);
  show("locate");
  if (!navigator.geolocation) return toast("当前浏览器不支持定位，请用系统浏览器打开");
  const current = id;
  $("locate").disabled = true;
  text("locate", "定位中");
  show("coordinates", false);
  navigator.geolocation.getCurrentPosition(
    (pos) => {
      if (stopped || sent || current !== id) return;
      const { latitude: lat, longitude: lon, accuracy } = pos.coords;
      $("locate").disabled = false;
      text("locate", "定位");
      if (
        ![lat, lon, accuracy].every(Number.isFinite) ||
        accuracy <= 0 ||
        Math.abs(lat) > 90 ||
        Math.abs(lon) > 180
      ) {
        toast("定位无效，请重试");
        return;
      }
      show("coordinates");
      text("coordinates", "已定位 · 精度约 " + Math.round(accuracy) + " 米");
      show("locate", false);
      show("submit");
      show("locate-again");
      ready({ lat, lon, accuracy });
    },
    () => {
      if (stopped || sent || current !== id) return;
      $("locate").disabled = false;
      text("locate", "重试定位");
      toast("请允许浏览器访问位置后重试");
    },
    { enableHighAccuracy: true, timeout: 12500, maximumAge: 0 },
  );
}
$("locate").onclick = $("locate-again").onclick = locate;
function stopCamera() {
  scanEpoch++;
  stream?.getTracks().forEach((t) => t.stop());
  stream = undefined;
  $("camera").srcObject = null;
  show("camera", false);
  show("scan-btn", $("rescan").hidden);
  $("scan-btn").disabled = false;
}
function setQR(raw) {
  stopCamera();
  const value = raw?.trim();
  if (!value || bytes(value).length > 4096) {
    ready(null);
    show("rescan", false);
    show("scan-btn");
    if (raw !== "" || $("paste").hidden) toast("未识别到有效二维码，请重试");
    return;
  }
  show("scan-btn", false);
  show("rescan");
  ready({ qr: value });
}
function beginScan() {
  ready(null);
  stopCamera();
  show("paste", false);
  $("paste").value = "";
  show("rescan", false);
  show("scan-btn");
  return scanEpoch;
}
$("scan-btn").onclick = $("rescan").onclick = async () => {
  const epoch = beginScan();
  $("scan-btn").disabled = true;
  try {
    await scannerReady();
    if (epoch !== scanEpoch || document.hidden) return;
    const video = $("camera");
    const current = await navigator.mediaDevices.getUserMedia({
      video: { facingMode: { ideal: "environment" } },
      audio: false,
    });
    if (epoch !== scanEpoch || document.hidden) {
      current.getTracks().forEach((t) => t.stop());
      return;
    }
    stream = current;
    video.srcObject = stream;
    show("camera");
    show("scan-btn", false);
    await video.play();
    const tick = () => {
      if (current !== stream) return;
      let qr;
      if (video.readyState >= 2) qr = scan(video, video.videoWidth, video.videoHeight);
      if (qr) setQR(qr);
      else setTimeout(tick, 175);
    };
    tick();
  } catch {
    if (epoch !== scanEpoch) return;
    stopCamera();
    toast("无法使用相机，可从相册选择");
  }
};
$("photo").addEventListener("change", async (e) => {
  const file = e.target.files[0];
  if (!file) return;
  const epoch = beginScan();
  e.target.value = "";
  if (file.size > 15000000) return toast("图片过大，请选择小于 15 MB 的文件");
  const url = URL.createObjectURL(file);
  try {
    const image = new Image();
    image.src = url;
    await Promise.all([image.decode(), scannerReady()]);
    if (epoch === scanEpoch) setQR(scan(image, image.naturalWidth, image.naturalHeight));
  } catch {
    if (epoch === scanEpoch) toast("图片无法读取，请重新选择");
  } finally {
    URL.revokeObjectURL(url);
  }
});
$("paste-btn").onclick = () => {
  beginScan();
  show("paste");
  $("paste").focus();
};
$("paste").addEventListener("input", (e) => setQR(e.target.value));
document.querySelector('label[for="photo"]').addEventListener("keydown", (e) => {
  if (e.key === "Enter" || e.key === " ") {
    e.preventDefault();
    $("photo").click();
  }
});

async function openRoom(code, expected) {
  const raw = decode(code);
  key = await crypto.subtle.importKey("raw", raw, "AES-GCM", false, ["encrypt", "decrypt"]);
  id = encode(new Uint8Array(await crypto.subtle.digest("SHA-256", raw)).slice(0, 16));
  raw.fill(0);
  if (expected && expected !== id) throw new Error("closed");
  const data = await call("view");
  if (data.state !== "open") return outcome("链接已使用", "请核对签到记录。", "warning");
  target = await crypt("target", data.box);
  if (!Object.hasOwn(modes, target.mode)) throw Error("closed");
  clearForm();
  stopped = false;
  sent = false;
  const mode = target.mode;
  showPage(mode, modes[mode]);
  const n = Number.isInteger(target.count) && target.count > 0 ? target.count : 1;
  const chosen = expected ? snapshot?.rooms.find((r) => r.key === expected) : null;
  const ambiguous =
    chosen &&
    snapshot.rooms.some(
      (r) => r.key !== chosen.key && r.course === chosen.course && r.type === chosen.type,
    );
  text("course", (target.course || modes[mode]) + (ambiguous ? " · #" + chosen.id : ""));
  text("scope", target.demo ? "演练 · 不提交至学校" : n > 1 ? "同场 " + n + " 人待签" : "1 人待签");
  text("submit-label", target.demo ? "确认演练" : mode === "radar" ? "签到" : "确认签到");
  $("submit").setAttribute(
    "aria-label",
    target.demo ? "确认演练" : n > 1 ? "为同场 " + n + " 人签到" : "确认签到",
  );
  show("submit", mode !== "radar");
  show("locate", mode === "radar");
  text("locate", "定位");
  if (mode === "qr") scannerReady().catch(() => {});
  deadline = data.expires;
  timer = setInterval(clock, 500);
  clock();
}
async function choose(room) {
  if (page() !== "dashboard") return;
  sequence++;
  showPage("loading");
  try {
    const info = await api("open", { id: room });
    await openRoom(info.key, room);
  } catch (e) {
    problem(e);
  }
}
function bootstrap() {
  const hash = location.hash.slice(1);
  if (hash) history.replaceState(null, "", location.pathname);
  theme();
  if (!hash) {
    loadHome();
    return;
  }
  if (/^pair\.[A-Za-z0-9_-]{43}$/.test(hash)) {
    invite(hash.slice(5));
    return;
  }
  if (!validTicket(hash)) {
    problem(new Error("closed"));
    return;
  }
  ticket = hash.slice(44);
  openRoom(hash.slice(0, 43)).catch(problem);
}
bootstrap();
