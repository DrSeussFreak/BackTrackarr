// Takes buttons and links this person may not use off the page. The server
// refuses them anyway; this keeps them from seeing what they can't use.
(function () {
  var el = document.getElementById("bt-deny");
  if (!el) return;
  var rules;
  try { rules = JSON.parse(el.textContent).map(function (r) { return { m: r.m, re: new RegExp(r.re) }; }); } catch (e) { return; }
  function denied(method, href) {
    var path;
    try { var u = new URL(href, location.href); if (u.origin !== location.origin) return false; path = u.pathname; } catch (e) { return false; }
    method = (method || "GET").toUpperCase();
    for (var i = 0; i < rules.length; i++) if (rules[i].m === method && rules[i].re.test(path)) return true;
    return false;
  }
  function sweep(root) {
    root.querySelectorAll("form[action]").forEach(function (f) {
      if (denied(f.getAttribute("method"), f.getAttribute("action"))) f.remove();
    });
    root.querySelectorAll("button[formaction]").forEach(function (b) {
      var f = b.form;
      if (denied(b.getAttribute("formmethod") || (f && f.getAttribute("method")), b.getAttribute("formaction"))) b.remove();
    });
    root.querySelectorAll("a[href]").forEach(function (a) {
      var h = a.getAttribute("href");
      if (h && h.charAt(0) !== "#" && denied("GET", h)) {
        var t = document.createElement("span");
        t.className = a.className;
        t.innerHTML = a.innerHTML;
        if (a.closest("nav, .menu, .row, .btn-row") || a.classList.contains("btn")) a.remove(); else a.replaceWith(t);
      }
    });
  }
  sweep(document);
  new MutationObserver(function (ms) {
    ms.forEach(function (m) { m.addedNodes.forEach(function (n) { if (n.nodeType === 1) sweep(n.parentNode || n); }); });
  }).observe(document.body, { childList: true, subtree: true });
})();
