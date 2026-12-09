import AppKit
import SwiftUI

/// The places in the top bar, as on the website.
enum Section: Hashable {
    case dashboard, history, nowPlaying, recs
    case web(String) // a page of the website, by its path
    case native(String) // a website page drawn natively from its JSON, by its path
}

/// A tab in the top bar. The order and names are the website's.
struct NavTab: Hashable {
    let title: String
    let section: Section
    /// The website's section key when the tab can be hidden (Appearance → Sections).
    var key: String? = nil
}

let navTabs: [NavTab] = [
    NavTab(title: "Home", section: .dashboard),
    NavTab(title: "History", section: .history),
    NavTab(title: "Watchlist", section: .native("/watchlist"), key: "watchlist"),
    NavTab(title: "Calendar", section: .native("/calendar"), key: "calendar"),
    NavTab(title: "For you", section: .recs, key: "recs"),
    NavTab(title: "Streaming", section: .native("/streaming"), key: "streaming"),
    NavTab(title: "Library", section: .native("/library"), key: "library"),
    NavTab(title: "Books", section: .native("/books"), key: "books"),
    NavTab(title: "Games", section: .native("/games"), key: "games"),
    NavTab(title: "Comics", section: .native("/comics"), key: "comics"),
]

/// A website page in the Admin menu.
struct WebPlace: Hashable {
    let title: String
    let path: String
    let note: String
}

/// The Admin menu, grouped as on the website.
let adminGroups: [(String, [WebPlace])] = [
    ("Connect", [
        WebPlace(title: "Setup", path: "/setup", note: "connect Plex and more"),
        WebPlace(title: "Sync", path: "/sync", note: "send plays out"),
        WebPlace(title: "Import", path: "/import", note: "files and services"),
        WebPlace(title: "Connections", path: "/connections", note: "test each service"),
    ]),
    ("Upkeep", [
        WebPlace(title: "Auto-delete", path: "/autodelete", note: ""),
        WebPlace(title: "Jobs", path: "/jobs", note: ""),
        WebPlace(title: "Health", path: "/health", note: ""),
    ]),
    ("Preferences", [
        WebPlace(title: "Settings", path: "/settings", note: ""),
        WebPlace(title: "Appearance", path: "/appearance", note: "colours, fonts and sections"),
        WebPlace(title: "Notifications", path: "/notifications", note: ""),
        WebPlace(title: "Security", path: "/security", note: ""),
    ]),
]

/// Pages opened from another page; Back returns to the one before.
enum Route: Hashable {
    case title(Int)
    case show(String)
    case season(String, Int)
    case history(String) // History, searching for this
    case search(String) // every result for a search
    case native(String) // a website page drawn natively (path and query)
    case web(String)
}

/// Whose plays the native pages show.
enum Viewer: Hashable {
    case person(String)
    case everyone
}

@MainActor
final class AppState: ObservableObject {
    static let shared = AppState()

    @Published private(set) var section: Section = .dashboard
    @Published var stack: [Route] = []
    @Published var me: Me?
    @Published var meError: String?
    @Published var viewer: Viewer = .person("")
    @Published private(set) var needsSignIn = false
    @Published var signInProblem = false
    /// Bumped to put the cursor in the search box (⌘F).
    @Published var focusSearch = 0
    /// Bumped to make every page load again (after signing in or marking).
    @Published var reloadToken = 0
    /// A short note shown at the bottom of the window for a few seconds.
    @Published var notice: Notice?
    /// Sections hidden on the website's Appearance page, for the signed-in person.
    @Published private(set) var hidden: Set<String> = []

    func isHidden(_ key: String) -> Bool { hidden.contains(key) }

    /// The tabs to show: the website's, less the hidden sections.
    var visibleTabs: [NavTab] { navTabs.filter { $0.key.map { !hidden.contains($0) } ?? true } }

    /// Takes in the server's hidden list. A hidden tab that is open goes to Home.
    func applyHidden(_ list: [String]?) {
        guard let list else { return }
        let next = Set(list)
        guard next != hidden else { return }
        hidden = next
        if stack.isEmpty, let t = navTabs.first(where: { $0.section == section }), let k = t.key, next.contains(k) {
            select(.dashboard)
        }
        reloadToken += 1 // Home and pages drop the hidden bits
    }

    /// Reads the hidden list again: when the app comes to the front, and after
    /// the website (where Appearance saves) was showing.
    func refreshHidden() {
        guard me != nil, !needsSignIn else { return }
        Task {
            if let r: SectionsReply = try? await API.shared.get("/api/sections") { applyHidden(r.hidden) }
        }
    }

    /// Hides or shows one section, saved to the sign-in as on the website.
    func setSection(_ key: String, hidden hide: Bool) {
        let name = navTabs.first { $0.key == key }?.title ?? key
        Task {
            do {
                let r: SectionsReply = try await API.shared.post("/sections", form: [("key", key), ("hide", hide ? "1" : "0")])
                applyHidden(r.hidden)
                say(hide ? "\(name) is hidden. Show it again from Admin → Sections." : "\(name) is back.")
            } catch {
                say("Couldn't change \(name): \(error.localizedDescription)", bad: true)
            }
        }
    }

    struct Notice: Equatable, Identifiable {
        let id = UUID()
        let text: String
        var bad = false
    }

