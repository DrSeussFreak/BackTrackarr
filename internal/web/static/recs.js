// Recommendations: ask before anything is sent to Claude.
(() => {
  const form = document.getElementById("rec-form");
  if (!form) return;
  form.addEventListener("submit", (e) => {
    const allow = form.querySelector("[name=allow_claude]");
    if (!allow || !allow.checked) return;
    const ok = confirm("This request may use Claude.\n\nYour titles and ratings will be sent to Anthropic, and it uses your Anthropic API credit.\n\nContinue?");
    if (!ok) e.preventDefault();
  });
})();

// How many requests a target takes, said before it's sent.
(() => {
  const count = document.getElementById("rec-count");
  const out = document.getElementById("rec-estimate");
  if (!count || !out) return;
  const per = Number(out.dataset.batch) || 20;
  const show = () => {
    const n = Math.min(Math.max(Number(count.value) || 0, 0), Number(count.max) || 500);
    const calls = Math.max(Math.ceil(n / per), 1);
    out.textContent = calls <= 1
      ? "That takes about one request. New titles appear below as they arrive."
      : `That takes about ${calls} requests to the service, one after another, and keeps filling in the background. New titles appear below as they arrive.`;
  };
  count.addEventListener("input", show);
  show();
})();

// The list: tick several titles, and remember where movies and shows go.
(() => {
  const bulk = document.getElementById("rec-bulk");
  if (!bulk) return;
  const boxes = () => [...document.querySelectorAll('input[name=id][form=rec-bulk]')];
  const all = document.getElementById("rec-all");
  const picked = document.getElementById("rec-picked");
  const count = () => {
    const n = boxes().filter((b) => b.checked).length;
    picked.textContent = n ? `${n} selected` : "";
    if (all) all.checked = n > 0 && n === boxes().length;
  };
  if (all) all.addEventListener("change", () => { boxes().forEach((b) => { b.checked = all.checked; }); count(); });
  document.addEventListener("change", (e) => { if (e.target.matches && e.target.matches("input[name=id][form=rec-bulk]")) count(); });
  bulk.addEventListener("submit", (e) => {
    const n = boxes().filter((b) => b.checked).length;
    if (!n) { e.preventDefault(); picked.textContent = "Tick at least one title first."; return; }
    const what = e.submitter && e.submitter.value;
    if (what === "ignore" && !confirm(`Ignore ${n === 1 ? "this title? It" : n + " titles? They"} won't be recommended again. You can restore ${n === 1 ? "it" : "them"} under “Set aside”.`)) e.preventDefault();
    if (what === "watched" && !confirm(`Mark ${n === 1 ? "1 title" : n + " titles"} as already watched? Movies are recorded as watched now.`)) e.preventDefault();
  });
  // Changing where movies or shows go saves it, and moves each row's picker.
  bulk.querySelectorAll("select.rec-default").forEach((sel) => {
    sel.addEventListener("change", () => {
      const kind = sel.name === "movie_instance" ? "movie" : "show";
      document.querySelectorAll(`select.rec-to[data-kind=${kind}]`).forEach((row) => { row.value = sel.value; });
      fetch("/recs/defaults", { method: "POST", credentials: "same-origin", body: new URLSearchParams({ [sel.name]: sel.value }) }).catch(() => {});
    });
  });
})();
