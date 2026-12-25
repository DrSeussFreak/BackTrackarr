// Lets people add, remove, resize and reorder the cards on Home, and steps
// the Watchlist pick card on to another title.
(() => {
  // Watchlist pick: Another shows the next title; after the last one the
  // link reloads the page, which picks a fresh few.
  document.querySelectorAll("#card-pick [data-another]").forEach((a) => {
    a.addEventListener("click", (e) => {
      const picks = [...a.closest("section").querySelectorAll("[data-pick] > li")];
      const at = picks.findIndex((li) => !li.hidden);
      if (picks.length < 2 || at === picks.length - 1) return;
      e.preventDefault();
      picks[at].hidden = true;
      picks[at + 1].hidden = false;
    });
  });

  const home = document.getElementById("home");
  const start = document.getElementById("home-customize");
  const addStart = document.getElementById("home-add");
  const bar = document.getElementById("home-bar");
  if (!home || !start || !bar) return;
  const gallery = document.getElementById("home-gallery");
  const galleryOpen = document.getElementById("home-gallery-open");
  const galleryList = gallery.querySelector("[data-gallery-list]");
  const galleryEmpty = gallery.querySelector("[data-gallery-empty]");
  const items = () => [...home.querySelectorAll(":scope > .home-item")];
  const shown = () => items().filter((el) => el.dataset.hidden !== "1");
  const hiddenAtLoad = new Set(items().filter((el) => el.dataset.hidden === "1").map((el) => el.dataset.id));
  let before = null;
  let dragging = null;
  let editing = false;

  const button = (text, label, fn) => {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "ghost";
    b.textContent = text;
    b.setAttribute("aria-label", label);
    b.addEventListener("click", fn);
    return b;
  };

  const setGallery = (open) => {
    gallery.hidden = !open;
    galleryOpen.setAttribute("aria-expanded", open ? "true" : "false");
  };

  // The gallery lists every card not on Home, each with Add.
  const fillGallery = () => {
    galleryList.replaceChildren();
    const off = items().filter((el) => el.dataset.hidden === "1");
    galleryEmpty.hidden = off.length > 0;
    off.forEach((el) => {
      const li = document.createElement("li");
      const text = document.createElement("span");
      const name = document.createElement("b");
      name.textContent = el.dataset.title;
      const desc = document.createElement("span");
      desc.className = "muted small";
      desc.textContent = el.dataset.desc || "";
      text.append(name, document.createElement("br"), desc);
      li.append(text, button("Add", "Add " + el.dataset.title + " to Home", () => add(el)));
      galleryList.append(li);
    });
  };

  const add = (el) => {
    el.dataset.hidden = "";
    el.hidden = false;
    home.prepend(el); // at the top, where it can be seen
    refresh();
    el.classList.add("just-added");
    setTimeout(() => el.classList.remove("just-added"), 1600);
    el.scrollIntoView({ block: "nearest", behavior: "smooth" });
    el.querySelector(":scope > .home-tools button")?.focus({ preventScroll: true });
  };

  const remove = (el) => {
    const list = shown();
    const next = list[list.indexOf(el) + 1] || list[list.indexOf(el) - 1];
    el.dataset.hidden = "1";
    el.hidden = true;
    refresh();
    (next?.querySelector(":scope > .home-tools button") || galleryOpen).focus();
  };

  const refresh = () => {
    const list = shown();
    list.forEach((el, i) => {
      const t = el.querySelector(":scope > .home-tools");
      if (!t) return;
      t.querySelector("[data-up]").disabled = i === 0;
      t.querySelector("[data-down]").disabled = i === list.length - 1;
      t.querySelector("[data-wide]").textContent = el.classList.contains("wide") ? "Make half width" : "Make full width";
    });
    fillGallery();
  };

  // Moving skips cards that aren't on Home.
  const move = (el, by) => {
    const list = shown();
    const other = list[list.indexOf(el) + by];
    if (!other) return;
    if (by < 0) home.insertBefore(el, other);
    else home.insertBefore(el, other.nextElementSibling);
    refresh();
  };

  const tools = (el) => {
    const t = document.createElement("div");
    t.className = "home-tools";
    const name = document.createElement("b");
    name.textContent = "⠿ " + el.dataset.title;
    const up = button("↑", "Move " + el.dataset.title + " up", () => {
      move(el, -1);
      up.focus();
    });
    up.dataset.up = "1";
    const down = button("↓", "Move " + el.dataset.title + " down", () => {
      move(el, 1);
      down.focus();
    });
    down.dataset.down = "1";
    const wide = button("", "Change width of " + el.dataset.title, () => {
      el.classList.toggle("wide");
      refresh();
    });
    wide.dataset.wide = "1";
    const rm = button("Remove", "Remove " + el.dataset.title + " from Home", () => remove(el));
    t.append(name, up, down, wide, rm);
    el.prepend(t);
    el.draggable = true;
  };

  const stop = () => {
    editing = false;
    home.classList.remove("editing");
    bar.hidden = true;
    start.hidden = false;
    if (addStart) addStart.hidden = false;
    setGallery(false);
    items().forEach((el) => {
      el.querySelector(":scope > .home-tools")?.remove();
      el.draggable = false;
      el.hidden = el.dataset.hidden === "1";
    });
  };

  const begin = () => {
    if (editing) return;
    editing = true;
    before = items().map((el) => ({ el, wide: el.classList.contains("wide"), hidden: el.dataset.hidden }));
    home.classList.add("editing");
    bar.hidden = false;
    start.hidden = true;
    if (addStart) addStart.hidden = true;
    items().forEach((el) => {
      el.hidden = el.dataset.hidden === "1";
      tools(el);
    });
    refresh();
  };

  start.addEventListener("click", begin);
  addStart?.addEventListener("click", () => {
    addStart.closest("details")?.removeAttribute("open");
    begin();
    setGallery(true);
    bar.scrollIntoView({ block: "nearest" });
    galleryList.querySelector("button")?.focus();
  });
  galleryOpen.addEventListener("click", () => setGallery(gallery.hidden));

  document.getElementById("home-cancel").addEventListener("click", () => {
    before.forEach(({ el, wide, hidden }) => {
      home.append(el);
      el.classList.toggle("wide", wide);
      el.dataset.hidden = hidden || "";
    });
    stop();
  });

  document.getElementById("home-save").addEventListener("click", async (e) => {
    const save = e.currentTarget;
    const status = document.getElementById("home-status");
    const layout = items().map((el) => ({ id: el.dataset.id, hidden: el.dataset.hidden === "1", wide: el.classList.contains("wide") }));
    // A card added just now has nothing in it yet: reload to fill it in.
    const fresh = items().some((el) => el.dataset.hidden !== "1" && hiddenAtLoad.has(el.dataset.id));
    save.disabled = true;
    status.textContent = "Saving…";
    try {
      const res = await fetch("/home/layout", { method: "POST", credentials: "same-origin", body: new URLSearchParams({ layout: JSON.stringify(layout) }) });
      if (!res.ok) throw new Error();
      if (fresh) {
        location.reload();
        return;
      }
      status.textContent = "";
      stop();
    } catch {
      status.textContent = "Couldn't save. Try again.";
    }
    save.disabled = false;
  });

  home.addEventListener("dragstart", (e) => {
    if (!home.classList.contains("editing")) return;
    dragging = e.target.closest(".home-item");
    if (dragging) {
      dragging.classList.add("dragging");
      e.dataTransfer.effectAllowed = "move";
      e.dataTransfer.setData("text/plain", dragging.dataset.id);
    }
  });
  home.addEventListener("dragover", (e) => {
    if (!dragging) return;
    e.preventDefault();
    const over = e.target.closest(".home-item");
    if (!over || over === dragging) return;
    const box = over.getBoundingClientRect();
    const after = e.clientY > box.top + box.height / 2 || (Math.abs(e.clientY - (box.top + box.height / 2)) < box.height / 4 && e.clientX > box.left + box.width / 2);
    home.insertBefore(dragging, after ? over.nextElementSibling : over);
  });
  home.addEventListener("dragend", () => {
    dragging?.classList.remove("dragging");
    dragging = null;
    refresh();
  });
})();
