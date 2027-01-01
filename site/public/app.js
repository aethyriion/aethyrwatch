"use strict";

// --- Copy buttons: "Copied" for two seconds ---
const says = document.getElementById("says");
for (const button of document.querySelectorAll("[data-copy]")) {
  const label = button.textContent;
  let timer;
  button.addEventListener("click", async () => {
    const source = document.getElementById(button.dataset.copy);
    button.style.minWidth = getComputedStyle(button).width; // the button must not shrink under the finger
    clearTimeout(timer);
    says.textContent = "";
    try {
      await navigator.clipboard.writeText(source.textContent.trim());
      button.textContent = "Copied";
      says.textContent = "Copied the server address.";
    } catch {
      getSelection().selectAllChildren(source); // so that Ctrl+C, or a long press, does it
      button.textContent = "Selected";
      says.textContent = "Your browser did not allow copying. The address is selected.";
    }
    timer = setTimeout(() => {
      button.textContent = label;
      says.textContent = "";
    }, 2000);
  });
}

// --- The phone menu closes after a choice, on Escape and on a click elsewhere ---
const menu = document.querySelector(".menu");
menu.addEventListener("click", (event) => {
  if (event.target.closest("a")) menu.open = false;
});
document.addEventListener("click", (event) => {
  if (!menu.contains(event.target)) menu.open = false;
});
menu.addEventListener("keydown", (event) => {
  if (event.key === "Escape" && menu.open) {
    menu.open = false;
    menu.querySelector("summary").focus();
  }
});

// --- Live status. Whatever cannot be read is a dash: never an old or a made-up number ---
const NONE = "–";
const box = document.getElementById("status");
const field = (name) => box.querySelector(`[data-status="${name}"]`);
const set = (name, value) => { field(name).textContent = value; };
const sourceLink = document.getElementById("source-link");
const source = { label: sourceLink.textContent, href: sourceLink.href };

const count = (value) => (Number.isSafeInteger(value) && value >= 0 ? String(value) : NONE);
const version = (value) => (typeof value === "string" && /^[\w.+-]{1,40}$/.test(value) ? value : null);

function day(value) {
  const date = new Date(typeof value === "string" ? value : NaN);
  if (Number.isNaN(date.getTime())) return NONE;
  const old = date.getUTCFullYear() !== new Date().getUTCFullYear();
  return date.toLocaleDateString("en-GB", { day: "numeric", month: "short", year: old ? "numeric" : undefined, timeZone: "UTC" });
}

function show(state, badge, data = {}) {
  box.dataset.state = state;
  set("badge", badge);
  if (typeof data.name === "string" && data.name.trim() && data.name.length <= 24) set("name", data.name.trim());
  const known = version(data.version);
  set("players", state === "live" ? count(data.players) : NONE);
  set("matches", state === "live" ? count(data.matches) : NONE);
  set("version", known ? (/^[0-9a-f]{40}$/.test(known) ? known.slice(0, 7) : known) : NONE);
  set("updated", day(data.updated));

  const link = sourceLink.dataset.versionHref;
  sourceLink.textContent = known && link ? `Source of ${field("version").textContent}` : source.label;
  sourceLink.href = known && link ? link.replaceAll("{version}", encodeURIComponent(known)) : source.href;
}

async function refresh() {
  const url = document.querySelector('meta[name="status-url"]').content;
  try {
    const answer = await fetch(url, { credentials: "omit", cache: "no-store", signal: AbortSignal.timeout(8000) });
    if (!answer.ok) throw new Error(`status ${answer.status}`);
    const all = await answer.json();
    const data = Array.isArray(all?.servers) ? all.servers[0] : all; // the panel's list, or its answer for one server
    if (typeof data?.live !== "boolean") throw new Error("not a status");
    if (data.live) show("live", "Live", data);
    else show("offline", "Offline", data);
  } catch {
    show("unknown", "Status unknown");
  }
}

let last = 0;
function tick() {
  if (document.hidden || Date.now() - last < 60000) return;
  last = Date.now();
  refresh();
}
set("badge", "Checking");
tick();
setInterval(tick, 5000);
document.addEventListener("visibilitychange", tick);
