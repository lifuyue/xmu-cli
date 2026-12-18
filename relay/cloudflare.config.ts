import { bindings, defineConfig, exports } from "cf/config";
import * as entrypoint from "./src/worker.js" with { type: "cf-worker" };

const name = process.env.XMUCLI_WORKER_NAME || "xmucli-sign";
const domain = process.env.XMUCLI_RELAY_HOST?.trim();
if (!domain || !/^[a-z0-9.-]+\.[a-z]{2,}$/i.test(domain)) {
  throw new Error("Set XMUCLI_RELAY_HOST to a DNS hostname before building or deploying.");
}
export default defineConfig({
  worker: {
    name,
    compatibilityDate: "2026-11-17",
    entrypoint,
    domains: [domain],
    workersDev: false,
    previewUrls: false,
    observability: { enabled: false },
    exports: { Room: exports.durableObject({ storage: "sqlite" }) },
    env: {
      ROOMS: bindings.durableObject({ worker: name, exportName: "Room" }),
      HOST_TOKEN: bindings.secret(),
    },
  },
});
