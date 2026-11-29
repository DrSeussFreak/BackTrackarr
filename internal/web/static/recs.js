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
