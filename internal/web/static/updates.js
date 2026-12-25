// App updates: search and filters, and each choice saves when it is changed.
(() => {
  const root = document.getElementById("upd");
  if (!root) return;
  root.classList.add("js");
  const rows = [...root.querySelectorAll("tr[data-group]")], chips = [...root.querySelectorAll("[data-show]")];
  const q = document.getElementById("upd-q"), server = document.getElementById("upd-server"), none = document.getElementById("upd-none");
  let show = "";
  const openStacks = new Set(); // stacks whose every app is listed; otherwise only the ones to look at
  // Kept for this tab, because the page reloads while something is updating.
  try { const s = JSON.parse(sessionStorage.getItem("updates") || "{}"); show = s.show || ""; q.value = s.q || ""; (s.open || []).forEach((id) => openStacks.add(id)); if (server) server.value = s.server || ""; } catch { /* optional */ }
  const apply = () => {
    if (server && server.selectedIndex < 0) server.value = "";
    const words = q.value.toLowerCase().split(/\s+/).filter(Boolean);
    let n = 0;
    rows.forEach((r) => {
      const d = r.dataset, text = d.find.toLowerCase();
      const ok = (!show || d.group === show || d.mode === show) && (!server || !server.value || d.server === server.value) && words.every((w) => text.includes(w));
      r.hidden = !ok;
      const all = openStacks.has(r.id) || words.length > 0;
      let folded = 0, last = null;
      for (let p = r.nextElementSibling; p?.classList.contains("upd-part"); p = p.nextElementSibling) { // its stack's apps
        const quiet = !p.dataset.look;
        p.hidden = !ok || (quiet && !all);
        if (quiet) folded++;
        p.classList.remove("last");
        if (!p.hidden) last = p;
      }
      last?.classList.add("last");
      r.classList.toggle("alone", !last);
      const more = r.querySelector(".upd-more");
      if (more) {
        more.hidden = !folded || words.length > 0;
        more.textContent = openStacks.has(r.id) ? "Hide its apps" : "Show its apps";
        more.setAttribute("aria-expanded", openStacks.has(r.id));
      }
      if (ok) n++;
    });
    root.querySelectorAll(".upd-server").forEach((b) => { b.hidden = !b.querySelector("tr[data-group]:not([hidden])"); });
    chips.forEach((c) => { const on = c.dataset.show === show; c.classList.toggle("on", on); c.setAttribute("aria-pressed", on); });
    none.hidden = n > 0;
    try { sessionStorage.setItem("updates", JSON.stringify({ show, open: [...openStacks], q: q.value, server: server ? server.value : "" })); } catch { /* optional */ }
  };
  chips.forEach((c) => c.addEventListener("click", () => { show = c.dataset.show; apply(); }));
  root.querySelectorAll(".upd-more").forEach((b) => b.addEventListener("click", () => {
    if (!openStacks.delete(b.dataset.of)) openStacks.add(b.dataset.of);
    apply();
  }));
  q.addEventListener("input", apply);
  server?.addEventListener("change", apply);
  // Without the page jumping: the row keeps its place.
  root.querySelectorAll(".upd-choice select").forEach((s) => s.addEventListener("change", () => {
    try { sessionStorage.setItem("updates-y", String(scrollY)); } catch { /* optional */ }
    s.form.requestSubmit();
  }));
  root.querySelectorAll('form[action="/updates/go"]').forEach((f) => f.addEventListener("submit", () => {
    try { sessionStorage.setItem("updates-y", String(scrollY)); } catch { /* optional */ }
  }));
  apply();
  try {
    const y = sessionStorage.getItem("updates-y");
    sessionStorage.removeItem("updates-y");
    if (y) scrollTo(0, Number(y));
  } catch { /* optional */ }
})();
