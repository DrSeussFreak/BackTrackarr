// Menus that drop open close again on a click elsewhere, or Escape. And a link
// to something inside a closed fold opens the fold and goes there.
(() => {
  const reveal = () => {
    let el = null;
    try { el = document.getElementById(decodeURIComponent(location.hash.slice(1))); } catch { return; }
    if (!el) return;
    let opened = false;
    for (let d = el.closest("details"); d; d = d.parentElement?.closest("details")) if (!d.open) { d.open = true; opened = true; }
    if (opened) el.scrollIntoView();
  };
  addEventListener("hashchange", reveal);
  // A box that needs filling in can't be shown while its fold is closed.
  document.addEventListener("invalid", (e) => { for (let d = e.target.closest("details"); d; d = d.parentElement?.closest("details")) d.open = true; }, true);
  reveal();
  const pops = () => document.querySelectorAll("details.pop[open]");
  document.addEventListener("click", (e) => pops().forEach((p) => { if (!p.contains(e.target)) p.open = false; }));
  document.addEventListener("keydown", (e) => { if (e.key === "Escape") pops().forEach((p) => { p.open = false; p.querySelector("summary")?.focus(); }); });
  // On a phone the menu scrolls sideways: start with this page's own entry in view.
  const nav = document.querySelector("header.top nav.watchnav"), on = nav?.querySelector("[aria-current], .on");
  if (on && on.offsetLeft + on.offsetWidth > nav.offsetLeft + nav.clientWidth) nav.scrollLeft = on.offsetLeft - nav.offsetLeft - (nav.clientWidth - on.offsetWidth) / 2;
})();
