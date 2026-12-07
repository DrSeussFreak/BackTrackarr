import AppKit
import SwiftUI

/// A movie or an episode.
struct TitleView: View {
    @ObservedObject var state = AppState.shared
    let id: Int
    @State private var marking: MarkTarget?

    var body: some View {
        Loaded(key: "title|\(id)|" + state.loadKey) { () -> TitleDetail in
            try await API.shared.get("/api/title/\(id)", [("user", state.userParam(everyone: "all"))])
        } content: { t, _ in
            ScrollView {
                VStack(alignment: .leading, spacing: 22) {
                    header(t)
                    InfoDetails(info: t.info)
                    plays(t)
                    if let ratings = t.ratings, !ratings.isEmpty { RatingsCard(ratings: ratings) }
                    LibraryAndLinks(info: t.info)
                }
                .padding(24)
                .frame(maxWidth: 1000, alignment: .leading)
            }
        }
        .sheet(item: $marking) { target in MarkSheet(target: target) { marking = nil } }
    }

    private func header(_ t: TitleDetail) -> some View {
        let m = t.media
        return HStack(alignment: .top, spacing: 22) {
            Poster(path: t.info?.poster, width: 180, symbol: m.isEpisode ? "tv" : "film")
            VStack(alignment: .leading, spacing: 10) {
                Tag(text: m.isEpisode ? "Episode" : m.isMovie ? "Movie" : m.kind.capitalized, color: Theme.kindColor(m.kind))
                if m.isEpisode {
                    Button { state.open(.season(m.showTitle ?? "", m.season ?? 0)) } label: {
                        Text((m.showTitle ?? "") + " · " + m.episodeCode).font(.system(size: 14, weight: .medium)).foregroundColor(Theme.accent)
                    }
                    .buttonStyle(.plain).help("Open the season")
                    Text(m.title).font(.system(size: 28, weight: .bold)).textSelection(.enabled)
                } else {
                    Text(m.headline).font(.system(size: 28, weight: .bold)).textSelection(.enabled)
                }
                if let tagline = t.info?.tagline, !tagline.isEmpty {
                    Text(tagline).font(.system(size: 14)).italic().foregroundColor(Theme.muted)
                }
                FactsLine(info: t.info)
                if let summary = t.info?.summary, !summary.isEmpty {
                    Text(summary).font(.system(size: 13)).foregroundColor(Theme.ink.opacity(0.9))
                        .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                }
                HStack(spacing: 10) {
                    if t.canMark == true {
                        Button {
                            marking = MarkTarget(kind: m.isEpisode ? "episode" : "movie", mediaID: m.id ?? id,
                                                 show: m.showTitle ?? "", label: m.isEpisode ? "\(m.showTitle ?? "") \(m.episodeCode) · \(m.title)" : m.headline)
                        } label: { Label("Mark as Watched…", systemImage: "checkmark.circle") }
                        .buttonStyle(AccentButtonStyle())
                    }
                    if m.isEpisode, let show = m.showTitle {
                        Button { state.open(.show(show)) } label: { Label("All Seasons", systemImage: "rectangle.stack") }
                            .buttonStyle(GhostButtonStyle())
                    }
                    Button { state.open(.web("/title/\(id)")) } label: { Label("Open on Website", systemImage: "globe") }
                        .buttonStyle(GhostButtonStyle())
                }
                .padding(.top, 4)
            }
        }
    }

    private func plays(_ t: TitleDetail) -> some View {
        let plays = t.plays ?? []
        return Card {
            SectionTitle(text: plays.isEmpty ? "Not watched yet" : plays.count == 1 ? "Watched once" : "Watched \(plays.count) times",
                         note: state.viewer == .everyone ? "by everyone" : "by " + state.viewerLabel)
            ForEach(plays) { p in
                HStack {
                    Image(systemName: "checkmark.circle.fill").foregroundColor(Theme.ok)
                    Text(Fmt.date(p.watchedAt)).font(.system(size: 13))
                    Spacer()
                    Text(state.displayName(p.user)).font(.system(size: 12)).foregroundColor(Theme.ink.opacity(0.8))
                    if let s = p.source, !s.isEmpty { Tag(text: s) }
                }
            }
        }
    }
}

