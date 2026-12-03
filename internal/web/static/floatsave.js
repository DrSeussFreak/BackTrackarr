// A Save button that floats at the bottom of the screen once a form marked
// data-float-save has a change, so it can be saved without scrolling to the
// form's own button (long pages, phones). It presses that form's own button,
// so any confirmation it asks for still comes up.
(() => {
  const forms = [...document.querySelectorAll("form[data-float-save]")];
  if (!forms.length) return;
  const bar = document.createElement("div");
  bar.className = "float-save";
  bar.hidden = true;
  const note = document.createElement("span");
  const save = document.createElement("button");
  save.type = "button";
  bar.append(note, save);
  document.body.append(bar);
  let current = null;
  const ownButton = (f) => [...f.querySelectorAll("button")].filter((b) => b.type === "submit" && !b.name).pop();
  const show = (f) => {
    current = f;
    note.textContent = f.dataset.floatSave || "Unsaved changes";
    save.textContent = (ownButton(f) || {}).textContent || "Save";
    bar.hidden = false;
  };
  forms.forEach((f) => {
    f.addEventListener("input", () => show(f));
    f.addEventListener("change", () => show(f));
    f.addEventListener("submit", () => { bar.hidden = true; });
  });
  save.addEventListener("click", () => {
    if (!current) return;
    const b = ownButton(current);
    if (b) b.click(); else current.requestSubmit();
  });
})();
