import { defineConfig, devices } from "@playwright/test";

// The end-to-end suite: one real afm serve, seeded by global setup, driven
// in headless Chromium. The tests share that server, so they run one at a
// time. Files end in .e2e.ts, which Vitest's own run never picks up.
export default defineConfig({
  testDir: ".",
  testMatch: "**/*.e2e.ts",
  globalSetup: "./harness/global-setup.mjs",
  workers: 1,
  fullyParallel: false,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  outputDir: "test-results",
  reporter: [["list"], ["./harness/failures.mjs"]],
  use: {
    ...devices["Desktop Chrome"],
    headless: true,
    screenshot: "only-on-failure",
    trace: "retain-on-failure",
  },
});
