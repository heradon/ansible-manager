import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  build: {
    outDir: "../internal/webdist/dist",
    emptyOutDir: true,
    sourcemap: false,
    chunkSizeWarningLimit: 1600
  },
  server: {
    port: 5173,
    proxy: {
      "/api": {
        target: "http://127.0.0.1:8080",
        changeOrigin: false
      }
    }
  }
});

