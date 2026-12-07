import SwiftUI

/// A show: what it is, and its seasons.
struct ShowView: View {
    @ObservedObject var state = AppState.shared
    let show: String
    @State private var marking: MarkTarget?

    var body: some View {
        Loaded(key: "show|\(show)|" + state.loadKey) { () -> ShowDetail in
            try await API.shared.get("/api/show", [("t", show), ("user", state.userParam(everyone: "all"))])
        } content: { d, _ in
            ScrollView {
                VStack(alignment: .leading, spacing: 22) {
                    HStack(alignment: .top, spacing: 22) {
                        Poster(path: d.info?.poster, width: 180, symbol: "tv")
                        VStack(alignment: .leading, spacing: 10) {
                            Tag(text: "Show", color: Theme.episode)
                            Text(d.show).font(.system(size: 28, weight: .bold)).textSelection(.enabled)
                            FactsLine(info: d.info)
                            if let summary = d.info?.summary, !summary.isEmpty {
                                Text(summary).font(.system(size: 13)).foregroundColor(Theme.ink.opacity(0.9))
                                    .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                            }
                            if let next = d.info?.nextAir, !next.isEmpty {
                                Label("Next episode \(next)" + (d.info?.nextName.map { ": " + $0 } ?? ""), systemImage: "calendar")
                                    .font(.system(size: 12)).foregroundColor(Theme.episode)
                            }
                            Progress(watched: d.watched ?? 0, total: d.total ?? 0, who: state.viewerLabel)
                            HStack(spacing: 10) {
                                Button {
                                    marking = MarkTarget(kind: "show", show: d.show, label: d.show + ", every episode")
                                } label: { Label("Mark Whole Show as Watched…", systemImage: "checkmark.circle") }
                                .buttonStyle(AccentButtonStyle())
                                Button { state.open(.web("/show?" + API.formEncode([("t", d.show)]))) } label: { Label("Open on Website", systemImage: "globe") }
                                    .buttonStyle(GhostButtonStyle())
                            }
                            .padding(.top, 4)
                        }
                    }

                    SectionTitle(text: "Seasons")
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 200), spacing: 12)], spacing: 12) {
                        ForEach(d.seasons ?? [], id: \.self) { s in
                            Button { state.open(.season(d.show, s.number)) } label: { SeasonCard(s: s) }
                                .buttonStyle(RowButtonStyle())
                        }
                    }
                    InfoDetails(info: d.info)
                    if let ratings = d.ratings, !ratings.isEmpty { RatingsCard(ratings: ratings) }
                    LibraryAndLinks(info: d.info)
                }
                .padding(24)
                .frame(maxWidth: 1000, alignment: .leading)
            }
        }
        .sheet(item: $marking) { target in MarkSheet(target: target) { marking = nil } }
    }
}

private struct SeasonCard: View {
    let s: SeasonRow
    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                Text(Fmt.seasonName(s.number)).font(.system(size: 15, weight: .semibold))
                Spacer()
                if s.total > 0 && s.watched >= s.total {
                    Image(systemName: "checkmark.circle.fill").foregroundColor(Theme.ok)
                } else {
                    Image(systemName: "chevron.right").foregroundColor(Theme.muted)
                }
            }
            Bar(value: s.total > 0 ? Double(s.watched) / Double(s.total) : 0, color: s.watched >= s.total ? Theme.ok : Theme.accent)
            Text("\(s.watched) of \(s.total) episodes watched").font(.system(size: 12)).foregroundColor(Theme.muted)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 12).fill(Theme.panel))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line))
    }
}

private struct Progress: View {
    let watched: Int
    let total: Int
    let who: String
    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text("\(who): \(watched) of \(total) episodes watched").font(.system(size: 12)).foregroundColor(Theme.muted)
            Bar(value: total > 0 ? Double(watched) / Double(total) : 0, color: total > 0 && watched >= total ? Theme.ok : Theme.accent)
                .frame(maxWidth: 360)
        }
    }
}

/// One season's episodes.
struct SeasonView: View {
    @ObservedObject var state = AppState.shared
    let show: String
    let season: Int
    @State private var marking: MarkTarget?

    var body: some View {
        Loaded(key: "season|\(show)|\(season)|" + state.loadKey) { () -> ShowDetail in
            try await API.shared.get("/api/show", [("t", show), ("s", String(season)), ("user", state.userParam(everyone: "all"))])
        } content: { d, _ in
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    PageTitle(title: Fmt.seasonName(season), subtitle: show) {
                        HStack(spacing: 10) {
                            Button { state.open(.show(show)) } label: { Label("All Seasons", systemImage: "rectangle.stack") }
                                .buttonStyle(GhostButtonStyle())
                            Button {
                                marking = MarkTarget(kind: "season", show: show, season: season, label: "\(show), \(Fmt.seasonName(season))")
                            } label: { Label("Mark Season as Watched…", systemImage: "checkmark.circle") }
                            .buttonStyle(AccentButtonStyle())
                        }
                    }
                    Progress(watched: d.watched ?? 0, total: d.total ?? 0, who: state.viewerLabel)
                    VStack(spacing: 2) {
                        ForEach(d.episodes ?? [], id: \.self) { e in
                            EpisodeLine(e: e, open: {
                                if let id = e.mediaId, id > 0 { state.open(.title(id)) }
                            }, mark: {
                                marking = MarkTarget(kind: "season", show: show, season: e.season, episode: e.number,
                                                     label: String(format: "%@ S%02dE%02d", show, e.season, e.number) + (e.title.map { " · " + $0 } ?? ""))
                            })
                        }
                    }
                    .padding(8)
                    .background(RoundedRectangle(cornerRadius: 12).fill(Theme.panel))
                    .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line))
                }
                .padding(24)
                .frame(maxWidth: 1000, alignment: .leading)
            }
        }
        .sheet(item: $marking) { target in MarkSheet(target: target) { marking = nil } }
    }
}

private struct EpisodeLine: View {
    let e: EpisodeRow
    let open: () -> Void
    let mark: () -> Void

    var body: some View {
        HStack(spacing: 12) {
            Button(action: open) {
                HStack(spacing: 12) {
                    Image(systemName: e.plays > 0 ? "checkmark.circle.fill" : "circle")
                        .font(.system(size: 17))
                        .foregroundColor(e.plays > 0 ? Theme.ok : Theme.muted)
                    Text(String(format: "E%02d", e.number)).font(.system(size: 12, design: .monospaced)).foregroundColor(Theme.muted)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(e.title ?? "Episode \(e.number)").font(.system(size: 13, weight: .medium)).lineLimit(1)
                        HStack(spacing: 8) {
                            if let r = e.released, !r.isEmpty { Text(r).font(.system(size: 11)).foregroundColor(Theme.muted) }
                            if !e.aired { Tag(text: "not out yet", color: Theme.warn) }
                            if e.plays > 1 { Tag(text: "watched \(e.plays) times", color: Theme.ok) }
                            if let last = e.last, last > 0 { Text("last " + Fmt.ago(last)).font(.system(size: 11)).foregroundColor(Theme.muted) }
                        }
                    }
                    Spacer()
                    if (e.mediaId ?? 0) > 0 { Image(systemName: "chevron.right").font(.system(size: 10)).foregroundColor(Theme.muted) }
                }
                .padding(.horizontal, 8).padding(.vertical, 6)
            }
            .buttonStyle(RowButtonStyle())
            .disabled((e.mediaId ?? 0) == 0)

            if e.aired && e.plays == 0 {
                Button("Mark…", action: mark).buttonStyle(GhostButtonStyle()).help("Mark this episode as watched")
            }
        }
    }
}
