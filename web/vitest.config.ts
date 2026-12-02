import { defineConfig, mergeConfig } from "vitest/config";
import viteConfig from "./vite.config.ts";

// Tests reuse the app's Vite config (plugins, the "@" alias).
export default mergeConfig(
  viteConfig,
  defineConfig({
    test: {
      environment: "jsdom",
      include: ["src/**/*.test.{ts,tsx}"],
      setupFiles: ["src/test/setup.ts"],
      restoreMocks: true,
      // Node 22+ ships its own localStorage, which shadows the browser one jsdom provides.
      execArgv: ["--no-experimental-webstorage"],
    },
  }),
);
