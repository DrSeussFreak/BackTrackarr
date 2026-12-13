import SwiftUI

struct DashboardView: View {
    @ObservedObject var state = AppState.shared

    private struct Data {
        let stats: Stats
        let upNext: UpNext
        let playing: [NowPlayingRow]
        let recent: [PlayRow]
    }

    var body: some View {
        Loaded(key: "dash|" + state.loadKey) { () -> Data in
            let user = state.userParam(everyone: nil)
            async let stats: Stats = API.shared.get("/api/stats", [("user", user)])
            async let next: UpNext = API.shared.get("/api/upnext", [("user", user)])
            // These two are extras: the page still shows without them.
            async let playing: NowPlayingList? = try? API.shared.get("/api/now-playing")
            async let recent: HistoryPage? = try? API.shared.get("/api/history", [("user", user), ("limit", "8")])
            return try await Data(stats: stats, upNext: next, playing: (await playing)?.items ?? [], recent: (await recent)?.items ?? [])
        } content: { data, reload in
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    PageTitle(title: "Home", subtitle: state.viewerLabel == "Everyone" ? "Everyone's watching" : state.viewerLabel + "'s watching") {
                        Button("Customize") { state.open(.page("/home/customize")) }
                            .buttonStyle(GhostButtonStyle())
                            .help("Arrange the cards on the website's Home")
                        RefreshButton(reload: reload)
                    }
                    if !data.playing.isEmpty { NowPlayingPanel(rows: data.playing) }
                    ContinueWatching(next: data.upNext)
                    StatTiles(stats: data.stats)
                    ComingSoonPanel(next: data.upNext)
                    TopLists(stats: data.stats)
                    if !data.recent.isEmpty { RecentPanel(rows: data.recent) }
                    SequelsPanel(next: data.upNext)
                }
                .padding(24)
                .frame(maxWidth: 1200, alignment: .leading)
                .frame(maxWidth: .infinity)
            }
            // Now playing changes by the minute: refresh on its own while Home is open.
            .task {
                while !Task.isCancelled {
                    try? await Task.sleep(nanoseconds: 60_000_000_000)
                    if Task.isCancelled { break }
                    reload()
                }
            }
        }
    }
}

/// What's playing now, in short. The full page has the controls.
private struct NowPlayingPanel: View {
    @ObservedObject var state = AppState.shared
    let rows: [NowPlayingRow]
    var body: some View {
        Card {
            SectionTitle(text: "Now playing", more: "Open", action: { state.select(.nowPlaying) })
            ForEach(rows.prefix(4)) { row in
                    HStack(spacing: 10) {
                        Image(systemName: row.state == "pause" ? "pause.circle.fill" : "play.circle.fill")
                            .foregroundColor(Theme.accent).font(.system(size: 18))
                        VStack(alignment: .leading, spacing: 1) {
                            if row.media.isEpisode, let show = row.media.showTitle, !show.isEmpty {
                                ShowLinks(show: show, font: .system(size: 14, weight: .semibold), showColor: Theme.ink)
                                ShowLinks(show: show, season: row.media.season ?? 0, code: row.media.episodeCode,
                                          rest: " · " + row.media.title + " · " + state.displayName(row.user), includeShow: false)
                            } else {
                                Text(row.media.headline).font(.system(size: 14, weight: .semibold)).lineLimit(1)
                                Text(row.media.subline + " · " + state.displayName(row.user)).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1)
                            }
                        }
                        Spacer()
                        Bar(value: (row.progress ?? 0) / 100).frame(width: 140)
                        Text("\(Int((row.progress ?? 0).rounded()))%").font(.system(size: 12, design: .monospaced)).foregroundColor(Theme.muted)
                    }
                    .padding(.horizontal, 6).padding(.vertical, 4)
                    .rowClick(enabled: row.media.hasTitlePage) {
                        if let id = row.media.id { state.open(.title(id)) }
                    }
            }
        }
    }
}

private struct StatTiles: View {
    let stats: Stats
    var body: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
            tile("Plays", Fmt.count(stats.plays))
            tile("Movies", Fmt.count(stats.movies))
            tile("Episodes", Fmt.count(stats.episodes))
            tile("Shows", Fmt.count(stats.shows))
            tile("Time watched", Fmt.hours(stats.seconds))
            tile("This year", Fmt.count(stats.thisYear))
        }
    }

    // .card .k and .card .v on the site.
    private func tile(_ label: String, _ value: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label).font(.system(size: 13)).foregroundColor(Theme.muted)
            Text(value).font(.system(size: 24, weight: .semibold).monospacedDigit()).foregroundColor(Theme.ink)
                .lineLimit(1).minimumScaleFactor(0.6)
        }
        .padding(.horizontal, 16).padding(.vertical, 14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 14).fill(Theme.panel).cardShadow())
        .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.line))
    }
}

