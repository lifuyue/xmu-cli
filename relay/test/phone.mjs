// Opt-in browser test, reads one private link from stdin; never print the URL.
import { chromium } from "playwright-core";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";

const scenario = process.argv[2];
const options = process.env.CHROME_BIN ? { executablePath: process.env.CHROME_BIN } : { channel: "chrome" };
const browser = await chromium.launch({ headless: true, ...options });
try {
  const page = await browser.newPage({ viewport: { width: 375, height: 740 }, isMobile: true, hasTouch: true });
  const errors = [];
  const screenshot = async name => {
    if (process.env.XMUCLI_SCREENSHOTS) await page.screenshot({ path: join(process.env.XMUCLI_SCREENSHOTS, name + ".png") });
  };
  page.on("pageerror", e => errors.push(e.name));
  const url = new URL(readFileSync(0, "utf8").trim());
  assert.equal(url.origin, process.env.XMUCLI_TEST_ORIGIN);
  await page.goto(url.href, { timeout: 12000 });
  if (scenario === "multi") {
    await page.locator("#choices button").first().waitFor({ timeout: 18000 });
    assert.equal(await page.locator("#choices button").count(), 2);
    await screenshot("choices");
    await page.locator("#choices button").first().click();
  }
  await page.locator("#code").waitFor({ timeout: 20000 });
  assert.equal(page.url().includes("#"), false);
  const title = page.locator("#title");
  assert.equal(await title.textContent(), "模拟课堂");
  if (scenario === "group") assert.match(await page.locator("#submit-label").textContent(), /同场 2 人/);
  await page.locator("#code").fill("0018");
  await page.waitForTimeout(220);
  await screenshot("input-" + scenario);
  await page.locator("#submit").click();
  await page.locator("#result").waitFor({ timeout: 18000 });
  assert.equal(await title.textContent(), scenario === "group" ? "签到已确认" : "演练完成");
  if (scenario === "group") assert.match(await page.locator("#hint").textContent(), /核实 2 个账号/);
  await screenshot("receipt-" + scenario);
  assert.equal(errors.length, 0);
} catch (e) {
  console.error("Browser scenario failed", scenario, e.name);
  process.exitCode = 1;
} finally {
  await browser.close();
}
