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
    chunkSizeWarningLimit: 600,
    sourcemap: false,
    // No data: URLs: the CSP only allows same-origin fonts and scripts.
    assetsInlineLimit: 0,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes("@codemirror") || id.includes("codemirror") || id.includes("@lezer")) return "editor";
          if (id.includes("uplot")) return "charts";
          if (id.includes("@radix-ui") || id.includes("cmdk") || id.includes("sonner")) return "ui-vendor";
          if (id.includes("@tanstack")) return "tanstack";
        },
      },
    },
  },
  server: {
    proxy: { "/api": { target, changeOrigin: false }, "/mcp": target },
  },
});
