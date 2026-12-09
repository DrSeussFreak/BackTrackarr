import AppKit
import WidgetKit

/// Fetches what the menu-bar item and the widgets show: now playing, up
/// next, coming soon and totals, for the main person. It refreshes every few
/// minutes while the app runs (the window can be closed), when the menu
/// opens, and on Refresh. A failed refresh keeps the last good data and says
/// what went wrong, so the menu and widgets never go blank.
@MainActor
final class Feed {
    static let shared = Feed()

    private(set) var snapshot: WidgetSnapshot = WidgetSnapshot.load() ?? WidgetSnapshot(checked: .distantPast, person: "")
    private(set) var upNext: UpNext?
    private var running: Task<Void, Never>?
    private var timer: Timer?
    private var lastFull = Date.distantPast
    var changed: (() -> Void)?

    /// How often everything is fetched, and how often just Now playing is.
    private let fullEvery: TimeInterval = 5 * 60
    private let playingEvery: TimeInterval = 60

    func start() {
        refresh()
        timer = Timer.scheduledTimer(withTimeInterval: playingEvery, repeats: true) { _ in
            Task { @MainActor in
                let f = Feed.shared
                f.refresh(onlyPlaying: Date().timeIntervalSince(f.lastFull) < f.fullEvery)
            }
        }
    }

    func refresh(onlyPlaying: Bool = false) {
        guard running == nil else { return }
        let state = AppState.shared
        guard !state.server.isEmpty else {
            fail("Enter your server's address in the BackTrackarr window.")
            return
        }
        running = Task {
            defer { running = nil }
            var snap = snapshot
            snap.checked = Date()
            // Who: the main person, as Home shows by default. Learn who that
            // is first, or the server would answer for everyone.
            if state.me == nil { await state.loadMe() }
            do {
                let user: String? = state.mainPerson.isEmpty ? nil : state.mainPerson
                async let playing: NowPlayingList = API.shared.get("/api/now-playing")
                if onlyPlaying {
                    snap.playing = Self.playing(try await playing)
                } else {
                    async let next: UpNext = API.shared.get("/api/upnext", [("user", user)])
                    async let stats: Stats = API.shared.get("/api/stats", [("user", user)])
                    let (p, n, s) = try await (playing, next, stats)
                    snap.playing = Self.playing(p)
                    snap.upNext = (n.episodes ?? []).map {
                        .init(show: $0.show, season: $0.season, episode: $0.episode, title: $0.title ?? "", more: $0.more ?? 0)
                    }
                    snap.soon = (n.comingSoon ?? []).map {
                        .init(title: $0.title, detail: $0.detail ?? "", at: Date(timeIntervalSince1970: TimeInterval($0.at)),
                              kind: $0.kind, ready: $0.readyToWatch, dateOnly: $0.dateOnly == true, season: $0.season)
                    }
                    snap.stats = .init(plays: s.plays ?? 0, movies: s.movies ?? 0, episodes: s.episodes ?? 0,
                                       thisYear: s.thisYear ?? 0, hours: (s.seconds ?? 0) / 3600)
                    snap.person = state.displayName(n.user ?? user ?? "")
                    upNext = n
                    lastFull = Date()
                    Notifier.shared.check(n)
                }
                snap.updated = Date()
                snap.problem = nil
            } catch is CancellationError {
                return
            } catch APIError.signIn {
                snap.problem = "Open BackTrackarr and sign in."
            } catch {
                snap.problem = error.localizedDescription
            }
            publish(snap)
        }
    }

    private func fail(_ message: String) {
        var snap = snapshot
        snap.checked = Date()
        snap.problem = message
        publish(snap)
    }

    private func publish(_ snap: WidgetSnapshot) {
        snapshot = snap
        snap.save()
        WidgetCenter.shared.reloadAllTimelines()
        changed?()
    }

    private static func playing(_ list: NowPlayingList) -> [WidgetSnapshot.Playing] {
        (list.items ?? []).map { r in
            .init(title: r.media.headline, subtitle: r.media.subline, user: AppState.shared.displayName(r.user),
                  progress: max(0, min(1, (r.progress ?? 0) / 100)), paused: r.state == "pause",
                  mediaID: r.media.hasTitlePage ? r.media.id : nil)
        }
    }

    /// The server changed: forget the old server's data.
    func reset() {
        upNext = nil
        lastFull = .distantPast
        publish(WidgetSnapshot(checked: Date(), problem: "Checking…", person: ""))
        refresh()
    }
}

// MARK: Words shared by the menu

enum Ago {
    static func text(_ date: Date?) -> String {
        guard let date else { return "never" }
        let s = Date().timeIntervalSince(date)
        if s < 60 { return "just now" }
        let f = RelativeDateTimeFormatter()
        f.unitsStyle = .short
        return f.localizedString(for: date, relativeTo: Date())
    }

    static func soon(_ s: WidgetSnapshot.Soon) -> String {
        if s.ready { return "ready to watch" }
        let f = DateFormatter()
        f.doesRelativeDateFormatting = true
        f.dateStyle = .short
        f.timeStyle = s.dateOnly ? .none : .short
        return f.string(from: s.at)
    }
}
