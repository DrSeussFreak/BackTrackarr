import AppKit
import SwiftUI

/// The sidebar's places.
enum Section: Hashable {
    case dashboard, history, nowPlaying, recs
    case web(String) // a page of the website, by its path
}

/// Pages opened from another page; Back returns to the one before.
enum Route: Hashable {
    case title(Int)
    case show(String)
    case season(String, Int)
    case history(String) // History, searching for this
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
    /// Bumped to make every page load again (after signing in or marking).
    @Published var reloadToken = 0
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
        section = s
        stack = []
        if case .web(let path) = s { Web.shared.load(path) }
    }

    func open(_ r: Route) {
        if stack.last == r { return }
        stack.append(r)
        if case .web(let path) = r { Web.shared.load(path) }
    }

    func back() {
        guard !stack.isEmpty else {
            if case .web = section { Web.shared.webView.goBack() }
            return
        }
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
