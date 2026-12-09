import SwiftUI
import WidgetKit

// BackTrackarr's desktop and Notification Center widgets. They show the
// snapshot the app saves (see Shared.swift): the widget runs sandboxed and
// can't use the app's sign-in, so it never talks to the server itself. When
// the app hasn't refreshed in a while, or the server couldn't be reached,
// the widget says so. Clicking opens the matching page in the app.

@main
struct BackTrackarrWidgets: WidgetBundle {
    var body: some Widget {
        NowPlayingWidget()
        UpNextWidget()
        ComingSoonWidget()
        StatsWidget()
    }
}

// MARK: Timeline

struct SnapEntry: TimelineEntry {
    let date: Date
    let snap: WidgetSnapshot?
}

struct SnapProvider: TimelineProvider {
    func placeholder(in context: Context) -> SnapEntry { SnapEntry(date: Date(), snap: .sample) }

    func getSnapshot(in context: Context, completion: @escaping (SnapEntry) -> Void) {
        completion(SnapEntry(date: Date(), snap: WidgetSnapshot.load() ?? (context.isPreview ? .sample : nil)))
    }

    func getTimeline(in context: Context, completion: @escaping (Timeline<SnapEntry>) -> Void) {
        // The app asks for a reload whenever it saves new data. Reading the
        // file again every 15 minutes keeps "updated … ago" honest.
        let entry = SnapEntry(date: Date(), snap: WidgetSnapshot.load())
        completion(Timeline(entries: [entry], policy: .after(Date().addingTimeInterval(15 * 60))))
    }
}

// MARK: Look (the site's colours)

enum WTheme {
    static func dyn(_ light: UInt32, _ dark: UInt32) -> Color {
        Color(nsColor: NSColor(name: nil) { a in
            let hex = a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? dark : light
            return NSColor(srgbRed: CGFloat((hex >> 16) & 0xFF) / 255, green: CGFloat((hex >> 8) & 0xFF) / 255,
                           blue: CGFloat(hex & 0xFF) / 255, alpha: 1)
        })
    }
    static let bg = dyn(0xFFFFFF, 0x222220)
    static let ink = dyn(0x1C1C1A, 0xEFEEE9)
    static let muted = dyn(0x62625D, 0xA8A8A0)
    static let line = dyn(0xE4E3DF, 0x36362F)
    static let orange = dyn(0xC2410C, 0xFB923C)
    static let ok = dyn(0x15803D, 0x4ADE80)
    static let warn = dyn(0xB45309, 0xFBBF24)
    static let episode = dyn(0x0369A1, 0x38BDF8)
    static let movie = dyn(0x7C3AED, 0xA78BFA)
}

/// The frame every widget shares: a heading, the content, and a footer that
/// says how fresh the data is, or what went wrong.
struct Frame<Content: View>: View {
    let title: String
    let symbol: String
    let snap: WidgetSnapshot?
    @ViewBuilder let content: (WidgetSnapshot) -> Content

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 5) {
                Image(systemName: symbol).foregroundColor(WTheme.orange)
                Text(title).font(.system(size: 12, weight: .semibold)).foregroundColor(WTheme.ink)
                Spacer(minLength: 0)
            }
            if let snap, snap.updated != nil {
                content(snap)
                Spacer(minLength: 0)
                footer(snap)
            } else {
                Spacer(minLength: 0)
                Text(snap?.problem ?? "Open BackTrackarr to connect to your server.")
                    .font(.system(size: 12)).foregroundColor(WTheme.muted)
                Spacer(minLength: 0)
            }
        }
        .containerBackground(WTheme.bg, for: .widget)
    }

    @ViewBuilder private func footer(_ snap: WidgetSnapshot) -> some View {
        let stale = (snap.updated.map { Date().timeIntervalSince($0) } ?? .infinity) > 30 * 60
        if let problem = snap.problem {
            Label(problem.count > 60 ? "Can't reach your server" : problem, systemImage: "exclamationmark.triangle.fill")
                .font(.system(size: 10)).foregroundColor(WTheme.warn).lineLimit(1)
        } else if stale {
            Text("Updated \(snap.updated ?? Date(), style: .relative) ago · open BackTrackarr")
                .font(.system(size: 10)).foregroundColor(WTheme.warn).lineLimit(1)
        }
    }
}