/// Year, length, rating, genres and the like, on one line.
struct FactsLine: View {
    let info: TitleInfo?
    var body: some View {
        let parts: [String] = [
            info?.released ?? "",
            info.flatMap { $0.minutes.map { m in m >= 60 ? "\(m / 60) h \(m % 60) min" : "\(m) min" } } ?? "",
            info?.rated ?? "",
            (info?.genres ?? []).prefix(4).joined(separator: ", "),
            info?.network ?? info?.studio ?? "",
            info?.status ?? "",
        ].filter { !$0.isEmpty }
        HStack(spacing: 10) {
            if !parts.isEmpty {
                Text(parts.joined(separator: "  ·  ")).font(.system(size: 12)).foregroundColor(Theme.muted)
            }
            if let score = info?.score, score > 0 {
                Tag(text: String(format: "★ %.1f", score) + (info?.votes.map { " (\(Fmt.count($0)))" } ?? ""), color: Theme.warn)
            }
        }
    }
}

/// Cast and crew.
struct InfoDetails: View {
    let info: TitleInfo?
    var body: some View {
        let people = info?.people ?? []
        let cast = info?.cast ?? []
        let crew = info?.crew ?? []
        if !people.isEmpty || !cast.isEmpty || !crew.isEmpty {
            Card {
                SectionTitle(text: "Cast and crew")
                if !crew.isEmpty {
                    Text(crew.joined(separator: " · ")).font(.system(size: 12)).foregroundColor(Theme.ink.opacity(0.85))
                }
                if !people.isEmpty {
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 190), spacing: 10, alignment: .leading)], alignment: .leading, spacing: 6) {
                        ForEach(people.prefix(18), id: \.self) { p in
                            VStack(alignment: .leading, spacing: 1) {
                                Text(p.name).font(.system(size: 12, weight: .medium))
                                if let role = p.role, !role.isEmpty { Text(role).font(.system(size: 11)).foregroundColor(Theme.muted).lineLimit(1) }
                            }
                        }
                    }
                } else if !cast.isEmpty {
                    Text(cast.prefix(12).joined(separator: ", ")).font(.system(size: 12))
                }
            }
        }
    }
}

struct RatingsCard: View {
    @ObservedObject var state = AppState.shared
    let ratings: [UserRating]
    var body: some View {
        Card {
            SectionTitle(text: "Ratings")
            ForEach(ratings, id: \.self) { r in
                HStack {
                    Text(state.displayName(r.user)).font(.system(size: 13))
                    Spacer()
                    Text(String(format: "%.1f / 10", r.rating)).font(.system(size: 13, weight: .semibold)).foregroundColor(Theme.warn)
                }
            }
        }
    }
}

/// Where the title is (Plex, Sonarr, Radarr) and links to it elsewhere.
struct LibraryAndLinks: View {
    @ObservedObject var state = AppState.shared
    let info: TitleInfo?
    var body: some View {
        let library = info?.library ?? [], links = info?.links ?? []
        if !library.isEmpty || !links.isEmpty || info?.trailer?.isEmpty == false {
            Card {
                if !library.isEmpty {
                    SectionTitle(text: "In your library")
                    ForEach(library, id: \.self) { l in
                        HStack {
                            Image(systemName: "externaldrive").foregroundColor(Theme.muted)
                            Text(l.where).font(.system(size: 13, weight: .medium))
                            if let note = l.note, !note.isEmpty { Text(note).font(.system(size: 12)).foregroundColor(Theme.muted) }
                            Spacer()
                            if let u = l.url, !u.isEmpty {
                                Button("Open") { open(u) }.buttonStyle(GhostButtonStyle())
                            }
                        }
                    }
                }
                if !links.isEmpty || info?.trailer?.isEmpty == false {
                    SectionTitle(text: "Elsewhere").padding(.top, library.isEmpty ? 0 : 8)
                    HStack(spacing: 8) {
                        if let trailer = info?.trailer, !trailer.isEmpty {
                            Button { open(trailer) } label: { Label("Trailer", systemImage: "play.rectangle") }.buttonStyle(GhostButtonStyle())
                        }
                        ForEach(links, id: \.self) { l in
                            Button(l.name) { open(l.url) }.buttonStyle(GhostButtonStyle())
                        }
                    }
                }
            }
        }
    }

    /// Addresses on the site open in the app; others in the browser.
    private func open(_ address: String) {
        if address.hasPrefix("/") { state.open(.web(address)); return }
        if let url = URL(string: address) { Web.openOutside(url) }
    }
}
