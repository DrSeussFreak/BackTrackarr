// Settings page: filter by app and importance, and fill Sonarr, Radarr and Whisparr
// root folders and quality profiles from the apps themselves.
(() => {
  const form = document.getElementById("settings-form");
  if (!form) return;

  // ---------- parts of the page, one at a time ----------
  const tabs = [...document.querySelectorAll("#settings-tabs [data-tab]")];
  const panes = [...document.querySelectorAll(".tabpane")];
  const paneOf = (hash) => {
    const id = (hash || "").replace("#", "");
    if (!id) return "";
    if (id === "all-settings") return "all";
    const el = document.getElementById(id);
    return el ? (el.closest(".tabpane")?.dataset.pane || "") : "";
  };
  function showTab(name, save) {
    if (!panes.some((p) => p.dataset.pane === name)) name = "apps";
    panes.forEach((p) => p.classList.toggle("on", p.dataset.pane === name));
    tabs.forEach((t) => {
      t.classList.toggle("on", t.dataset.tab === name);
      if (t.dataset.tab === name) t.setAttribute("aria-current", "page"); else t.removeAttribute("aria-current");
    });
    if (save) { try { localStorage.setItem("settings-tab", name); } catch { /* optional */ } }
  }
  if (tabs.length) {
    document.documentElement.classList.add("settings-tabbed");
    let start = paneOf(location.hash);
    if (!start) { try { start = localStorage.getItem("settings-tab") || ""; } catch { start = ""; } }
    showTab(start || "apps", false);
    tabs.forEach((t) => t.addEventListener("click", (e) => { e.preventDefault(); history.replaceState(null, "", t.getAttribute("href")); showTab(t.dataset.tab, true); window.scrollTo(0, 0); }));
    window.addEventListener("hashchange", () => { const p = paneOf(location.hash); if (p) showTab(p, false); });
  }

  // ---------- one server shown, more on request ----------
  form.querySelectorAll("tr.add-more button").forEach((b) => b.addEventListener("click", () => {
    const row = b.closest("tr");
    form.querySelectorAll('tr.spare[data-spare="' + row.dataset.add + '"]').forEach((r) => r.classList.remove("spare"));
    row.remove();
    form.querySelector('tr[data-spare="' + row.dataset.add + '"] input')?.focus();
  }));

  // ---------- filter ----------
  const buttons = [...document.querySelectorAll("[data-filter]")];
  const groups = [...form.querySelectorAll("details.panel")];
  const defaultOpen = new Map(groups.map((g) => [g, g.open]));
  const note = document.getElementById("settings-filter-note");
  const remember = (v) => { try { localStorage.setItem("settings-filter", v); } catch { /* optional */ } };
  const appPick = document.getElementById("settings-app");
  const search = document.getElementById("settings-search");
  let level = "all";
  const recalled = () => { try { return localStorage.getItem("settings-filter") || "all"; } catch { return "all"; } };

  function applyFilter(want, save) {
    level = buttons.some((b) => b.dataset.filter === want) ? want : "all";
    const app = appPick ? appPick.value : "";
    const words = (search ? search.value : "").toLowerCase().split(/\s+/).filter(Boolean);
    const filtered = level !== "all" || app || words.length > 0;
    let shown = 0;
    groups.forEach((g) => {
      let inGroup = 0;
      g.querySelectorAll("tr[data-level]").forEach((row) => {
        const text = words.length ? row.textContent.toLowerCase() + " " + row.dataset.app.toLowerCase() : "";
        const match = (level === "all" || row.dataset.level === level) && (!app || row.dataset.app === app) && words.every((w) => text.includes(w)) &&
          !(row.classList.contains("spare") && filtered);
        row.hidden = !match;
        if (match) inGroup++;
      });
      g.hidden = inGroup === 0;
      g.open = !filtered ? defaultOpen.get(g) : inGroup > 0;
      g.querySelectorAll("tr.add-more").forEach((r) => { r.hidden = filtered; });
      shown += inGroup;
    });
    buttons.forEach((b) => {
      const on = b.dataset.filter === level;
      b.classList.toggle("on", on);
      b.setAttribute("aria-pressed", on ? "true" : "false");
    });
    if (note) note.textContent = !filtered ? "" : shown + (level === "all" ? "" : " " + level) + " setting" + (shown === 1 ? "" : "s") + (app ? " for " + app : "");
    if (save) remember(level);
  }
  buttons.forEach((b) => b.addEventListener("click", () => applyFilter(b.dataset.filter, true)));
  applyFilter(recalled(), false);
  appPick?.addEventListener("change", () => applyFilter(level, false));
  search?.addEventListener("input", () => applyFilter(level, false));
  document.querySelectorAll(".show-app").forEach((b) => b.addEventListener("click", () => {
    appPick.value = b.dataset.app;
    if (search) search.value = "";
    showTab("all", false);
    applyFilter("all", false); // all of this app's settings, whatever was picked before
    document.getElementById("all-settings")?.scrollIntoView({ block: "start" });
  }));

  // ---------- auto-save ----------
  const MANUAL = new Set(["ADMIN_USER", "BASE_URL", "TRUST_PROXY", "WEBHOOK_TOKEN", "PLEX_ALLOW_WRITES"]);
  const bar = document.getElementById("settings-save-status");
  const queue = new Map(); // key -> {kind, value}
  const manualDirty = new Set();
  const failed = new Map();
  let saving = null;
  let saveTimer = 0;

  const MODEL_FOR = { ANTHROPIC_API_KEY: "CLAUDE_MODEL", GEMINI_API_KEY: "GEMINI_MODEL", OPENAI_API_KEY: "OPENAI_MODEL" };

  const rowFor = (key) => form.querySelector('tr[data-key="' + key + '"]');
  const labelFor = (key) => rowFor(key)?.querySelector("label b")?.textContent || key;

  function setBar(text, state) {
    if (!bar) return;
    bar.textContent = text;
    bar.dataset.state = state || "";
  }

  function refreshBar() {
    if (saving || queue.size) return setBar("Saving…", "saving");
    if (failed.size) return setBar(failed.size === 1 ? "1 field couldn't be saved. See the message beside it." : failed.size + " fields couldn't be saved. See the messages beside them.", "bad");
    if (manualDirty.size) return setBar("Click Save and apply to change: " + [...manualDirty].map(labelFor).join(", "), "warn");
    setBar("All changes saved.", "ok");
  }

  function fieldNote(key, text) {
    const row = rowFor(key);
    if (!row) return;
    let n = row.querySelector(".save-note");
    if (!text) { n?.remove(); return; }
    if (!n) {
      n = document.createElement("div");
      n.className = "save-note bad small";
      n.setAttribute("role", "alert");
      row.querySelector("td:nth-child(2)").append(n);
    }
    n.textContent = text;
  }

  function applySaved(key, f) {
    const row = rowFor(key);
    const el = form.elements.namedItem(key);
    if (!row || !el) return;
    if (row.dataset.type === "secret") {
      el.value = "";
      el.placeholder = f.is_set ? "•••••• set" : "not set";
    } else if (!queue.has(key)) {
      el.value = f.value;
    }
    const was = form.elements.namedItem("was_" + key);
    if (was) was.value = f.value;
    ["clear_", "reset_"].forEach((p) => {
      const box = form.elements.namedItem(p + key);
      if (box) box.checked = false;
    });
    const label = row.querySelector("td:last-child > span");
    if (label) {
      label.className = f.source === "saved" ? "ok" : f.source === "env" ? "warn" : "muted";
      label.textContent = f.source === "env" ? "from env" : f.source;
    }
  }

  async function sendQueued() {
    const batch = new Map(queue);
    queue.clear();
    const body = new URLSearchParams();
    batch.forEach((v, key) => {
      if (v.kind === "reset") body.set("reset_" + key, "1");
      else if (v.kind === "clear") body.set("clear_" + key, "1");
      else body.set(key, v.value);
    });
    let lastError = "Couldn't save.";
    for (let attempt = 0; attempt < 6; attempt++) {
      try {
        const res = await fetch("/settings/autosave", { method: "POST", credentials: "same-origin", body });
        if (res.redirected || res.status === 401) {
          lastError = "Sign in again to save.";
          break;
        }
        if (!res.ok) throw new Error();
        const data = await res.json();
        batch.forEach((_, key) => { failed.delete(key); fieldNote(key, ""); });
        Object.entries(data.saved || {}).forEach(([key, f]) => applySaved(key, f));
        Object.keys(data.saved || {}).forEach((key) => { if (MODEL_FOR[key]) loadModels(MODEL_FOR[key]); });
        Object.entries(data.errors || {}).forEach(([key, msg]) => { failed.set(key, msg); fieldNote(key, msg); });
        return;
      } catch {
        // The app may be reloading to apply an earlier change.
        await new Promise((r) => setTimeout(r, 1000 + attempt * 700));
      }
    }
    batch.forEach((_, key) => {
      failed.set(key, lastError);
      fieldNote(key, lastError + " Click Save and apply to try again.");
    });
  }

  function flushSaves() {
    clearTimeout(saveTimer);
    if (!saving && !queue.size) return Promise.resolve();
    if (!saving) {
      saving = (async () => {
        while (queue.size) await sendQueued();
      })().finally(() => {
        saving = null;
        refreshBar();
      });
    }
    refreshBar();
    return saving;
  }

  function queueSave(key, change) {
    if (MANUAL.has(key)) {
      manualDirty.add(key);
      refreshBar();
      return;
    }
    queue.set(key, change);
    refreshBar();
    clearTimeout(saveTimer);
    saveTimer = setTimeout(flushSaves, 350);
  }

  form.addEventListener("change", (e) => {
    const el = e.target;
    if (!el.name) return;
    const m = el.name.match(/^(reset|clear)_(.+)$/);
    if (m) {
      if (el.checked) queueSave(m[2], { kind: m[1] });
      return;
    }
    const row = rowFor(el.name);
    if (!row) return;
    if (el.validity?.badInput) {
      failed.set(el.name, "Enter a number.");
      fieldNote(el.name, "Enter a number. This field wasn't saved.");
      refreshBar();
      return;
    }
    const value = el.value.trim();
    if (row.dataset.type === "secret" && !value) return;
    queueSave(el.name, { kind: "value", value });
  });

  function leaving(e) {
    if (saving || queue.size || manualDirty.size) {
      e.preventDefault();
      e.returnValue = "";
    }
  }
  window.addEventListener("beforeunload", leaving);
  form.addEventListener("submit", () => window.removeEventListener("beforeunload", leaving));

  // ---------- AI model dropdowns ----------
  // After a key is saved the app reloads and fetches that key's model list, so
  // the dropdown is filled in as soon as it arrives.
  const loading = new Map(); // model setting -> the newest load's number

  async function loadModels(key) {
    const mine = (loading.get(key) || 0) + 1;
    loading.set(key, mine);
    for (let attempt = 0; attempt < 30; attempt++) {
      await new Promise((r) => setTimeout(r, attempt ? 2000 : 500));
      if (loading.get(key) !== mine) return;
      try {
        const res = await fetch("/settings/ai-models", { credentials: "same-origin" });
        if (!res.ok || res.redirected) continue;
        const m = (await res.json())[key];
        const el = form.elements.namedItem(key);
        if (!m || !el) return;
        if (!m.has_key || !m.ready) continue;
        if (queue.has(key)) return;
        el.replaceChildren(...m.options.map((o) => new Option(o.label, o.value, false, o.value === m.selected)));
        el.disabled = false;
        el.dataset.ready = "true";
        const was = form.elements.namedItem("was_" + key);
        if (was) was.value = m.selected;
        return;
      } catch { /* the app may be reloading */ }
    }
  }
  form.querySelectorAll('select[data-model][data-ready="false"]').forEach((el) => loadModels(el.name));

  // ---------- connection tests ----------
  let probes = [];
  try { probes = JSON.parse(form.dataset.probes || "[]"); } catch { /* no test buttons */ }
  probes.forEach((p) => {
    const firstEl = p.keys.map((k) => form.elements.namedItem(k)).find(Boolean);
    if (!firstEl) return;
    const cell = firstEl.closest("td");
    const button = document.createElement("button");
    button.type = "button";
    button.className = "ghost conn-inline";
    button.textContent = "Test " + p.name;
    const out = document.createElement("div");
    out.className = "conn-result small";
    out.setAttribute("role", "status");
    cell.append(button, out);
    button.addEventListener("click", async () => {
      button.disabled = true;
      out.dataset.status = "testing";
      out.textContent = "Saving and testing…";
      document.activeElement?.blur?.();
      await new Promise((r) => setTimeout(r, 30));
      await flushSaves();
      const notSaved = p.keys.filter((k) => failed.has(k) || manualDirty.has(k));
      const body = new URLSearchParams({ id: p.id });
      p.keys.forEach((k) => {
        const el = form.elements.namedItem(k);
        if (el && el.value.trim()) body.set(k, el.value.trim());
      });
      out.textContent = "Testing…";
      try {
        const res = await fetch("/connections/test", { method: "POST", credentials: "same-origin", body });
        if (!res.ok || res.redirected) throw new Error();
        const r = await res.json();
        out.dataset.status = r.status;
        const head = document.createElement("b");
        head.textContent = r.headline;
        out.replaceChildren(head);
        (r.details || []).forEach((d) => {
          const line = document.createElement("div");
          line.className = "muted";
          line.textContent = d;
          out.append(line);
        });
        if (r.fix) {
          const fix = document.createElement("div");
          fix.textContent = "How to fix: " + r.fix;
          out.append(fix);
        }
        if (notSaved.length) {
          const warn = document.createElement("div");
          warn.className = "bad";
          warn.textContent = "Not saved yet: " + notSaved.map(labelFor).join(", ") + ". This test used what's typed.";
          out.append(warn);
        }
      } catch {
        out.dataset.status = "fail";
        out.textContent = "Couldn't run the test. Reload this page and sign in if asked.";
      }
      button.disabled = false;
    });
  });

  // ---------- root folders and quality profiles ----------
  const field = (name) => form.elements.namedItem(name);

  function toSelect(el, values, blank) {
    const current = el.value.trim();
    const select = document.createElement("select");
    select.id = el.id;
    select.name = el.name;
    const add = (value, label) => {
      const o = document.createElement("option");
      o.value = value;
      o.textContent = label;
      select.append(o);
    };
    add("", blank);
    values.forEach((v) => add(v, v));
    if (current && !values.includes(current)) add(current, current + " (saved, not found in the app)");
    select.value = current;
    el.replaceWith(select);
    return select;
  }

  function status(row, text, bad) {
    let s = row.querySelector(".arr-status");
    if (!s) {
      s = document.createElement("div");
      s.className = "arr-status small";
      s.setAttribute("role", "status");
      row.querySelector("td:nth-child(2)").append(s);
    }
    s.textContent = text;
    s.classList.toggle("bad", !!bad);
    s.classList.toggle("muted", !bad);
  }

  form.querySelectorAll('input[name$="_ROOT_FOLDER"]:not([name^="was_"]):not([name^="reset_"])').forEach((rootInput) => {
    const prefix = rootInput.name.replace(/_ROOT_FOLDER$/, "");
    const urlEl = field(prefix + "_URL");
    const keyEl = field(prefix + "_API_KEY");
    if (!urlEl || !keyEl) return;
    let seq = 0;
    let timer = 0;

    async function load() {
      await flushSaves();
      const url = urlEl.value.trim();
      const key = keyEl.value.trim();
      const row = field(prefix + "_ROOT_FOLDER").closest("tr");
      const clear = form.elements.namedItem("clear_" + prefix + "_API_KEY");
      const hasKey = key || (keyEl.placeholder.startsWith("•") && !(clear && clear.checked));
      if (!url || !hasKey) return;
      const mine = ++seq;
      status(row, "Reading from the app…");
      try {
        const res = await fetch("/settings/arr-options", { method: "POST", credentials: "same-origin",
          body: new URLSearchParams({ prefix, url, key }) });
        const data = await res.json();
        if (mine !== seq) return;
        if (data.error) {
          status(row, data.error, true);
          return;
        }
        const roots = data.roots || [];
        const profiles = data.profiles || [];
        const newRoot = toSelect(field(prefix + "_ROOT_FOLDER"), roots, "First root folder (default)");
        toSelect(field(prefix + "_QUALITY_PROFILE"), profiles, "First profile (default)");
        status(newRoot.closest("tr"), "Found " + roots.length + " root folder" + (roots.length === 1 ? "" : "s") +
          " and " + profiles.length + " quality profile" + (profiles.length === 1 ? "" : "s") + ".");
      } catch {
        if (mine === seq) status(row, "Couldn't reach BackTrackarr. Try again.", true);
      }
    }
    const later = () => { clearTimeout(timer); timer = setTimeout(load, 500); };
    urlEl.addEventListener("change", later);
    keyEl.addEventListener("change", later);
    load();
  });
})();
