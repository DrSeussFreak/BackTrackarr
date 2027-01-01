import AppKit
import SwiftUI

/// A movie or an episode, laid out like the website's title page: the hero
/// band with every action, then cards for plays and ratings.
struct TitleView: View {
    @ObservedObject var state = AppState.shared
    let id: Int
    @State private var marking: MarkTarget?
    @State private var unmarking: MarkTarget?
    @State private var flash: String?
    @State private var flashBad = false

    var body: some View {
        Loaded(key: "title|\(id)|" + state.loadKey) { () -> TitleDetail in
            try await API.shared.get("/api/title/\(id)", [("user", state.userParam(everyone: "all"))])
        } content: { t, reload in
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if let flash { FlashLine(text: flash, bad: flashBad) }
                    hero(t)
                    cards(t, reload: reload)
                    TitleDetails(info: t.info)
                    plays(t)
                }
                .padding(.horizontal, 24).padding(.bottom, 24).padding(.top, 8)
                .frame(maxWidth: 1100, alignment: .leading)
                .frame(maxWidth: .infinity)
            }
        }
        .sheet(item: $marking) { target in MarkSheet(target: target) { marking = nil } }
        .sheet(item: $unmarking) { target in UnmarkSheet(target: target) { unmarking = nil } }
    }

    private func target(_ t: TitleDetail) -> MarkTarget {
        let m = t.media
        return MarkTarget(kind: m.isEpisode ? "episode" : "movie", mediaID: m.id ?? id, show: m.showTitle ?? "",
                          label: m.isEpisode ? "\(m.showTitle ?? "") \(m.episodeCode) · \(m.title)" : m.headline)
    }

    private func hero(_ t: TitleDetail) -> some View {
        let m = t.media
        return Hero(poster: t.info?.poster, symbol: m.isEpisode ? "tv" : "film") {
            HStack(spacing: 8) {
                Chip(text: m.isEpisode ? "Episode" : m.isMovie ? "Movie" : m.kind.capitalized,
                     fill: m.isMovie ? Color(hex: 0x7C3AED) : Color(hex: 0x0369A1), ink: .white)
                Text(metaLine(t.info)).font(.system(size: 13)).foregroundColor(Theme.heroInk.opacity(0.78))
            }
            if m.isEpisode {
                ShowLinks(show: m.showTitle ?? "", season: m.season ?? 0, code: m.episodeCode,
                          font: .system(size: 15, weight: .medium), color: Color(hex: 0xFED7AA))
            }
            Text(m.isEpisode ? m.title : m.headline)
                .font(.system(size: 34, weight: .bold)).foregroundColor(.white)
                .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
            HeroChips(info: t.info)
            HStack(spacing: 8) {
                if t.canMark == true {
                    Button { marking = target(t) } label: { Text("✓ Mark as watched…").lineLimit(1).fixedSize() }
                        .buttonStyle(AccentButtonStyle())
                        .help("Adds a play to one person's history. You see what will happen first.")
                    if !(t.plays ?? []).isEmpty {
                        Button { unmarking = target(t) } label: { Text("Mark as unwatched…").lineLimit(1).fixedSize() }
                            .buttonStyle(HeroGhostButtonStyle())
                            .help("Removes this title's plays from one person's history. You see what will be removed first. Plex isn't changed.")
                    }
                }
                if m.isEpisode || m.isMovie {
                    WatchControls(page: "/title/\(id)", pageQuery: [("user", state.markPerson)],
                                  kind: m.isEpisode ? "show" : "movie", title: m.isEpisode ? (m.showTitle ?? "") : m.title,
                                  year: m.isMovie ? m.year : nil, checkInID: t.canMark == true ? (m.id ?? id) : nil)
                } else if t.canMark == true {
                    CheckInButton(mediaID: m.id ?? id)
                }
                if m.isEpisode, let show = m.showTitle {
                    Button { state.open(.show(show)) } label: { Text("All seasons") }
                        .buttonStyle(HeroGhostButtonStyle())
                    DropShowButton(show: show, onDark: true)
                }
            }
            .padding(.top, 4)
        }
    }

    private func metaLine(_ info: TitleInfo?) -> String {
        [info?.released ?? "",
         info.flatMap { $0.minutes.map { "\($0) min" } } ?? "",
         info?.rated ?? "", info?.network ?? info?.studio ?? "", info?.status ?? ""]
            .filter { !$0.isEmpty }.joined(separator: " · ")
    }

    /// The row of cards under the hero: how often, and ratings.
    private func cards(_ t: TitleDetail, reload: @escaping () -> Void) -> some View {
        let plays = t.plays ?? []
        let others = (t.ratings ?? []).filter { $0.user != state.markPerson }
        return LazyVGrid(columns: [GridItem(.adaptive(minimum: 170), spacing: 12)], alignment: .leading, spacing: 12) {
            StatCard(label: "Watched", value: "\(plays.count)×")
            if t.canMark == true {
                RateCard(mediaID: t.media.id ?? id, ratings: t.ratings ?? []) { message, bad in
                    flash = message; flashBad = bad
                    if !bad { reload() }
                }
                .gridCellColumns2()
            }
            ForEach(others, id: \.self) { r in
                StatCard(label: "\(state.displayName(r.user))'s rating", value: score(r.rating), note: "of 10" + (r.at.map { ", rated " + Fmt.dateIn($0) } ?? ""))
            }
        }
    }

    private func plays(_ t: TitleDetail) -> some View {
        let plays = t.plays ?? []
        return Card {
            SectionTitle(text: "Each time it was watched", note: state.viewer == .everyone ? "by everyone" : "by " + state.viewerLabel)
            if plays.isEmpty { EmptyNote(icon: "eye.slash", text: "Not watched yet.") }
            ForEach(plays) { p in
                HStack {
                    Text(Fmt.date(p.watchedAt)).font(.system(size: 13, design: .monospaced))
                    Spacer()
                    Text(state.displayName(p.user)).font(.system(size: 13)).foregroundColor(Theme.accent)
                    if let s = p.source, !s.isEmpty {
                        Text(s + (playerLabel(p.player, p.product).map { " · " + $0 } ?? "")).font(.system(size: 12)).foregroundColor(Theme.muted)
                    }
                }
                .padding(.vertical, 2)
                Rectangle().fill(Theme.line).frame(height: 1)
            }
        }
    }
}

