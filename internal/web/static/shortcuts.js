// Search suggestions in the header, keyboard shortcuts with a "?" help
// overlay, and star ratings that save without leaving the page.
(function () {
  "use strict";

  // ---------- header search with suggestions ----------
  const input = document.getElementById("navsearch");
  const list = document.getElementById("navsearch-list");
  if (input && list) {
    let timer = 0, seq = 0, items = [], active = -1;
    const close = () => { list.hidden = true; input.setAttribute("aria-expanded", "false"); active = -1; };
    const mark = () => {
      [...list.children].forEach((li, i) => li.setAttribute("aria-selected", i === active ? "true" : "false"));
    };
    const show = (rows, q) => {
      items = rows;
      list.textContent = "";
      rows.forEach((r, i) => {
        const li = document.createElement("li");
        li.setAttribute("role", "option");
        li.id = "navsearch-opt-" + i;
        const tag = document.createElement("span");
        tag.className = "tag " + (r.kind === "show" ? "show" : r.kind === "movie" ? "movie" : r.kind === "episode" ? "episode" : "");
        tag.textContent = r.kind;
        const b = document.createElement("b");
        b.textContent = r.title + (r.year ? " (" + r.year + ")" : "");
        li.append(tag, b);
        if (r.kind === "episode" || r.sub) {
          const s = document.createElement("span");
          s.className = "muted small";
          s.textContent = " " + (r.kind === "episode" ? r.label : r.sub);
          li.append(s);
        }
        li.addEventListener("mousedown", (e) => { e.preventDefault(); location.href = r.url; });
        list.append(li);
      });
      const all = document.createElement("li");
      all.setAttribute("role", "option");
      all.className = "muted small";
      all.textContent = rows.length ? "See all results for “" + q + "”" : "Nothing found yet. Press Enter to search everything.";
      all.addEventListener("mousedown", (e) => { e.preventDefault(); input.form.submit(); });
      list.append(all);
      list.hidden = false;
      input.setAttribute("aria-expanded", "true");
      active = -1;
    };
    input.addEventListener("input", () => {
      clearTimeout(timer);
      const q = input.value.trim();
      if (q.length < 2) { close(); return; }
      timer = setTimeout(() => {
        const mine = ++seq;
        fetch("/api/search?q=" + encodeURIComponent(q), { headers: { Accept: "application/json" }, credentials: "same-origin" })
          .then((r) => r.ok ? r.json() : { items: [] })
          .then((d) => { if (mine === seq && document.activeElement === input) show(d.items || [], q); })
          .catch(() => {});
      }, 160);
    });
    input.addEventListener("keydown", (e) => {
      const n = list.children.length;
      if (list.hidden || !n) return;
      if (e.key === "ArrowDown") { active = (active + 1) % n; mark(); e.preventDefault(); }
      else if (e.key === "ArrowUp") { active = (active - 1 + n) % n; mark(); e.preventDefault(); }
      else if (e.key === "Enter" && active >= 0 && active < items.length) { e.preventDefault(); location.href = items[active].url; }
      else if (e.key === "Escape") { close(); }
    });
    input.addEventListener("blur", () => setTimeout(close, 120));
  }

  // ---------- star ratings ----------
  document.querySelectorAll("form[data-rate]").forEach((form) => {
    const msg = form.parentElement.querySelector(".rate-msg");
    form.addEventListener("submit", (e) => {
      const btn = e.submitter;
      if (!btn || !window.fetch) return; // without them the form posts as usual
      e.preventDefault();
      const body = new URLSearchParams(new FormData(form));
      body.set("rating", btn.value);
      fetch(form.action, { method: "POST", body, headers: { Accept: "application/json" }, credentials: "same-origin" })
        .then((r) => r.json().then((d) => ({ ok: r.ok, d })))
        .then(({ ok, d }) => {
          if (!ok) throw new Error(d.error || "couldn't save");
          const v = Number(d.rating);
          form.querySelectorAll(".star").forEach((s) => s.classList.toggle("on", Number(s.value) <= v));
          if (msg) msg.textContent = d.message;
        })
        .catch((err) => { if (msg) msg.textContent = "Couldn't save the rating: " + err.message; });
    });
  });

  // ---------- keyboard shortcuts ----------
  const go = { h: ["/", "Home"], i: ["/history", "History"], w: ["/watchlist", "Watchlist"], c: ["/calendar", "Calendar"],
    f: ["/recs", "For you"], y: ["/year", "Year in review"], s: ["/sync", "Sync"] };
  // Sections hidden on Appearance lose their shortcuts too.
  const hidden = (document.body.dataset.hide || "").split(" ").filter(Boolean);
  const sectionOf = { w: "watchlist", c: "calendar", f: "recs" };
  Object.keys(sectionOf).forEach((k) => { if (hidden.includes(sectionOf[k])) delete go[k]; });
  let dialog = null;
  const help = (focusSections) => {
    if (!dialog) {
      dialog = document.createElement("dialog");
      dialog.className = "keys";
      dialog.setAttribute("aria-label", "Keyboard shortcuts");
      const rows = [["/", "Search"], ["?", "Show this help"], ["Esc", "Close menus and this help"]];
      Object.keys(go).forEach((k) => rows.push(["g then " + k, "Go to " + go[k][1]]));
      if (!hidden.includes("watchlist")) rows.push(["w", "Want to watch (on a title or show)"]);
      rows.push(["h", "Hide or show the section you're on"], ["e", "Choose which sections show"]);
      rows.push(["c", "I'm watching this now (on a title)"], ["1 to 9", "Rate 1 to 9 on a title (0 rates 10)"],
        ["j / k", "Next / earlier (on the calendar)"]);
      const h = document.createElement("h2");
      h.textContent = "Keyboard shortcuts";
      const t = document.createElement("table");
      rows.forEach(([k, v]) => {
        const tr = t.insertRow();
        const a = tr.insertCell(), b = tr.insertCell();
        k.split(" ").forEach((part) => {
          if (part === "then" || part === "to" || part === "/") { a.append(" " + part + " "); return; }
          const kbd = document.createElement("kbd");
          kbd.textContent = part.replace(/,$/, "");
          a.append(kbd);
        });
        b.textContent = v;
      });
      const close = document.createElement("button");
      close.type = "button";
      close.className = "ghost";
      close.textContent = "Close";
      close.addEventListener("click", () => dialog.close());
      dialog.append(h, t);
      // Sections: tick boxes that save at once, then reload so the menu matches.
      const tpl = document.getElementById("bt-sections");
      if (tpl) {
        const form = tpl.content.firstElementChild.cloneNode(true);
        const status = form.querySelector("[data-sections-status]");
        form.addEventListener("change", () => {
          if (status) status.textContent = "Saving…";
          fetch(form.action, { method: "POST", body: new URLSearchParams(new FormData(form)), credentials: "same-origin", headers: { Accept: "application/json" } })
            .then((r) => { if (!r.ok) throw new Error(); if (status) status.textContent = "Saved."; location.reload(); })
            .catch(() => { if (status) status.textContent = "Couldn't save. Try again, or use the Appearance page."; });
        });
        dialog.append(form);
      }
      dialog.append(close);
      dialog.addEventListener("click", (e) => { if (e.target === dialog) dialog.close(); });
      document.body.append(dialog);
    }
    if (dialog.open && !focusSections) { dialog.close(); return; }
    if (!dialog.open) dialog.showModal();
    const box = focusSections && dialog.querySelector(".sections-editor input");
    if (box) { box.scrollIntoView({ block: "nearest" }); box.focus(); }
  };
  const click = (sel) => { const el = document.querySelector(sel); if (el) { el.click(); return true; } return false; };
  let pendingG = 0;
  document.addEventListener("keydown", (e) => {
    if (e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey) return;
    const t = e.target;
    if (t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
    const k = e.key;
    if (pendingG && Date.now() - pendingG < 1200) {
      pendingG = 0;
      if (go[k]) { e.preventDefault(); location.href = go[k][0]; }
      return;
    }
    if (k === "g") { pendingG = Date.now(); return; }
    if (k === "/") { if (input) { e.preventDefault(); input.focus(); input.select(); } return; }
    if (k === "?") { e.preventDefault(); help(); return; }
    if (k === "w" && click("[data-key=w]")) { e.preventDefault(); return; }
    if (k === "h" && click("[data-key=h]")) { e.preventDefault(); return; }
    if (k === "e") { e.preventDefault(); help(true); return; }
    if (k === "c" && click("[data-key=c]")) { e.preventDefault(); return; }
    if (k === "j" && click("[data-key=j]")) { e.preventDefault(); return; }
    if (k === "k" && click("[data-key=k]")) { e.preventDefault(); return; }
    if (/^[0-9]$/.test(k)) {
      const v = k === "0" ? "10" : k;
      if (click("form[data-rate] .star[value='" + v + "']")) e.preventDefault();
    }
  });
})();
