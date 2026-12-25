// A link to something inside a closed fold opens the fold and goes there.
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
  // On a phone the menu scrolls sideways: start with this page's own entry in view.
  const nav = document.querySelector("header.top nav.watchnav"), on = nav?.querySelector("[aria-current], .on");
  if (on && on.offsetLeft + on.offsetWidth > nav.offsetLeft + nav.clientWidth) nav.scrollLeft = on.offsetLeft - nav.offsetLeft - (nav.clientWidth - on.offsetWidth) / 2;
})();