/// The last few plays, like Recently watched on the site.
private struct RecentPanel: View {
    @ObservedObject var state = AppState.shared
    let rows: [PlayRow]
    var body: some View {
        Card {
            SectionTitle(text: "Recently watched", more: "All history", action: { state.select(.history) })
            VStack(spacing: 0) {
                ForEach(rows) { row in
                    PlayLine(row: row, showPerson: state.viewer == .everyone, showDay: true)
                        .rowClick(enabled: row.media.hasTitlePage) {
                            if let id = row.media.id { state.open(.title(id)) }
                        }
                }
            }
        }
    }
}

/// A show's poster, found from its page on the server, and kept.
@MainActor
final class ShowPosters {
    static let shared = ShowPosters()
    private var known: [String: String] = [:]
    private var running: [String: Task<String?, Never>] = [:]

    func poster(_ show: String) async -> String? {
        if let p = known[show] { return p.isEmpty ? nil : p }
        let task = running[show] ?? Task {
            let d: ShowDetail? = try? await API.shared.get("/api/show", [("t", show)])
            return d?.info?.poster
        }
        running[show] = task
        let p = await task.value
        running[show] = nil
        known[show] = p ?? ""
        return p
    }
}

struct ContinueWatching: View {
    @ObservedObject var state = AppState.shared
    let next: UpNext

    var body: some View {
        let episodes = next.episodes ?? []
        Card {
            SectionTitle(text: "Continue watching", note: next.user.map { "for " + state.displayName($0) } ?? "")
            if episodes.isEmpty {
                EmptyNote(icon: "checkmark.circle", text: "You're caught up. New episodes of shows you watch appear here.")
            } else {
                ScrollView(.horizontal, showsIndicators: true) {
                    HStack(alignment: .top, spacing: 12) {
                        ForEach(episodes, id: \.self) { e in
                            NextEpisodeCard(e: e)
                                .contextMenu {
                                    Button("Open \(e.show)") { state.open(.show(e.show)) }
                                    // The show's page has the Drop button and its confirmation.
                                    Button("Drop \(e.show)…") {
                                        var q = [("t", e.show)]
                                        if let u = next.user, !u.isEmpty { q.append(("user", u)) }
                                        state.openSite("/show?" + API.formEncode(q))
                                    }
                                }
                        }
                    }
                    .padding(.vertical, 4).padding(.bottom, 8)
                }
            }
        }
    }
}

/// A poster card, like .poster-card on the site.
/// The poster and episode name open the season; the show's name opens the show.
private struct NextEpisodeCard: View {
    @ObservedObject var state = AppState.shared
    let e: NextEpisode
    @State private var poster: String?
    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Button { state.open(.season(e.show, e.season)) } label: { art }
                .buttonStyle(LiftButtonStyle())
                .help("Open \(e.show), \(Fmt.seasonName(e.season)). Right-click to drop the show.")
            Button { state.open(.show(e.show)) } label: {
                Text(e.show).font(.system(size: 14, weight: .semibold)).lineLimit(2).multilineTextAlignment(.leading)
            }
            .buttonStyle(TextLinkButtonStyle(color: Theme.ink))
            .help("Open \(e.show): all seasons")
            Button { state.open(.season(e.show, e.season)) } label: {
                Text(e.title ?? "").font(.system(size: 12)).lineLimit(1)
            }
            .buttonStyle(TextLinkButtonStyle(color: Theme.muted))
            .help("Open \(e.show), \(Fmt.seasonName(e.season))")
        }
        .frame(width: 128, alignment: .leading)
        .task(id: e.show) { poster = await ShowPosters.shared.poster(e.show) }
    }

    private var art: some View {
            ZStack(alignment: .topLeading) {
                Poster(path: poster, width: 128, initial: initialOf(e.show), tint: Theme.episode)
                Text(String(format: "S%02dE%02d", e.season, e.episode))
                    .font(.system(size: 11, weight: .bold)).foregroundColor(.white)
                    .padding(.horizontal, 7).padding(.vertical, 2)
                    .background(Capsule().fill(Color.black.opacity(0.72)))
                    .padding(6)
                if let more = e.more, more > 0 {
                    Text("+\(more)")
                        .font(.system(size: 11, weight: .bold)).foregroundColor(.white)
                        .padding(.horizontal, 7).padding(.vertical, 2)
                        .background(Capsule().fill(Color.black.opacity(0.72)))
                        .padding(6)
                        .frame(width: 128, alignment: .trailing)
                }
            }
    }
}

