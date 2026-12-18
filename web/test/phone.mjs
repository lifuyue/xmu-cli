// Browser acceptance test for TestPhoneStage only. The isolated Go fixture has
// two invented profiles and no real upstream transport. Never use a live invite.
import { isIPv4 } from "node:net";
import { chromium } from "playwright-core";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { strict as assert } from "node:assert";

let step = "fixture";
const origin = process.env.XMUCLI_TEST_ORIGIN;
const output = process.env.XMUCLI_SCREENSHOTS;
const screenshot = async (page, name) => {
  if (output) await page.screenshot({ path: join(output, name + ".png"), fullPage: true, animations:"disabled" });
};
const launch = process.env.CHROME_BIN ? { executablePath: process.env.CHROME_BIN } : { channel: "chrome" };
// Optional propagation check against a known edge on the test domain.
 // This changes only Chromium DNS lookup. Normal TLS verification stays on.
if (isIPv4(process.env.XMUCLI_TEST_ADDRESS)) {
  launch.args = ["--no-proxy-server","--disable-quic","--host-resolver-rules=MAP "+new URL(origin).hostname+" "+process.env.XMUCLI_TEST_ADDRESS];
}
const browser = await chromium.launch({ headless: true, ...launch });
const errors = [];
const privateFields = /fixture-[ab]|"profile"|"password"|"binding"|"username"|"cookie"|"token"|"device_id"/i;
const mobile = async () => {
  const context = await browser.newContext({
    viewport: {width:390, height:844}, isMobile:true, hasTouch:true, locale:"zh-CN",
    geolocation:{longitude:0,latitude:0,accuracy:18}, permissions:["geolocation"],
  });
  // Keep the browser's actual clipboard untouched.
  await context.addInitScript(() => Object.defineProperty(navigator,"clipboard",{value:{writeText:async value=>{window.guestLink=value;}}}));
  const page=await context.newPage();
  page.setDefaultTimeout(18000);
  page.on("pageerror",e=>errors.push(e.name));
  page.on("request",req=>{
    const addr=new URL(req.url());
    if(addr.origin!==origin || addr.hash || addr.search) errors.push("unexpected browser destination");
  });
  page.on("response",async res=>{
    const path=new URL(res.url()).pathname;
    if(path!=="/api/home"||res.status()!==200)return;
    try{
      const raw=await res.text();
      if(privateFields.test(raw)||raw.includes("/#"))errors.push("private fields");
    }catch{} // A navigation may have cancelled a background poll.
  });
  return page;
};
const see=async(p,selector)=>p.locator(selector).waitFor({state:"visible"});
const click=async(p,selector)=>p.locator(selector).click();
const title=async(p,value)=>p.locator("#title").filter({hasText:value}).waitFor({state:"visible"});
async function submit(p,expected){
  await click(p,"#submit");
  await title(p,expected);
}
const choose=async(p,course)=>{
  await p.locator(".room").filter({hasText:course}).click();
  await title(p,course);
  await see(p,"#submit");
  assert.match(await p.locator("#submit-label").textContent(),/同场 2 人/);
};
const back=async p=>{await click(p,"#return");await see(p,"#dashboard");};
const clean=async p=>{
  assert.equal(new URL(p.url()).hash,"");
  assert.equal(await p.evaluate(()=>localStorage.length+sessionStorage.length),0);
  assert.equal(await p.evaluate(()=>document.documentElement.scrollWidth>innerWidth+1),false);
};
try {
  const links=JSON.parse(readFileSync(0,"utf8"));
  assert.equal(links.length,3);
  for(const link of links){
    const u=new URL(link);
    assert.equal(u.origin,origin);assert.match(u.hash,/^#pair\.[a-zA-Z0-9_-]{43}$/);
  }
  const phone=await mobile(), guest=await mobile();
  step="unpaired";
  await phone.goto(origin+"/");
  await see(phone,"#home");
  await clean(phone);await screenshot(phone,"connect");
  step="pair";
  await phone.goto(links[0],{waitUntil:"commit"});
  // Same-page fragment navigation must initialise a fresh invitation.
  await see(phone,"#pair");
  await clean(phone);await screenshot(phone,"invite");
  await click(phone,"#pair");await see(phone,"#dashboard");
  await click(phone,"#device");
  assert.equal(await phone.locator("#device-name").textContent(),"手机演练");
  await click(phone,"#device");
  const cookies=await phone.context().cookies();
  const session=cookies.find(c=>c.name==="__Host-xmucli");
  assert.ok(session && session.httpOnly && session.secure && session.sameSite==="Strict");
  await phone.reload();await see(phone,"#dashboard");await clean(phone);
  await title(phone,"暂无开放签到");await screenshot(phone,"waiting");
  step="invite replay";
  await guest.goto(links[0]);await click(guest,"#pair");await title(guest,"邀请已使用或过期");
  await guest.goto(origin+"/");await see(guest,"#home");
  step="manual refresh";
  await click(phone,"#refresh");
  await title(phone,"有 4 场签到");
  assert.equal(await phone.locator(".room").count(),4);
  await phone.locator("#refresh-label").filter({hasText:"立即刷新"}).waitFor();
  await clean(phone);await screenshot(phone,"dashboard");
  for(const width of [320,360,430,768]){
    await phone.setViewportSize({width,height:790});await clean(phone);
  }
  await phone.setViewportSize({width:390,height:844});
  step="single-class sharing";
  await choose(phone,"数据结构与算法");
  await clean(phone);
  await click(phone,"#share");await see(phone,"#share-tip");
  const link=await phone.evaluate(()=>window.guestLink);
  assert.equal(new URL(link).origin,origin);
  await guest.goto("about:blank");
  await guest.goto(link);await see(guest,"#code");await clean(guest);
  assert.equal(await guest.locator("#history").isVisible(),false);
  assert.equal(await guest.locator("#share").isVisible(),false);
  assert.equal(await guest.locator("#device").isVisible(),false);
  await guest.locator("#code").fill("0018");
  await screenshot(guest,"guest");
  await submit(guest,"签到已确认");
  assert.match(await guest.locator("#hint").textContent(),/2 个账号/);
  await screenshot(guest,"success");
  step="guest replay";
  await guest.goto("about:blank");await guest.goto(link);await title(guest,"链接已使用");
  await guest.goto(origin+"/");await see(guest,"#home");
  await back(phone);
  step="QR image";
  await choose(phone,"计算机网络");
  await phone.locator("#photo").setInputFiles(fileURLToPath(new URL("fixture.png",import.meta.url)));
  await phone.locator("#submit:enabled").waitFor();
  await screenshot(phone,"scan");await submit(phone,"签到已确认");await back(phone);
  step="simulated browser location";
  await choose(phone,"大学物理实验");
  await click(phone,"#locate");await phone.locator("#submit:enabled").waitFor();
  await screenshot(phone,"location");await submit(phone,"签到已确认");await back(phone);
  step="partial and per-account status";
  await choose(phone,"软件工程实践");
  await phone.locator("#code").fill("0018");await submit(phone,"签到未确认");
  await back(phone);
  await phone.locator("#receipts details").nth(3).waitFor();
  const partial=phone.locator("details").filter({hasText:"软件工程实践"});
  await partial.locator("summary").click();
  assert.equal(await partial.locator(".receiptPerson").count(),2);
  assert.match(await partial.textContent(),/已核实/);
  assert.match(await partial.textContent(),/学校未接受/);
  await clean(phone);await screenshot(phone,"results");
  step="logout";
  await click(phone,"#device");await click(phone,"#logout");await click(phone,"#leave");
  await see(phone,"#home");await phone.reload();await see(phone,"#home");
  assert.equal((await phone.context().cookies()).filter(c=>c.name==="__Host-xmucli").length,0);
  if (errors.length) console.error("Browser checks", [...new Set(errors)]);
  assert.deepEqual(errors,[]);
  console.log("PASS mobile pairing, replay protection, dashboard, guest, image QR, location, partial result and revocation");
} catch (e) {
  // Browser exceptions can contain a full navigated URL. Never log arguments.
  console.error("FAILED",step,e.name,e.code??"",String(e.message).match(/net::[A-Z_]+/)?.[0]||"",e.stack?.match(/phone.mjs:(\d+)/)?.[1]??"");
  process.exitCode=1;
} finally {
  await browser.close();
}