func score(_ r: Double) -> String {
    r == r.rounded() ? String(Int(r)) : String(format: "%.1f", r)
}

/// A small card with a label and a big number (.card on the site).
struct StatCard: View {
    let label: String
    let value: String
    var note = ""
    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(label).font(.system(size: 13)).foregroundColor(Theme.muted)
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                Text(value).font(.system(size: 24, weight: .semibold).monospacedDigit()).lineLimit(1).minimumScaleFactor(0.6)
                if !note.isEmpty { Text(note).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1) }
            }
        }
        .padding(.horizontal, 16).padding(.vertical, 14)
        .frame(maxWidth: .infinity, minHeight: 78, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 14).fill(Theme.panel).cardShadow())
        .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.line))
    }
}

extension View {
    /// LazyVGrid can't span columns on macOS 12; a wider minimum does the job.
    func gridCellColumns2() -> some View { frame(minWidth: 340) }
}

/// Ten stars for the person the app records for. Ratings stay in
/// BackTrackarr and go to rating services; never to Plex.
struct RateCard: View {
    @ObservedObject var state = AppState.shared
    let mediaID: Int
    let ratings: [UserRating]
    let done: (String, Bool) -> Void
    @State private var busy = false
    @State private var shown: Double?

    private var mine: Double { shown ?? ratings.first { $0.user == state.markPerson }?.rating ?? 0 }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(state.people.count > 1 ? "\(state.displayName(state.markPerson))'s rating" : "Your rating")
                .font(.system(size: 13)).foregroundColor(Theme.muted)
            StarRow(rating: mine) { n in Task { await rate(Double(n)) } }
                .disabled(busy)
            HStack(spacing: 6) {
                if mine > 0 {
                    Text(score(mine)).font(.system(size: 12, weight: .bold))
                    Text("of 10").font(.system(size: 12)).foregroundColor(Theme.muted)
                    Button("clear") { Task { await rate(0) } }
                        .buttonStyle(.plain).font(.system(size: 12)).foregroundColor(Theme.muted)
                        .help("Clear the rating here. Other services keep theirs.")
                } else {
                    Text("Click a star to rate").font(.system(size: 12)).foregroundColor(Theme.muted)
                }
                if busy { ProgressView().controlSize(.mini) }
            }
        }
        .padding(.horizontal, 16).padding(.vertical, 12)
        .frame(maxWidth: .infinity, minHeight: 78, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 14).fill(Theme.panel).cardShadow())
        .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.line))
    }

    private func rate(_ value: Double) async {
        busy = true
        defer { busy = false }
        do {
            let r: RateReply = try await API.shared.post("/title/\(mediaID)/rate",
                                                         form: [("rating", score(value)), ("user", state.markPerson)])
            shown = value
            done(r.message ?? "Saved.", false)
        } catch {
            done("Couldn't save the rating: " + error.localizedDescription, true)
        }
    }
}

