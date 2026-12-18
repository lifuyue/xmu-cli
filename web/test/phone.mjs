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
  if (output)
    await page.screenshot({ path: join(output, name + ".png"), fullPage: true, animations: "disabled" });
};
const launch = process.env.CHROME_BIN ? { executablePath: process.env.CHROME_BIN } : { channel: "chrome" };
// Optional propagation check against a known edge on the test domain.
// This changes only Chromium DNS lookup. Normal TLS verification stays on.
if (isIPv4(process.env.XMUCLI_TEST_ADDRESS)) {
  launch.args = [
    "--no-proxy-server",
    "--disable-quic",
    "--host-resolver-rules=MAP " + new URL(origin).hostname + " " + process.env.XMUCLI_TEST_ADDRESS,
  ];
}
if (
  new URL(origin).hostname === "127.0.0.1" &&
  /^[a-zA-Z0-9+/]{43}=$/.test(process.env.XMUCLI_TEST_PIN || "")
) {
  launch.args = [
    "--no-proxy-server",
    "--ignore-certificate-errors-spki-list=" + process.env.XMUCLI_TEST_PIN,
  ];
}
const browser = await chromium.launch({ headless: true, ...launch });
const errors = [];
const privateFields =
  /fixture-[ab]|"profile"|"password"|"binding"|"username"|"cookie"|"token"|"device_id"/i;
const mobile = async () => {
  const context = await browser.newContext({
    viewport: { width: 402, height: 774 },
    colorScheme: "dark",
    isMobile: true,
    hasTouch: true,
    locale: "zh-CN",
    geolocation: { longitude: -34.125, latitude: 12.375, accuracy: 18.375 },
    permissions: ["geolocation"],
  });
  // Keep the browser's actual clipboard untouched.
  await context.addInitScript(() =>
    Object.defineProperty(navigator, "clipboard", {
      value: {
        writeText: async (value) => {
          window.guestLink = value;
        },
      },
    }),
  );
  // A local canvas stream exercises the actual frame decoder with a packed QR.
  // Never request a real hardware device or transmit the image.
  const encoded = readFileSync(new URL("camera.png", import.meta.url)).toString("base64");
  await context.addInitScript((src) => {
    if (!navigator.mediaDevices) return;
    navigator.mediaDevices.getUserMedia = async () => {
      const image = new Image();
      image.src = "data:image/png;base64," + src;
      await image.decode();
      const canvas = document.createElement("canvas");
      canvas.width = canvas.height = 420;
      const ctx = canvas.getContext("2d");
      const draw = () => {
        ctx.imageSmoothingEnabled = false;
        ctx.fillStyle = "white";
        ctx.fillRect(0, 0, 420, 420);
        ctx.drawImage(image, 18, 18, 384, 384);
      };
      draw();
      const stream = canvas.captureStream(12);
      window.testStream = stream;
      const timer = setInterval(() => {
        if (stream.active) draw();
        else clearInterval(timer);
      }, 90);
      return stream;
    };
  }, encoded);
  const page = await context.newPage();
  page.setDefaultTimeout(18000);
  page.on("pageerror", (e) =>
    errors.push(e.name + " " + (e.stack?.match(/app\.js:\d+:\d+/)?.[0] ?? "init")),
  );
  page.on("request", (req) => {
    const addr = new URL(req.url());
    if (addr.origin !== origin || addr.hash || addr.search) errors.push("unexpected browser destination");
  });
  page.on("response", async (res) => {
    const path = new URL(res.url()).pathname;
    if (path !== "/api/home" || res.status() !== 200) return;
    try {
      const raw = await res.text();
      if (privateFields.test(raw) || raw.includes("/#")) errors.push("private fields");
    } catch {} // A navigation may have cancelled a background poll.
  });
  return page;
};
const see = async (p, selector) => p.locator(selector).waitFor({ state: "visible" });
const click = async (p, selector) => p.locator(selector).click();
const title = async (p, value) =>
  p.locator("#title").filter({ hasText: value }).waitFor({ state: "visible" });
