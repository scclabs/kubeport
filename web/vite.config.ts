import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// kp-apiserver serves this bundle from its own origin, under `/`, and serves
// `/api/v1` from the same process. Nothing here needs a base path or an asset
// CDN: the whole point is that kp-apiserver is one image with the console inside it.
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: "dist",
    // Vite copies files in web/console/dist? No — the Go build copies
    // web/dist -> web/console/dist itself (see the Dockerfile and the
    // `console` build tag), so this stays the single source of truth.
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
    // `make web-dev` with `make run-apiserver` in another shell: forward the
    // canonical `/v1`, legacy `/api`, and `/.well-known` routes instead of
    // asking the developer to fight CORS.
    proxy: {
      "/v1": { target: "http://127.0.0.1:8080", changeOrigin: true, ws: true },
      "/api": { target: "http://127.0.0.1:8080", changeOrigin: true, ws: true },
      "/.well-known": { target: "http://127.0.0.1:8080", changeOrigin: true },
    },
  },
});
