import { defineConfig } from "@playwright/test";

// The public home page needs neither admin credentials nor a Core session.
export default defineConfig({
  testDir: "./tests/e2e/home",
  use: {
    baseURL: process.env.PLAYWRIGHT_BASE_URL || "http://127.0.0.1:3300",
    locale: "zh-CN",
    reducedMotion: "reduce",
  },
});
