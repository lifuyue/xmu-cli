// Explicit opt-in smoke test against the configured relay. Only sign demo is run.
// It never contacts either school site and never prints a live link.
import { strict as assert } from "node:assert";
import { spawn } from "node:child_process";
import { createInterface } from "node:readline";
import { once } from "node:events";
import { setTimeout as delay } from "node:timers/promises";

const cli = process.env.XMUCLI_BIN || "xmucli";
const sample = { number: { code: "0012" }, qr: { qr: '{"courseId":1,"rollcallId":1,"data":"sample-token"}' }, radar: { lat: 0, lon: 0, accuracy: 45 } };
const b64 = b => Buffer.from(b).toString("base64url");

async function exercise(mode, cancel = false) {
  const proc = spawn(cli, ["sign", "demo", mode, "--ttl", "45s", "--json"], { stdio: ["ignore", "pipe", "pipe"] });
  const lines = createInterface({ input: proc.stdout })[Symbol.asyncIterator]();
  const exit = once(proc, "exit");
  const kill = setTimeout(() => proc.kill("SIGKILL"), 55000);
  try {
    const first = JSON.parse((await lines.next()).value);
    const target = first.data?.[0];
    assert.equal(target?.demo, true, "demo setup failed");
    const u = new URL(target.url);
    const [secret, time, sig] = u.hash.slice(1).split(".");
    const raw = Buffer.from(secret, "base64url");
    const key = await crypto.subtle.importKey("raw", raw, "AES-GCM", false, ["encrypt", "decrypt"]);
    const id = b64((await crypto.subtle.digest("SHA-256", raw)).slice(0, 16));
    const aad = kind => Buffer.from("xmucli:v1:" + id + ":" + kind);
    const call = (action, data = null) => fetch(u.origin + "/v1/" + id + "/" + action, {
      method: "POST", headers: { "Content-Type": "application/json", Authorization: "Bearer " + time + "." + sig },
      body: JSON.stringify(data), signal: AbortSignal.timeout(6000), redirect: "error",
    });
    const open = async (kind, box) => {
      const buf = Buffer.from(box, "base64url");
      const data = await crypto.subtle.decrypt({ name: "AES-GCM", iv: buf.slice(0,12), additionalData: aad(kind) }, key, buf.slice(12));
      return JSON.parse(new TextDecoder().decode(data));
    };
    const info = await (await call("view")).json();
    const meta = await open("target", info.box);
    assert.equal(meta.mode, mode); assert.equal(meta.demo, true);
    assert.equal((await call("inbox")).status, 403);
    if (cancel) {
      proc.kill("SIGINT");
      await exit;
      assert.equal((await call("view")).status, 410);
      console.log("pass cancel");
      return;
    }
    const iv = crypto.getRandomValues(new Uint8Array(12));
    const ct = await crypto.subtle.encrypt({ name: "AES-GCM", iv, additionalData: aad("input") }, key, Buffer.from(JSON.stringify(sample[mode])));
    const box = b64(Buffer.concat([iv, Buffer.from(ct)]));
    const results = await Promise.all([call("send", { box }), call("send", { box })]);
    assert.deepEqual(results.map(r => r.status).sort(), [200,409]);
    const final = JSON.parse((await lines.next()).value);
    assert.equal(final.data[0].delivered, true);
    assert.equal(final.data[0].receipt_delivered, true);
    assert.equal(final.data[0].verified, false);
    assert.equal((await exit)[0], 0);
    const done = await (await call("view")).json();
    assert.equal(done.state, "done");
    assert.equal((await open("receipt",done.box)).ok,true);
    assert.equal((await call("send", { box })).status,409);
    console.log("pass",mode,"and replay rejection");
  } finally {
    clearTimeout(kill);
    if (proc.exitCode === null) proc.kill("SIGINT");
  }
}
for (const mode of Object.keys(sample)) { await exercise(mode); await delay(250); }
await exercise("number",true);
