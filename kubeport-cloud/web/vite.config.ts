import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// kp-cloud serves this bundle under `/` and serves `/api/v1` and `/ai/v1` from the same origin.
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: "dist",
    // The Go `console` build embeds `web/dist` via `go:embed`, so `dist` stays the single source of truth.
    emptyOutDir: true,
    target: "es2020",
    assetsInlineLimit: 4096,
    rollupOptions: {
      output: {
        // One vendor chunk, so a console release that only changes views
        // does not invalidate the React bytes in every operator's cache.
        manualChunks(id: string) {
          if (id.includes("node_modules/react")) {
            return "react";
          }
          return undefined;
        },
      },
    },
  },
  server: {
    // `make web-dev` with local `kp-cloud`: forward `/v1`, `/api`, `/ai`, `/docs`, and `/.well-known`.
    proxy: {
      "/v1": { target: "http://127.0.0.1:8090", changeOrigin: true, ws: true },
      "/api": { target: "http://127.0.0.1:8090", changeOrigin: true, ws: true },
      "/ai": { target: "http://127.0.0.1:8090", changeOrigin: true },
      "/docs": { target: "http://127.0.0.1:8090", changeOrigin: true },
      "/.well-known": { target: "http://127.0.0.1:8090", changeOrigin: true },
    },
  },
});