private struct ComingSoonPanel: View {
    @ObservedObject var state = AppState.shared
    let next: UpNext
    var body: some View {
        let soon = next.comingSoon ?? []
        if (!soon.isEmpty || next.comingSoonProblem != nil) && !state.isHidden("calendar") {
            Card {
                SectionTitle(text: "Coming soon", more: "Calendar", action: { state.select(.native("/calendar")) })
                if let problem = next.comingSoonProblem, !problem.isEmpty {
                    Text(problem).font(.system(size: 12)).foregroundColor(Theme.warn)
                }
                VStack(spacing: 0) {
                    ForEach(soon, id: \.self) { s in
                        Button {
                            if s.kind == "episode" {
                                if let season = s.season { state.open(.season(s.title, season)) } else { state.open(.show(s.title)) }
                            } else {
                                state.openFind(s.kind, s.title)
                            }
                        } label: { SoonRow(s: s) }
                        .buttonStyle(RowButtonStyle())
                        .help(s.kind == "episode" ? "Open \(s.title)" + (s.season.map { ", " + Fmt.seasonName($0) } ?? "") : "Open \(s.title)")
                    }
                }
            }
        }
    }
}

private struct SequelsPanel: View {
    @ObservedObject var state = AppState.shared
    let next: UpNext
    var body: some View {
        let movies = next.movies ?? []
        if !movies.isEmpty {
            Card {
                SectionTitle(text: "Sequels and prequels")
                ForEach(movies, id: \.self) { m in
                    HStack {
                        Circle().fill(Theme.movie).frame(width: 8, height: 8)
                        Button { state.openFind("movie", m.title, year: m.year) } label: {
                            Text(m.title + (m.year.map { " (\($0))" } ?? "")).font(.system(size: 13, weight: .medium))
                        }
                        .buttonStyle(TextLinkButtonStyle(color: Theme.ink))
                        .help("Open \(m.title)")
                        if let kind = m.kind { Tag(text: kind, color: Theme.movie) }
                        Spacer()
                        if let after = m.after {
                            HStack(spacing: 0) {
                                Text("after ").font(.system(size: 12)).foregroundColor(Theme.muted)
                                Button { state.openFind("movie", after) } label: { Text(after).font(.system(size: 12)).lineLimit(1) }
                                    .buttonStyle(TextLinkButtonStyle(color: Theme.muted))
                                    .help("Open \(after)")
                            }
                        }
                    }
                    .padding(.vertical, 4).padding(.horizontal, 6)
                }
            }
        }
    }
}

private struct SoonRow: View {
    let s: ComingSoon
    var body: some View {
        HStack(spacing: 10) {
            Text(Fmt.soon(s.at, dateOnly: s.dateOnly == true))
                .font(.system(size: 12, design: .monospaced)).foregroundColor(Theme.muted)
                .frame(width: 170, alignment: .leading)
            Text(s.title).font(.system(size: 13, weight: .medium)).lineLimit(1)
            if let d = s.detail, !d.isEmpty { Text(d).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1) }
            Spacer()
            if s.kind == "episode" && s.aired {
                if s.here == true { Tag(text: "aired, ready to watch", color: Theme.ok) } else { Tag(text: "aired, not here yet") }
            } else {
                Tag(text: s.what ?? s.kind, color: Theme.kindColor(s.kind))
                if s.here == true { Tag(text: "here early") }
            }
        }
        .padding(.vertical, 4).padding(.horizontal, 4)
    }
}

private struct TopLists: View {
    @ObservedObject var state = AppState.shared
    let stats: Stats
    var body: some View {
        let shows = stats.topShows ?? [], movies = stats.topMovies ?? [], again = stats.rewatched ?? []
        if !shows.isEmpty || !movies.isEmpty || !again.isEmpty {
            HStack(alignment: .top, spacing: 12) {
                if !shows.isEmpty {
                    Card {
                        SectionTitle(text: "Top shows")
                        ForEach(shows.prefix(10), id: \.self) { n in
                            Button { state.open(.show(n.name)) } label: { row(n.name, n.count, "episodes") }
                                .buttonStyle(RowButtonStyle())
                        }
                    }
                }
                if !movies.isEmpty {
                    Card {
                        SectionTitle(text: "Most-watched movies")
                        ForEach(movies.prefix(10), id: \.self) { n in
                            // The movie's own page; History when it isn't in the library.
                            Button { state.openFind("movie", n.name) } label: { row(n.name, n.count, "plays") }
                                .buttonStyle(RowButtonStyle())
                        }
                    }
                }
                if !again.isEmpty {
                    Card {
                        SectionTitle(text: "Most rewatched")
                        ForEach(again.prefix(10), id: \.self) { n in
                            // "Show · S01E02" opens that season; anything else the movie.
                            Button { state.openRanked(n.name) } label: { row(n.name, n.count, "plays") }
                                .buttonStyle(RowButtonStyle())
                        }
                    }
                }
            }
        }
    }

    private func row(_ name: String, _ count: Int?, _ unit: String) -> some View {
        HStack {
            Text(name).font(.system(size: 13)).lineLimit(1)
            Spacer()
            Text("\(Fmt.count(count)) \(unit)").font(.system(size: 12)).foregroundColor(Theme.muted)
        }
        .padding(.vertical, 3).padding(.horizontal, 4)
    }
}
