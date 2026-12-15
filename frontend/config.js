// EasyVege frontend configuration. This is the only file to edit per environment.
//
// apiBaseUrl: where the Go backend runs.
//   Local dev:   http://localhost:8080   (go run ./cmd/api)
//   Production:  your deployed backend URL, e.g. https://easyvege-api.example.com
//   The page's origin must also be listed in the backend's ALLOWED_ORIGINS (CORS).
//   The end-to-end tests run their own backend on another port and set
//   window.EASYVEGE_API_BASE_URL before the page loads; normal visitors never do.
export const config = {
  apiBaseUrl: globalThis.EASYVEGE_API_BASE_URL ?? "http://localhost:8080",

  // ntfy server used by the Home page's "Send test notification" button.
  ntfyBaseUrl: "https://ntfy.sh",

  // How often dashboards and the customer page reload stock (milliseconds).
  refreshIntervalMs: 10_000,
};
