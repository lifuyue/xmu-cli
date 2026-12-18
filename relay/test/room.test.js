import test from "node:test";
import assert from "node:assert/strict";
import { authorized, route, step, ticket } from "../src/state.js";

const id = "A".repeat(22), secret = "T".repeat(43);
const start = 1824000000000;
const box = "A".repeat(120);
const room = () => step(undefined, "start", { ttl: 45, box }, start).next;

test("link permits view and one input only", async () => {
  const pass = await ticket(secret, id, start + 45000);
  const auth = (action, who = pass, where = id, now = start) =>
    authorized(secret, "Bearer " + who, where, action, now);
  for (const a of ["view", "send"]) {
    assert.ok(await auth(a));
    assert.ok(!await auth(a, pass, "B".repeat(22)));
    assert.ok(!await auth(a, pass, id, start + 105001));
    assert.ok(!await auth(a, secret));
  }
  for (const a of ["inbox", "finish", "start", "cancel"]) {
    assert.ok(!await auth(a));
    assert.ok(await auth(a, secret));
    assert.ok(!await auth(a, "not-a-host"));
  }
  assert.ok(route.test("/v1/" + id + "/send"));
  assert.ok(!route.test("/v1/whatever/send"));
});
test("no replay, no echo to guest, expiry after delivery", () => {
  const open = room();
  assert.equal(step(open, "view", null, start).result.box, box);
  const sent = step(open, "send", { box }, start + 40000).next;
  assert.equal(sent.target, undefined);
  assert.equal(step(sent, "send", { box }, start + 40001).status, 409);
  assert.equal(step(sent, "view", null, start + 40002).result.box, undefined);
  assert.equal(step(sent, "inbox", null, start + 46000).result.box, box);
  const done = step(sent, "finish", { box }, start + 47000).next;
  assert.equal(done.input, undefined);
  assert.equal(step(done, "view", null, start + 48000).result.box, box);
  assert.equal(step(done, "inbox", null, start + 48000).result.box, undefined);
  assert.equal(step(done, "view", null, start + 92000).status, 410);
});
test("limits, cancellation and expired rooms", () => {
  for (const ttl of [0, 29, 301, 32.5, "30"]) assert.equal(step(null, "start", { ttl, box }, start).status, 400);
  for (const payload of [null, "invalid", "A".repeat(12001), "<script>".repeat(20)]) {
    assert.equal(step(room(), "send", { box: payload }, start).status, 400);
  }
  assert.equal(step(room(), "cancel", {}, start).next, null);
  assert.equal(step(room(), "send", { box }, start + 45000).status, 410);
  assert.equal(step(undefined, "view", null, start).status, 410);
});
