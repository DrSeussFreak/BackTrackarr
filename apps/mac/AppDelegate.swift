import AppKit
import SwiftUI

/// The window, the menus, and the menu-bar item.
@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate, NSMenuDelegate, NSMenuItemValidation {
    private var window: NSWindow!
    private var statusItem: NSStatusItem!
    private var upNext: UpNext?             // the last answer from /api/upnext, for the main person
    private var upNextNote = "Checking…"    // shown when there is no answer to show
    private var upNextTimer: Timer?
    private let state = AppState.shared

    func applicationDidFinishLaunching(_ note: Notification) {
        NSApp.appearance = NSAppearance(named: .darkAqua)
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

    func applicationShouldHandleReopen(_ app: NSApplication, hasVisibleWindows: Bool) -> Bool {
        if !hasVisibleWindows { window.makeKeyAndOrderFront(nil) }
        return true
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        sender.orderOut(nil) // keeps uploads, the menu-bar item and notifications going; Quit ends the app
        return false
    }

    // MARK: Continue watching, in the menu bar

    /// A menu-bar item listing what to watch next for the main person. The
    /// same check feeds the "ready to watch" notifications.
    private func setUpStatusItem() {
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        if let button = statusItem.button {
            if let image = NSImage(systemSymbolName: "play.tv", accessibilityDescription: "BackTrackarr: continue watching") {
                button.image = image
            } else {
                button.title = "BT"
            }
            button.toolTip = "BackTrackarr: continue watching"
        }
        let menu = NSMenu()
        menu.delegate = self
        menu.autoenablesItems = false
        statusItem.menu = menu
        rebuildUpNextMenu()
        refreshUpNext()
        upNextTimer = Timer.scheduledTimer(withTimeInterval: 15 * 60, repeats: true) { _ in
            Task { @MainActor in (NSApp.delegate as? AppDelegate)?.refreshUpNext() }
        }
    }

    func menuWillOpen(_ menu: NSMenu) {
        guard menu === statusItem?.menu else { return }
        rebuildUpNextMenu()
        refreshUpNext() // fresh for next time; the menu shows what it has now
    }

    func refreshUpNext() {
        guard !state.server.isEmpty else {
            upNextNote = "Enter your server's address in the BackTrackarr window."
            rebuildUpNextMenu()
            return
        }
        Task {
            do {
                let next: UpNext = try await API.shared.get("/api/upnext")
                upNext = next
                Notifier.shared.check(next)
            } catch APIError.signIn {
                upNextNote = "Open BackTrackarr and sign in."
            } catch {
                // A failed refresh keeps the last list; the note shows only when there is none.
                upNextNote = error.localizedDescription
            }
            rebuildUpNextMenu()
        }
    }

    private func rebuildUpNextMenu() {
        guard let menu = statusItem?.menu else { return }
        menu.removeAllItems()
        func heading(_ title: String) {
            if !menu.items.isEmpty { menu.addItem(.separator()) }
            let item = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            item.isEnabled = false
            menu.addItem(item)
        }
        func row(_ title: String, _ note: String, _ route: Route?) {
            let item = NSMenuItem(title: note.isEmpty ? title : title + "   " + note, action: #selector(openMenuRow(_:)), keyEquivalent: "")
            item.target = self
            item.representedObject = route.map { RouteBox($0) }
            menu.addItem(item)
        }
        if let data = upNext {
            let episodes = data.episodes ?? [], movies = data.movies ?? [], soon = data.comingSoon ?? []
            if !episodes.isEmpty {
                heading("Next episodes")
                for e in episodes.prefix(10) {
                    row(e.show + String(format: "  S%02dE%02d", e.season, e.episode), (e.more ?? 0) > 0 ? "+\(e.more ?? 0) more" : "",
                        .season(e.show, e.season))
                }
            }
            if !movies.isEmpty {
                heading("Sequels and prequels")
                for m in movies.prefix(8) {
                    row(m.title, m.kind ?? "", .history(m.after ?? m.title))
                }
            }
            if !soon.isEmpty {
                heading("Coming soon")
                let day = DateFormatter()
                day.dateFormat = "EEE d MMM"
                for s in soon.prefix(10) {
                    let when = day.string(from: Date(timeIntervalSince1970: TimeInterval(s.at)))
                    let detail = s.detail ?? ""
                    let route: Route? = s.kind == "episode" ? (s.season.map { .season(s.title, $0) } ?? .show(s.title)) : nil
                    row(s.title + (detail.isEmpty ? "" : "  " + detail), s.readyToWatch ? "ready to watch" : when, route)
                }
            }
            if episodes.isEmpty && movies.isEmpty && soon.isEmpty {
                heading("You're caught up, and nothing is due soon.")
            }
        } else {
            heading(upNextNote)
        }
        menu.addItem(.separator())
        let open = NSMenuItem(title: "Open BackTrackarr", action: #selector(openMenuRow(_:)), keyEquivalent: "")
        open.target = self
        menu.addItem(open)
        let again = NSMenuItem(title: "Refresh", action: #selector(refreshFromMenu(_:)), keyEquivalent: "")
        again.target = self
        menu.addItem(again)
    }

    @objc private func refreshFromMenu(_ sender: Any?) { refreshUpNext() }

    /// Shows the window and, for a row, the page it points to.
    @objc private func openMenuRow(_ sender: NSMenuItem) {
        showWindow()
        if let box = sender.representedObject as? RouteBox, !state.server.isEmpty {
            state.open(box.route)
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
                upNext = nil
                upNextNote = "Checking…"
                state.serverChanged()
                return
            }
            alert.informativeText = "Enter a full address, such as https://example.com"
        }
    }

    @objc func goHome(_ sender: Any?) { state.select(.dashboard) }
    @objc func goHistory(_ sender: Any?) { state.select(.history) }
    @objc func goNowPlaying(_ sender: Any?) { state.select(.nowPlaying) }
    @objc func goRecs(_ sender: Any?) { state.select(.recs) }
    @objc func reloadPage(_ sender: Any?) { state.reload() }
    @objc func goBackPage(_ sender: Any?) { state.back() }
    @objc func goForwardPage(_ sender: Any?) { if state.showingWeb { Web.shared.webView.goForward() } }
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
            item("Dashboard", #selector(goHome(_:)), "1"),
            item("History", #selector(goHistory(_:)), "2"),
            item("Now Playing", #selector(goNowPlaying(_:)), "3"),
            item("For You", #selector(goRecs(_:)), "4"),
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
