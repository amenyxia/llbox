import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { fileURLToPath, URL } from "node:url";

// The build lands in the Go embed directory; `go build` ships it.
// `npm run dev` proxies the API to a local node (LLBOX_DEV_TARGET).
const target = process.env.LLBOX_DEV_TARGET ?? "http://127.0.0.1:8470";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  build: {
    outDir: "../internal/webui/dist",
    emptyOutDir: true,
    chunkSizeWarningLimit: 1500,
    sourcemap: false,
    // No data: URLs: the CSP only allows same-origin fonts and scripts.
    assetsInlineLimit: 0,
  },
  server: {
    proxy: { "/api": { target, changeOrigin: false }, "/mcp": target },
  },
});