struct Muted: View {
    let text: String
    var body: some View { Text(text).font(.system(size: 12)).foregroundColor(WTheme.muted) }
}

// MARK: Now playing

struct NowPlayingWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: "nowplaying", provider: SnapProvider()) { e in NowPlayingView(snap: e.snap) }
            .configurationDisplayName("Now playing")
            .description("What's playing in your house right now.")
            .supportedFamilies([.systemSmall, .systemMedium])
    }
}

struct NowPlayingView: View {
    @Environment(\.widgetFamily) var family
    let snap: WidgetSnapshot?
    var body: some View {
        Frame(title: "Now playing", symbol: "play.circle.fill", snap: snap) { s in
            if s.playing.isEmpty {
                Muted(text: "Nobody is watching right now.")
            }
            ForEach(s.playing.prefix(family == .systemSmall ? 1 : 3), id: \.self) { p in
                Link(destination: p.mediaID.map { AppLink.title($0) } ?? AppLink.nowPlaying) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text((p.paused ? "⏸ " : "") + p.title).font(.system(size: 13, weight: .semibold)).foregroundColor(WTheme.ink).lineLimit(1)
                        Text("\(p.subtitle) · \(p.user)").font(.system(size: 11)).foregroundColor(WTheme.muted).lineLimit(1)
                        ProgressView(value: p.progress).tint(WTheme.orange)
                    }
                }
            }
        }
        .widgetURL(AppLink.nowPlaying)
    }
}

// MARK: Up next

struct UpNextWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: "upnext", provider: SnapProvider()) { e in UpNextView(snap: e.snap) }
            .configurationDisplayName("Up next")
            .description("The next episode of each show you're watching.")
            .supportedFamilies([.systemSmall, .systemMedium, .systemLarge])
    }
}

struct UpNextView: View {
    @Environment(\.widgetFamily) var family
    let snap: WidgetSnapshot?
    private var count: Int { family == .systemSmall ? 2 : family == .systemMedium ? 3 : 8 }
    var body: some View {
        Frame(title: "Up next", symbol: "list.bullet", snap: snap) { s in
            if s.upNext.isEmpty { Muted(text: "You're caught up.") }
            ForEach(s.upNext.prefix(count), id: \.self) { e in
                Link(destination: AppLink.season(e.show, e.season)) {
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Text(e.code).font(.system(size: 10, weight: .bold, design: .monospaced)).foregroundColor(WTheme.episode)
                        VStack(alignment: .leading, spacing: 0) {
                            Text(e.show).font(.system(size: 13, weight: .semibold)).foregroundColor(WTheme.ink).lineLimit(1)
                            if family != .systemSmall, !e.title.isEmpty {
                                Text(e.title + (e.more > 0 ? " · +\(e.more) more" : "")).font(.system(size: 11)).foregroundColor(WTheme.muted).lineLimit(1)
                            }
                        }
                    }
                }
            }
        }
        .widgetURL(AppLink.home)
    }
}

// MARK: Coming soon

struct ComingSoonWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: "comingsoon", provider: SnapProvider()) { e in ComingSoonView(snap: e.snap) }
            .configurationDisplayName("Coming soon")
            .description("Episodes and movies due in the next two days.")
            .supportedFamilies([.systemSmall, .systemMedium, .systemLarge])
    }
}

