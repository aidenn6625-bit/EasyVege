// EasyVege frontend configuration.
//
// Where is the Go API?
//   - Opened from this computer (localhost / 127.0.0.1): http://localhost:8080
//   - Opened from anywhere else (e.g. your Vercel site):  PRODUCTION_API_URL below
//
// After deploying the backend to Render, put its URL here (no trailing slash),
// commit, and Vercel redeploys the frontend. The Vercel URL must also be listed
// in the backend's ALLOWED_ORIGINS on Render, or the browser blocks the calls (CORS).
const PRODUCTION_API_URL = "https://easyvege-api.onrender.com";

const LOCAL_API_URL = "http://localhost:8080";
const isLocal = ["localhost", "127.0.0.1", "[::1]"].includes(location.hostname);

export const config = {
  // The end-to-end tests run their own API on another port and set
  // window.EASYVEGE_API_BASE_URL before the page loads; normal visitors never do.
  apiBaseUrl: globalThis.EASYVEGE_API_BASE_URL ?? (isLocal ? LOCAL_API_URL : PRODUCTION_API_URL),

  // ntfy server used by the Home page's "Send test notification" button.
  ntfyBaseUrl: "https://ntfy.sh",

  // How often dashboards and the customer page reload stock (milliseconds).
  refreshIntervalMs: 10_000,
};
