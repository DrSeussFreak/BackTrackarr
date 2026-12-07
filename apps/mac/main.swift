import AppKit

// A native client for a self-hosted BackTrackarr server. The core pages are
// native; every other page is the website, shown inside the app.
MainActor.assumeIsolated {
    let app = NSApplication.shared
    let delegate = AppDelegate()
    app.delegate = delegate
    app.setActivationPolicy(.regular)
    app.run()
}