struct ComingSoonView: View {
    @Environment(\.widgetFamily) var family
    let snap: WidgetSnapshot?
    private var count: Int { family == .systemSmall ? 2 : family == .systemMedium ? 3 : 8 }
    var body: some View {
        Frame(title: "Coming soon", symbol: "calendar", snap: snap) { s in
            let soon = s.soonTwoDays
            if soon.isEmpty { Muted(text: "Nothing due in the next two days.") }
            ForEach(soon.prefix(count), id: \.self) { item in
                Link(destination: item.kind == "episode" ? (item.season.map { AppLink.season(item.title, $0) } ?? AppLink.show(item.title)) : AppLink.calendar) {
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Circle().fill(item.kind == "movie" ? WTheme.movie : WTheme.episode).frame(width: 6, height: 6)
                        VStack(alignment: .leading, spacing: 0) {
                            Text(item.title).font(.system(size: 13, weight: .semibold)).foregroundColor(WTheme.ink).lineLimit(1)
                            Group {
                                if item.ready {
                                    Text("Ready to watch").foregroundColor(WTheme.ok)
                                } else if item.dateOnly {
                                    Text(item.at, style: .date).foregroundColor(WTheme.muted)
                                } else {
                                    Text(item.at, format: .dateTime.weekday(.abbreviated).hour().minute()).foregroundColor(WTheme.muted)
                                }
                            }
                            .font(.system(size: 11)).lineLimit(1)
                        }
                    }
                }
            }
        }
        .widgetURL(AppLink.calendar)
    }
}

// MARK: Stats

struct StatsWidget: Widget {
    var body: some WidgetConfiguration {
        StaticConfiguration(kind: "stats", provider: SnapProvider()) { e in StatsView(snap: e.snap) }
            .configurationDisplayName("Stats")
            .description("Plays, this year, and time watched.")
            .supportedFamilies([.systemSmall, .systemMedium])
    }
}

struct StatsView: View {
    @Environment(\.widgetFamily) var family
    let snap: WidgetSnapshot?
    var body: some View {
        Frame(title: snap?.person.isEmpty == false ? "Stats · \(snap?.person ?? "")" : "Stats", symbol: "chart.bar.fill", snap: snap) { s in
            if let st = s.stats {
                let tiles: [(String, String)] = [("Plays", n(st.plays)), ("This year", n(st.thisYear)),
                                                 ("Movies", n(st.movies)), ("Episodes", n(st.episodes)),
                                                 ("Watched", st.hours >= 48 ? n(st.hours / 24) + " days" : n(st.hours) + " h")]
                LazyVGrid(columns: Array(repeating: GridItem(.flexible(), alignment: .leading), count: family == .systemSmall ? 2 : 3),
                          alignment: .leading, spacing: 6) {
                    ForEach(tiles.prefix(family == .systemSmall ? 4 : 5), id: \.0) { t in
                        VStack(alignment: .leading, spacing: 0) {
                            Text(t.0).font(.system(size: 10)).foregroundColor(WTheme.muted)
                            Text(t.1).font(.system(size: 16, weight: .semibold).monospacedDigit()).foregroundColor(WTheme.ink)
                                .lineLimit(1).minimumScaleFactor(0.6)
                        }
                    }
                }
            } else {
                Muted(text: "No totals yet.")
            }
        }
        .widgetURL(AppLink.home)
    }

    private func n(_ v: Int) -> String { NumberFormatter.localizedString(from: NSNumber(value: v), number: .decimal) }
}

// MARK: Gallery preview

extension WidgetSnapshot {
    static var sample: WidgetSnapshot {
        WidgetSnapshot(updated: Date(), checked: Date(), problem: nil, person: "You",
                       playing: [.init(title: "A Movie (2024)", subtitle: "Movie", user: "You", progress: 0.4, paused: false, mediaID: nil)],
                       upNext: [.init(show: "A Show", season: 2, episode: 3, title: "An Episode", more: 4),
                                .init(show: "Another Show", season: 1, episode: 8, title: "Finale", more: 0)],
                       soon: [.init(title: "A Show", detail: "S02E04", at: Date().addingTimeInterval(86400), kind: "episode",
                                    ready: false, dateOnly: false, season: 2)],
                       stats: .init(plays: 1234, movies: 210, episodes: 1024, thisYear: 180, hours: 2000))
    }
}
