// The Worker only handles bounded opaque ciphertext. No account or location fields.
export const route = /^\/v1\/([A-Za-z0-9_-]{22})\/(start|reserve|handoff|inbox|finish|cancel|view|send)$/;
const validBox = (s) => typeof s === "string" && /^[a-zA-Z0-9_-]{40,12000}$/.test(s);

const bytes = (s) => new TextEncoder().encode(s);
const b64 = (b) => btoa(String.fromCharCode(...new Uint8Array(b))).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");

async function hmac(raw) {
  return crypto.subtle.importKey("raw", bytes(raw), { name: "HMAC", hash: "SHA-256" }, false, ["sign", "verify"]);
}

export async function ticket(token, id, expires) {
  const until = expires + 60000;
  const key = await hmac(token);
  const sig = await crypto.subtle.sign("HMAC", key, bytes("guest:" + id + ":" + until));
  return until + "." + b64(sig);
}

export async function authorized(secret, auth, id, action, now) {
  if (!secret || secret.length < 32 || !auth?.startsWith("Bearer ")) return false;
  const supplied = auth.slice(7);
  if (action === "view" || action === "send") {
    if (!/^\d{13}\.[A-Za-z0-9_-]{43}$/.test(supplied)) return false;
    const [until, signature] = supplied.split(".");
    if (Number(until) < now || Number(until) > now + (action === "view" ? 7260000 : 360000)) return false;
    const sig = Uint8Array.from(atob(signature.replaceAll("-", "+").replaceAll("_", "/") + "="), c => c.charCodeAt(0));
    if (b64(sig) !== signature) return false;
    return crypto.subtle.verify("HMAC", await hmac(secret), sig, bytes("guest:" + id + ":" + until));
  }
  if (supplied.length > 256) return false;
  const key = await hmac(secret);
  const expected = await crypto.subtle.sign("HMAC", key, bytes("host:" + secret));
  return crypto.subtle.verify("HMAC", key, expected, bytes("host:" + supplied));
}

export function step(current, action, input, now) {
  const closed = { status: 410, next: null };
  const conflict = { status: 409 };
  const bad = { status: 400 };
  if (action === "reserve") {
    if (current) return conflict;
    if (input?.ttl !== 7200) return bad;
    const expires = now + 7200000;
    return { next: { state: "waiting", expires, deadline: expires }, result: { expires, state: "waiting" } };
  }
  if (action === "start") {
    if (current) return conflict;
    const ttl = input?.ttl;
    if (!Number.isInteger(ttl) || ttl < 30 || ttl > 300 || !validBox(input.box)) return bad;
    const expires = now + ttl * 1000;
    return {
      next: { state: "open", expires, deadline: expires, target: input.box },
      result: { expires, state: "open" },
    };
  }
  if (!current || current.deadline <= now) return closed;
  const { state, expires } = current;
  switch (action) {
    case "cancel": return { next: null, result: { state: "closed" } };
    case "handoff": {
      if (state !== "waiting") return conflict;
      if (!validBox(input?.box) || !Number.isSafeInteger(input.expires) ||
          input.expires <= now || input.expires > now + 300000) return bad;
      const deadline = Math.min(expires, input.expires);
      return { next: { state: "routed", expires: deadline, deadline, target: input.box }, result: { state: "routed" } };
    }
    case "send":
      if (state !== "open") return conflict;
      if (!validBox(input?.box)) return bad;
      return {
        next: { state: "sent", expires, deadline: now + 60000, input: input.box },
        result: { state: "sent" },
      };
    case "view":
      return { result: { state, expires, box: (state === "open" || state === "routed") ? current.target : current.receipt } };
    case "inbox":
      return { result: { state, expires, box: current.input } };
    case "finish":
      if (state !== "sent") return conflict;
      if (!validBox(input?.box)) return bad;
      return {
        next: { state: "done", expires, deadline: Math.min(expires + 60000, now + 45000), receipt: input.box },
        result: { state: "done" },
      };
    default: return bad;
  }
}
