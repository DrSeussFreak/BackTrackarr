import SwiftUI

struct DashboardView: View {
    @ObservedObject var state = AppState.shared

    private struct Data {
        let stats: Stats
        let upNext: UpNext
    }

    var body: some View {
        Loaded(key: "dash|" + state.loadKey) { () -> Data in
            async let stats: Stats = API.shared.get("/api/stats", [("user", state.userParam(everyone: nil))])
            async let next: UpNext = API.shared.get("/api/upnext", [("user", state.userParam(everyone: nil))])
            return try await Data(stats: stats, upNext: next)
        } content: { data, reload in
            ScrollView {
                VStack(alignment: .leading, spacing: 24) {
                    PageTitle(title: "Dashboard", subtitle: "What \(state.viewerLabel == "Everyone" ? "everyone has" : state.viewerLabel + " has") watched") {
                        Button { reload() } label: { Label("Refresh", systemImage: "arrow.clockwise") }
                            .buttonStyle(GhostButtonStyle())
                    }
                    StatTiles(stats: data.stats)
                    ContinueWatching(next: data.upNext)
                    TopLists(stats: data.stats)
                }
                .padding(24)
                .frame(maxWidth: 1100, alignment: .leading)
            }
        }
    }
}

private struct StatTiles: View {
    let stats: Stats
    var body: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
            tile("Plays", Fmt.count(stats.plays), "play.fill")
            tile("Movies", Fmt.count(stats.movies), "film")
            tile("Episodes", Fmt.count(stats.episodes), "tv")
            tile("Shows", Fmt.count(stats.shows), "rectangle.stack")
            tile("Time watched", Fmt.hours(stats.seconds), "clock")
            tile("This year", Fmt.count(stats.thisYear), "calendar")
        }
    }

    private func tile(_ label: String, _ value: String, _ icon: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Label(label, systemImage: icon).font(.system(size: 12)).foregroundColor(Theme.muted)
            Text(value).font(.system(size: 24, weight: .bold)).foregroundColor(Theme.ink)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 12).fill(Theme.panel))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line))
    }
}

struct ContinueWatching: View {
    @ObservedObject var state = AppState.shared
    let next: UpNext

    var body: some View {
        let episodes = next.episodes ?? [], movies = next.movies ?? [], soon = next.comingSoon ?? []
        VStack(alignment: .leading, spacing: 12) {
            SectionTitle(text: "Continue watching",
                         note: next.user.map { "for " + state.displayName($0) } ?? "")
            if episodes.isEmpty && movies.isEmpty && soon.isEmpty {
                Card { EmptyNote(icon: "checkmark.circle", text: "You're caught up, and nothing is due soon.") }
            }
            if !episodes.isEmpty {
                LazyVGrid(columns: [GridItem(.adaptive(minimum: 230), spacing: 12)], spacing: 12) {
                    ForEach(episodes, id: \.self) { e in
                        Button { state.open(.season(e.show, e.season)) } label: { NextEpisodeCard(e: e) }
                            .buttonStyle(RowButtonStyle())
                            .help("Open \(e.show), \(Fmt.seasonName(e.season))")
                    }
                }
            }
            if !movies.isEmpty {
                Card {
                    Text("Sequels and prequels").font(.system(size: 14, weight: .semibold))
                    ForEach(movies, id: \.self) { m in
                        Button { state.open(.history(m.after ?? m.series ?? m.title)) } label: {
                            HStack {
                                Image(systemName: "film").foregroundColor(Theme.movie)
                                Text(m.title + (m.year.map { " (\($0))" } ?? "")).font(.system(size: 13, weight: .medium))
                                if let kind = m.kind { Tag(text: kind, color: Theme.movie) }
                                Spacer()
                                if let after = m.after { Text("after " + after).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1) }
                            }
                            .padding(.vertical, 4).padding(.horizontal, 4)
                        }
                        .buttonStyle(RowButtonStyle())
                        .help("Show plays from this series in History")
                    }
                }
            }
            if !soon.isEmpty || next.comingSoonProblem != nil {
                Card {
                    Text("Coming soon").font(.system(size: 14, weight: .semibold))
                    if let problem = next.comingSoonProblem, !problem.isEmpty {
                        Text(problem).font(.system(size: 12)).foregroundColor(Theme.warn)
                    }
                    ForEach(soon, id: \.self) { s in
                        Button {
                            if s.kind == "episode" {
                                if let season = s.season { state.open(.season(s.title, season)) } else { state.open(.show(s.title)) }
                            }
                        } label: { SoonRow(s: s) }
                        .buttonStyle(RowButtonStyle())
                        .disabled(s.kind != "episode")
                    }
                }
            }
        }
    }
}

private struct NextEpisodeCard: View {
    let e: NextEpisode
    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Image(systemName: "play.circle.fill").foregroundColor(Theme.accent).font(.system(size: 18))
                Text(e.show).font(.system(size: 14, weight: .semibold)).lineLimit(1)
                Spacer()
            }
            Text(String(format: "S%02dE%02d", e.season, e.episode) + (e.title.map { " · " + $0 } ?? ""))
                .font(.system(size: 12)).foregroundColor(Theme.ink.opacity(0.85)).lineLimit(1)
            HStack {
                if let more = e.more, more > 0 { Tag(text: "+\(more) more", color: Theme.episode) }
                Spacer()
                if let last = e.lastWatched, last > 0 {
                    Text("watched " + Fmt.ago(last)).font(.system(size: 11)).foregroundColor(Theme.muted)
                }
            }
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 12).fill(Theme.panel))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line))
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
        let shows = stats.topShows ?? [], movies = stats.topMovies ?? []
        if !shows.isEmpty || !movies.isEmpty {
            HStack(alignment: .top, spacing: 12) {
                if !shows.isEmpty {
                    Card {
                        Text("Most watched shows").font(.system(size: 14, weight: .semibold))
                        ForEach(shows.prefix(10), id: \.self) { n in
                            Button { state.open(.show(n.name)) } label: { row(n.name, n.count, "episodes") }
                                .buttonStyle(RowButtonStyle())
                        }
                    }
                }
                if !movies.isEmpty {
                    Card {
                        Text("Most watched movies").font(.system(size: 14, weight: .semibold))
                        ForEach(movies.prefix(10), id: \.self) { n in
                            Button {
                                // The name ends in the year, which a search of titles won't match.
                                state.open(.history(n.name.replacingOccurrences(of: #" \(\d{4}\)$"#, with: "", options: .regularExpression)))
                            } label: { row(n.name, n.count, "plays") }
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
