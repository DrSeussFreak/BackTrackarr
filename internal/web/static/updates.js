// App updates: search and filters, and each choice saves when it is changed.
(() => {
  const root = document.getElementById("upd");
  if (!root) return;
  root.classList.add("js");
  const rows = [...root.querySelectorAll("tr[data-group]")], chips = [...root.querySelectorAll("[data-show]")];
  const q = document.getElementById("upd-q"), server = document.getElementById("upd-server"), none = document.getElementById("upd-none");
  let show = "";
  // Kept for this tab, because the page reloads while something is updating.
  try { const s = JSON.parse(sessionStorage.getItem("updates") || "{}"); show = s.show || ""; q.value = s.q || ""; if (server) server.value = s.server || ""; } catch { /* optional */ }
  const apply = () => {
    if (server && server.selectedIndex < 0) server.value = "";
    const words = q.value.toLowerCase().split(/\s+/).filter(Boolean);
    let n = 0;
    rows.forEach((r) => {
      const d = r.dataset, text = d.find.toLowerCase();
      const ok = (!show || d.group === show || d.mode === show) && (!server || !server.value || d.server === server.value) && words.every((w) => text.includes(w));
      r.hidden = !ok;
      for (let p = r.nextElementSibling; p?.classList.contains("upd-part"); p = p.nextElementSibling) p.hidden = !ok; // its stack's apps
      if (ok) n++;
    });
    root.querySelectorAll(".upd-server").forEach((b) => { b.hidden = !b.querySelector("tr[data-group]:not([hidden])"); });
    chips.forEach((c) => { const on = c.dataset.show === show; c.classList.toggle("on", on); c.setAttribute("aria-pressed", on); });
    none.hidden = n > 0;
    try { sessionStorage.setItem("updates", JSON.stringify({ show, q: q.value, server: server ? server.value : "" })); } catch { /* optional */ }
  };
  chips.forEach((c) => c.addEventListener("click", () => { show = c.dataset.show; apply(); }));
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
