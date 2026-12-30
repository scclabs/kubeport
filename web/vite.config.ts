import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

const backend = process.env.KP_CONSOLE_API ?? "http://127.0.0.1:8080";
const fileserverProxy = process.env.KP_FILESERVER_PROXY ?? "http://127.0.0.1:18082";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      "@": new URL("./src", import.meta.url).pathname,
    },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2020",
    assetsInlineLimit: 4096,
    rollupOptions: {
      output: {
        manualChunks(id: string) {
          if (id.includes("node_modules/react")) {
            return "react";
          }
          if (id.includes("node_modules/@ui-sdk")) {
            return "ui-sdk";
          }
          if (id.includes("node_modules/lucide-react")) {
            return "icons";
          }
          if (id.includes("/src/resources/definitions") || id.includes("/src/fieldLabels")) {
            return "schema";
          }
          return undefined;
        },
      },
    },
  },
  server: {
    proxy: {
      "/v1": { target: backend, changeOrigin: true, ws: true },
      "/.well-known": { target: backend, changeOrigin: true },
      "/files": { target: fileserverProxy, changeOrigin: true },
      "/healthz": { target: backend, changeOrigin: true },
      "/readyz": { target: backend, changeOrigin: true },
    },
  },
});
