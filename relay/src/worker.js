import { DurableObject } from "cloudflare:workers";
import page from "./index.html?raw";
import css from "./style.css?raw";
import app from "./mobile.txt?raw";
import license from "../NOTICE.txt?raw";
import { authorized, route, step, ticket } from "./state.js";

const headers = {
  "Cache-Control": "no-store",
  "Content-Security-Policy": "default-src 'none'; base-uri 'none'; connect-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; media-src 'self' blob:; frame-ancestors 'none'; form-action 'none'; object-src 'none'",
  "X-Content-Type-Options": "nosniff",
  "Referrer-Policy": "no-referrer",
  "Permissions-Policy": "camera=(self), geolocation=(self), microphone=()",
  "Strict-Transport-Security": "max-age=31536000",
  "Cross-Origin-Opener-Policy": "same-origin",
  "Cross-Origin-Resource-Policy": "same-origin",
};
const assets = new Map([
  ["/", [page, "text/html"]],
  ["/app.js", [app, "text/javascript"]],
  ["/app.css", [css, "text/css"]],
  ["/NOTICE.txt", [license, "text/plain"]],
]);
function reply(data, status = 200) {
  return Response.json(data, { status, headers });
}

export class Room extends DurableObject {
  async fetch(req) {
    const { action, input } = await req.json();
    return this.ctx.blockConcurrencyWhile(async () => {
      const store = this.ctx.storage;
      const current = await store.get("room");
      const outcome = step(current, action, input, Date.now());
      if (outcome.next === null) {
        await store.deleteAll();
        await store.deleteAlarm();
      } else if (outcome.next) {
        await store.setAlarm(outcome.next.deadline);
        await store.put("room", outcome.next);
      }
      return reply(outcome.result ?? { error: "unavailable" }, outcome.status);
    });
  }
  async alarm() {
    const store = this.ctx.storage;
    const current = await store.get("room");
    if (current && current.deadline > Date.now()) await store.setAlarm(current.deadline);
    else await store.deleteAll();
  }
}

export default {
  async fetch(req, env) {
    const u = new URL(req.url);
    const path = u.pathname;
    if (req.method === "GET" || req.method === "HEAD") {
      if (path === "/healthz") return reply({ service: "xmucli", version: 1, ready: !!env.HOST_TOKEN && !!env.ROOMS });
      if (assets.has(path)) {
        const [body, mime] = assets.get(path);
        return new Response(req.method === "HEAD" ? null : body, {
          headers: { ...headers, "Content-Type": mime + "; charset=utf-8" },
        });
      }
    }
    const match = route.exec(path);
    if (!match || req.method !== "POST" || u.search) return reply({ error: "unknown_route" }, 404);
    if (req.headers.has("Origin") && req.headers.get("Origin") !== u.origin) return reply({ error: "forbidden" }, 403);
    const [, id, action] = match;
    if (!await authorized(env.HOST_TOKEN, req.headers.get("Authorization"), id, action, Date.now())) return reply({ error: "forbidden" }, 403);
    if (!req.headers.get("Content-Type")?.startsWith("application/json")) return reply({ error: "bad_type" }, 415);
    const size = Number(req.headers.get("Content-Length"));
    if (!Number.isInteger(size) || size < 1 || size > 12500) return reply({ error: "bad_size" }, 413);
    let input;
    try { input = await req.json(); } catch { return reply({ error: "bad_input" }, 400); }
    const room = env.ROOMS.get(env.ROOMS.idFromName(id));
    const res = await room.fetch("https://internal/room", { method: "POST", body: JSON.stringify({ action, input }) });
    if (!["start","reserve"].includes(action) || !res.ok) return res;
    const result = await res.json();
    result.ticket = await ticket(env.HOST_TOKEN, id, result.expires);
    return reply(result);
  },
};
