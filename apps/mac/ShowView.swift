import SwiftUI

/// A show: what it is, and its seasons. Laid out like the website's show page.
struct ShowView: View {
    @ObservedObject var state = AppState.shared
    let show: String
    @State private var marking: MarkTarget?
    @State private var unmarking: MarkTarget?

    var body: some View {
        Loaded(key: "show|\(show)|" + state.loadKey) { () -> ShowDetail in
            try await API.shared.get("/api/show", [("t", show), ("user", state.userParam(everyone: "all"))])
        } content: { d, reload in
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    Hero(poster: d.info?.poster, symbol: "tv") {
                        HStack(spacing: 8) {
                            Chip(text: "Show", fill: Color(hex: 0x0369A1), ink: .white)
                            Text([d.info?.released ?? "", d.info?.network ?? "", d.info?.status ?? "",
                                  (d.info?.seasons).map { "\($0) season\($0 == 1 ? "" : "s")" } ?? ""]
                                    .filter { !$0.isEmpty }.joined(separator: " · "))
                                .font(.system(size: 13)).foregroundColor(Theme.heroInk.opacity(0.78))
                        }
                        Text(d.show).font(.system(size: 34, weight: .bold)).foregroundColor(.white)
                            .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                        HeroChips(info: d.info)
                        Progress(watched: d.watched ?? 0, total: d.total ?? 0, who: state.viewerLabel, onDark: true)
                        HStack(spacing: 8) {
                            Button { marking = MarkTarget(kind: "show", show: d.show, label: d.show + ", every episode") } label: {
                                Text("✓ Mark whole show as watched…")
                            }
                            .buttonStyle(AccentButtonStyle())
                            if (d.plays ?? 0) > 0 || (d.watched ?? 0) > 0 {
                                Button { unmarking = MarkTarget(kind: "show", show: d.show, label: d.show + ", every episode") } label: {
                                    Text("Mark as unwatched…")
                                }
                                .buttonStyle(HeroGhostButtonStyle())
                                .help("Removes the show's plays from one person's history. You see what will be removed first. Plex isn't changed.")
                            }
                            WatchControls(page: "/show", pageQuery: [("t", d.show), ("user", state.markPerson)], kind: "show", title: d.show)
                            DropShowButton(show: d.show, known: state.droppedFor(d), onDark: true, changed: reload)
                        }
                        .padding(.top, 4)
                    }

                    Card {
                        SectionTitle(text: "Seasons")
                        LazyVGrid(columns: [GridItem(.adaptive(minimum: 200), spacing: 12)], spacing: 12) {
                            ForEach(d.seasons ?? [], id: \.self) { s in
                                Button { state.open(.season(d.show, s.number)) } label: { SeasonCard(s: s) }
                                    .buttonStyle(LiftButtonStyle())
                            }
                        }
                    }
                    if let ratings = d.ratings, !ratings.isEmpty {
                        LazyVGrid(columns: [GridItem(.adaptive(minimum: 170), spacing: 12)], alignment: .leading, spacing: 12) {
                            ForEach(ratings, id: \.self) { r in
                                StatCard(label: "\(state.displayName(r.user))'s rating", value: score(r.rating), note: "of 10")
                            }
                        }
                    }
                    TitleDetails(info: d.info)
                }
                .padding(.horizontal, 24).padding(.bottom, 24).padding(.top, 8)
                .frame(maxWidth: 1100, alignment: .leading)
                .frame(maxWidth: .infinity)
            }
        }
        .sheet(item: $marking) { target in MarkSheet(target: target) { marking = nil } }
        .sheet(item: $unmarking) { target in UnmarkSheet(target: target) { unmarking = nil } }
    }

    /// The website's page for the show, for the person picked in the app.
    private func webShowPage(_ title: String) -> String {
        var q = [("t", title)]
        if !state.markPerson.isEmpty { q.append(("user", state.markPerson)) }
        return "/show?" + API.formEncode(q)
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
            Text("\(s.watched) of \(Fmt.plural(s.total, "episode")) watched").font(.system(size: 12)).foregroundColor(Theme.muted)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.raised))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
    }
}

private struct Progress: View {
    let watched: Int
    let total: Int
    let who: String
    var onDark = false
    var body: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text("\(who): \(watched) of \(Fmt.plural(total, "episode")) watched").font(.system(size: 12))
                .foregroundColor(onDark ? Theme.heroInk.opacity(0.78) : Theme.muted)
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
    @State private var unmarking: MarkTarget?

