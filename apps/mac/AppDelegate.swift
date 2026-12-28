import AppKit
import SwiftUI

/// The window, the menus, and the menu-bar item.
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate, NSMenuDelegate, NSMenuItemValidation {
    private var window: NSWindow!
    private var statusItem: NSStatusItem!
    private let state = AppState.shared

    func applicationDidFinishLaunching(_ note: Notification) {
        WhatsNew.shared.check() // before the window saves its place, which tells an update from a new install
        buildMenu()

        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1280, height: 860),
                          styleMask: [.titled, .closable, .miniaturizable, .resizable],
                          backing: .buffered, defer: false)
        window.title = "BackTrackarr"
        window.minSize = NSSize(width: 820, height: 540)
        window.backgroundColor = Theme.nsBackground
        window.contentView = NSHostingView(rootView: RootView())
        window.delegate = self
        window.center()
        window.setFrameAutosaveName("BackTrackarrMain")
        window.makeKeyAndOrderFront(nil)
        Web.shared.window = window
        NSApp.activate(ignoringOtherApps: true)

        Notifier.shared.start()
        if state.server.isEmpty { changeServer(nil) }
        setUpStatusItem()
    }

    func showWindow() {
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    /// Back to the front: sections may have been hidden or shown elsewhere.
    func applicationDidBecomeActive(_ note: Notification) {
        state.refreshHidden()
    }

    func applicationShouldHandleReopen(_ app: NSApplication, hasVisibleWindows: Bool) -> Bool {
        if !hasVisibleWindows { window.makeKeyAndOrderFront(nil) }
        return true
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        sender.orderOut(nil) // keeps uploads, the menu-bar item and notifications going; Quit ends the app
        return false
    }

    // MARK: The menu-bar item

    /// A menu-bar item with Now playing, Up next, Coming soon (the next two
    /// days) and totals, for the main person. Feed keeps it fresh, and the
    /// same data goes to the desktop widgets.
    private func setUpStatusItem() {
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        statusItem.button?.toolTip = "BackTrackarr"
        let menu = NSMenu()
        menu.delegate = self
        menu.autoenablesItems = false
        statusItem.menu = menu
        Feed.shared.changed = { [weak self] in self?.rebuildStatusMenu() }
        rebuildStatusMenu()
        Feed.shared.start()
    }

    func menuWillOpen(_ menu: NSMenu) {
        guard menu === statusItem?.menu else { return }
        rebuildStatusMenu()
        Feed.shared.refresh() // the menu updates itself when the answer comes
    }

    /// Kept for callers from before the feed: a full refresh.
    func refreshUpNext() { Feed.shared.refresh() }

    private func updateStatusButton(_ snap: WidgetSnapshot) {
        guard let button = statusItem?.button else { return }
        let playing = snap.playing.filter { !$0.paused }.count
        let symbol = playing > 0 ? "play.tv.fill" : "play.tv"
        button.image = NSImage(systemSymbolName: symbol, accessibilityDescription: "BackTrackarr")
        button.imagePosition = .imageLeading
        button.title = playing > 0 ? " \(playing)" : ""
        button.toolTip = playing > 0 ? "BackTrackarr: \(playing) playing now" : "BackTrackarr: up next and coming soon"
        if button.image == nil { button.title = "BT" }
    }

    private func rebuildStatusMenu() {
        guard let menu = statusItem?.menu else { return }
        let snap = Feed.shared.snapshot
        updateStatusButton(snap)
        menu.removeAllItems()

        func heading(_ title: String, _ symbol: String) {
            if !menu.items.isEmpty { menu.addItem(.separator()) }
            let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            item.isEnabled = false
            item.image = NSImage(systemSymbolName: symbol, accessibilityDescription: nil)
            item.attributedTitle = NSAttributedString(string: title.uppercased(), attributes: [
                .font: NSFont.systemFont(ofSize: 11, weight: .semibold), .foregroundColor: NSColor.secondaryLabelColor])
            menu.addItem(item)
        }
        func row(_ title: String, _ note: String, _ link: URL?) {
            let item = NSMenuItem(title: title, action: link == nil ? nil : #selector(openLinkRow(_:)), keyEquivalent: "")
            item.target = self
            item.representedObject = link
            item.isEnabled = link != nil
            let a = NSMutableAttributedString(string: title, attributes: [.font: NSFont.menuFont(ofSize: 0)])
            if !note.isEmpty {
                a.append(NSAttributedString(string: "   " + note, attributes: [
                    .font: NSFont.menuFont(ofSize: 11), .foregroundColor: NSColor.secondaryLabelColor]))
            }
            item.attributedTitle = a
            menu.addItem(item)
        }
        func note(_ text: String) {
            let item = NSMenuItem(title: text, action: nil, keyEquivalent: "")
            item.isEnabled = false
            menu.addItem(item)
        }

        if snap.updated == nil {
            heading("BackTrackarr", "play.tv")
            note(snap.problem ?? "Checking…")
        } else {
            heading("Now playing", "play.circle")
            if snap.playing.isEmpty { note("Nobody is watching right now") }
            for p in snap.playing.prefix(5) {
                row((p.paused ? "⏸ " : "▶ ") + p.title, "\(p.subtitle) · \(p.user) · \(Int((p.progress * 100).rounded()))%",
                    p.mediaID.map { AppLink.title($0) } ?? AppLink.nowPlaying)
            }

            heading("Up next" + (snap.person.isEmpty ? "" : " for " + snap.person), "list.bullet")
            if snap.upNext.isEmpty { note("You're caught up") }
            for e in snap.upNext.prefix(8) {
                row(e.show + "  " + e.code, [e.title, e.more > 0 ? "+\(e.more) more" : ""].filter { !$0.isEmpty }.joined(separator: " · "),
                    AppLink.season(e.show, e.season))
            }

            let soon = snap.soonTwoDays
            heading("Coming soon · next 2 days", "calendar")
            if soon.isEmpty { note("Nothing due in the next two days") }
            for s in soon.prefix(8) {
                row(s.title + (s.detail.isEmpty ? "" : "  " + s.detail), Ago.soon(s),
                    s.kind == "episode" ? (s.season.map { AppLink.season(s.title, $0) } ?? AppLink.show(s.title)) : AppLink.calendar)
            }

            if let st = snap.stats {
                heading("Stats", "chart.bar")
                row(Fmt.plural(st.plays, "play"), "\(Fmt.count(st.thisYear)) this year", AppLink.home)
                row(Fmt.plural(st.movies, "movie") + " · " + Fmt.plural(st.episodes, "episode"), Fmt.hours(st.hours * 3600) + " watched", AppLink.home)
            }

            menu.addItem(.separator())
            if let problem = snap.problem {
                note("⚠︎ " + problem)
                note("Showing what was there " + Ago.text(snap.updated))
            } else {
                note("Updated " + Ago.text(snap.updated))
            }
        }

        menu.addItem(.separator())
        let open = NSMenuItem(title: "Open BackTrackarr", action: #selector(openLinkRow(_:)), keyEquivalent: "o")
        open.target = self
        menu.addItem(open)
        let again = NSMenuItem(title: "Refresh", action: #selector(refreshFromMenu(_:)), keyEquivalent: "r")
        again.target = self
        menu.addItem(again)
    }

    @objc private func refreshFromMenu(_ sender: Any?) { Feed.shared.refresh() }

    /// Shows the window and, for a row, the page it points to.
    @objc private func openLinkRow(_ sender: NSMenuItem) {
        if let url = sender.representedObject as? URL { openAppLink(url) } else { showWindow() }
    }

    // MARK: backtrackarr:// links (widgets and the menu-bar item)

    func application(_ application: NSApplication, open urls: [URL]) {
        for url in urls where url.scheme == AppLink.scheme { openAppLink(url) }
    }

    func openAppLink(_ url: URL) {
        showWindow()
        guard !state.server.isEmpty else { return }
        let q = Dictionary(URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems?.map { ($0.name, $0.value ?? "") } ?? [],
                           uniquingKeysWith: { a, _ in a })
        switch url.host ?? "" {
        case "now-playing": state.select(.nowPlaying)
        case "calendar": state.select(.native("/calendar"))
        case "history": state.select(.history)
        case "season":
            if let show = q["show"], let s = q["s"].flatMap(Int.init) { state.select(.dashboard); state.open(.season(show, s)) }
        case "show":
            if let show = q["show"] { state.select(.dashboard); state.open(.show(show)) }
        case "title":
            if let id = q["id"].flatMap(Int.init) { state.select(.dashboard); state.open(.title(id)) }
        default: state.select(.dashboard)
        }
    }

    // MARK: Menu actions

    private static func normalize(_ raw: String) -> String? {
        var v = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        while v.hasSuffix("/") { v.removeLast() }
        if v.isEmpty { return nil }
        if !v.contains("://") { v = "https://" + v }
        guard let u = URL(string: v), u.host != nil, ["http", "https"].contains(u.scheme?.lowercased() ?? "") else { return nil }
        return v
    }

    @objc func changeServer(_ sender: Any?) {
        let alert = NSAlert()
        alert.messageText = "BackTrackarr server"
        alert.informativeText = "Enter the address you use to open BackTrackarr."
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 340, height: 24))
        field.placeholderString = "https://backtrackarr.example.com"
        field.stringValue = state.server
        alert.accessoryView = field
        alert.addButton(withTitle: "Connect")
        alert.addButton(withTitle: state.server.isEmpty ? "Quit" : "Cancel")
        alert.window.initialFirstResponder = field
        while true {
            guard alert.runModal() == .alertFirstButtonReturn else {
                if state.server.isEmpty { NSApp.terminate(nil) }
                return
            }
            if let address = Self.normalize(field.stringValue) {
                state.server = address
                state.serverChanged()
                Feed.shared.reset()
                return
            }
            alert.informativeText = "Enter a full address, such as https://example.com"
        }
    }

    @objc func goHome(_ sender: Any?) { state.select(.dashboard) }
    @objc func goHistory(_ sender: Any?) { state.select(.history) }
    @objc func goNowPlaying(_ sender: Any?) { state.select(.nowPlaying) }
    @objc func goRecs(_ sender: Any?) { state.select(.recs) }
    @objc func goWatchlist(_ sender: Any?) { state.select(.native("/watchlist")) }
    @objc func goCalendar(_ sender: Any?) { state.select(.native("/calendar")) }
    @objc func goYear(_ sender: Any?) { state.select(.native("/year")) }
    @objc func findTitle(_ sender: Any?) { showWindow(); state.focusSearch += 1 }
    @objc func reloadPage(_ sender: Any?) { state.reload() }
    @objc func goBackPage(_ sender: Any?) { state.back() }
    @objc func goForwardPage(_ sender: Any?) { if state.showingWeb { Web.shared.webView.goForward() } }
    @objc func showWhatsNew(_ sender: Any?) {
        showWindow()
        WhatsNew.shared.showAll()
    }
    @objc func toggleNotifications(_ sender: NSMenuItem) { state.notifyEnabled.toggle() }

    func validateMenuItem(_ item: NSMenuItem) -> Bool {
        if item.action == #selector(toggleNotifications(_:)) { item.state = state.notifyEnabled ? .on : .off }
        return true
    }

    private func buildMenu() {
        let main = NSMenu()
        func add(_ title: String, _ items: [NSMenuItem]) -> NSMenu {
            let holder = NSMenuItem()
            let menu = NSMenu(title: title)
            items.forEach(menu.addItem)
            holder.submenu = menu
            main.addItem(holder)
            return menu
        }
        func item(_ title: String, _ action: Selector, _ key: String, _ mods: NSEvent.ModifierFlags = .command) -> NSMenuItem {
            let i = NSMenuItem(title: title, action: action, keyEquivalent: key)
            i.keyEquivalentModifierMask = mods
            return i
        }
        _ = add("BackTrackarr", [
            item("About BackTrackarr", #selector(NSApplication.orderFrontStandardAboutPanel(_:)), ""),
            item("What's New", #selector(showWhatsNew(_:)), ""),
            .separator(),
            item("Change Server…", #selector(changeServer(_:)), ","),
            item("Notify When a New Episode Is Ready", #selector(toggleNotifications(_:)), ""),
            .separator(),
            item("Hide BackTrackarr", #selector(NSApplication.hide(_:)), "h"),
            item("Quit BackTrackarr", #selector(NSApplication.terminate(_:)), "q"),
        ])
        _ = add("Edit", [
            item("Undo", Selector(("undo:")), "z"),
            item("Redo", Selector(("redo:")), "Z", [.command, .shift]),
            .separator(),
            item("Cut", #selector(NSText.cut(_:)), "x"),
            item("Copy", #selector(NSText.copy(_:)), "c"),
            item("Paste", #selector(NSText.paste(_:)), "v"),
            item("Select All", #selector(NSText.selectAll(_:)), "a"),
        ])
        _ = add("View", [
            item("Reload", #selector(reloadPage(_:)), "r"),
            .separator(),
            item("Enter Full Screen", #selector(NSWindow.toggleFullScreen(_:)), "f", [.command, .control]),
        ])
        _ = add("Go", [
            item("Back", #selector(goBackPage(_:)), "["),
            item("Forward", #selector(goForwardPage(_:)), "]"),
            .separator(),
            item("Home", #selector(goHome(_:)), "1"),
            item("History", #selector(goHistory(_:)), "2"),
            item("Watchlist", #selector(goWatchlist(_:)), "3"),
            item("Calendar", #selector(goCalendar(_:)), "4"),
            item("For You", #selector(goRecs(_:)), "5"),
            item("Now Playing", #selector(goNowPlaying(_:)), "6"),
            item("Year in Review", #selector(goYear(_:)), "7"),
            .separator(),
            item("Search…", #selector(findTitle(_:)), "f"),
        ])
        let windowMenu = add("Window", [
            item("Minimize", #selector(NSWindow.performMiniaturize(_:)), "m"),
            item("Close", #selector(NSWindow.performClose(_:)), "w"),
        ])
        NSApp.windowsMenu = windowMenu
        NSApp.mainMenu = main
    }
}

/// Carries a Route in a menu item.
final class RouteBox: NSObject {
    let route: Route
    init(_ route: Route) { self.route = route }
}
