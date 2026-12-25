import { defineConfig } from "@playwright/test";
import fs from "node:fs";

const systemChromium = process.env.CHROMIUM_EXECUTABLE_PATH || "/usr/bin/chromium";
const useSystemChromium = fs.existsSync(systemChromium);

export default defineConfig({
  testDir: "./tests",
  testMatch: "**/*.e2e.ts",
  timeout: 60_000,
  expect: { timeout: 15_000 },
  retries: 0,
  workers: 1,
  use: {
    baseURL: process.env.E2E_BASE_URL || "http://127.0.0.1:5177",
    headless: true,
    launchOptions: useSystemChromium ? { executablePath: systemChromium } : {},
  },
});
