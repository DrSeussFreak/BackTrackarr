import AppKit
import SwiftUI

struct RootView: View {
    @ObservedObject var state = AppState.shared
    @StateObject private var search = SearchModel()

    var body: some View {
        VStack(spacing: 0) {
            if !state.needsSignIn && !state.server.isEmpty && state.me != nil {
                TopBar(search: search)
            }
            detail
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .overlay(SearchSuggestions(search: search), alignment: .topTrailing)
                .overlay(alignment: .bottom) {
                    if let n = state.notice {
                        FlashLine(text: n.text, bad: n.bad)
                            .background(RoundedRectangle(cornerRadius: 10).fill(Theme.panel))
                            .frame(maxWidth: 640)
                            .shadow(color: .black.opacity(0.25), radius: 12, y: 4)
                            .padding(20)
                            .onTapGesture { state.notice = nil }
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                            .id(n.id)
                    }
                }
                .animation(.easeOut(duration: 0.2), value: state.notice)
        }
        .background(Theme.bg)
        .foregroundColor(Theme.ink)
        .tint(Theme.accent)
    }

    @ViewBuilder private var detail: some View {
        if state.server.isEmpty {
            Welcome()
        } else if state.needsSignIn {
            SignInPane()
        } else if state.me == nil {
            if let problem = state.meError {
                ProblemView(message: problem) { Task { await state.loadMe() } }
            } else {
                LoadingView().task { await state.loadMe() }
            }
        } else if let top = state.stack.last {
            VStack(spacing: 0) {
                // A website page has its own bar, with Back in it.
                if case .web = top {} else { BackBar() }
                routeView(top).id(top)
            }
        } else {
            sectionView(state.section)
        }
    }

    @ViewBuilder private func sectionView(_ s: Section) -> some View {
        switch s {
        case .dashboard: DashboardView()
        case .history: HistoryView(initialSearch: "")
        case .nowPlaying: NowPlayingView()
        case .recs: RecsView()
        case .web: WebPage()
        case .native(let path): NativePage(path: path)
        }
    }

    @ViewBuilder private func routeView(_ r: Route) -> some View {
        switch r {
        case .title(let id): TitleView(id: id)
        case .show(let name): ShowView(show: name)
        case .season(let name, let n): SeasonView(show: name, season: n)
        case .history(let q): HistoryView(initialSearch: q)
        case .search(let q): SearchPageView(initial: q)
        case .native(let path): NativePage(path: path)
        case .web: WebPage()
        }
    }
}

/// The bar above an opened page, with the way back.
struct BackBar: View {
    @ObservedObject var state = AppState.shared
    var body: some View {
        HStack {
            Button { state.back() } label: {
                Label("Back", systemImage: "chevron.left")
            }
            .buttonStyle(GhostButtonStyle())
            .help("Go back (⌘[)")
            Spacer()
        }
        .padding(.horizontal, 24).padding(.vertical, 8)
        .background(Theme.bg)
    }
}

// MARK: Top bar, like header.top on the website

struct TopBar: View {
    @ObservedObject var state = AppState.shared
    @ObservedObject var search: SearchModel

    var body: some View {
        HStack(spacing: 12) {
            Button { state.select(.dashboard) } label: {
                Image(nsImage: NSApp.applicationIconImage).resizable().frame(width: 28, height: 28)
            }
            .buttonStyle(.plain)
            .help("BackTrackarr: Home")

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 2) {
                    ForEach(state.visibleTabs, id: \.self) { tab in
                        NavLink(title: tab.title, on: isOn(tab.section)) { state.select(tab.section) }
                            .contextMenu {
                                if let key = tab.key {
                                    Button("Hide \(tab.title)") { state.setSection(key, hidden: true) }
                                }
                            }
                            .help(tab.key == nil ? "" : "Right-click to hide \(tab.title)")
                    }
                }
                .padding(.vertical, 2)
            }
            .frame(minWidth: 120)

            SearchBox(search: search)
                .frame(minWidth: 120, idealWidth: 180, maxWidth: 180)
            PersonPicker()
                .frame(maxWidth: 140)
            AdminButton()
        }
        .padding(.horizontal, 20).padding(.vertical, 8)
        .background(Theme.panel.opacity(0.92))
        .overlay(Rectangle().fill(Theme.line).frame(height: 1), alignment: .bottom)
    }

    private func isOn(_ s: Section) -> Bool { state.section == s && state.stack.isEmpty }
}

