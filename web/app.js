"use strict";
const $ = (s) => document.querySelector(s);
// Email text only ever goes in as text, never as HTML.
function h(tag, props = {}, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v == null || v === false) continue;
    if (k === "class") e.className = v;
    else if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else e.setAttribute(k, v === true ? "" : v);
  }
  e.append(...kids.flat().filter((x) => x != null && x !== false));
  return e;
}

const GROUPS = [
  ["action", "Needs action"], ["reply", "Needs a reply"], ["fyi", "For information"],
  ["newsletter", "Newsletters"], ["spam", "Blocked"], ["unsorted", "Not sorted yet"],
];
const LABEL = Object.fromEntries(GROUPS);
let S = null, view = "today", open = null, known = null, timer = 0;

async function api(path, body) {
  const opt = body === undefined ? {} : body instanceof FormData ? { method: "POST", body }
    : { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) };
  let r;
  try { r = await fetch("/api/" + path, opt); } catch { throw new Error("Inbox Copilot isn't running. Start it again in the terminal."); }
  const j = await r.json();
  if (!r.ok) throw new Error(j.error || "Something went wrong.");
  return j;
}
function toast(msg, stay) {
  $("#toast").textContent = msg;
  clearTimeout(timer);
  if (!stay) timer = setTimeout(() => { $("#toast").textContent = ""; }, 7000);
}
const act = (fn) => async (ev) => { try { await fn(ev); } catch (e) { toast(e.message); } };

const groupOf = (e) => (e.result ? e.result.category : "unsorted");
const sender = (e) => e.from_name || e.from;
const day = (s) => new Date(s + "T12:00:00");
const fmtDay = (d) => d.toLocaleDateString("en-GB", { weekday: "short", day: "numeric", month: "short" });
// Show the time as it was where the email was sent.
const sentAt = (e) => fmtDay(day(e.date.slice(0, 10))) + ", " + e.date.slice(11, 16);
const plural = (n, one, many = one + "s") => `${n} ${n === 1 ? one : many}`;

function row(e, { title, when, tag } = {}) {
  const fresh = known && e.result && !known.has(e.id);
  const r = e.result;
  return h("li", {}, h("button", {
    type: "button", class: "row" + (fresh ? " fresh" : ""), "data-id": e.id,
    "aria-current": open === e.id ? "true" : null, onclick: () => show(e.id),
  },
  h("strong", {}, title || e.subject),
  h("span", { class: "when" }, when ?? sentAt(e)),
  h("span", {}, sender(e) + (title && title !== e.subject ? " · " + e.subject : "")),
  tag || (r && r.scam === "suspicious" ? h("span", { class: "tag" }, "Be careful") : h("span", {})),
  view !== "today" && (e.error || (r && r.reason)) ? h("span", { class: "why" }, e.error || r.reason) : null));
}
function section(title, rows, cls = "") {
  return rows.length ? h("section", { class: "group " + cls }, h("h2", {}, title), h("ul", { class: "rows" }, rows)) : null;
}

function drawToday(by) {
  const items = by.action.map((e) => ({ e, a: e.result.action, due: e.result.action && e.result.action.due }));
  items.sort((x, y) => (x.due || "9999").localeCompare(y.due || "9999"));
  const week = day(S.today); week.setDate(week.getDate() + 7);
  // A big import brings months of mail: Today keeps to the last two weeks.
  const old = day(S.today); old.setDate(old.getDate() - 14);
  const stale = { action: 0, reply: 0 };
  const parts = { late: [], today: [], week: [], later: [], none: [] };
  for (const { e, a, due } of items) {
    if (day(due || e.date.slice(0, 10)) < old) { stale.action++; continue; }
    const key = !due ? "none" : due < S.today ? "late" : due === S.today ? "today" : day(due) <= week ? "week" : "later";
    parts[key].push(row(e, { title: a ? a.task : e.subject, when: due ? fmtDay(day(due)) : "No date" }));
  }
  const replies = by.reply.filter((e) => day(e.date.slice(0, 10)) >= old || !++stale.reply);
  const rest = [["fyi", (n) => `${n} for information`], ["newsletter", (n) => plural(n, "newsletter")],
    ["spam", (n) => `${n} blocked`], ["unsorted", (n) => `${n} not sorted yet`]]
    .filter(([k]) => by[k].length)
    .map(([k, f]) => h("button", { type: "button", onclick: () => go(k) }, f(by[k].length)));
  for (const [k, name] of [["reply", "older reply"], ["action", "older action"]]) {
    if (stale[k]) rest.unshift(h("button", { type: "button", onclick: () => go(k) }, plural(stale[k], name, k === "reply" ? "older replies" : undefined)));
  }
  return [
    section("Overdue", parts.late, "late"), section("Due today", parts.today), section("Next 7 days", parts.week),
    section("Later", parts.later), section("No due date", parts.none),
    section("Waiting for your reply", replies.map((e) => row(e))),
    rest.length ? h("section", { class: "group" }, h("h2", {}, "Everything else"), h("div", { class: "rest" }, rest)) : null,
  ].filter(Boolean);
}

