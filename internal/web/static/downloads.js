// Downloads: who has downloaded what in Frontarr's apps, from /api/offline.
// Totals, people, devices and every download, with search and filters, and
// Remove for one, a person, a device or everything. Each removal asks first.
(() => {
  const root = document.getElementById("dl");
  if (!root) return;
  const body = document.getElementById("dl-body"), msg = document.getElementById("dl-msg");
  const pickPerson = document.getElementById("dl-person"), pickDevice = document.getElementById("dl-device");
  const pickStatus = document.getElementById("dl-status"), box = document.getElementById("dl-q"), removed = document.getElementById("dl-removed");
  const f = { q: "", person: "", device: "", status: "", removed: "" };
  const appName = { android: "Android app", mac: "Mac app", ios: "iPhone or iPad app", web: "Browser" };
  let turn = 0, timer = 0;

  const el = (tag, props, ...kids) => {
    const e = document.createElement(tag);
    Object.assign(e, props || {});
    e.append(...kids.flat().filter((k) => k !== null && k !== undefined && k !== false && k !== ""));
    return e;
  };
  const plural = (n, one, many) => n + " " + (n === 1 ? one : many || one + "s");
  const size = (n) => !n ? "" : n >= 1e9 ? (n / 1e9).toFixed(1) + " GB" : Math.max(1, Math.round(n / 1e6)) + " MB";
  const ago = (t) => {
    if (!t) return "never";
    const s = Math.max(0, Date.now() / 1000 - t);
    if (s < 90) return "just now";
    if (s < 3600) return Math.round(s / 60) + " minutes ago";
    if (s < 86400 * 2) return plural(Math.round(s / 3600), "hour") + " ago";
    return plural(Math.round(s / 86400), "day") + " ago";
  };
  const say = (text, bad) => {
    msg.textContent = text; msg.hidden = !text;
    msg.classList.toggle("alert", !!bad);
    clearTimeout(say.t); say.t = setTimeout(() => { msg.hidden = true; }, 8000);
  };
  const call = async (path, data) => {
    const r = await fetch(path, data === undefined ? { headers: { Accept: "application/json" }, credentials: "same-origin" }
      : { method: "POST", headers: { Accept: "application/json", "Content-Type": "application/json" }, credentials: "same-origin", body: JSON.stringify(data) });
    let out = {};
    try { out = await r.json(); } catch { /* not JSON */ }
    if (!r.ok) throw new Error(out.error || out.message || "That didn't work (" + r.status + ").");
    return out;
  };
  // act sends a remove, keep or stop, after asking when sure is set.
  const act = (what, pick, sure) => async (e) => {
    if (sure && !confirm(sure)) return;
    const b = e.currentTarget; b.disabled = true;
    try { const r = await call("/api/offline/" + what, pick); say(r.message || "Done."); }
    catch (err) { say(err.message, true); }
    finally { b.disabled = false; }
    load();
  };
  const btn = (text, onclick, cls) => el("button", { type: "button", className: cls || "ghost small", onclick }, text);
  const line = (...parts) => parts.filter(Boolean).join(" · ");
  const fill = (sel, opts, v) => sel.replaceChildren(...opts.map(([val, text]) => el("option", { value: val, selected: val === v }, text)));

  async function load() {
    const my = ++turn, p = new URLSearchParams(Object.entries(f).filter((x) => x[1]));
    let d;
    try { d = await call("/api/offline" + (p.size ? "?" + p : "")); }
    catch (e) { if (my === turn) body.replaceChildren(el("p", { className: "bad" }, e.message)); return; }
    if (my !== turn) return;
    const ev = d.everyone, t = d.total, whose = ev ? "everyone's" : "your";
    const gone = (n, b) => plural(n, "download") + (b ? ", " + size(b) : "");
    const state = (x) => x.status === "removed" ? ["Removed", "muted"] : x.removing ? ["Waiting for the device", "warn"]
      : x.status === "done" ? [x.app === "web" ? "Saved" : "Downloaded", "ok"] : x.status === "failed" ? ["Failed", "bad"] : ["Downloading", ""];

    const person = (g) => el("li", { className: f.person === g.id ? "on" : "" },
      el("div", { className: "dl-what" }, el("b", {}, g.name + (g.owner ? " (owner)" : "")),
        el("span", { className: "muted small" }, line(plural(g.files, "download"), size(g.bytes), plural(g.devices, "device"),
          g.removing && g.removing + " waiting to be removed", g.allowed === false && "downloads turned off"))),
      btn(f.person === g.id ? "Show everyone" : "Show only theirs", () => { f.person = f.person === g.id ? "" : g.id; f.device = ""; load(); }),
      btn("Remove all of theirs", act("remove", { person: g.id }, "Remove everything " + g.name + " has downloaded, on all their devices? " + gone(g.files, g.bytes) + ". Each device deletes its files the next time it opens Frontarr. Nothing is removed from Plex.")),
      d.can_stop && !g.owner && (g.allowed === false
        ? btn("Let them download again", act("stop", { person: g.id, stop: false }))
        : btn("Stop them downloading", act("stop", { person: g.id, stop: true }, "Stop " + g.name + " downloading? They can still watch. What they have already stays until you remove it."))));

    const device = (g) => el("li", { className: f.device === g.id ? "on" : "" },
      el("div", { className: "dl-what" }, el("b", {}, g.name),
        el("span", { className: "muted small" }, line(ev && g.person, appName[g.app] || g.app, plural(g.files, "download"), size(g.bytes), "last checked in " + ago(g.last_seen)))),
      btn(f.device === g.id ? "Show every device" : "Show only this device", () => { f.device = f.device === g.id ? "" : g.id; f.person = ""; load(); }),
      btn("Remove everything on it", act("remove", { device: g.id }, "Remove everything on " + g.name + "? " + gone(g.files, g.bytes) + ". It deletes its files the next time it opens Frontarr. Nothing is removed from Plex.")));

    const item = (x) => {
      const [label, cls] = state(x);
      return el("li", {},
        el("div", { className: "dl-what" }, el("b", {}, x.title || "A title"),
          el("span", { className: "muted small" }, line(ev && x.name, x.device_name, x.converted ? "Smaller copy" : "Original", size(x.size),
            x.status === "removed" ? "removed " + ago(x.updated) : "started " + ago(x.started))),
          x.removing && el("span", { className: "muted small" }, (x.app === "web"
            ? "A browser saved this file on their computer. They'll be asked to delete it when they next open Frontarr there. "
            : "It's deleted the next time " + x.device_name + " opens Frontarr. ") + "Last checked in " + ago(x.last_seen) + (x.remove_by ? " · asked by " + x.remove_by : "") + ".")),
        el("span", { className: "dl-state " + cls }, label),
        x.status === "removed" ? null : x.removing
          ? btn("Keep it after all", act("keep", { id: x.id }))
          : btn("Remove", act("remove", { id: x.id }, "Remove \u201c" + x.title + "\u201d from " + x.device_name + (ev ? " (" + x.name + ")" : "") + "? The file is deleted there the next time it opens Frontarr. It stays in Plex.")));
    };

    const narrowed = f.q || f.person || f.device || f.status;
    const cards = t.files ? el("div", { className: "cards" },
      [["Downloads", t.files], ["Space", size(t.bytes) || "0 MB"], ev && ["People", t.people], ["Devices", t.devices], ["Waiting to be removed", t.removing]]
        .filter(Boolean).map(([k, v]) => el("div", { className: "card" }, el("div", { className: "k" }, k), el("div", { className: "v" }, String(v))))) : null;
    body.replaceChildren(...[
      cards || el("p", { className: "panel muted" }, ev ? "Nobody has downloaded anything yet." : "You haven't downloaded anything in Frontarr's apps yet."),
      t.files > 0 && el("p", { className: "row" }, btn(ev ? "Remove everything, everywhere" : "Remove all my downloads",
        act("remove", { all: true }, "Remove ALL of " + whose + " downloads, on every device? " + gone(t.files, t.bytes) + ". Each device deletes its files the next time it opens Frontarr. Nothing is removed from Plex."), "danger")),
      ev && d.people.length > 0 && el("section", { className: "panel" }, el("h2", {}, "People"), el("ul", { className: "dl-list" }, d.people.map(person))),
      d.devices.length > 0 && el("section", { className: "panel" }, el("h2", {}, "Devices"), el("ul", { className: "dl-list" }, d.devices.map(device))),
      el("section", { className: "panel" }, el("h2", {}, "Downloads" + (narrowed ? " (" + d.items.length + " shown)" : "")),
        d.items.length ? el("ul", { className: "dl-list" }, d.items.map(item)) : el("p", { className: "muted" }, narrowed ? "Nothing matches." : "Nothing here.")),
    ].filter(Boolean));
    // The pick lists follow who and what there is.
    fill(pickPerson, [["", "Everyone"], ...d.people.map((g) => [g.id, g.name])], f.person);
    fill(pickDevice, [["", "Every device"], ...d.devices.map((g) => [g.id, g.name + (ev && g.person ? " (" + g.person + ")" : "")])], f.device);
  }

  pickPerson.addEventListener("change", () => { f.person = pickPerson.value; load(); });
  pickDevice.addEventListener("change", () => { f.device = pickDevice.value; load(); });
  pickStatus.addEventListener("change", () => { f.status = pickStatus.value; load(); });
  removed.addEventListener("change", () => { f.removed = removed.checked ? "1" : ""; load(); });
  box.addEventListener("input", () => { clearTimeout(timer); timer = setTimeout(() => { f.q = box.value.trim(); load(); }, 250); });
  document.addEventListener("visibilitychange", () => { if (!document.hidden) load(); });
  setInterval(() => { if (!document.hidden) load(); }, 60000);
  load();
})();
