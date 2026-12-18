import { bindings, defineConfig, exports } from "cf/config";
import * as entrypoint from "./src/worker.js" with { type: "cf-worker" };

const name = "xmucli-sign";
export default defineConfig({
  worker: {
    name,
    compatibilityDate: "2026-11-17",
    entrypoint,
    domains: ["sign.dsbdunk.com"],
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
