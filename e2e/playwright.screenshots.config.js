// Captures the README screenshots into docs/screenshots/:
//
//   cd e2e
//   npm run screenshots
//
// Reuses the e2e setup (fresh easyvege_e2e database, Go API + frontend servers)
// from playwright.config.js, seeds realistic demo data, and saves one PNG per page.
// Kept separate from the test suite: `npx playwright test` does not run it.
import { defineConfig, devices } from "@playwright/test";
import base from "./playwright.config.js";

export default defineConfig({
  ...base,
  testDir: "./screenshots",
  retries: 0,
  reporter: [["list"]],
  projects: [
    {
      name: "screenshots",
      use: {
        ...devices["Desktop Chrome"],
        viewport: { width: 1440, height: 900 },
        deviceScaleFactor: 2,              // crisp on high-DPI screens
        locale: "en-GB",
        timezoneId: "Asia/Kuala_Lumpur",
        colorScheme: "light",
        trace: "off",
        video: "off",
        screenshot: "off",
      },
    },
  ],
});
