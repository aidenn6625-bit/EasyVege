// Recreates the e2e database from scratch: DROP + CREATE easyvege_e2e, then
// apply backend/migrations/*.up.sql in order. No seed data: every test creates
// the vegetables and batches it needs.
//
// Playwright runs this right before starting the Go API (see playwright.config.js),
// so each `npx playwright test` begins with an empty, freshly migrated schema.
import fs from "node:fs";
import path from "node:path";
import pg from "pg";
import { E2E_DB_NAME, adminDbUrl, e2eDbUrl, repoRoot } from "./db.js";

const admin = new pg.Client({ connectionString: adminDbUrl() });
await admin.connect();
await admin.query(`DROP DATABASE IF EXISTS ${E2E_DB_NAME} WITH (FORCE)`);
await admin.query(`CREATE DATABASE ${E2E_DB_NAME}`);
await admin.end();

const dir = path.join(repoRoot, "backend", "migrations");
const files = fs.readdirSync(dir).filter((f) => f.endsWith(".up.sql")).sort();
const db = new pg.Client({ connectionString: e2eDbUrl() });
await db.connect();
for (const f of files) {
  // A multi-statement script (with its own BEGIN/COMMIT) runs as one simple query.
  await db.query(fs.readFileSync(path.join(dir, f), "utf8"));
  console.log(`e2e: applied ${f} to ${E2E_DB_NAME}`);
}
await db.end();
