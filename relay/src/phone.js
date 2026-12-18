import jsQR from "jsqr";

const el = id => document.getElementById(id);
const text = (id, s) => { el(id).textContent = s; };
const show = (id, visible = true) => { el(id).hidden = !visible; };
const encode = b => btoa(String.fromCharCode(...new Uint8Array(b))).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");
const decode = s => Uint8Array.from(atob(s.replaceAll("-", "+").replaceAll("_", "/")), c => c.charCodeAt(0));
const bytes = s => new TextEncoder().encode(s);
const modes = { number: "数字签到", radar: "雷达签到", qr: "扫码签到" };
let id, ticket, key, deadline, timer, target, input = {}, sent = false, stopped = false, stream;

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
  const res = await fetch("/v1/" + id + "/" + action, {
    method: "POST", cache: "no-store", redirect: "error", credentials: "omit",
    headers: { "Content-Type": "application/json", Authorization: "Bearer " + ticket },
    body: JSON.stringify(payload), signal: AbortSignal.timeout(8000),
  });
  if (!res.ok) throw new Error([403, 404, 409, 410].includes(res.status) ? "closed" : "network");
  return res.json();
}
function hideInput() {
  stopCamera();
  for (const mode of Object.keys(modes)) show(mode, false);
  for (const id of ["error", "submit", "timer"]) show(id, false);
  el("code").value = el("paste").value = el("photo").value = "";
  text("coordinates", "");
  input = {};
  clearInterval(timer);
}
function finish(title, hint, success = false) {
  stopped = true;
  hideInput();
  text("title", title); text("hint", hint);
  show("result", success);
  key = ticket = undefined;
}
function fail(msg) { text("error", msg); show("error", !!msg); }
function updateReady(value, message = "") {
  if (sent || stopped) return;
  input = value ?? {};
  el("submit").disabled = value == null;
  if (message) text("hint", message);
  fail("");
}
function clock() {
  const remain = Math.max(0, Math.ceil((deadline - Date.now()) / 1000));
  text("left", [Math.floor(remain / 60), remain % 60].map(n => String(n).padStart(2, "0")).join(":"));
  el("timer").classList.toggle("urgent", remain <= 20);
  if (remain === 0 && !sent) finish("链接已过期", "请在发起签到的终端创建新链接。");
}
async function waitForReceipt() {
  const end = Date.now() + 55000;
  let failures = 0;
  while (Date.now() < end) {
    await new Promise(resolve => setTimeout(resolve, 1300));
    try {
      const state = await call("view");
      if (state.state === "done") {
        const r = await crypt("receipt", state.box);
        finish(r.ok ? (target?.demo ? "演练完成" : "签到已确认") : "签到未确认", r.message, r.ok);
        return;
      }
      if (state.state === "open") break;
      failures = 0;
    } catch (e) { if (e.message === "closed" || ++failures > 3) break; }
  }
  finish("尚未收到回执", "请在终端检查结果。为避免重复签到，本页不会重新提交。");
}
el("submit").addEventListener("click", async () => {
  if (sent || stopped || el("submit").disabled || Date.now() >= deadline) return;
  sent = true;
  el("submit").disabled = true;
  const value = input;
  hideInput();
  text("title", "正在等待终端确认");
  text("hint", "请保持本页和终端在线。");
  try {
    const box = await crypt("input", value);
    await call("send", { box });
  } catch (e) {
    if (e.message === "closed") {
      finish("链接已使用或过期", "请先在终端查看结果。");
      return;
    }
  }
  await waitForReceipt();
});
el("code").addEventListener("input", event => {
  const code = event.target.value.trim();
  const valid = /^[0-9]{1,12}$/.test(code);
  updateReady(valid ? { code } : null);
  if (!valid && code) fail("请输入数字，保留开头的 0。");
});
el("code").addEventListener("keydown", e => { if (e.key === "Enter") el("submit").click(); });
el("locate").addEventListener("click", () => {
  updateReady(null); text("coordinates", "");
  if (!navigator.geolocation) return fail("当前浏览器不支持定位，请使用系统浏览器打开。");
  el("locate").disabled = true;
  text("coordinates", "正在定位…");
  navigator.geolocation.getCurrentPosition(p => {
    el("locate").disabled = false;
    if (sent || stopped) return;
    const { latitude: lat, longitude: lon, accuracy } = p.coords;
    if (![lat, lon, accuracy].every(Number.isFinite) || accuracy <= 0) {
      text("coordinates", ""); fail("无法确定位置精度，请重试。"); return;
    }
    text("coordinates", lat.toFixed(5) + ", " + lon.toFixed(5) + " · 精度约 " + Math.round(accuracy) + " 米");
    updateReady({ lat, lon, accuracy });
  }, () => {
    text("coordinates", ""); el("locate").disabled = false;
    fail("未能定位，请允许浏览器访问位置后重试。");
  }, { enableHighAccuracy: true, timeout: 12500, maximumAge: 0 });
});
function stopCamera() {
  stream?.getTracks().forEach(t => t.stop());
  stream = undefined;
  el("camera").srcObject = null;
  show("camera", false);
}
window.addEventListener("pagehide", stopCamera);
document.addEventListener("visibilitychange", () => { if (document.hidden) stopCamera(); });