function draw() {
  const by = Object.fromEntries(GROUPS.map(([k]) => [k, []]));
  for (const e of S.emails) by[groupOf(e)].push(e);

  $("#nav").replaceChildren(...[["today", "Today"], ...GROUPS].map(([k, name]) => h("button", {
    type: "button", "aria-current": view === k ? "page" : null, onclick: () => go(k),
  }, name, k === "today" ? null : h("b", {}, String(by[k].length)))));

  $("#title").textContent = view === "today" ? "Today" : LABEL[view];
  $("#sub").textContent = view === "today" ? day(S.today).toLocaleDateString("en-GB", { weekday: "long", day: "numeric", month: "long", year: "numeric" })
    : plural(by[view].length, "email");

  const left = by.unsorted.length, btn = $("#sort");
  btn.textContent = S.running ? "Stop" : left ? `Sort ${plural(left, "email")}` : "All sorted";
  btn.disabled = !S.running && (!left || !S.model);
  drawReset();
  $("#progress").hidden = !S.running;
  if (S.running) {
    $("#fill").style.width = (100 * S.sorted / S.total) + "%";
    const cur = S.emails.find((e) => e.id === S.current);
    $("#now").textContent = `${S.model} · ${S.sorted} of ${S.total} sorted` + (cur ? ` · reading “${cur.subject}”` : "");
  }
  $("#problem").hidden = !S.problem;
  $("#problem").textContent = S.problem;

  const focus = document.activeElement && document.activeElement.dataset.id;
  let body = view === "today" ? drawToday(by) : [by[view].length ? h("ul", { class: "rows" }, by[view].map((e) => row(e, {
    tag: e.result && e.result.scam === "phishing" ? h("span", { class: "tag bad" }, "Phishing") : null }))) : null].filter(Boolean);
  if (!body.length) {
    body = [h("p", { class: "empty" }, !S.emails.length ? "No email yet. Import .eml or .mbox files to start."
      : view === "today" ? "Nothing needs you right now." : "Nothing here.")];
  } else if (view === "today" && left === S.emails.length) {
    body = [h("p", { class: "empty" }, S.model ? `${plural(left, "email")} waiting. Press Sort to see what needs you.` : "Choose a model to start sorting.")];
  }
  $("#list").replaceChildren(...body);
  if (focus) { const b = $(`.row[data-id="${focus}"]`); if (b) b.focus({ preventScroll: true }); }
  $("#demo").hidden = !S.demo;
  $("#demo-restore").disabled = !S.saved_run;
  known = new Set(S.emails.filter((e) => e.result).map((e) => e.id));
  drawReader();
}

function verdict(e) {
  const r = e.result;
  if (!r) return h("div", { class: "verdict" }, h("h3", {}, e.error || (S.current === e.id ? "Reading this email…" : "Not sorted yet")));
  const a = r.action;
  const head = r.scam === "phishing" ? "Blocked: this looks like phishing" : r.scam === "suspicious" ? "Be careful with this one" : a ? a.task : LABEL[r.category];
  return h("div", { class: "verdict" + (r.scam === "phishing" ? " bad" : r.scam === "suspicious" ? " warn" : "") },
    h("h3", {}, head),
    a ? h("p", {}, (r.scam === "suspicious" ? "It asks: " + a.task + ". " : "") + (a.due ? "Due " + fmtDay(day(a.due)) : "No due date") + (a.from ? " · asked by " + a.from : "")) : null,
    r.reason ? h("p", {}, r.reason) : null,
    h("small", {}, `${LABEL[r.category]} · ${r.model} · ${r.seconds.toFixed(1)} s`));
}
let readerKey = "";
function drawReader() {
  const box = $("#reader"), e = S.emails.find((x) => x.id === open);
  const key = e ? JSON.stringify([e.id, e.result, e.error, S.current === e.id, S.running]) : "";
  if (key === readerKey && box.childElementCount) return;
  readerKey = key;
  box.classList.toggle("open", !!e);
  if (!e) { box.replaceChildren(h("p", { class: "hint" }, "Choose an email to read it here.")); return; }
  box.replaceChildren(...[
    h("button", { class: "back", type: "button", onclick: close }, "← Back"),
    h("h2", {}, e.subject || "(no subject)"),
    h("p", { class: "meta" }, (e.from_name ? e.from_name + " · " : "") + e.from, h("br"), sentAt(e),
      e.attachments ? [h("br"), "Attached: " + e.attachments.join(", ")] : null),
    verdict(e),
    e.link_sites ? h("p", { class: "sites" }, "Links in this email mention: ", h("strong", {}, e.link_sites.join(", ")), ". Links are shown as plain text.") : null,
    h("div", { class: "text" }, e.text),
    e.truncated ? h("p", { class: "hint" }, "This email is long. Only its first part is shown and was read by the model.") : null,
    h("button", { class: "again", type: "button", disabled: S.running || !S.model, onclick: act(() => api("sort", { id: e.id })) }, e.result ? "Read again" : "Read this email")].filter(Boolean));
}
function show(id) { open = id; draw(); const r = $("#reader"); r.scrollTop = 0; if (getComputedStyle($(".back")).display !== "none") r.focus(); }
function close() { const id = open; open = null; draw(); const b = $(`.row[data-id="${id}"]`); if (b) b.focus(); }
function go(v) { view = v; draw(); $("main").scrollTop = 0; }