async function submit(p, expected) {
  await click(p, "#submit");
  await title(p, expected);
}
const choose = async (p, course) => {
  await p.locator(".room").filter({ hasText: course }).click();
  await p.locator("#course").filter({ hasText: course }).waitFor();
  assert.match(await p.locator("#scope").textContent(), /同场 2 人/);
  await clean(p);
};
const back = async (p) => {
  await click(p, "#return");
  await see(p, "#dashboard");
};
const clean = async (p) => {
  assert.equal(new URL(p.url()).hash, "");
  assert.equal(await p.evaluate(() => localStorage.length + sessionStorage.length), 0);
  assert.equal(await p.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1), false);
};
try {
  const links = JSON.parse(readFileSync(0, "utf8"));
  assert.equal(links.length, 3);
  for (const link of links) {
    const u = new URL(link);
    assert.equal(u.origin, origin);
    assert.match(u.hash, /^#pair\.[a-zA-Z0-9_-]{43}$/);
  }
  const phone = await mobile(),
    guest = await mobile();
  step = "unpaired";
  await phone.goto(origin + "/");
  await see(phone, "#home");
  await clean(phone);
  await screenshot(phone, "connect");
  step = "pair";
  await phone.goto(links[0], { waitUntil: "commit" });
  // Same-page fragment navigation must initialise a fresh invitation.
  await see(phone, "#pair");
  await clean(phone);
  await screenshot(phone, "invite");
  await click(phone, "#pair");
  await see(phone, "#dashboard");
  await click(phone, "#device");
  await click(phone, "#settings-btn");
  assert.equal(await phone.locator("#device-name").textContent(), "手机演练");
  await click(phone, "#back");
  const cookies = await phone.context().cookies();
  const session = cookies.find((c) => c.name === "__Host-xmucli");
  assert.ok(session && session.httpOnly && session.secure && session.sameSite === "Strict");
  await phone.reload();
  await see(phone, "#dashboard");
  await clean(phone);
  await see(phone, "#empty");
  assert.equal(await phone.locator("#history").isVisible(), false);
  assert.equal(await phone.locator("#settings").isVisible(), false);
  await screenshot(phone, "waiting");
  await phone.emulateMedia({ colorScheme: "light" });
  await screenshot(phone, "light");
  await phone.emulateMedia({ colorScheme: "dark" });
  step = "invite replay";
  await guest.goto(links[0]);
  await click(guest, "#pair");
  await title(guest, "邀请已使用或过期");
  await guest.goto(origin + "/");
  await see(guest, "#home");
  step = "manual refresh";
  const cdp = await phone.context().newCDPSession(phone);
  const swipe = async (type, y) =>
    cdp.send("Input.dispatchTouchEvent", { type, touchPoints: type === "touchEnd" ? [] : [{ x: 190, y }] });
  await swipe("touchStart", 190);
  for (let y = 208; y <= 352; y += 18) await swipe("touchMove", y);
  await swipe("touchEnd", 0);
  await phone.locator(".room").nth(5).waitFor();
  assert.equal(await phone.locator(".room").count(), 6);
  await phone.locator("#refresh[aria-busy=false]").waitFor();
  await phone.locator("#toast").waitFor({ state: "hidden" });
  assert.match(await phone.locator(".room").first().textContent(), /10:00/);
  await clean(phone);
  await screenshot(phone, "dashboard");
  for (const width of [320, 360, 430, 768]) {
    await phone.setViewportSize({ width, height: 790 });
    await clean(phone);
  }
  await phone.setViewportSize({ width: 390, height: 844 });
  step = "single-class sharing";
  await choose(phone, "数据结构与算法");
  await clean(phone);
  await click(phone, "#share");
  await see(phone, "#share-tip");
  await click(phone, "#copy-link");
  const link = await phone.evaluate(() => window.guestLink);
  assert.equal(new URL(link).origin, origin);
  await guest.goto("about:blank");
  await guest.goto(link);
  await see(guest, "#code");
  await clean(guest);
  assert.equal(await guest.locator("#history").isVisible(), false);
  assert.equal(await guest.locator("#share").isVisible(), false);
  assert.equal(await guest.locator("#device").isVisible(), false);
  await guest.locator("#code").fill("0018");
  assert.equal(await guest.locator("#cells").textContent(), "0018");
  await screenshot(guest, "guest");
  await submit(guest, "签到成功");
  assert.match(await guest.locator("#hint").textContent(), /2 个账号/);
  await screenshot(guest, "success");
  step = "guest replay";
  await guest.goto("about:blank");
  await guest.goto(link);
  await title(guest, "链接已使用");
  await guest.goto(origin + "/");
  await see(guest, "#home");
  await click(phone, "#back");
  await see(phone, "#dashboard");
  step = "paired number";
  await choose(phone, "高等数学");
  await phone.locator("#code").fill("00123456");
  assert.equal(await phone.locator("#code").inputValue(), "00123456");
  await phone.locator("#code").fill("");
  await phone.locator("#code").pressSequentially("0018");
  assert.equal(await phone.locator("#cells").textContent(), "0018");
  await phone.setViewportSize({ width: 320, height: 510 });
  await clean(phone);
  await phone.setViewportSize({ width: 390, height: 844 });
  await screenshot(phone, "number");
  await submit(phone, "签到成功");
  await back(phone);
  step = "QR image";
  await choose(phone, "计算机网络");
  await screenshot(phone, "scanner");
  await click(phone, "#paste-btn");
  await phone.locator("#paste").fill("fixture-ticket");
  await phone.locator("#submit:enabled").waitFor();
  await phone.locator("#photo").setInputFiles(fileURLToPath(new URL("fixture.png", import.meta.url)));
  await phone.locator("#submit:enabled").waitFor();
  await screenshot(phone, "scan");
  await submit(phone, "签到成功");
  await back(phone);
  step = "camera QR";
  await choose(phone, "线性代数");
  await click(phone, "#scan-btn");
  await phone.locator("#submit:enabled").waitFor();
  assert.equal(await phone.evaluate(() => window.testStream.active), false);
  await submit(phone, "签到成功");
  await back(phone);
  step = "simulated browser location";
  await choose(phone, "大学物理实验");
  await screenshot(phone, "radar");
  await click(phone, "#locate");
  await phone.locator("#submit:enabled").waitFor();
  assert.match(await phone.locator("#coordinates").textContent(), /18 米/);
  await screenshot(phone, "location");
  await submit(phone, "签到成功");
  await back(phone);
  step = "partial and per-account status";
  await choose(phone, "软件工程实践");
  await phone.locator("#code").fill("0018");
  await submit(phone, "签到未完全确认");
  await back(phone);
  await click(phone, "#device");
  await click(phone, "#history-btn");
  await phone.locator("#receipts details").nth(5).waitFor();
  const partial = phone.locator("details").filter({ hasText: "软件工程实践" });
  await partial.locator("summary").click();
  assert.equal(await partial.locator(".receipt-person").count(), 2);
  assert.match(await partial.textContent(), /已核实/);
  assert.match(await partial.textContent(), /学校未接受/);
  await clean(phone);
  await screenshot(phone, "results");
  step = "logout";
  await click(phone, "#back");
  await click(phone, "#device");
  await click(phone, "#settings-btn");
  await click(phone, "#logout");
  await click(phone, "#leave");
  await see(phone, "#home");
  await phone.reload();
  await see(phone, "#home");
  assert.equal((await phone.context().cookies()).filter((c) => c.name === "__Host-xmucli").length, 0);
  if (errors.length) console.error("Browser checks", [...new Set(errors)]);
  assert.deepEqual(errors, []);
  console.log(
    "PASS mobile pairing, replay protection, pull refresh, guest and paired digits, camera and image QR, location, partial result and revocation",
  );
} catch (e) {
  // Browser exceptions can contain a full navigated URL. Never log arguments.
  console.error(
    "FAILED",
    step,
    e.name,
    e.code ?? "",
    String(e.message).match(/net::[A-Z_]+/)?.[0] || "",
    e.stack?.match(/phone.mjs:(\d+)/)?.[1] ?? "",
  );
  process.exitCode = 1;
} finally {
  await browser.close();
}
