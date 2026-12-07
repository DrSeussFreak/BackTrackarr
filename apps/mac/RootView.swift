import AppKit
import SwiftUI

/// A website page in the sidebar.
struct WebPlace: Hashable {
    let title: String
    let path: String
    let icon: String
}

let websitePlaces: [WebPlace] = [
    WebPlace(title: "Streaming", path: "/streaming", icon: "dot.radiowaves.left.and.right"),
    WebPlace(title: "Library", path: "/library", icon: "books.vertical"),
    WebPlace(title: "Comics", path: "/comics", icon: "square.stack"),
    WebPlace(title: "Books", path: "/books", icon: "book"),
    WebPlace(title: "Games", path: "/games", icon: "gamecontroller"),
    WebPlace(title: "Sync", path: "/sync", icon: "arrow.triangle.2.circlepath"),
    WebPlace(title: "Setup", path: "/setup", icon: "wrench.and.screwdriver"),
    WebPlace(title: "Import", path: "/import", icon: "square.and.arrow.down"),
    WebPlace(title: "Auto-delete", path: "/autodelete", icon: "trash"),
    WebPlace(title: "Jobs", path: "/jobs", icon: "list.bullet.rectangle"),
    WebPlace(title: "Health", path: "/health", icon: "heart.text.square"),
    WebPlace(title: "Connections", path: "/connections", icon: "link"),
    WebPlace(title: "Settings", path: "/settings", icon: "gearshape"),
    WebPlace(title: "Notifications", path: "/notifications", icon: "bell"),
    WebPlace(title: "Security", path: "/security", icon: "lock.shield"),
]

struct RootView: View {
    @ObservedObject var state = AppState.shared

    var body: some View {
        HStack(spacing: 0) {
            if !state.needsSignIn && !state.server.isEmpty {
                Sidebar()
                    .frame(width: 224)
                Rectangle().fill(Theme.line).frame(width: 1)
            }
            detail
                .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
        .background(Theme.bg)
        .foregroundColor(Theme.ink)
        .preferredColorScheme(.dark)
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
                BackBar()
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
        }
    }

    @ViewBuilder private func routeView(_ r: Route) -> some View {
        switch r {
        case .title(let id): TitleView(id: id)
        case .show(let name): ShowView(show: name)
        case .season(let name, let n): SeasonView(show: name, season: n)
        case .history(let q): HistoryView(initialSearch: q)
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
        .padding(.horizontal, 20).padding(.vertical, 10)
        .background(Theme.bg)
        .overlay(Rectangle().fill(Theme.line).frame(height: 1), alignment: .bottom)
    }
}

// MARK: Sidebar

struct Sidebar: View {
    @ObservedObject var state = AppState.shared

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Image(nsImage: NSApp.applicationIconImage).resizable().frame(width: 26, height: 26)
                Text("BackTrackarr").font(.system(size: 15, weight: .bold))
            }
            .padding(.horizontal, 16).padding(.top, 14).padding(.bottom, 12)

            PersonPicker().padding(.horizontal, 12).padding(.bottom, 10)

            ScrollView {
                VStack(alignment: .leading, spacing: 2) {
                    item("Dashboard", "house", .dashboard)
                    item("History", "clock.arrow.circlepath", .history)
                    item("Now Playing", "play.circle", .nowPlaying)
                    item("For You", "sparkles", .recs)
                    Text("ON THE WEBSITE")
                        .font(.system(size: 10, weight: .semibold)).foregroundColor(Theme.muted)
                        .padding(.horizontal, 10).padding(.top, 16).padding(.bottom, 4)
                    ForEach(websitePlaces, id: \.self) { place in
                        item(place.title, place.icon, .web(place.path))
                    }
                }
                .padding(.horizontal, 8)
            }

            Rectangle().fill(Theme.line).frame(height: 1)
            VStack(alignment: .leading, spacing: 8) {
                Toggle(isOn: $state.notifyEnabled) {
                    Text("Tell me when a new episode is ready").font(.system(size: 11)).foregroundColor(Theme.muted)
                }
                .toggleStyle(.switch).controlSize(.mini)
                HStack(spacing: 6) {
                    Image(systemName: "server.rack").foregroundColor(Theme.muted).font(.system(size: 10))
                    Text(state.serverHost).font(.system(size: 11)).foregroundColor(Theme.muted).lineLimit(1).truncationMode(.middle)
                    Spacer()
                    Button("Change") { (NSApp.delegate as? AppDelegate)?.changeServer(nil) }
                        .buttonStyle(.plain).font(.system(size: 11)).foregroundColor(Theme.accent)
                }
            }
            .padding(12)
        }
        .background(Theme.panel)
    }

    private func isOn(_ s: Section) -> Bool { state.section == s && state.stack.isEmpty }

    private func item(_ title: String, _ icon: String, _ s: Section) -> some View {
        Button { state.select(s) } label: {
            HStack(spacing: 10) {
                Image(systemName: icon).frame(width: 18).foregroundColor(isOn(s) ? Theme.accent : Theme.muted)
                Text(title).font(.system(size: 13, weight: isOn(s) ? .semibold : .regular))
                Spacer()
            }
            .padding(.horizontal, 10).padding(.vertical, 6)
            .foregroundColor(isOn(s) ? Theme.ink : Theme.ink.opacity(0.85))
            .background(RoundedRectangle(cornerRadius: 7).fill(isOn(s) ? Theme.accent.opacity(0.16) : Color.clear))
        }
        .buttonStyle(RowButtonStyle())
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
                VStack(alignment: .leading, spacing: 0) {
                    Text("Showing").font(.system(size: 10)).foregroundColor(Theme.muted)
                    Text(state.viewerLabel).font(.system(size: 13, weight: .semibold)).lineLimit(1)
                }
                Spacer()
                Image(systemName: "chevron.up.chevron.down").font(.system(size: 10)).foregroundColor(Theme.muted)
            }
            .padding(.horizontal, 10).padding(.vertical, 7)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raised))
            .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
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
    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Button { Web.shared.webView.goBack() } label: { Image(systemName: "chevron.left") }
                    .help("Back a page on the website")
                Button { Web.shared.webView.goForward() } label: { Image(systemName: "chevron.right") }
                    .help("Forward a page")
                Button { Web.shared.reload() } label: { Image(systemName: "arrow.clockwise") }
                    .help("Reload (⌘R)")
                Spacer()
                Button {
                    if let url = Web.shared.webView.url { NSWorkspace.shared.open(url) }
                } label: { Label("Open in Browser", systemImage: "safari") }
                    .help("Open this page in your web browser")
            }
            .buttonStyle(GhostButtonStyle())
            .padding(.horizontal, 14).padding(.vertical, 8)
            .overlay(Rectangle().fill(Theme.line).frame(height: 1), alignment: .bottom)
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
