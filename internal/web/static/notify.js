// Notifications: one section at a time, and the kinds only when picking.
(() => {
  const secs = [...document.querySelectorAll(".nsec")], nav = document.getElementById("nsec-nav");
  if (!nav || !secs.length) return;
  const links = [...nav.querySelectorAll("a")];
  const show = (id, keep) => {
    const sec = secs.find((s) => s.id === id) || secs[0];
    secs.forEach((s) => { s.hidden = s !== sec; });
    links.forEach((a) => { const on = a.hash === "#" + (links.some((l) => l.hash === "#" + sec.id) ? sec.id : "add"); a.classList.toggle("on", on); on ? a.setAttribute("aria-current", "true") : a.removeAttribute("aria-current"); });
    if (keep) try { sessionStorage.setItem("notify-section", sec.id); } catch { /* optional */ }
  };
  // An address can point at a section, or at something inside one.
  const go = () => {
    let el = null;
    try { el = location.hash.length > 1 && document.getElementById(decodeURIComponent(location.hash.slice(1))); } catch { /* not an id */ }
    const sec = el && el.closest(".nsec");
    if (!sec) return false;
    show(sec.id, true);
    if (el !== sec) el.scrollIntoView();
    return true;
  };
  links.forEach((a) => a.addEventListener("click", (e) => { e.preventDefault(); history.replaceState(null, "", a.hash); show(a.hash.slice(1), true); }));
  addEventListener("hashchange", go);
  if (!go()) {
    let last = "";
    try { last = sessionStorage.getItem("notify-section") || ""; } catch { /* optional */ }
    show(last);
  }
  document.querySelectorAll(".nconn-form").forEach((f) => {
    // Every app's ticks always show what is sent. Changing one means picking.
    const send = f.elements.send, ticks = [...f.querySelectorAll('input[name="kinds"]')];
    const count = () => f.querySelectorAll(".napp").forEach((a) => { a.querySelector(".napp-n").textContent = a.querySelectorAll("input:checked").length; });
    ticks.forEach((t) => t.addEventListener("change", () => { send.value = "pick"; count(); }));
    send.addEventListener("change", () => {
      if (send.value !== "pick") ticks.forEach((t) => { t.checked = send.value === "all" || "same" in t.dataset; });
      count();
    });
    f.querySelectorAll(".napp-all").forEach((p) => {
      p.hidden = false;
      p.addEventListener("click", (e) => {
        if (!("all" in e.target.dataset)) return;
        p.parentElement.querySelectorAll("input").forEach((t) => { t.checked = !!e.target.dataset.all; });
        send.value = "pick";
        count();
      });
    });
    f.addEventListener("submit", (e) => { if (f.dataset.warn && f.elements.on.checked && !confirm(f.dataset.warn)) e.preventDefault(); });
  });
  // A service without a button at the top is opened from Add connection.
  document.querySelectorAll('.nadd a, .nconn-kinds a[href="#discord"]').forEach((a) => a.addEventListener("click", (e) => { e.preventDefault(); history.replaceState(null, "", a.hash); show(a.hash.slice(1), true); scrollTo(0, 0); }));
})();