/// A tab in the top bar: muted text, a soft pill when chosen.
private struct NavLink: View {
    let title: String
    let on: Bool
    let action: () -> Void
    @State private var hover = false
    var body: some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 14, weight: .medium))
                .foregroundColor(on || hover ? Theme.ink : Theme.muted)
                .padding(.horizontal, 10).padding(.vertical, 6)
                .background(Capsule().fill(on || hover ? Theme.bg : Color.clear))
                .overlay(Capsule().stroke(on ? Theme.line : Color.clear))
                .contentShape(Capsule())
                .fixedSize()
        }
        .buttonStyle(.plain)
        .onHover { hover = $0 }
        .accessibilityAddTraits(on ? .isSelected : [])
    }
}

/// The gear menu: the website's Admin menu, plus the app's own settings.
struct AdminButton: View {
    @ObservedObject var state = AppState.shared
    @State private var hover = false
    var body: some View {
        Button { popUp() } label: {
            HStack(spacing: 5) {
                Image(systemName: "gearshape").font(.system(size: 14))
                Text("Admin").font(.system(size: 14, weight: .medium))
                Image(systemName: "chevron.down").font(.system(size: 9, weight: .semibold))
            }
            .foregroundColor(isAdminPage || hover ? Theme.ink : Theme.muted)
            .padding(.horizontal, 10).padding(.vertical, 6)
            .background(Capsule().fill(isAdminPage || hover ? Theme.bg : Color.clear))
            .overlay(Capsule().stroke(isAdminPage ? Theme.line : Color.clear))
            .contentShape(Capsule())
            .fixedSize()
        }
        .buttonStyle(.plain)
        .onHover { hover = $0 }
        .help("Settings, imports and upkeep")
    }

    private var isAdminPage: Bool {
        guard state.stack.isEmpty, case .web(let path) = state.section else { return false }
        return adminGroups.contains { $0.1.contains { $0.path == path } }
    }