function scan(source, w, h) {
  if (!w || !h) return null;
  const scale = Math.min(1, 1200 / Math.max(w, h));
  const canvas = document.createElement("canvas");
  canvas.width = Math.round(w * scale); canvas.height = Math.round(h * scale);
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  ctx.drawImage(source, 0, 0, canvas.width, canvas.height);
  const img = ctx.getImageData(0, 0, canvas.width, canvas.height);
  return jsQR(img.data, img.width, img.height)?.data;
}
function setQR(s) {
  stopCamera();
  if (!s || bytes(s.trim()).length > 4096) { updateReady(null); fail("未识别到有效二维码，请重新选择。"); return; }
  updateReady({ qr: s.trim() }, "已读取二维码，请核对课程后提交。");
}
el("scan-btn").addEventListener("click", async () => {
  stopCamera(); updateReady(null);
  try {
    const video = el("camera");
    const current = await navigator.mediaDevices.getUserMedia({ video: { facingMode: { ideal: "environment" } }, audio: false });
    if (stopped || sent) { current.getTracks().forEach(t => t.stop()); return; }
    stream = current; video.srcObject = stream;
    show("camera"); await video.play();
    const tick = () => {
      if (stream !== current) return;
      const qr = scan(video, video.videoWidth, video.videoHeight);
      if (qr) setQR(qr); else setTimeout(tick, 220);
    };
    tick();
  } catch { stopCamera(); fail("无法打开相机，请允许相机权限或从相册选择。"); }
});
el("photo").addEventListener("change", async e => {
  const file = e.target.files[0];
  if (!file) return;
  updateReady(null); stopCamera();
  e.target.value = "";
  if (file.size > 15000000) return fail("图片过大，请选择小于 15 MB 的截图。");
  const url = URL.createObjectURL(file);
  try {
    const img = new Image(); img.src = url;
    await img.decode();
    setQR(scan(img, img.width, img.height));
  } catch { fail("无法读取图片，请使用清晰的二维码截图。"); }
  finally { URL.revokeObjectURL(url); }
});
el("paste-btn").addEventListener("click", () => { stopCamera(); updateReady(null); show("paste"); el("paste").focus(); });
el("paste").addEventListener("input", e => setQR(e.target.value));
document.querySelector('label[for="photo"]').addEventListener("keydown", e => {
  if (e.key === "Enter" || e.key === " ") el("photo").click();
});

async function open() {
  const hash = location.hash.slice(1);
  if (!hash) {
    text("title", "从终端发起签到");
    text("hint", "在电脑上选定课程，打开生成的链接或用手机扫描终端二维码。");
    show("home"); return;
  }
  history.replaceState(null, "", location.pathname);
  if (!/^[\w-]{43}\.\d{13}\.[\w-]{43}$/.test(hash)) throw new Error("closed");
  const raw = decode(hash.slice(0, 43)); ticket = hash.slice(44);
  key = await crypto.subtle.importKey("raw", raw, "AES-GCM", false, ["encrypt", "decrypt"]);
  id = encode(new Uint8Array(await crypto.subtle.digest("SHA-256", raw)).slice(0, 16));
  const data = await call("view");
  if (data.state !== "open") return finish("链接已使用", "请在电脑终端查看本次结果。");
  target = await crypt("target", data.box);
  if (!Object.hasOwn(modes, target.mode)) throw new Error("closed");
  text("kind", modes[target.mode]); text("title", target.course);
  show("demo", target.demo);
  const hint = target.demo ? "本次仅测试连接，不会提交到学校。" :
    (target.label ? target.label + " · " : "") + "请本人确认课程，链接仅可使用一次。";
  text("hint", hint);
  text("submit-label", target.demo ? "确认演练" : "确认签到");
  show(target.mode); show("submit"); show("timer");
  deadline = data.expires; timer = setInterval(clock, 500); clock();
}
open().catch(e => {
  if (e.message === "closed" || e.name === "OperationError") finish("链接无效或已过期", "请在终端重新发起签到，并使用完整链接。");
  else finish("连接暂不可用", "请检查网络，使用系统浏览器重新打开原始链接。");
});
