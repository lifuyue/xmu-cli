"use strict";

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
  if (paired) return api("room/"+id+"/"+action,payload);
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
  for (const id of ["error", "submit", "timer", "share", "share-link", "share-tip","return"]) show(id, false);
  el("code").value = el("paste").value = el("photo").value = "";
  el("share-link").value="";
  text("coordinates", "");
  input = {};
  clearInterval(timer);
}
function finish(title, hint, success = false) {
  stopped = true;
  hideInput();
  text("title", title); text("hint", hint);
  show("result", success && !paired); show("return",paired);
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
  const remain = Math.max(0, Math.ceil((deadline - now()) / 1000));
  const parts = remain >= 3600 ? [Math.floor(remain/3600), Math.floor(remain/60)%60,remain%60] : [Math.floor(remain/60),remain%60];
  text("left", parts.map(n => String(n).padStart(2, "0")).join(":"));
  el("timer").classList.toggle("urgent", remain <= 20);
  if (remain === 0 && !sent) finish("链接已过期", paired ? "请返回场次列表刷新。" : "请向现场发起人获取新链接。");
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
    } catch (e) { if (e.message === "unpaired") return unpaired(true); if (e.message === "closed" || ++failures > 3) break; }
  }
  finish("尚未收到回执", "请核对最近回执或学校记录。本页不会重新提交。");
}
el("submit").addEventListener("click", async () => {
  if (sent || stopped || el("submit").disabled || now() >= deadline) return;
  sent = true;
  el("submit").disabled = true;
  const value = input;
  hideInput();
  text("title", "正在核实签到结果");
  text("hint", "请保留此页，等待逐个回查。");
  try {
    const box = await crypt("input", value);
    await call("send", { box });
  } catch (e) {
    if (e.message === "unpaired") return unpaired(true);
    if (e.message === "closed") {
      finish("链接已使用或过期", "请先核对最近回执或学校记录。");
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

// Keep the image decoder off the hot path for paired home and numeric sessions.
let loadingDecoder;
function scannerReady() {
  if (typeof window.jsQR === "function") return Promise.resolve();
  if (!loadingDecoder) {
    loadingDecoder = new Promise((resolve, reject) => {
      const script = document.createElement("script");
      script.src = "/jsQR.min.js";
      script.onload = () => typeof window.jsQR === "function" ? resolve() : reject(new Error("scanner"));
      script.onerror = () => reject(new Error("scanner"));
      document.head.append(script);
    }).catch(error => { loadingDecoder = undefined; throw error; });
  }
  return loadingDecoder;
}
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
    await scannerReady();
    if (stopped || sent || document.hidden) return;
    const video = el("camera");
    const current = await navigator.mediaDevices.getUserMedia({ video: { facingMode: { ideal: "environment" } }, audio: false });
    if (stopped || sent || document.hidden) { current.getTracks().forEach(t => t.stop()); return; }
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
    await Promise.all([img.decode(), scannerReady()]);
    if (stopped || sent) return;
    setQR(scan(img, img.width, img.height));
  } catch { fail("无法读取图片，请使用清晰的二维码截图。"); }
  finally { URL.revokeObjectURL(url); }
});
el("paste-btn").addEventListener("click", () => { stopCamera(); updateReady(null); show("paste"); el("paste").focus(); });
el("paste").addEventListener("input", e => setQR(e.target.value));
document.querySelector('label[for="photo"]').addEventListener("keydown", e => {
  if (e.key === "Enter" || e.key === " ") el("photo").click();
});

const validTicket = s => typeof s === "string" && /^[\w-]{43}\.\d{13}\.[\w-]{43}$/.test(s);
let paired = false, onHome = false, refreshBusy = false, latest = 0, delta = 0, loading = false;
const now = () => Date.now() + delta;
const delay = t => new Promise(resolve => setTimeout(resolve, t));
const fmt = (stamp, withDay = false) => {
  const options = { timeZone:"Asia/Shanghai",hour:"2-digit",minute:"2-digit",hourCycle:"h23" };
  if(withDay) Object.assign(options,{month:"2-digit",day:"2-digit"});
  return new Intl.DateTimeFormat("zh-CN", options).format(new Date(stamp));
};
function node(tag, value, css) {
  const item = document.createElement(tag);
  if (value != null) item.textContent = value;
  if (css) item.className = css;
  return item;
}
function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  const use = document.createElementNS(svg.namespaceURI,"use");
  use.setAttribute("href","#"+name);
  svg.append(use);
  return svg;
}
function problem(err) {
  if (stopped) return;
  if (err.message === "unpaired") return unpaired(true);
  if (err.message === "closed" || err.name === "OperationError")
    finish("链接无效或已过期", paired ? "请返回场次列表重新检查。" : "请重新打开最新的完整链接。");
  else finish("连接暂不可用", "请检查网络，使用系统浏览器重新打开原始链接。");
}
function startClock(expires) {
  clearInterval(timer);
  deadline = expires;
  timer = setInterval(clock, 500); clock();
}
async function api(path, body) {
  const res = await fetch("/api/" + path, {
    method: body === undefined ? "GET" : "POST", credentials:"same-origin", cache:"no-store", redirect:"error",
    signal: AbortSignal.timeout(12000),
    headers: { "Content-Type":"application/json", "X-Xmucli":"device" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!res.ok) {
    const name = {401:"unpaired", 403:"closed",404:"closed",409:"closed",410:"closed",429:"limited",503:"offline"}[res.status];
    throw new Error(name || "network");
  }
  return res.json();
}
function unpaired(expired) {
  onHome=false; paired=false; loading=false; latest++;
  hideInput();
  key=ticket=target=id=undefined;
  for (const k of ["device","dashboard","account","invite","return","history","result","retry"]) show(k,false);
  el("rooms").replaceChildren(); el("receipts").replaceChildren();
  text("device-name","");text("validity","");
  text("kind","课堂签到");
  text("title", expired ? "此设备已解除配对" : "连接你的课堂");
  text("hint", expired ? "设备已退出或会话过期，可在电脑上重新配对。" : "首次使用，在已连接签到服务器的电脑上运行");
  show("home");
}
function showHistory(rows) {
  const root=el("receipts");
  const expanded = new Set(Array.from(root.querySelectorAll("details[open]"), d => d.dataset.id));
  root.replaceChildren(); show("history");
  text("receipt-count",rows.length ? "近 30 天" : "");
  if (!rows.length) root.append(node("p","签到后可在这里查看逐账号核验结果。"));
  for (const r of rows) {
    const details=node("details"), summary=node("summary");
    const header=node("div",null,"receiptHeading");
    header.append(node("span",r.course),node("span",r.failed ? r.confirmed + " 已确认 · " + r.failed + " 未确认" : "已确认 " + r.confirmed + " 人",r.failed ? "caution" : "positive"));
    summary.append(header,node("span",fmt(r.at,true)+" · "+(modes[r.type]||"签到")+" · #"+r.id,"summaryTime"));
    details.dataset.id=r.id+"-"+r.at;
    if (expanded.has(details.dataset.id)) details.open=true;
    details.append(summary);
    for (const member of r.people) {
      const state=member.status;
      const note={ verified:"已核实",unverified:"等待核实",auth_required:"需重新登录",rejected:"学校未接受",rate_limited:"请求受限",invalid:"输入无效",location_missing:"未提供位置",not_active:"已结束" }[state] || "未确认";
      const item=node("div",null,"receiptPerson");
      item.append(node("span",member.label),node("span",note,state==="verified"?"positive":"caution"));
      details.append(item);
    }
    if (r.failed) details.append(node("p","请核对学校记录，勿重复提交。","note"));
    root.append(details);
  }
}
function draw(data) {
  onHome=true;paired=true;
  delta=data.now-Date.now();
  for(const k of ["home","invite","retry","return","error"])show(k,false);
  show("device");show("dashboard");
  text("kind",data.watching?"课内检查中":"我的课堂");
  if(data.watching) el("kind").prepend(node("span",null,"pulse"));
  text("device-name",data.name);text("validity", "可用至 "+new Intl.DateTimeFormat("zh-CN",{timeZone:"Asia/Shanghai",year:"numeric",month:"long",day:"numeric"}).format(data.expires));
  const n=data.rooms.length;
  text("title",n ? (n===1?"有一场签到":"有 "+n+" 场签到"):"暂无开放签到");
  const schedule = data.watching ? "按课表自动检查中，发现新场次将显示在这里。" :
    (data.boundary?"下次检查从 "+fmt(data.boundary,true)+" 开始。":"暂未找到后续排课。")+"临时加课可手动刷新。";
  text("hint", !data.count?"还没有参与签到的档案，请先用 xmucli sign add 添加账号。":n ? "选择在场的课程，核对人数后提交。":schedule);
  text("attention",data.attention ? data.attention+" 个账号检查异常，请在电脑上查看服务状态。" : "");
  text("last-check",data.checked?"上次检查 "+fmt(data.checked,true):"等待首次检查");
  const list=el("rooms");list.replaceChildren();
  for(const room of data.rooms){
    const item=node("button",null,"room"), label=node("span");
    item.append(label,icon("arrow"));
    label.append(node("b",room.course),node("small",modes[room.type]+" · "+room.pending+" 人待签 · #"+room.id),node("small","入口有效至 "+fmt(room.expires)+""));
    item.addEventListener("click",()=>choose(room.key));
    list.append(item);
  }
  showHistory(data.results);
}
async function loadHome() {
  if (loading || !onHome) return;
  loading=true; const seq=++latest;
  try{
    const data=await api("home");
    if(seq===latest && onHome) draw(data);
  }catch(e){
    if(seq!==latest||!onHome)return;
    if(e.message==="unpaired"){unpaired(paired);return;}
    text("kind","我的课堂");
    text("title","暂时无法连接");
    text("hint",e.message==="limited"?"操作过于频繁，请稍后再试。":"请检查网络或签到服务状态。");
    el("rooms").replaceChildren();show("history",false);show("dashboard",false);show("retry");
  }finally{loading=false;}
}
async function refresh() {
  if(refreshBusy||!onHome)return;
  refreshBusy=true;const seq=++latest;
  el("refresh").disabled=true;text("refresh-label","正在检查");fail("");
  try{
    const req=await api("refresh",{});
    for(let n=0;n<18;n++){
      await delay(n<6 ? 900 : 2000);
      if(!onHome||seq!==latest)return;
      const data=await api("home");
      if(!onHome||seq!==latest)return;
      if(data.refreshed>=req.requested){draw(data);text("refresh-label","已刷新");await delay(900);return;}
    }
    fail("服务器仍在检查，请稍后再看。");
  }catch(e){
    if(!onHome||seq!==latest)return;
    if(e.message==="unpaired")unpaired(true);
    else fail("暂时无法刷新，请稍后重试。");
  }finally{
    refreshBusy=false;el("refresh").disabled=false;text("refresh-label","立即刷新");
  }
}
async function choose(room) {
  if (!onHome) return;
  onHome=false;latest++;
  for(const k of ["device","dashboard","history","account","error"])show(k,false);
  text("kind","课堂签到");text("title","正在核对场次");text("hint","");
  try{
    const info=await api("open",{id:room});
    await openRoom(info.key,room);
  }catch(e){problem(e);}
}
el("refresh").onclick=refresh;
el("retry").onclick=loadHome;
el("device").onclick=()=>{
  const open=el("account").hidden;
  el("device").setAttribute("aria-expanded",String(open));show("account",open);
};
el("logout").onclick=()=>{show("logout",false);show("logout-confirm");};
el("stay").onclick=()=>{show("logout-confirm",false);show("logout");};
el("leave").onclick=async()=>{
  el("leave").disabled=true;
  try{await api("logout",{});unpaired(true);}
  catch(e){if(e.message==="unpaired")unpaired(true);else fail("解除失败，请检查网络后重试。");}
  finally{el("leave").disabled=false;}
};
el("copy-command").onclick=async()=>{
  try{await navigator.clipboard.writeText("xmucli sign pair");text("copy-command","已复制");}
  catch{text("copy-command","请长按复制");}
};
el("share").onclick=async()=>{
  if(!paired||sent||stopped)return;
  el("share").disabled=true;
  try{
    const result=await api("share",{id});
    if(sent||stopped||result.expires<=now())return;
    try{await navigator.clipboard.writeText(result.url);text("share","已复制本场链接");}
    catch{el("share-link").value=result.url;show("share-link");el("share-link").select();}
    text("share-tip","仅限本场，持有者可以提交一次。请只交给已授权的现场发起人。");show("share-tip");
  }catch(e){if(e.message==="unpaired")unpaired(true);else fail("链接已失效，请返回场次列表。");}
  finally{el("share").disabled=false;}
};
for (const key of ["return","cancel-pair"]) el(key).onclick=()=>location.replace("/");
setInterval(()=>{if(!document.hidden&&onHome&&!refreshBusy)loadHome();},15000);
document.addEventListener("visibilitychange",()=>{if(!document.hidden&&onHome&&!refreshBusy)loadHome();});
window.addEventListener("pageshow", e=>{if(e.persisted&&paired)location.replace("/");});
function invite(code) {
  text("kind","设备授权");text("title","配对这台手机？");
  text("hint","配对后可查看和刷新服务器上的场次，发起签到并查看结果，电脑无需保持在线。");
  show("invite");
  el("pair").onclick=async()=>{
    if(el("pair").disabled)return;
    el("pair").disabled=true;fail("");
    try{await api("pair",{code});code="";location.replace("/");}
    catch(e){
      if(e.message==="closed"){
        code="";show("invite",false);text("title","邀请已使用或过期");text("hint","请用 xmucli sign pair 生成新邀请。");show("return");
      }else{el("pair").disabled=false;fail("无法完成配对，请检查网络或邀请有效期。");}
    }
  };
}

async function openRoom(code,expected) {
  const raw = decode(code);
  key = await crypto.subtle.importKey("raw", raw, "AES-GCM", false, ["encrypt", "decrypt"]);
  id = encode(new Uint8Array(await crypto.subtle.digest("SHA-256", raw)).slice(0, 16));
  raw.fill(0);
  if(expected&&expected!==id)throw new Error("closed");
  const data=await call("view");
  if (data.state !== "open") return finish("链接已使用", "可在 xmucli 中查看本次结果。");
  target = await crypt("target", data.box);
  if (!Object.hasOwn(modes, target.mode)) throw new Error("closed");
  text("kind", modes[target.mode]); text("title", target.course);
  show("demo", target.demo);
  const group = !target.demo && Number.isInteger(target.count) && target.count > 1;
  const hint = target.demo ? "本次仅测试连接，不会提交到学校。" :
    (target.label ? target.label + " · " : "") +
    (group ? "请确认成员均已授权且在场。每人单独核实结果。" : "请核对课程，链接仅可使用一次。");
  text("hint", hint);
  text("submit-label", target.demo ? "确认演练" : group ? "为同场 " + target.count + " 人提交" : "确认签到");
  if (target.mode === "qr") scannerReady().catch(()=>{ /* allow a retry or paste */ });
  show("share",paired);show("return",paired);show(target.mode); show("submit"); show("timer");
  startClock(data.expires);
}

function bootstrap(){
  const hash=location.hash.slice(1);
  if(hash)history.replaceState(null,"",location.pathname);
  if(!hash){onHome=true;loadHome();return;}
  if(/^pair\.[A-Za-z0-9_-]{43}$/.test(hash)){invite(hash.slice(5));return;}
  if(!validTicket(hash)){problem(new Error("closed"));return;}
  ticket=hash.slice(44);
  openRoom(hash.slice(0,43)).catch(problem);
}
// Navigating to another invitation on the same origin may only change
// the fragment. Start a fresh document to isolate private and guest flows.
window.addEventListener("hashchange", () => {
  if (location.hash) { stopCamera(); location.reload(); }
});
bootstrap();