async function refresh() { S = await api("state"); draw(); }
async function loadModels() {
  const sel = $("#model"), note = $("#model-note");
  let list = [];
  note.textContent = "";
  try {
    list = await api("models");
    if (!list || !list.length) note.textContent = "No models yet. Run: ollama pull granite4.2:3b";
  } catch (e) { note.textContent = e.message; }
  const names = (list || []).map((m) => m.name);
  const size = Object.fromEntries((list || []).map((m) => [m.name, ` (${(m.size / 1e9).toFixed(1)} GB)`]));
  if (S.model && !names.includes(S.model)) names.unshift(S.model);
  sel.replaceChildren(...(S.model ? [] : [h("option", { value: "" }, "Choose a model")]),
    ...names.map((n) => h("option", { value: n }, n + (size[n] || ""))));
  sel.value = S.model;
}

$("#sort").addEventListener("click", act(() => api(S.running ? "stop" : "sort", {})));
$("#model").addEventListener("change", act(async (ev) => { await api("model", { model: ev.target.value }); await refresh(); await loadModels(); }));
$("#model").addEventListener("focus", () => { if ($("#model-note").textContent) loadModels(); });
$("#files").addEventListener("change", act(async (ev) => {
  const f = new FormData(), box = $("#files");
  for (const x of ev.target.files) f.append("files", x, x.name);
  ev.target.value = "";
  box.disabled = true;
  toast("Reading the file…", true);
  let r;
  try { r = await api(`import?newest=${$("#newest").value}&spam=${$("#spam").checked ? 1 : 0}`, f); } finally { box.disabled = false; }
  toast([`${plural(r.added, "email")} added.`, r.known && `${r.known} already here.`,
    r.older && `${r.older} older left out.`, r.skipped && `${r.skipped} sent, spam or trash left out.`,
    r.broken && `${r.broken} couldn't be read.`, r.problems.length && `Skipped: ${r.problems.join("; ")}.`].filter(Boolean).join(" "));
}));
$("#demo-save").addEventListener("click", act(async () => { await api("demo/save", {}); toast("Run saved."); }));
$("#demo-restore").addEventListener("click", act(async () => { known = null; await api("demo/reset", { live: 6 }); toast("Saved run restored. 6 emails are left to sort live."); }));
// Reset asks once more, because sorting a big inbox again takes a while.
let sure = 0;
function unsure() { clearTimeout(sure); sure = 0; drawReset(); }
function drawReset() {
  const n = S.emails.filter((e) => e.result || e.error).length, b = $("#reset");
  b.hidden = S.running || !n;
  b.textContent = sure ? `Clear ${plural(n, "result")}?` : "Reset";
  b.classList.toggle("sure", !!sure);
}
$("#reset").addEventListener("click", act(async () => {
  if (!sure) { sure = setTimeout(unsure, 5000); drawReset(); return; }
  unsure();
  known = null;
  await api("reset", {});
  await refresh();
  $("#sort").focus();
  toast("Results cleared. Your emails are still here.");
}));
document.addEventListener("keydown", (ev) => { if (ev.key === "Escape" && open) close(); });

refresh().then(() => {
  loadModels();
  const live = new EventSource("/api/events");
  live.onmessage = act(refresh);
  let lost = false;
  live.onerror = () => { if (!lost) toast("Lost touch with Inbox Copilot. Is it still running?"); lost = true; };
  live.onopen = () => { lost = false; };
}).catch((e) => toast(e.message));