    var body: some View {
        Loaded(key: "season|\(show)|\(season)|" + state.loadKey) { () -> ShowDetail in
            try await API.shared.get("/api/show", [("t", show), ("s", String(season)), ("user", state.userParam(everyone: "all"))])
        } content: { d, reload in
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    PageTitle(title: Fmt.seasonName(season), subtitle: show,
                              subtitleAction: { state.open(.show(show)) }, subtitleHelp: "Open \(show): all seasons") {
                        HStack(spacing: 10) {
                            Button { state.open(.show(show)) } label: { Label("All seasons", systemImage: "rectangle.stack") }
                                .buttonStyle(GhostButtonStyle())
                            DropShowButton(show: show, known: state.droppedFor(d), changed: reload)
                            PagePlezyButton(page: "/show", query: [("t", show), ("s", String(season))])
                            if (d.watched ?? 0) > 0 {
                                Button {
                                    unmarking = MarkTarget(kind: "season", show: show, season: season, label: "\(show), \(Fmt.seasonName(season))")
                                } label: { Text("Mark as unwatched…") }
                                .buttonStyle(GhostButtonStyle())
                                .help("Removes this season's plays from one person's history. Plex isn't changed.")
                            }
                            Button {
                                marking = MarkTarget(kind: "season", show: show, season: season, label: "\(show), \(Fmt.seasonName(season))")
                            } label: { Text("✓ Mark season as watched…") }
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
                            }, unmark: {
                                unmarking = MarkTarget(kind: "season", show: show, season: e.season, episode: e.number,
                                                       label: String(format: "%@ S%02dE%02d", show, e.season, e.number) + (e.title.map { " · " + $0 } ?? ""))
                            })
                        }
                    }
                    .padding(8)
                    .background(RoundedRectangle(cornerRadius: 14).fill(Theme.panel).cardShadow())
                    .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.line))
                }
                .padding(.horizontal, 24).padding(.bottom, 24).padding(.top, 8)
                .frame(maxWidth: 1100, alignment: .leading)
                .frame(maxWidth: .infinity)
            }
        }
        .sheet(item: $marking) { target in MarkSheet(target: target) { marking = nil } }
        .sheet(item: $unmarking) { target in UnmarkSheet(target: target) { unmarking = nil } }
    }
}

private struct EpisodeLine: View {
    let e: EpisodeRow
    let open: () -> Void
    let mark: () -> Void
    let unmark: () -> Void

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
            } else if e.plays > 0 {
                Button("Unwatch…", action: unmark).buttonStyle(GhostButtonStyle()).help("Mark this episode as unwatched. You see what will be removed first.")
            }
        }
    }
}

/// "⊘ Drop show" / "⊘ Dropped · Undrop", like the website's show page, for the
/// person picked in the header. Dropping asks first; undropping doesn't.
/// `known` is the dropped state the page already loaded for that person, if it
/// did; otherwise the button asks the server itself.
struct DropShowButton: View {
    @ObservedObject var state = AppState.shared
    let show: String
    var known: Bool? = nil
    var onDark = false
    /// Called after a change, to load the page again.
    var changed: () -> Void = {}

    @State private var dropped: Bool?
    @State private var busy = false
    @State private var confirming = false

    private var person: String { state.markPerson }
    private var who: String { state.displayName(person) }

    var body: some View {
        Group {
            if dropped == true {
                Button { Task { await send(undo: true) } } label: { Text("⊘ Dropped · Undrop") }
                    .help("\(who) dropped this show: no reminders about it. Press to undrop.")
                    .modifier(DropStyle(onDark: onDark, on: true))
            } else {
                Button { confirming = true } label: { Text("⊘ Drop show") }
                    .help("Stop being reminded about this show, for \(who)")
                    .modifier(DropStyle(onDark: onDark, on: false))
            }
        }
        .disabled(busy || show.isEmpty)
        .alert("Drop \(show) for \(who)?", isPresented: $confirming) {
            Button("Drop show", role: .destructive) { Task { await send(undo: false) } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("It stops showing in Continue watching, coming soon and the calendar, and new episodes are not announced. Anything watched is still recorded. You can undrop it any time.")
        }
        .task(id: "\(show)|\(person)|\(known.map(String.init) ?? "?")|\(state.loadKey)") { await load() }
    }

    private func load() async {
        if let known { dropped = known; return }
        guard !show.isEmpty, !person.isEmpty else { return }
        if let d: ShowDetail = try? await API.shared.get("/api/show", [("t", show), ("user", person)]) {
            dropped = d.dropped
        }
    }

    private func send(undo: Bool) async {
        busy = true
        defer { busy = false }
        var form = [("title", show), ("user", person)]
        if undo { form.append(("undo", "1")) }
        do {
            let r: DropReply = try await API.shared.post("/api/show/drop", form: form)
            dropped = r.dropped
            state.say(r.message ?? (r.dropped ? "Dropped \(show) for \(who)." : "\(show) is back for \(who)."))
            changed()
            Feed.shared.refresh() // Up next in the menu bar and widgets
        } catch APIError.unsupported {
            state.say("Your BackTrackarr server is too old to drop shows from the app. Update the server, or use Drop show on the website's page for the show.", bad: true)
        } catch is CancellationError {
        } catch APIError.signIn {
        } catch {
            state.say(error.localizedDescription, bad: true)
        }
    }
}

private struct DropStyle: ViewModifier {
    let onDark: Bool
    let on: Bool
    func body(content: Content) -> some View {
        if onDark { content.buttonStyle(HeroGhostButtonStyle(on: on)) } else { content.buttonStyle(GhostButtonStyle(on: on)) }
    }
}