/// Score and genres on the hero, and the tagline.
struct HeroChips: View {
    let info: TitleInfo?
    var body: some View {
        let genres = info?.genres ?? []
        if (info?.score ?? 0) > 0 || !genres.isEmpty {
            HStack(spacing: 6) {
                if let s = info?.score, s > 0 {
                    Chip(text: String(format: "★ %.1f TMDB", s), fill: Theme.star, ink: Color(hex: 0x1C1C1A))
                        .help(String(format: "%.1f of 10 from %@ TMDB users", s, Fmt.count(info?.votes)))
                }
                ForEach(genres.prefix(5), id: \.self) { Chip(text: $0) }
            }
        }
        if let tagline = info?.tagline, !tagline.isEmpty {
            Text(tagline).font(.system(size: 14)).italic().foregroundColor(Theme.heroInk.opacity(0.85))
        }
    }
}

/// The summary, cast, links and library, in one panel (.titleinfo).
struct TitleDetails: View {
    let info: TitleInfo?
    var body: some View {
        let hasAny = info?.summary?.isEmpty == false || !(info?.people ?? []).isEmpty || !(info?.cast ?? []).isEmpty
            || !(info?.library ?? []).isEmpty || !(info?.links ?? []).isEmpty || info?.nextAir?.isEmpty == false
        if hasAny {
            Card {
                if let summary = info?.summary, !summary.isEmpty {
                    Text(summary).font(.system(size: 15)).lineSpacing(3)
                        .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                }
                if let next = info?.nextAir, !next.isEmpty {
                    Text("**Next episode:** \(next)" + (info?.nextName.map { ", “\($0)”" } ?? "")).font(.system(size: 13))
                }
                InfoDetails(info: info)
                LibraryAndLinks(info: info)
                AutoDeleteSection(info: info)
                if let from = info?.from, !from.isEmpty {
                    Text("Details from \(from)" + (from.contains("TMDB") ? ". This product uses the TMDB API but is not endorsed or certified by TMDB." : "."))
                        .font(.system(size: 11)).foregroundColor(Theme.muted)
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
            VStack(alignment: .leading, spacing: 8) {
                Text("Cast").font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.muted)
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

/// Where the title is (Plex, Sonarr, Radarr) and links to it elsewhere.
struct LibraryAndLinks: View {
    @ObservedObject var state = AppState.shared
    let info: TitleInfo?
    var body: some View {
        let library = info?.library ?? [], links = info?.links ?? []
        if !library.isEmpty || !links.isEmpty || info?.trailer?.isEmpty == false {
            VStack(alignment: .leading, spacing: 8) {
                if !links.isEmpty || info?.trailer?.isEmpty == false {
                    HStack(spacing: 8) {
                        if let trailer = info?.trailer, !trailer.isEmpty {
                            Button { open(trailer) } label: { Text("▶ Trailer") }.buttonStyle(AccentButtonStyle())
                        }
                        ForEach(links, id: \.self) { l in
                            Button(l.name + " ↗") { open(l.url) }.buttonStyle(GhostButtonStyle())
                        }
                    }
                }
                if !library.isEmpty {
                    Text("In your library").font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.muted).padding(.top, 4)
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
            }
        }
    }

    /// Addresses on the site open in the app; others in the browser.
    private func open(_ address: String) {
        if address.hasPrefix("/") { state.openSite(address); return }
        if let url = URL(string: address) { Web.openOutside(url) }
    }
}
