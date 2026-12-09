import Foundation

// What the menu-bar item and the desktop widgets show. The app fetches it
// from the server and saves it as a small JSON file; the widgets, which run
// sandboxed and can't use the app's sign-in, only read that file. This file
// is compiled into both the app and the widget extension.

struct WidgetSnapshot: Codable {
    struct Playing: Codable, Hashable {
        var title: String
        var subtitle: String
        var user: String
        var progress: Double   // 0...1
        var paused: Bool
        var mediaID: Int?
    }

    struct Next: Codable, Hashable {
        var show: String
        var season: Int
        var episode: Int
        var title: String
        var more: Int
        var code: String { String(format: "S%02dE%02d", season, episode) }
    }

    struct Soon: Codable, Hashable {
        var title: String
        var detail: String
        var at: Date
        var kind: String       // episode | movie
        var ready: Bool        // aired and already here
        var dateOnly: Bool
        var season: Int?
    }

    struct Stats: Codable, Hashable {
        var plays: Int
        var movies: Int
        var episodes: Int
        var thisYear: Int
        var hours: Int
    }

    /// When the data was last fetched without a problem.
    var updated: Date?
    /// When the app last tried.
    var checked: Date
    /// Why the last try failed, in words; nil when it worked.
    var problem: String?
    /// Whose up next and stats these are.
    var person: String
    var playing: [Playing] = []
    var upNext: [Next] = []
    var soon: [Soon] = []
    var stats: Stats?

    /// Coming soon, cut to the next two days (and anything aired and ready).
    var soonTwoDays: [Soon] {
        let end = Date().addingTimeInterval(2 * 86400)
        return soon.filter { $0.ready || $0.at <= end }
    }

    /// The real home folder. In the sandboxed widget NSHomeDirectory() is the
    /// widget's own container, so ask the user database instead.
    static var homeFolder: URL {
        if let pw = getpwuid(getuid()), let dir = pw.pointee.pw_dir {
            return URL(fileURLWithPath: String(cString: dir), isDirectory: true)
        }
        return FileManager.default.homeDirectoryForCurrentUser
    }

    /// ~/Library/Application Support/BackTrackarr/widget-snapshot.json. The
    /// widget's entitlements allow reading that one folder.
    static var fileURL: URL {
        homeFolder.appendingPathComponent("Library/Application Support/BackTrackarr", isDirectory: true)
            .appendingPathComponent("widget-snapshot.json")
    }

    static func load() -> WidgetSnapshot? {
        guard let data = try? Data(contentsOf: fileURL) else { return nil }
        let d = JSONDecoder()
        d.dateDecodingStrategy = .secondsSince1970
        return try? d.decode(WidgetSnapshot.self, from: data)
    }

    func save() {
        let e = JSONEncoder()
        e.dateEncodingStrategy = .secondsSince1970
        guard let data = try? e.encode(self) else { return }
        let url = Self.fileURL
        try? FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try? data.write(to: url, options: .atomic)
    }
}

/// Links the widgets and menu open in the app: backtrackarr://…
enum AppLink {
    static let scheme = "backtrackarr"
    static func url(_ path: String, _ query: [String: String] = [:]) -> URL {
        var c = URLComponents()
        c.scheme = scheme
        c.host = path
        if !query.isEmpty { c.queryItems = query.sorted { $0.key < $1.key }.map { URLQueryItem(name: $0.key, value: $0.value) } }
        return c.url ?? URL(string: scheme + "://home")!
    }
    static var home: URL { url("home") }
    static var nowPlaying: URL { url("now-playing") }
    static var calendar: URL { url("calendar") }
    static var history: URL { url("history") }
    static func season(_ show: String, _ season: Int) -> URL { url("season", ["show": show, "s": String(season)]) }
    static func show(_ show: String) -> URL { url("show", ["show": show]) }
    static func title(_ id: Int) -> URL { url("title", ["id": String(id)]) }
}
