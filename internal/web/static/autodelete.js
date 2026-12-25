// The search box suggests titles as you type; the other filters apply as soon
// as they change. Without this script the Show button does the same job.
(() => {
  const filters = document.getElementById("catalog-filters");
  const box = document.getElementById("catalog-q");
  if (!filters || !box) return;
  const go = () => (filters.requestSubmit ? filters.requestSubmit() : filters.submit());
  filters.querySelectorAll("select").forEach((s) => s.addEventListener("change", go));

  const list = document.createElement("ul");
  list.className = "suggest-list"; list.id = "catalog-hints"; list.hidden = true;
  list.setAttribute("role", "listbox");
  box.setAttribute("role", "combobox");
  box.setAttribute("aria-autocomplete", "list");
  box.setAttribute("aria-controls", list.id);
  box.setAttribute("aria-expanded", "false");
  box.after(list);
  let hints = [], at = -1, timer = 0, asked = 0;

  const close = () => { list.hidden = true; at = -1; box.setAttribute("aria-expanded", "false"); box.removeAttribute("aria-activedescendant"); };
  const mark = (i) => {
    at = i;
    [...list.children].forEach((li, n) => li.setAttribute("aria-selected", n === at ? "true" : "false"));
    if (at >= 0) box.setAttribute("aria-activedescendant", "catalog-hint-" + at); else box.removeAttribute("aria-activedescendant");
  };
  const pick = (h) => { box.value = h.title; close(); go(); };
  const draw = () => {
    list.replaceChildren(...hints.map((h, i) => {
      const li = document.createElement("li");
      li.id = "catalog-hint-" + i; li.setAttribute("role", "option"); li.setAttribute("aria-selected", "false");
      const name = document.createElement("b"); name.textContent = h.title;
      const more = document.createElement("span"); more.className = "muted small";
      more.textContent = [h.year || "", h.kind === "series" ? "show" : "movie", h.instance].filter(Boolean).join(" · ");
      li.append(name, " ", more);
      li.addEventListener("mousedown", (e) => { e.preventDefault(); pick(h); }); // before the box loses focus
      return li;
    }));
    list.hidden = hints.length === 0;
    box.setAttribute("aria-expanded", String(hints.length > 0));
    at = -1;
  };
  const ask = async () => {
    const typed = box.value.trim();
    if (typed.length < 2) { hints = []; draw(); return; }
    const mine = ++asked;
    const p = new URLSearchParams({ q: typed, kind: filters.kind.value, instance: filters.instance.value });
    try {
      const r = await fetch("/autodelete/suggest?" + p, { headers: { Accept: "application/json" } });
      if (!r.ok || mine !== asked) return; // a newer keystroke has already asked
      hints = (await r.json()).titles || [];
      if (document.activeElement === box) draw();
    } catch { /* suggestions are a convenience: the search still works */ }
  };
  box.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(ask, 150); });
  box.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && !list.hidden) { e.preventDefault(); close(); return; }
    if (list.hidden || !hints.length) return;
    if (e.key === "ArrowDown") { e.preventDefault(); mark((at + 1) % hints.length); }
    else if (e.key === "ArrowUp") { e.preventDefault(); mark(at <= 0 ? hints.length - 1 : at - 1); }
    else if (e.key === "Enter" && at >= 0) { e.preventDefault(); pick(hints[at]); }
  });
  box.addEventListener("blur", close);
  box.addEventListener("search", () => { if (!box.value) go(); }); // the field's own clear button
})();

