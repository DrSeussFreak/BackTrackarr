// BackTrackarr service worker: lets the app be installed and shows a
// friendly page when the server can't be reached.
//
// It only ever stores public files from /static/. Pages, API answers and
// anything else that needs signing in always come from the server and are
// never written to the cache.
const CACHE = "bt-shell-v1";
const SHELL = ["/static/offline.html", "/static/app.css", "/static/favicon.svg", "/static/icon-192.png", "/static/logo-512.png"];

self.addEventListener("install", (event) => {
  event.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

function isShellFile(url) {
  return url.origin === self.location.origin && url.pathname.startsWith("/static/");
}

self.addEventListener("fetch", (event) => {
  const req = event.request;
  if (req.method !== "GET") return; // forms and API writes go straight through
  const url = new URL(req.url);

  // Pages: always from the network. Offline, show the offline page instead.
  if (req.mode === "navigate") {
    event.respondWith(fetch(req).catch(() => caches.match("/static/offline.html")));
    return;
  }

  // Public static files: answer from the cache, refresh it in the background.
  if (isShellFile(url)) {
    event.respondWith(
      caches.open(CACHE).then((cache) =>
        cache.match(req).then((hit) => {
          const fresh = fetch(req).then((res) => {
            if (res.ok && res.type === "basic") cache.put(req, res.clone());
            return res;
          }).catch(() => hit);
          return hit || fresh;
        })
      )
    );
  }
  // Everything else (/api/, /art/, pages' data) is left to the browser:
  // never cached here.
});
