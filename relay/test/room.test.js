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

test("a reservation can hand off once, cannot accept input and cannot extend class expiry", async () => {
  const reserve = step(null, "reserve", { ttl: 7200 }, start);
  const end = start + 7200000;
  assert.equal(reserve.next.deadline, end);
  const guest = "Bearer " + await ticket(secret, id, end);
  assert.equal(await authorized(secret, guest, id, "view", start), true);
  for (const action of ["reserve", "handoff", "start", "inbox", "finish", "cancel", "send"])
    assert.equal(await authorized(secret, guest, id, action, start), false);
  assert.equal(step(reserve.next, "send", { box }, start).status, 409);
  assert.equal(step(reserve.next, "view", null, start).result.state, "waiting");
  assert.equal(step(reserve.next, "handoff", { box, expires: start + 301000 }, start).status, 400);
  assert.equal(step(room(), "handoff", { box, expires: start + 30000 }, start).status, 409);
  const handoff = step(reserve.next, "handoff", { box, expires: start + 30000 }, start);
  assert.equal(step(handoff.next, "view", null, start).result.box, box);
  assert.equal(step(handoff.next, "view", null, start + 30000).status, 410);
  assert.equal(step(handoff.next, "handoff", { box, expires: start + 60000 }, start).status, 409);
  assert.equal(step(handoff.next, "send", { box }, start).status, 409);
  assert.equal(step(reserve.next, "handoff", { box, expires: end + 20000 }, end-1000).next.deadline, end);
  assert.equal(step(reserve.next, "cancel", {}, start).next, null);
  assert.equal(step(reserve.next, "view", null, end).status, 410);
  assert.equal(step(null, "reserve", { ttl: 99999 }, start).status, 400);
});
