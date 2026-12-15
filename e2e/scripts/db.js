// Database settings shared by the Playwright config, the reset script and the tests.
//
// The e2e suite always uses its own database, easyvege_e2e, on the same server
// as DB_URL (from the environment in CI, or the repository's .env locally),
// so your development data is never touched.
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

export const E2E_DB_NAME = "easyvege_e2e";

const here = path.dirname(fileURLToPath(import.meta.url));
export const repoRoot = path.resolve(here, "..", "..");

/** Reads KEY=value lines from the repository's .env (no variable expansion needed). */
function readDotEnv() {
  const file = path.join(repoRoot, ".env");
  if (!fs.existsSync(file)) return {};
  const vars = {};
  for (const line of fs.readFileSync(file, "utf8").split(/\r?\n/)) {
    const m = line.match(/^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*?)\s*$/);
    if (m && !line.trimStart().startsWith("#")) vars[m[1]] = m[2].replace(/^(['"])(.*)\1$/, "$2");
  }
  return vars;
}

/** Server connection URL (any database on it) from E2E_ADMIN_DB_URL, DB_URL or .env. */
function serverUrl() {
  const base = process.env.E2E_ADMIN_DB_URL || process.env.DB_URL || readDotEnv().DB_URL;
  if (!base) {
    throw new Error("Set DB_URL (or E2E_ADMIN_DB_URL), or create .env from .env.example, so the e2e tests can reach PostgreSQL.");
  }
  return new URL(base);
}

/**
 * Connection URL for the server's built-in "postgres" maintenance database,
 * used to DROP/CREATE easyvege_e2e (you cannot drop the database you are
 * connected to, and easyvege_e2e may not exist yet).
 */
export function adminDbUrl() {
  if (process.env.E2E_ADMIN_DB_URL) return process.env.E2E_ADMIN_DB_URL;
  const url = serverUrl();
  url.pathname = "/postgres";
  return url.toString();
}

/** Connection URL for the e2e database itself. */
export function e2eDbUrl() {
  const url = serverUrl();
  url.pathname = "/" + E2E_DB_NAME;
  return url.toString();
}