(() => {
  const form = document.getElementById("rules");
  if (!form) return;
  const picker = document.getElementById("people-picker");
  const boxes = picker ? [...picker.querySelectorAll("input[type=checkbox]")] : [];
  const unsaved = document.getElementById("unsaved");
  const fallback = form.querySelector("[name=default_people]");
  const fallbackWait = form.querySelector("[name=default_grace]");
  let target = null;

  const split = (v) => v.split(",").map((s) => s.trim()).filter(Boolean);
  // People are stored by their own name and shown by the name chosen for them.
  const labels = new Map(boxes.map((b) => [b.value.toLowerCase(), b.dataset.label || b.value]));
  const label = (n) => labels.get(n.toLowerCase()) || n;
  const dirty = () => { if (unsaved) unsaved.hidden = false; };

  // Each people field becomes a row of names with a Choose button. The text
  // field stays underneath, so the form works the same without this script.
  function dress(input) {
    const wrap = document.createElement("span");
    wrap.className = "people-chips";
    const names = document.createElement("span");
    const choose = document.createElement("button");
    choose.type = "button"; choose.className = "ghost small"; choose.textContent = "Choose";
    const draw = () => {
      const list = split(input.value);
      names.replaceChildren(...(list.length ? list.map((n) => {
        const chip = document.createElement("span"); chip.className = "tag"; chip.textContent = label(n); return chip;
      }) : [Object.assign(document.createElement("span"), { className: "muted small", textContent: input.placeholder || "nobody yet" })]));
    };
    choose.onclick = () => {
      if (!picker || !picker.showModal) { input.hidden = false; input.focus(); return; }
      target = { input, draw };
      const chosen = new Set(split(input.value).map((n) => n.toLowerCase()));
      boxes.forEach((b) => { b.checked = chosen.has(b.value.toLowerCase()); });
      document.getElementById("people-for").textContent = input.getAttribute("aria-label") || "For newly ticked titles";
      picker.showModal();
    };
    input.hidden = true;
    input.addEventListener("change", draw);
    wrap.append(names, choose);
    input.after(wrap);
    draw();
    return draw;
  }
  const draws = new Map();
  form.querySelectorAll("input.people").forEach((i) => draws.set(i, dress(i)));

  if (picker) {
    document.getElementById("people-done").onclick = () => {
      if (target) {
        target.input.value = boxes.filter((b) => b.checked).map((b) => b.value).join(", ");
        target.draw();
        // Choosing people for a title means you want it deleted: tick it.
        const row = target.input.closest("tr");
        if (row && target.input.value) { row.querySelector(".tick").checked = true; row.classList.add("on"); }
        dirty();
      }
      picker.close();
    };
    document.getElementById("people-cancel").onclick = () => picker.close();
  }

  // Ticking a title with nobody chosen fills in the default people.
  function onTick(box) {
    const row = box.closest("tr");
    row.classList.toggle("on", !!row.querySelector(".tick:checked, .whole:checked"));
    const people = row.querySelector("input.people");
    if (box.checked && !people.value.trim() && fallback) {
      people.value = fallback.value;
      draws.get(people)();
      // A title with nobody yet has no rule: it starts with the usual wait.
      const wait = row.querySelector("input[name^='grace|']");
      if (wait && fallbackWait && fallbackWait.value !== "") wait.value = fallbackWait.value;
    }
  }
  form.addEventListener("change", (e) => {
    if (e.target.classList.contains("tick")) onTick(e.target);
    // The whole-show box needs people too, and marks the row as on.
    if (e.target.classList.contains("whole")) onTick(e.target);
    if (e.target.id !== "tick-all") dirty();
  });
  const all = document.getElementById("tick-all");
  if (all) all.onchange = () => {
    form.querySelectorAll(".tick").forEach((b) => { if (b.checked !== all.checked) { b.checked = all.checked; onTick(b); } });
    dirty();
  };

  // Changes are kept as you move between pages and filters, and one Save
  // sends them all. They live in this tab until it is closed or saved.
  const STORE = "bt-autodelete-changes";
  const load = () => { try { return JSON.parse(sessionStorage.getItem(STORE) || "{}"); } catch (e) { return {}; } };
  const keep = (all) => { try { sessionStorage.setItem(STORE, JSON.stringify(all)); } catch (e) { /* private mode: this page only */ } };
  const keyOf = (row) => { const h = row.querySelector("input[name=row]"); return h ? h.value : ""; };
  const field = (row, prefix) => row.querySelector("[name='" + prefix + keyOf(row) + "']");
  const remember = (row) => {
    const k = keyOf(row);
    if (!k) return;
    const all = load();
    const whole = field(row, "whole|");
    all[k] = { on: field(row, "on|").checked, whole: !!(whole && whole.checked), people: field(row, "people|").value, grace: field(row, "grace|").value, keep: (field(row, "keep|") || {}).value,
      was: field(row, "was|").value, title: (row.querySelector("b") || {}).textContent || k };
    keep(all);
    count();
  };
  const count = () => {
    const n = Object.keys(load()).length;
    if (unsaved) {
      unsaved.hidden = n === 0;
      unsaved.textContent = n === 1 ? "1 title changed, not saved yet." : n + " titles changed across pages, not saved yet.";
    }
  };
  // Put back what was changed here before moving away.
  const stored = load();
  form.querySelectorAll("tbody tr").forEach((row) => {
    const c = stored[keyOf(row)];
    if (!c) return;
    // Changed since, in Frontarr or another tab: what is saved now wins.
    if (c.was !== field(row, "was|").value) { delete stored[keyOf(row)]; keep(stored); return; }
    field(row, "on|").checked = c.on;
    if (field(row, "whole|")) field(row, "whole|").checked = !!c.whole;
    row.classList.toggle("on", c.on || !!c.whole);
    const people = field(row, "people|");
    people.value = c.people;
    if (draws.get(people)) draws.get(people)();
    field(row, "grace|").value = c.grace;
    if (field(row, "keep|") && c.keep !== undefined) field(row, "keep|").value = c.keep;
  });
  count();
  // Coming back with the Back button shows an old copy of the page.
  addEventListener("pageshow", (e) => { if (e.persisted) location.reload(); });
  form.addEventListener("change", (e) => { const row = e.target.closest("tbody tr"); if (row) remember(row); });
  form.addEventListener("input", (e) => { const row = e.target.closest("tbody tr"); if (row) remember(row); });
  const pickerDone = document.getElementById("people-done");
  if (pickerDone) pickerDone.addEventListener("click", () => form.querySelectorAll("tbody tr").forEach((row) => {
    const c = load()[keyOf(row)], p = field(row, "people|");
    if (p && (!c || c.people !== p.value) && p.value !== (p.defaultValue || "")) remember(row);
  }));
  if (all) all.addEventListener("change", () => form.querySelectorAll("tbody tr").forEach(remember));
  // On Save, send the changes from other pages too.
  form.addEventListener("submit", () => {
    const here = new Set([...form.querySelectorAll("input[name=row]")].map((i) => i.value));
    const add = (name, value) => { const i = document.createElement("input"); i.type = "hidden"; i.name = name; i.value = value; form.append(i); };
    Object.entries(load()).forEach(([k, c]) => {
      if (here.has(k)) return;
      add("row", k); add("was|" + k, c.was); add("people|" + k, c.people); add("grace|" + k, c.grace);
      if (c.keep !== undefined) add("keep|" + k, c.keep);
      if (c.on) add("on|" + k, "1");
      if (c.whole) add("whole|" + k, "1");
    });
    try { sessionStorage.removeItem(STORE); } catch (e) { /* nothing kept */ }
  });
})();
