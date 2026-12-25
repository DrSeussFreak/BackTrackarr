import AppKit
import SwiftUI

/// The places in the top bar, as on the website.
enum Section: Hashable {
    case dashboard, history, nowPlaying, recs
    case page(String) // a website page drawn natively from its blocks, by its path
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
    var perm: String? = nil // what someone must be allowed to do to see it
}

/// The Admin menu, grouped as on the website.
let adminGroups: [(String, [WebPlace])] = [
    ("Connect", [
        WebPlace(title: "Setup", path: "/setup", note: "connect Plex and more", perm: "settings"),
        WebPlace(title: "Sync", path: "/sync", note: "send plays out", perm: "sync"),
        WebPlace(title: "Import", path: "/import", note: "files and services", perm: "import"),
        WebPlace(title: "Connections", path: "/connections", note: "test each service", perm: "settings"),
        WebPlace(title: "Frontarr", path: "/frontarr/pair", note: "pair and addresses", perm: "frontarr"),
    ]),
    ("Upkeep", [
        WebPlace(title: "Auto-delete", path: "/autodelete", note: "", perm: "autodelete"),
        WebPlace(title: "Jobs", path: "/jobs", note: "", perm: "jobs"),
        WebPlace(title: "Health", path: "/health", note: "", perm: "health"),
        WebPlace(title: "App updates", path: "/updates", note: "everything in Portainer", perm: "appupdates"),
    ]),
    ("People", [
        WebPlace(title: "People", path: "/people", note: "invites, roles and access", perm: "people"),
        WebPlace(title: "Downloads", path: "/downloads", note: "who has what, on which device"),
        WebPlace(title: "Requests", path: "/requests", note: "what people ask for", perm: "requests"),
    ]),
    ("Preferences", [
        WebPlace(title: "Settings", path: "/settings", note: "", perm: "settings"),
        WebPlace(title: "Appearance", path: "/appearance", note: "", perm: "appearance"),
        WebPlace(title: "Notifications", path: "/notifications", note: "", perm: "notifications"),
        WebPlace(title: "Notification center", path: "/notices", note: "", perm: "notifications"),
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
    case page(String) // any other website page, drawn from its blocks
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

    /// Whether the server lets this person use `perm`. An older server that
    /// doesn't say allows it.
    func allowed(_ perm: String?) -> Bool {
        guard let perm, let me, me.saysCan else { return true }
        return me.can?.contains(perm) ?? false
    }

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
    /// a drawn page (Appearance saves sections) was showing.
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

    /// The name to show for a person: the one chosen on Settings, People,
    /// or their own. Also finds people who aren't in the list (hidden ones,
    /// playlist owners).
    func displayName(_ raw: String) -> String {
        if raw.isEmpty { return "Everyone" }
        if let p = people.first(where: { $0.name == raw }), p.display?.isEmpty == false { return p.shown }
        let key = raw.lowercased()
        return me?.names?.first { $0.name == key }?.shown ?? raw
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
        if case .page = section, s != section { refreshHidden() } // leaving a drawn page: Appearance may have saved
        section = s
        stack = []
    }

    func open(_ r: Route) {
        if stack.last == r { return }
        stack.append(r)
    }

    func back() {
        guard !stack.isEmpty else { return }
        if case .page = stack.last { refreshHidden() }
        stack.removeLast()
    }

    /// The website is what's showing: only its sign-in page.
    var showingWeb: Bool { needsSignIn }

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
