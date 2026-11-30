(() => {
  const form = document.getElementById("rules");
  if (!form) return;
  const picker = document.getElementById("people-picker");
  const boxes = picker ? [...picker.querySelectorAll("input[type=checkbox]")] : [];
  const unsaved = document.getElementById("unsaved");
  const fallback = form.querySelector("[name=default_people]");
  let target = null;

  const split = (v) => v.split(",").map((s) => s.trim()).filter(Boolean);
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
        const chip = document.createElement("span"); chip.className = "tag"; chip.textContent = n; return chip;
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
    row.classList.toggle("on", box.checked);
    const people = row.querySelector("input.people");
    if (box.checked && !people.value.trim() && fallback) {
      people.value = fallback.value;
      draws.get(people)();
    }
  }
  form.addEventListener("change", (e) => {
    if (e.target.classList.contains("tick")) onTick(e.target);
    if (e.target.id !== "tick-all") dirty();
  });
  const all = document.getElementById("tick-all");
  if (all) all.onchange = () => {
    form.querySelectorAll(".tick").forEach((b) => { if (b.checked !== all.checked) { b.checked = all.checked; onTick(b); } });
    dirty();
  };

  let saving = false;
  form.addEventListener("submit", () => { saving = true; });
  window.addEventListener("beforeunload", (e) => { if (!saving && unsaved && !unsaved.hidden) { e.preventDefault(); e.returnValue = ""; } });
})();
