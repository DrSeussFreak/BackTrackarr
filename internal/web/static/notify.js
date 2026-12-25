// Notifications: one section at a time, and the kinds only when picking.
(() => {
  const secs = [...document.querySelectorAll(".nsec")], nav = document.getElementById("nsec-nav");
  if (!nav || !secs.length) return;
  const links = [...nav.querySelectorAll("a")];
  const show = (id, keep) => {
    const sec = secs.find((s) => s.id === id) || secs[0];
    secs.forEach((s) => { s.hidden = s !== sec; });
    links.forEach((a) => { const on = a.hash === "#" + sec.id; a.classList.toggle("on", on); on ? a.setAttribute("aria-current", "true") : a.removeAttribute("aria-current"); });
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
    const send = f.elements.send, kinds = f.querySelector(".nconn-kinds");
    const apply = () => { kinds.hidden = send.value !== "pick"; };
    send.addEventListener("change", apply);
    apply();
  });
})();
