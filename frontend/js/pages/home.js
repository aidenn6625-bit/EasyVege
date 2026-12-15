// Home page: role selector plus the admin notification settings (localStorage).
import { config } from "../../config.js";
import { $, html, render, renderNav, toast } from "../ui.js";

renderNav("home");

const STORAGE = { phone: "easyvege.adminPhone", topic: "easyvege.ntfyTopic" };
const TOPIC_RE = /^[A-Za-z0-9_-]{1,64}$/;

const form = $("#notify-form");
const phoneInput = $("#admin-phone");
const topicInput = $("#ntfy-topic");
const msg = $("#notify-msg");

phoneInput.value = localStorage.getItem(STORAGE.phone) ?? "";
topicInput.value = localStorage.getItem(STORAGE.topic) ?? "";
showSubscribeLink();

topicInput.addEventListener("input", showSubscribeLink);

// A random suffix makes the public topic name hard to guess.
$("#gen-topic").addEventListener("click", () => {
  topicInput.value = "easyvege-orders-" + crypto.randomUUID().replaceAll("-", "").slice(0, 16);
  showSubscribeLink();
});

form.addEventListener("submit", (e) => {
  e.preventDefault();
  const topic = topicInput.value.trim();
  if (topic && !TOPIC_RE.test(topic)) {
    showMessage("error", "The topic may only contain letters, numbers, - and _ (max 64).");
    return;
  }
  localStorage.setItem(STORAGE.phone, phoneInput.value.trim());
  if (topic) localStorage.setItem(STORAGE.topic, topic);
  else localStorage.removeItem(STORAGE.topic);
  showMessage("success", "Saved in this browser.");
  toast("Notification settings saved", "success");
});

// Posts a sample message straight from the browser to ntfy, so the admin can
// check the phone is subscribed before any real order comes in.
$("#test-notify").addEventListener("click", async (e) => {
  const topic = topicInput.value.trim();
  if (!TOPIC_RE.test(topic)) {
    showMessage("error", "Enter or generate a topic first.");
    return;
  }
  const button = e.currentTarget;
  button.disabled = true;
  try {
    const phone = phoneInput.value.trim();
    const res = await fetch(`${config.ntfyBaseUrl.replace(/\/+$/, "")}/${topic}`, {
      method: "POST",
      headers: { Title: "EasyVege test notification", Tags: "seedling" },
      body: `Test from the EasyVege admin portal${phone ? ` for ${phone}` : ""}. ` +
            `Real order alerts look like: "New order: Green Leaf Cafe - Tomato: 5 kg".`,
    });
    if (!res.ok) throw new Error(`ntfy answered HTTP ${res.status}`);
    showMessage("success", `Sent to topic "${topic}". It should appear on every device subscribed to it.`);
  } catch (err) {
    showMessage("error", `Could not send the test notification: ${err.message}`);
  } finally {
    button.disabled = false;
  }
});

function showSubscribeLink() {
  const topic = topicInput.value.trim();
  const el = $("#subscribe-link");
  if (TOPIC_RE.test(topic)) {
    const url = `${config.ntfyBaseUrl.replace(/\/+$/, "")}/${topic}`;
    render(el, html`(or open <a class="font-mono text-xs underline" href="${url}" target="_blank" rel="noopener">${url}</a>)`);
  } else {
    render(el, "");
  }
}

function showMessage(kind, text) {
  const cls = kind === "error"
    ? "border-red-200 bg-red-50 text-red-800"
    : "border-emerald-200 bg-emerald-50 text-emerald-800";
  render(msg, html`<p class="rounded-lg border px-3 py-2 text-sm ${cls}">${text}</p>`);
}
