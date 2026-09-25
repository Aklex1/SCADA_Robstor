import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// Dev server proxies the Go backend (REST + WebSocket).
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    host: true,
    proxy: {
      "/api": { target: "http://127.0.0.1:8090", ws: true, changeOrigin: true },
    },
  },
  build: { outDir: "dist", chunkSizeWarningLimit: 800 },
});
