import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: ".",
  testMatch: "live*.spec.ts",
  workers: 1,
  timeout: 45 * 60_000,
  expect: { timeout: 30_000 },
  outputDir: "../../build/browser-live",
  use: {
    browserName: "chromium",
    channel: process.env.BRIDGE_BROWSER_CHANNEL ?? "chromium",
    locale: "en-US",
    actionTimeout: 30_000,
  },
});