    func say(_ text: String, bad: Bool = false) {
        let n = Notice(text: text, bad: bad)
        notice = n
        DispatchQueue.main.asyncAfter(deadline: .now() + (bad ? 9 : 6)) { [weak self] in
            if self?.notice?.id == n.id { self?.notice = nil }
        }
    }
    @Published var notifyEnabled: Bool = UserDefaults.standard.object(forKey: "notifyNextEpisodes") as? Bool ?? true {
        didSet {
            UserDefaults.standard.set(notifyEnabled, forKey: "notifyNextEpisodes")
            if notifyEnabled { Notifier.shared.requestPermission() }
        }
    }

    private var lastSignedIn = Date.distantPast

    var server: String {
        get {
            UserDefaults.standard.string(forKey: "server")
                ?? (Bundle.main.object(forInfoDictionaryKey: "BTDefaultServer") as? String) ?? ""
        }
        set {
            objectWillChange.send()
            UserDefaults.standard.set(newValue, forKey: "server")
        }
    }

    var serverHost: String { URL(string: server)?.host ?? server }

    // MARK: People

    var people: [Person] { me?.people ?? [] }
    var mainPerson: String { me?.default ?? people.first?.name ?? "" }

    func displayName(_ raw: String) -> String {
        if raw.isEmpty { return "Everyone" }
        return people.first { $0.name == raw }?.shown ?? raw
    }

    var viewerLabel: String {
        switch viewer {
        case .everyone: return "Everyone"
        case .person(let n): return displayName(n.isEmpty ? mainPerson : n)
        }
    }

    /// A key that changes when the pages need to load again.
    var loadKey: String { "\(viewer)|\(reloadToken)|\(server)" }

    /// The user= value for an endpoint. forEveryone is what that endpoint
    /// takes for everyone: nil leaves user= out.
    func userParam(everyone: String?) -> String? {
        switch viewer {
        case .everyone: return everyone
        case .person(let n): return n.isEmpty ? (mainPerson.isEmpty ? nil : mainPerson) : n
        }
    }

    /// A page's `dropped` answer, if the page loaded it for the person Drop show
    /// acts for (the picked person); nil when it loaded everyone's plays.
    func droppedFor(_ d: ShowDetail) -> Bool? {
        userParam(everyone: nil) == markPerson ? d.dropped : nil
    }

    /// The one person Mark as watched records for.
    var markPerson: String {
        if case .person(let n) = viewer, !n.isEmpty { return n }
        return mainPerson
    }

    func loadMe() async {
        meError = nil
        do {
            let m: Me = try await API.shared.get("/api/me")
            me = m
            applyHidden(m.hidden ?? [])
            if case .person(let n) = viewer, n.isEmpty || !(m.people ?? []).contains(where: { $0.name == n }) {
                viewer = .person(m.default ?? m.people?.first?.name ?? "")
            }
        } catch APIError.signIn {
            // The sign-in page is showing.
        } catch {
            meError = error.localizedDescription
        }
    }

    // MARK: Navigation

    func select(_ s: Section) {
        if case .web = section, s != section { refreshHidden() } // leaving the website: Appearance may have saved
        section = s
        stack = []
        if case .web(let path) = s { Web.shared.load(path) }
    }

    func open(_ r: Route) {
        if stack.last == r { return }
        stack.append(r)
        if case .web(let path) = r { Web.shared.load(path) }
    }

    /// The website moved to another page by a link: light its tab.
    func webMoved(to path: String) {
        guard stack.isEmpty, case .web(let current) = section, current != path else { return }
        let known = navTabs.map(\.section) + adminGroups.flatMap { $0.1 }.map { Section.web($0.path) }
        if known.contains(.web(path)) { section = .web(path) }
        else if known.contains(.native(path)) { section = .native(path) }
    }

    func back() {
        guard !stack.isEmpty else {
            if case .web = section { Web.shared.webView.goBack() }
            return
        }
        if case .web = stack.last { refreshHidden() }
        stack.removeLast()
    }

    /// The website is what's showing.
    var showingWeb: Bool {
        if needsSignIn { return true }
        if let top = stack.last { if case .web = top { return true } else { return false } }
        if case .web = section { return true }
        return false
    }

    func reload() {
        if showingWeb { Web.shared.reload() } else { reloadToken += 1 }
    }

    // MARK: Signing in

    /// Shows the site's sign-in page. The API said the session is missing
    /// or over.
    func requireSignIn() {
        guard !needsSignIn else { return }
        needsSignIn = true
        if Date().timeIntervalSince(lastSignedIn) < 15 {
            // The page says signed in but the API still refuses the session:
            // don't bounce between the two. Leave the page up and say so.
            signInProblem = true
            return
        }
        signInProblem = false
        Web.shared.load("/login?next=%2F")
    }

    /// The sign-in page moved on to a page of the site: the cookie is set.
    func signedIn() {
        guard needsSignIn else { return }
        needsSignIn = false
        signInProblem = false
        lastSignedIn = Date()
        ImageStore.shared.clear()
        if case .web(let path) = section, stack.isEmpty { Web.shared.load(path) }
        reloadToken += 1
        Task {
            await loadMe()
            (NSApp.delegate as? AppDelegate)?.refreshUpNext()
        }
    }

    func retrySignIn() {
        signInProblem = false
        lastSignedIn = .distantPast
        Web.shared.load("/login?next=%2F")
    }

    /// A new server address: start again from its dashboard.
    func serverChanged() {
        me = nil
        meError = nil
        viewer = .person("")
        needsSignIn = false
        signInProblem = false
        stack = []
        section = .dashboard
        ImageStore.shared.clear()
        reloadToken += 1
        Task {
            await loadMe()
            (NSApp.delegate as? AppDelegate)?.refreshUpNext()
        }
    }
}