    private func popUp() {
        let menu = NSMenu()
        menu.autoenablesItems = false
        for (heading, places) in adminGroups {
            if !menu.items.isEmpty { menu.addItem(.separator()) }
            let h = NSMenuItem(title: heading.uppercased(), action: nil, keyEquivalent: "")
            h.isEnabled = false
            menu.addItem(h)
            for p in places {
                let item = NSMenuItem(title: p.title, action: #selector(MenuActions.openWeb(_:)), keyEquivalent: "")
                item.target = MenuActions.shared
                item.representedObject = p.path
                item.toolTip = p.note.isEmpty ? nil : p.note
                if !p.note.isEmpty {
                    let a = NSMutableAttributedString(string: p.title, attributes: [.font: NSFont.menuFont(ofSize: 0)])
                    a.append(NSAttributedString(string: "  " + p.note, attributes: [.font: NSFont.menuFont(ofSize: 11), .foregroundColor: NSColor.secondaryLabelColor]))
                    item.attributedTitle = a
                }
                if case .web(let path) = state.section, state.stack.isEmpty, path == p.path { item.state = .on }
                menu.addItem(item)
            }
        }
        // Sections: tick to show, untick to hide, as on the website's Appearance page.
        menu.addItem(.separator())
        let sections = NSMenuItem(title: "Sections", action: nil, keyEquivalent: "")
        let sub = NSMenu()
        sub.autoenablesItems = false
        let note = NSMenuItem(title: "Untick to hide. Nothing is deleted.", action: nil, keyEquivalent: "")
        note.isEnabled = false
        sub.addItem(note)
        for t in navTabs {
            guard let key = t.key else { continue }
            let item = NSMenuItem(title: t.title, action: #selector(MenuActions.toggleSection(_:)), keyEquivalent: "")
            item.target = MenuActions.shared
            item.representedObject = key
            item.state = state.isHidden(key) ? .off : .on
            sub.addItem(item)
        }
        sections.submenu = sub
        menu.addItem(sections)
        menu.addItem(.separator())
        let app = NSMenuItem(title: "THIS APP", action: nil, keyEquivalent: "")
        app.isEnabled = false
        menu.addItem(app)
        let yr = NSMenuItem(title: "Year in Review", action: #selector(MenuActions.year(_:)), keyEquivalent: "")
        yr.target = MenuActions.shared
        menu.addItem(yr)
        let np = NSMenuItem(title: "Now Playing", action: #selector(MenuActions.nowPlaying(_:)), keyEquivalent: "")
        np.target = MenuActions.shared
        menu.addItem(np)
        let notify = NSMenuItem(title: "Tell Me When a New Episode Is Ready", action: #selector(MenuActions.toggleNotify(_:)), keyEquivalent: "")
        notify.target = MenuActions.shared
        notify.state = state.notifyEnabled ? .on : .off
        menu.addItem(notify)
        let server = NSMenuItem(title: "Change Server… (\(state.serverHost))", action: #selector(MenuActions.changeServer(_:)), keyEquivalent: "")
        server.target = MenuActions.shared
        menu.addItem(server)
        menu.popUp(positioning: nil, at: NSEvent.mouseLocation, in: nil)
    }
}

@MainActor
final class MenuActions: NSObject {
    static let shared = MenuActions()
    @objc func openWeb(_ sender: NSMenuItem) {
        if let path = sender.representedObject as? String { AppState.shared.select(.web(path)) }
    }
    @objc func toggleSection(_ sender: NSMenuItem) {
        guard let key = sender.representedObject as? String else { return }
        AppState.shared.setSection(key, hidden: !AppState.shared.isHidden(key))
    }
    @objc func nowPlaying(_ sender: Any?) { AppState.shared.select(.nowPlaying) }
    @objc func year(_ sender: Any?) { AppState.shared.select(.native("/year")) }
    @objc func toggleNotify(_ sender: Any?) { AppState.shared.notifyEnabled.toggle() }
    @objc func changeServer(_ sender: Any?) { (NSApp.delegate as? AppDelegate)?.changeServer(nil) }
}

// MARK: Search, with suggestions as you type (like the website's nav search)

/// A search result: /api/search on the server.
struct SearchHit: Decodable, Hashable {
    let kind: String
    let title: String
    let year: Int?
    let sub: String?
    let id: Int?
    let show: String?
    let season: Int?
    let episode: Int?
    let plays: Int?
    let url: String?
    let label: String?
}

struct SearchReply: Decodable {
    let items: [SearchHit]?
}

@MainActor
final class SearchModel: ObservableObject {
    @Published var text = ""
    @Published var hits: [SearchHit] = []
    @Published var open = false
    @Published var busy = false
    @Published var problem: String?
    private var task: Task<Void, Never>?

    func changed() {
        task?.cancel()
        let q = text.trimmingCharacters(in: .whitespaces)
        guard q.count >= 2 else { hits = []; open = false; return }
        open = true
        busy = true
        task = Task {
            try? await Task.sleep(nanoseconds: 180_000_000)
            if Task.isCancelled { return }
            do {
                let r: SearchReply = try await API.shared.get("/api/search", [("q", q)])
                if Task.isCancelled { return }
                hits = r.items ?? []
                problem = nil
            } catch {
                if Task.isCancelled { return }
                hits = []
                problem = error.localizedDescription
            }
            busy = false
        }
    }

    func choose(_ h: SearchHit) {
        let state = AppState.shared
        close()
        switch h.kind {
        case "movie", "episode":
            if let id = h.id, id > 0 { state.open(.title(id)); return }
        case "show":
            state.open(.show(h.title)); return
        default: break
        }
        if let url = h.url, url.hasPrefix("/") { state.open(.web(url)) }
    }

    /// Every result, on the website's search page.
    func all() {
        let q = text.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { return }
        close()
        AppState.shared.open(.search(q))
    }

    func close() {
        task?.cancel()
        open = false
    }
}

struct SearchBox: View {
    @ObservedObject var state = AppState.shared
    @ObservedObject var search: SearchModel
    @FocusState private var focused: Bool

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "magnifyingglass").font(.system(size: 12)).foregroundColor(Theme.muted)
            TextField("Search", text: $search.text)
                .textFieldStyle(.plain)
                .font(.system(size: 14))
                .focused($focused)
                .onSubmit { search.all() }
                .onExitCommand { search.close(); focused = false }
            if !search.text.isEmpty {
                Button { search.text = ""; search.close() } label: {
                    Image(systemName: "xmark.circle.fill").foregroundColor(Theme.muted)
                }
                .buttonStyle(.plain).help("Clear the search")
            }
        }
        .padding(.horizontal, 12).padding(.vertical, 5)
        .background(Capsule().fill(focused ? Theme.panel : Theme.bg))
        .overlay(Capsule().stroke(focused ? Theme.accent.opacity(0.5) : Theme.line, lineWidth: focused ? 2 : 1))
        .onChange(of: search.text) { _ in search.changed() }
        .onChange(of: state.focusSearch) { _ in focused = true }
        .help("Search titles (⌘F)")
    }
}

/// The list under the search box.
struct SearchSuggestions: View {
    @ObservedObject var search: SearchModel

    var body: some View {
        if search.open {
            VStack(alignment: .leading, spacing: 0) {
                if search.hits.isEmpty {
                    HStack(spacing: 8) {
                        if search.busy { ProgressView().controlSize(.small) }
                        Text(search.busy ? "Searching…" : search.problem ?? "Nothing matches “\(search.text)”.")
                            .font(.system(size: 13)).foregroundColor(search.problem != nil && !search.busy ? Theme.warn : Theme.muted)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .padding(.horizontal, 12).padding(.vertical, 10)
                }
                ForEach(search.hits, id: \.self) { h in
                    Button { search.choose(h) } label: {
                        HStack(alignment: .firstTextBaseline, spacing: 8) {
                            Circle().fill(Theme.kindColor(h.kind)).frame(width: 7, height: 7)
                            VStack(alignment: .leading, spacing: 1) {
                                Text(h.title + (h.year.map { " (\($0))" } ?? "")).font(.system(size: 13, weight: .medium)).lineLimit(1)
                                Text([h.label ?? h.kind.capitalized, (h.plays ?? 0) > 0 ? "watched \(h.plays ?? 0)×" : ""].filter { !$0.isEmpty }.joined(separator: " · "))
                                    .font(.system(size: 11)).foregroundColor(Theme.muted).lineLimit(1)
                            }
                            Spacer(minLength: 0)
                        }
                        .padding(.horizontal, 10).padding(.vertical, 6)
                    }
                    .buttonStyle(RowButtonStyle())
                }
                Rectangle().fill(Theme.line).frame(height: 1).padding(.vertical, 4)
                Button { search.all() } label: {
                    HStack {
                        Text("All results for “\(search.text)”").font(.system(size: 13)).foregroundColor(Theme.accent)
                        Spacer()
                        Text("↩").font(.system(size: 12)).foregroundColor(Theme.muted)
                    }
                    .padding(.horizontal, 10).padding(.vertical, 6)
                }
                .buttonStyle(RowButtonStyle())
            }
            .padding(6)
            .frame(width: 320)
            .background(RoundedRectangle(cornerRadius: 10).fill(Theme.panel))
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
            .shadow(color: .black.opacity(0.18), radius: 15, x: 0, y: 10)
            .padding(.top, 2).padding(.trailing, 120)
        }
    }
}

/// Whose plays the pages show. People appear by their display names.
/// A button that pops up a real menu: SwiftUI's Menu flattens a custom label.
struct PersonPicker: View {
    @ObservedObject var state = AppState.shared

    var body: some View {
        Button { popUp() } label: {
            HStack(spacing: 8) {
                Image(systemName: state.viewer == .everyone ? "person.3.fill" : "person.crop.circle.fill")
                    .foregroundColor(Theme.accent)
                Text(state.viewerLabel).font(.system(size: 13, weight: .semibold)).lineLimit(1)
                Image(systemName: "chevron.down").font(.system(size: 9, weight: .semibold)).foregroundColor(Theme.muted)
            }
            .padding(.horizontal, 10).padding(.vertical, 5)
            .background(Capsule().fill(Theme.bg))
            .overlay(Capsule().stroke(Theme.line))
        }
        .buttonStyle(.plain)
        .help("Choose whose watching to show")
        .accessibilityLabel("Showing \(state.viewerLabel). Choose whose watching to show")
    }

    private func popUp() {
        let menu = NSMenu()
        func add(_ title: String, on: Bool, _ viewer: Viewer) {
            let item = NSMenuItem(title: title, action: #selector(ViewerChoice.choose(_:)), keyEquivalent: "")
            item.target = ViewerChoice.shared
            item.representedObject = ViewerBox(viewer)
            item.state = on ? .on : .off
            menu.addItem(item)
        }
        for p in state.people {
            add(p.shown + (p.name == state.mainPerson ? "  (main)" : ""), on: state.viewer == .person(p.name), .person(p.name))
        }
        if state.people.count > 1 {
            menu.addItem(.separator())
            add("Everyone", on: state.viewer == .everyone, .everyone)
        }
        if menu.items.isEmpty {
            let none = NSMenuItem(title: "Nobody has watched anything yet", action: nil, keyEquivalent: "")
            none.isEnabled = false
            menu.addItem(none)
        }
        menu.popUp(positioning: nil, at: NSEvent.mouseLocation, in: nil)
    }
}

final class ViewerBox: NSObject {
    let viewer: Viewer
    init(_ viewer: Viewer) { self.viewer = viewer }
}

@MainActor
final class ViewerChoice: NSObject {
    static let shared = ViewerChoice()
    @objc func choose(_ sender: NSMenuItem) {
        if let box = sender.representedObject as? ViewerBox { AppState.shared.viewer = box.viewer }
    }
}

// MARK: Website pages

struct WebPage: View {
    @ObservedObject var state = AppState.shared
    @ObservedObject var web = Web.shared

    /// Opened from a native page: Back returns to it.
    private var fromApp: Bool {
        if case .web = state.stack.last { return true }
        return false
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                if fromApp {
                    Button { state.back() } label: { Label("Back", systemImage: "chevron.left") }
                        .help("Go back (⌘[)")
                } else {
                    Button { web.webView.goBack() } label: { Image(systemName: "chevron.left") }
                        .help("Back a page on the website")
                    Button { web.webView.goForward() } label: { Image(systemName: "chevron.right") }
                        .help("Forward a page")
                }
                Button { web.reload() } label: { Image(systemName: "arrow.clockwise") }
                    .help("Reload (⌘R)")
                if web.loading {
                    ProgressView().controlSize(.small)
                    Text("Loading…").font(.system(size: 12)).foregroundColor(Theme.muted)
                }
                Spacer()
                Button {
                    if let url = web.webView.url { NSWorkspace.shared.open(url) }
                } label: { Label("Open in Browser", systemImage: "safari") }
                    .help("Open this page in your web browser")
            }
            .buttonStyle(GhostButtonStyle())
            .controlSize(.small)
            .padding(.horizontal, 24).padding(.vertical, 6)
            .background(Theme.bg)
            WebPane()
        }
    }
}

struct SignInPane: View {
    @ObservedObject var state = AppState.shared
    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 12) {
                Image(systemName: "lock.fill").foregroundColor(Theme.accent)
                VStack(alignment: .leading, spacing: 2) {
                    Text("Sign in to \(state.serverHost)").font(.system(size: 15, weight: .semibold))
                    Text(state.signInProblem
                         ? "You're signed in on the page, but the app couldn't use that sign-in. Try again, or check the server address."
                         : "This is your server's own sign-in page. The app never sees your password.")
                        .font(.system(size: 12)).foregroundColor(state.signInProblem ? Theme.warn : Theme.muted)
                }
                Spacer()
                if state.signInProblem {
                    Button("Try Again") { state.retrySignIn() }.buttonStyle(AccentButtonStyle())
                }
                Button("Change Server…") { (NSApp.delegate as? AppDelegate)?.changeServer(nil) }.buttonStyle(GhostButtonStyle())
            }
            .padding(14)
            .background(Theme.panel)
            .overlay(Rectangle().fill(Theme.line).frame(height: 1), alignment: .bottom)
            WebPane()
        }
    }
}

struct Welcome: View {
    var body: some View {
        VStack(spacing: 16) {
            Image(nsImage: NSApp.applicationIconImage).resizable().frame(width: 96, height: 96)
            Text("Welcome to BackTrackarr").font(.system(size: 24, weight: .bold))
            Text("Connect to your BackTrackarr server to see what you've watched.")
                .foregroundColor(Theme.muted)
            Button("Connect to Your Server…") { (NSApp.delegate as? AppDelegate)?.changeServer(nil) }
                .buttonStyle(AccentButtonStyle())
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}
