// Playwright configuration for the EasyVege end-to-end suite.
//
// `npx playwright test` does everything:
//   1. resets the easyvege_e2e database (scripts/reset-db.js),
//   2. starts the Go API      (go run ./cmd/api)  on API_PORT against that database,
//   3. starts the frontend    (go run ./cmd/web)  on WEB_PORT,
//   4. runs tests/*.spec.js in Chromium, then stops both servers.
//
// The ports differ from the dev defaults (8080 / 5500), so the suite can run
// while your own dev servers are up. Telegram alerts are disabled (empty
// TELEGRAM_* settings) so tests never send real messages.
import { defineConfig, devices } from "@playwright/test";
import { e2eDbUrl } from "./scripts/db.js";

export const API_PORT = Number(process.env.E2E_API_PORT ?? 18080);
export const WEB_PORT = Number(process.env.E2E_WEB_PORT ?? 15500);
export const API_URL = `http://localhost:${API_PORT}`;
export const WEB_URL = `http://localhost:${WEB_PORT}`;

// Shared with the tests (helpers.js) through the environment.
process.env.E2E_API_URL = API_URL;
process.env.E2E_DB_URL = e2eDbUrl();

const isCI = !!process.env.CI;

export default defineConfig({
  testDir: "./tests",
  // Tests share one backend and database; run them one at a time so stock
  // numbers seen in the UI are never changed by another test mid-assertion.
  fullyParallel: false,
  workers: 1,
  forbidOnly: isCI,
  retries: isCI ? 1 : 0,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: [["list"], ["html", { open: "never" }]],

  use: {
    baseURL: WEB_URL,
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
    video: "retain-on-failure",
  },

  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],

  webServer: [
    {
      // Reset the database first: the API pings it on startup.
      command: "node ../e2e/scripts/reset-db.js && go run ./cmd/api",
      cwd: "../backend",
      url: `${API_URL}/health`,
      timeout: 180_000, // first `go run` compiles the server
      reuseExistingServer: false,
      stdout: "pipe",
      stderr: "pipe",
      env: {
        DB_URL: e2eDbUrl(),
        PORT: String(API_PORT),
        ALLOWED_ORIGINS: WEB_URL,
        TELEGRAM_BOT_TOKEN: "", // never send real alerts from tests
        TELEGRAM_CHAT_ID: "",
        EXPIRY_SWEEP_INTERVAL: "1m",
      },
    },
    {
      command: `go run ./cmd/web -dir ../frontend -addr localhost:${WEB_PORT}`,
      cwd: "../backend",
      url: `${WEB_URL}/index.html`,
      timeout: 180_000,
      reuseExistingServer: false,
      stdout: "pipe",
    },
  ],
});
