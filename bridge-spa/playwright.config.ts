import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: "./e2e",
  testMatch: "ui.spec.ts",
  outputDir: "../build/bridge-browser-tests",
  use: {
    baseURL: "http://127.0.0.1:4183",
    channel: process.env.BRIDGE_BROWSER_CHANNEL ?? "chromium",
  },
  webServer: {
    command: "pnpm exec vite preview --host 127.0.0.1 --port 4183 --strictPort",
    url: "http://127.0.0.1:4183",
  },
});
