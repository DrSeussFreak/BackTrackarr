import AppKit
import UserNotifications

/// Says when a new next episode is ready to watch for the main person.
///
/// Each check of /api/upnext (every 15 minutes while the app runs, and on
/// Refresh) collects the episodes that are ready: the next episodes listed
/// under Continue watching, and coming-soon episodes that have aired and
/// arrived. Any not seen before get a notification. The first check on a
/// server only remembers what is there, so nothing old is announced.
@MainActor
final class Notifier: NSObject, UNUserNotificationCenterDelegate {
    static let shared = Notifier()
    private let maxRemembered = 1000

    func start() {
        UNUserNotificationCenter.current().delegate = self
        if AppState.shared.notifyEnabled { requestPermission() }
    }

    func requestPermission() {
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound]) { _, _ in }
    }

    private var rememberKey: String { "readyEpisodes|" + AppState.shared.server }

    func check(_ next: UpNext) {
        var ready: [(key: String, show: String, season: Int, episode: Int, title: String?)] = []
        for e in next.episodes ?? [] {
            ready.append((e.key, e.show, e.season, e.episode, e.title))
        }
        for s in next.comingSoon ?? [] where s.readyToWatch {
            guard let season = s.season, let episode = s.episode else { continue }
            ready.append(("\(s.title)|\(season)|\(episode)", s.title, season, episode, s.detail))
        }

        let defaults = UserDefaults.standard
        let known = defaults.stringArray(forKey: rememberKey)
        var remembered = known ?? []
        let seen = Set(remembered)
        let fresh = ready.filter { !seen.contains($0.key) }
        var added = Set<String>()
        for r in fresh where added.insert(r.key).inserted { remembered.append(r.key) }
        if remembered.count > maxRemembered { remembered.removeFirst(remembered.count - maxRemembered) }
        defaults.set(remembered, forKey: rememberKey)

        // First check on this server: just remember.
        guard known != nil, AppState.shared.notifyEnabled else { return }
        var posted = Set<String>()
        for r in fresh.prefix(6) where posted.insert(r.key).inserted {
            let content = UNMutableNotificationContent()
            content.title = "Ready to watch: " + r.show
            var body = String(format: "S%02dE%02d", r.season, r.episode)
            if let t = r.title, !t.isEmpty, !t.hasPrefix(body) { body += " · " + t } else if let t = r.title, !t.isEmpty { body = t }
            content.body = body
            content.sound = .default
            content.userInfo = ["show": r.show, "season": r.season]
            let request = UNNotificationRequest(identifier: "ready|" + r.key, content: content, trigger: nil)
            UNUserNotificationCenter.current().add(request) { _ in }
        }
    }

    // Show them even while the app is in front.
    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                            withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void) {
        completionHandler([.banner, .sound])
    }

    // Clicking one opens the season.
    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                            withCompletionHandler completionHandler: @escaping () -> Void) {
        let info = response.notification.request.content.userInfo
        let show = info["show"] as? String
        let season = info["season"] as? Int
        Task { @MainActor in
            (NSApp.delegate as? AppDelegate)?.showWindow()
            if let show {
                if let season { AppState.shared.open(.season(show, season)) } else { AppState.shared.open(.show(show)) }
            }
        }
        completionHandler()
    }
}
