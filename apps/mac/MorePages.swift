import SwiftUI

// Year in review, Streaming, Library, Books, Games and Comics, from each
// page's JSON. File imports and one-off settings stay on the website's page
// (a button opens it in the app).

// MARK: Shared pieces

struct NameCountRow: Decodable, Hashable {
    let name: String
    let count: Int?
}

struct JobInfo: Decodable, Hashable {
    let id: String
    let name: String?
    let state: String?
    let durable: Bool?
    let stopping: Bool?
    let message: String?
    let err: String?
    let done: Int?
    let total: Int?

    var active: Bool { ["running", "queued", "paused"].contains(state ?? "") }
}

/// Background jobs a page started, with the website's job buttons.
struct JobsCard: View {
    @ObservedObject var state = AppState.shared
    let jobs: [JobInfo]
    let reload: () -> Void
    @State private var ask: Confirm?

    var body: some View {
        let shown = jobs.filter { $0.active || $0.state == "failed" }.prefix(6)
        if !shown.isEmpty {
            Card {
                SectionTitle(text: "Working on it", note: "updates as it goes")
                ForEach(Array(shown), id: \.self) { j in
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 8) {
                            if j.state == "running" { ProgressView().controlSize(.small) }
                            Text(j.name ?? j.id).font(.system(size: 13, weight: .semibold))
                            Tag(text: j.state ?? "", color: j.state == "failed" ? Theme.bad : Theme.muted)
                            Spacer()
                            buttons(j)
                        }
                        if let t = j.total, t > 0 { Bar(value: Double(j.done ?? 0) / Double(t)) }
                        let m = (j.err?.isEmpty == false ? j.err : j.message) ?? ""
                        if !m.isEmpty { Text(m).font(.system(size: 12)).foregroundColor(j.err?.isEmpty == false ? Theme.bad : Theme.muted).lineLimit(2) }
                    }
                }
            }
            .confirm($ask)
            .task(id: jobs.map { $0.id + ($0.state ?? "") }.joined()) {
                // Keep the page fresh while something runs, as the website does.
                guard jobs.contains(where: { $0.active }) else { return }
                try? await Task.sleep(nanoseconds: 5_000_000_000)
                if !Task.isCancelled { reload() }
            }
        }
    }

    @ViewBuilder private func buttons(_ j: JobInfo) -> some View {
        let durable = j.durable == true, s = j.state ?? ""
        if durable && j.stopping != true && (s == "running" || s == "queued") { act("Pause", j, "pause") }
        if durable && s == "paused" { act("Resume", j, "resume") }
        if durable && s == "failed" { act("Retry", j, "retry") }
        if j.stopping != true && j.active {
            Button("Stop…") {
                ask = Confirm(title: "Stop \(j.name ?? "this job")?", message: "What it already did stays done.", button: "Stop") { run(j, "stop") }
            }
            .buttonStyle(GhostButtonStyle())
        }
    }

    private func act(_ label: String, _ j: JobInfo, _ what: String) -> some View {
        Button(label) { run(j, what) }.buttonStyle(GhostButtonStyle())
    }

    private func run(_ j: JobInfo, _ what: String) {
        Task { if await state.perform("/jobs/\(j.id)/\(what)", []) { reload() } }
    }
}

/// A button that runs a website action that answers by moving to another page.
struct PostButton: View {
    @ObservedObject var state = AppState.shared
    let label: String
    let path: String
    var form: [(String, String)] = []
    var accent = false
    var help = ""
    let done: () -> Void
    @State private var busy = false

    var body: some View {
        Button(busy ? label + "…" : label) {
            busy = true
            Task {
                if await state.perform(path, form) { done() }
                busy = false
            }
        }
        .modifier(AccentOrGhost(accent: accent))
        .disabled(busy)
        .help(help)
    }
}

struct AccentOrGhost: ViewModifier {
    let accent: Bool
    func body(content: Content) -> some View {
        if accent { content.buttonStyle(AccentButtonStyle()) } else { content.buttonStyle(GhostButtonStyle()) }
    }
}

/// A search box that applies on Return.
struct PageSearchField: View {
    let prompt: String
    @Binding var applied: String
    @State private var text = ""
    var body: some View {
        HStack(spacing: 6) {
            TextField(prompt, text: $text).textFieldStyle(.roundedBorder).frame(maxWidth: 320)
                .onSubmit { applied = text.trimmingCharacters(in: .whitespaces) }
            Button("Search") { applied = text.trimmingCharacters(in: .whitespaces) }.buttonStyle(GhostButtonStyle())
            if !applied.isEmpty { Button("Clear") { text = ""; applied = "" }.buttonStyle(TextLinkButtonStyle(color: Theme.muted)) }
        }
        .onAppear { text = applied }
    }
}

func durationText(_ seconds: Int?) -> String {
    let s = seconds ?? 0
    if s <= 0 { return "" }
    let h = s / 3600, m = (s % 3600) / 60
    return h > 0 ? "\(h) h \(m) min" : "\(m) min"
}

// MARK: Year in review

struct YearMonth: Decodable, Hashable { let name: String; let movies: Int?; let episodes: Int?; let plays: Int? }
struct YearTop: Decodable, Hashable { let title: String; let year: Int?; let count: Int?; let mediaID: Int? }
struct YearPlay: Decodable, Hashable {
    let at: Int?; let mediaID: Int?; let kind: String?; let title: String?; let show: String?; let year: Int?
    var text: String {
        if kind == "episode" { return [show ?? "", title ?? ""].filter { !$0.isEmpty }.joined(separator: " · ") }
        return (title ?? "") + ((year ?? 0) > 0 ? " (\(year ?? 0))" : "")
    }
}
struct HeatDay: Decodable, Hashable { let date: String?; let n: Int?; let level: Int?; let future: Bool? }
struct HeatInfo: Decodable { let days: [HeatDay]?; let total: Int?; let activeDays: Int?; let bestDay: Int? }

struct YearReview: Decodable {
    let year: Int
    let years: [Int]?
    let plays: Int?; let movies: Int?; let episodes: Int?; let shows: Int?; let days: Int?
    let seconds: Int?; let untimed: Int?
    let months: [YearMonth]?; let maxMonth: Int?
    let topMovies: [YearTop]?; let topShows: [YearTop]?
    let bingeShow: String?; let bingeDay: String?; let bingeN: Int?
    let busyDay: String?; let busyN: Int?; let weekday: String?; let streak: Int?
    let first: YearPlay?; let last: YearPlay?
    let decades: [NameCountRow]?; let decadeMax: Int?
    let heat: HeatInfo?
}

struct YearPage: Decodable {
    let title: String?
    let y: YearReview?
    let user: String?
    let users: [PageUser]?
}

struct YearView: View {
    @ObservedObject var state = AppState.shared
    let path: String
    @State private var year: Int? = nil
    @State private var who: String? = nil

    var body: some View {
        let y = year ?? Int(path.split(separator: "/").last ?? "") ?? Calendar.current.component(.year, from: Date())
        let user = who ?? state.userParam(everyone: "") ?? ""
        PageLoaded(path: "/year/\(y)", query: [("user", user)]) { (p: YearPage, _) in content(p, user) }
    }

    @ViewBuilder private func content(_ p: YearPage, _ user: String) -> some View {
        if let r = p.y {
            PageBody {
                PageTitle(title: p.title ?? "\(r.year) in review", subtitle: user.isEmpty ? "Everyone" : state.displayName(user)) {
                    Picker("", selection: Binding(get: { user }, set: { who = $0 })) {
                        Text("Everyone").tag("")
                        ForEach(p.users ?? [], id: \.self) { Text(state.displayName($0.name)).tag($0.name) }
                    }
                    .pickerStyle(.menu).labelsHidden().fixedSize()
                }
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(r.years ?? [], id: \.self) { yr in PillButton(label: String(yr), on: yr == r.year, small: true) { year = yr } }
                    }
                }
                if (r.plays ?? 0) == 0 {
                    Card { EmptyNote(icon: "calendar", text: "Nothing was watched in \(String(r.year)).") }
                } else {
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
                        StatCard(label: "Plays", value: Fmt.count(r.plays))
                        StatCard(label: "Movies", value: Fmt.count(r.movies))
                        StatCard(label: "Episodes", value: Fmt.count(r.episodes), note: Fmt.plural(r.shows, "show"))
                        StatCard(label: "Watched", value: Fmt.hours(r.seconds))
                        StatCard(label: "Days with a play", value: Fmt.count(r.days))
                        if let s = r.streak, s > 1 { StatCard(label: "Longest streak", value: "\(s) days") }
                    }
                    months(r)
                    HStack(alignment: .top, spacing: 12) {
                        tops("Top movies", r.topMovies ?? [], movies: true)
                        tops("Top shows", r.topShows ?? [], movies: false)
                    }
                    facts(r)
                    if let d = r.decades, !d.isEmpty {
                        Card {
                            SectionTitle(text: "Movies by decade")
                            ForEach(d, id: \.self) { row in
                                HStack {
                                    Text(row.name).font(.system(size: 12)).frame(width: 60, alignment: .leading)
                                    Bar(value: Double(row.count ?? 0) / Double(max(1, r.decadeMax ?? 1)), color: Theme.movie)
                                    Text(Fmt.count(row.count)).font(.system(size: 12).monospacedDigit()).frame(width: 40, alignment: .trailing)
                                }
                            }
                        }
                    }
                }
            }
        } else {
            ProblemView(message: "No year to show.") {}
        }
    }

    private func months(_ r: YearReview) -> some View {
        Card {
            SectionTitle(text: "Month by month")
            HStack(alignment: .bottom, spacing: 8) {
                ForEach(r.months ?? [], id: \.self) { m in
                    VStack(spacing: 4) {
                        Text(m.plays.map { $0 > 0 ? String($0) : "" } ?? "").font(.system(size: 10)).foregroundColor(Theme.muted)
                        let h = 120 * Double(m.plays ?? 0) / Double(max(1, r.maxMonth ?? 1))
                        VStack(spacing: 0) {
                            Rectangle().fill(Theme.episode).frame(height: h * Double(m.episodes ?? 0) / Double(max(1, m.plays ?? 1)))
                            Rectangle().fill(Theme.movie).frame(height: h * Double(m.movies ?? 0) / Double(max(1, m.plays ?? 1)))
                        }
                        .clipShape(RoundedRectangle(cornerRadius: 3))
                        Text(m.name).font(.system(size: 11)).foregroundColor(Theme.muted)
                    }
                    .frame(maxWidth: .infinity)
                    .help("\(m.name): \(Fmt.plural(m.movies, "movie")), \(Fmt.plural(m.episodes, "episode"))")
                }
            }
            .frame(height: 160, alignment: .bottom)
            HStack(spacing: 10) { Tag(text: "Movies", color: Theme.movie); Tag(text: "Episodes", color: Theme.episode) }
        }
    }

    private func tops(_ title: String, _ list: [YearTop], movies: Bool) -> some View {
        Card {
            SectionTitle(text: title)
            if list.isEmpty { EmptyNote(icon: movies ? "film" : "tv", text: "None this year.") }
            ForEach(Array(list.enumerated()), id: \.offset) { i, t in
                Button {
                    if movies, let id = t.mediaID, id > 0 { state.open(.title(id)) } else if !movies { state.open(.show(t.title)) }
                } label: {
                    HStack {
                        Text("\(i + 1).").font(.system(size: 12).monospacedDigit()).foregroundColor(Theme.muted).frame(width: 22, alignment: .trailing)
                        Text(t.title + ((t.year ?? 0) > 0 ? " (\(t.year ?? 0))" : "")).font(.system(size: 13)).lineLimit(1)
                        Spacer()
                        Text(movies ? "\(t.count ?? 0)×" : "\(t.count ?? 0) ep").font(.system(size: 12)).foregroundColor(Theme.muted)
                    }
                    .padding(.vertical, 2).contentShape(Rectangle())
                }
                .buttonStyle(RowButtonStyle())
            }
        }
    }

    private func facts(_ r: YearReview) -> some View {
        var lines: [String] = []
        if let f = r.first, (f.at ?? 0) > 0 { lines.append("First: \(f.text), \(Fmt.dateIn(f.at))") }
        if let l = r.last, (l.at ?? 0) > 0 { lines.append("Last: \(l.text), \(Fmt.dateIn(l.at))") }
        if let b = r.busyDay, !b.isEmpty { lines.append("Busiest day: \(b), \(Fmt.plural(r.busyN, "play"))") }
        if let w = r.weekday, !w.isEmpty { lines.append("Most-watched weekday: \(w)") }
        if let u = r.untimed, u > 0 { lines.append("\(Fmt.plural(u, "play")) had no running time, so the hours are a little low.") }
        return Card {
            SectionTitle(text: "Highlights")
            ForEach(lines, id: \.self) { Text($0).font(.system(size: 13)) }
            if let b = r.bingeShow, !b.isEmpty, (r.bingeN ?? 0) > 0 {
                HStack(spacing: 0) {
                    Text("Biggest binge: \(Fmt.plural(r.bingeN, "episode")) of ").font(.system(size: 13))
                    Button { state.open(.show(b)) } label: { Text(b).font(.system(size: 13)) }
                        .buttonStyle(TextLinkButtonStyle(color: Theme.accent))
                        .help("Open \(b)")
                    Text(" on \(r.bingeDay ?? "")").font(.system(size: 13))
                }
            }
        }
    }
}

// MARK: Streaming

struct StreamingPage: Decodable {
    let sources: [NameCountRow]?
    let canResolve: Bool?
    let traktPull: Int?
    let simklPull: Int?
    let jobs: [JobInfo]?
}

struct StreamingView: View {
    @ObservedObject var state = AppState.shared
    var body: some View {
        PageLoaded(path: "/streaming") { (p: StreamingPage, reload) in
            PageBody {
                PageTitle(title: "Streaming", subtitle: "What was watched on Netflix, Disney+ and other services") {
                    PostButton(label: "Pull from Trakt and Simkl now", path: "/streaming/pull", help: "Fetch new plays from Trakt and Simkl", done: reload)
                    Button("Import a file…") { state.open(.page("/streaming")) }.buttonStyle(AccentButtonStyle())
                        .help("Upload a viewing-history export, and get the browser userscript, on the website's page")
                }
                if p.canResolve == false {
                    FlashLine(text: "Add a TMDB or Trakt key in Settings so imported titles can be matched.", bad: true)
                }
                JobsCard(jobs: p.jobs ?? [], reload: reload)
                Card {
                    SectionTitle(text: "Plays by source")
                    let list = p.sources ?? []
                    let top = list.map { $0.count ?? 0 }.max() ?? 1
                    if list.isEmpty { EmptyNote(icon: "play.tv", text: "Nothing imported yet.") }
                    ForEach(list, id: \.self) { s in
                        HStack {
                            Text(s.name).font(.system(size: 13)).frame(width: 140, alignment: .leading)
                            Bar(value: Double(s.count ?? 0) / Double(max(1, top)))
                            Text(Fmt.count(s.count)).font(.system(size: 12).monospacedDigit()).frame(width: 64, alignment: .trailing)
                        }
                    }
                }
                Card {
                    SectionTitle(text: "Trakt and Simkl")
                    Text("Trakt: " + ((p.traktPull ?? 0) > 0 ? "last pulled \(Fmt.ago(p.traktPull))" : "never pulled")).font(.system(size: 13))
                    Text("Simkl: " + ((p.simklPull ?? 0) > 0 ? "last pulled \(Fmt.ago(p.simklPull))" : "never pulled")).font(.system(size: 13))
                }
            }
        }
    }
}

// MARK: Library (the Plex archive)

struct LibSection: Decodable, Hashable { let title: String?; let counts: [String: Int]?; let deleted: Int? }
struct LibSummary: Decodable {
    let sections: [LibSection]?
    let playlists: Int?; let collections: Int?; let versions: Int?
    let arrItems: [String: Int]?
}
struct LibList: Decodable, Hashable {
    /// Missing from servers before lists could be opened from the apps.
    let id: Int?
    let kind: String?; let owner: String?; let title: String; let smart: Bool?; let itemCount: Int?; let deletedAt: Int?; let summary: String?
}
struct LibItem: Decodable, Hashable {
    let ratingKey: String?; let sectionTitle: String?; let type: String?; let title: String; let year: Int?
    let parentTitle: String?; let grandparentTitle: String?; let index: Int?; let parentIndex: Int?
    let mediaId: Int?; let deletedAt: Int?; let file: String?
}

struct LibraryPage: Decodable {
    let sum: LibSummary?
    let lists: [LibList]?
    let items: [LibItem]?
    let next: Int?
    let hasMore: Bool?
    let lastRun: Int?
    let lastFull: Int?
    let hasPlex: Bool?
    let jobs: [JobInfo]?
}

struct LibraryView: View {
    @ObservedObject var state = AppState.shared
    @State private var q = ""
    @State private var type = ""
    @State private var offset = 0

    var body: some View {
        PageLoaded(path: "/library", query: [("q", q.isEmpty ? nil : q), ("type", type.isEmpty ? nil : type), ("offset", offset > 0 ? String(offset) : nil)]) { (p: LibraryPage, reload) in
            PageBody {
                PageTitle(title: "Library", subtitle: "A record of everything in Plex, kept even after it's deleted") {
                    if p.hasPlex == true {
                        PostButton(label: "Update now", path: "/library/archive", help: "Record what's in Plex now", done: reload)
                        PostButton(label: "Full sweep", path: "/library/archive", form: [("full", "1")], help: "Check every item again (slower)", done: reload)
                    }
                    Button("Exports, archive and restore…") { state.open(.page("/library")) }.buttonStyle(GhostButtonStyle())
                }
                if p.hasPlex != true { FlashLine(text: "Connect Plex in Setup to keep a record of your library.", bad: true) }
                JobsCard(jobs: p.jobs ?? [], reload: reload)
                summary(p)
                Card {
                    HStack {
                        PageSearchField(prompt: "Find a title in the library", applied: $q)
                        Picker("Type", selection: $type) {
                            Text("Anything").tag("")
                            ForEach(["movie", "show", "season", "episode", "artist", "album", "track"], id: \.self) { Text($0.capitalized).tag($0) }
                        }
                        .pickerStyle(.menu).fixedSize()
                    }
                    if q.isEmpty && type.isEmpty {
                        Text("Search, or pick a type, to list items.").font(.system(size: 12)).foregroundColor(Theme.muted)
                    } else if (p.items ?? []).isEmpty {
                        EmptyNote(icon: "magnifyingglass", text: "Nothing matches.")
                    }
                    ForEach(Array((p.items ?? []).enumerated()), id: \.offset) { _, it in itemRow(it) }
                    if p.hasMore == true || offset > 0 {
                        HStack {
                            if offset > 0 { Button("← Back") { offset = max(0, offset - 50) }.buttonStyle(GhostButtonStyle()) }
                            Spacer()
                            if p.hasMore == true { Button("More →") { offset = p.next ?? offset + 50 }.buttonStyle(GhostButtonStyle()) }
                        }
                    }
                }
                if let lists = p.lists, !lists.isEmpty {
                    Card {
                        SectionTitle(text: "Playlists and collections", note: "\(lists.count)")
                        ForEach(lists, id: \.self) { l in
                            Button { if let id = l.id, id > 0 { state.open(.page("/library/lists/\(id)")) } } label: {
                            HStack {
                                Tag(text: l.kind ?? "", color: Theme.episode)
                                Text(l.title).font(.system(size: 13, weight: .medium))
                                if l.smart == true { Tag(text: "smart") }
                                if (l.deletedAt ?? 0) > 0 { Tag(text: "deleted", color: Theme.bad) }
                                Spacer()
                                Text([l.owner.map { state.displayName($0) } ?? "", Fmt.plural(l.itemCount, "item")].filter { !$0.isEmpty }.joined(separator: " · "))
                                    .font(.system(size: 12)).foregroundColor(Theme.muted)
                            }
                            .padding(.vertical, 2).contentShape(Rectangle())
                            }
                            .buttonStyle(RowButtonStyle())
                            .disabled((l.id ?? 0) <= 0)
                            .help("Open \(l.title)")
                        }
                    }
                }
            }
        }
        .onChange(of: q) { _ in offset = 0 }
        .onChange(of: type) { _ in offset = 0 }
    }

    private func summary(_ p: LibraryPage) -> some View {
        let s = p.sum
        return Card {
            SectionTitle(text: "What's recorded", note: (p.lastRun ?? 0) > 0 ? "updated \(Fmt.ago(p.lastRun))" : "")
            LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
                ForEach(s?.sections ?? [], id: \.self) { sec in
                    let total = (sec.counts ?? [:]).values.reduce(0, +)
                    StatCard(label: sec.title ?? "Section", value: Fmt.count(total), note: (sec.deleted ?? 0) > 0 ? "\(sec.deleted ?? 0) gone" : "")
                }
                StatCard(label: "Playlists", value: Fmt.count(s?.playlists))
                StatCard(label: "Collections", value: Fmt.count(s?.collections))
            }
            if let arr = s?.arrItems, !arr.isEmpty {
                Text("In Sonarr and Radarr: " + arr.sorted { $0.key < $1.key }.map { "\($0.key) \(Fmt.count($0.value))" }.joined(separator: " · "))
                    .font(.system(size: 12)).foregroundColor(Theme.muted)
            }
        }
    }

    private func itemRow(_ it: LibItem) -> some View {
        let parent = [it.grandparentTitle ?? "", it.parentTitle ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
        return HStack(spacing: 8) {
            Tag(text: it.type ?? "", color: Theme.kindColor(it.type == "movie" ? "movie" : "episode"))
            // Each name opens its page, like the site: the show for an
            // episode or season, the title when it's in the history, else
            // the movie found by name.
            Button {
                if let id = it.mediaId, id > 0 { state.open(.title(id)) } else { state.openFind(it.type ?? "movie", it.title, year: it.year) }
            } label: {
                Text(it.title + ((it.year ?? 0) > 0 ? " (\(it.year ?? 0))" : "")).font(.system(size: 13, weight: .medium)).lineLimit(1)
            }
            .buttonStyle(TextLinkButtonStyle(color: Theme.ink))
            .help("Open \(it.title)")
            if let show = it.grandparentTitle, !show.isEmpty {
                ShowLinks(show: show, season: it.parentIndex, code: it.parentIndex.map { Fmt.seasonName($0) },
                          font: .system(size: 12))
            } else if !parent.isEmpty {
                if ["season", "episode"].contains(it.type ?? "") {
                    ShowLinks(show: parent, font: .system(size: 12))
                } else {
                    Text(parent).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1)
                }
            }
            if (it.deletedAt ?? 0) > 0 { Tag(text: "deleted \(Fmt.ago(it.deletedAt))", color: Theme.bad) }
            Spacer()
            Text(it.sectionTitle ?? "").font(.system(size: 11)).foregroundColor(Theme.muted)
            if let id = it.mediaId, id > 0 {
                Button("Open") { state.open(.title(id)) }.buttonStyle(GhostButtonStyle())
            }
        }
        .padding(.vertical, 2)
        .help(it.file ?? "")
    }
}

// MARK: Books and Games

struct ShelfItem: Decodable, Hashable, Identifiable {
    let id: Int
    let mediaType: String?; let source: String?; let title: String
    let creator: String?; let series: String?; let platform: String?
    let year: Int?; let status: String?; let rating: Double?; let progress: Double?
    let playtimeS: Int?; let durationS: Int?; let lastActivity: Int?; let finishes: Int?
}
struct ShelfEvent: Decodable, Hashable {
    let itemId: Int?; let kind: String?; let at: Int?; let user: String?; let source: String?
    let mediaType: String?; let title: String?; let creator: String?; let platform: String?
}
struct ShelfStats: Decodable {
    let titles: Int?; let finished: Int?; let reads: Int?; let sessions: Int?; let seconds: Int?; let thisYear: Int?
    let creators: [NameCountRow]?; let platforms: [NameCountRow]?; let topPlayed: [NameCountRow]?
}
struct ShelfPage: Decodable {
    let title: String?
    let isGames: Bool?
    let type: String?
    let stats: ShelfStats?
    let items: [ShelfItem]?
    let recent: [ShelfEvent]?
    let statuses: [String]?
    let nextURL: String?
    let hasMore: Bool?
    let jobs: [JobInfo]?
}

struct ShelfView: View {
    @ObservedObject var state = AppState.shared
    let path: String // /books or /games
    @State private var q = ""
    @State private var type = ""
    @State private var status = ""
    @State private var offset = 0

    private var games: Bool { path == "/games" }

    var body: some View {
        PageLoaded(path: path, query: [("q", q.isEmpty ? nil : q), ("type", type.isEmpty || games ? nil : type),
                                       ("status", status.isEmpty ? nil : status), ("offset", offset > 0 ? String(offset) : nil)]) { (p: ShelfPage, reload) in
            PageBody {
                PageTitle(title: p.title ?? (games ? "Games" : "Books"), subtitle: games ? "What you've played" : "What you've read and listened to") {
                    PostButton(label: "Sync now", path: path + "/sync", help: "Fetch new activity from the connected services", done: reload)
                    Button("Import or connect…") { state.open(.page(path)) }.buttonStyle(GhostButtonStyle())
                        .help("Upload an export file or connect a service, on the website's page")
                }
                JobsCard(jobs: p.jobs ?? [], reload: reload)
                stats(p)
                HStack(spacing: 10) {
                    PageSearchField(prompt: games ? "Find a game" : "Find a book or author", applied: $q)
                    if !games {
                        Picker("", selection: $type) { Text("Books & audiobooks").tag(""); Text("Books").tag("book"); Text("Audiobooks").tag("audiobook") }
                            .pickerStyle(.menu).labelsHidden().fixedSize()
                    }
                    if let st = p.statuses, !st.isEmpty {
                        Picker("", selection: $status) { Text("Any status").tag(""); ForEach(st, id: \.self) { Text($0).tag($0) } }
                            .pickerStyle(.menu).labelsHidden().fixedSize()
                    }
                }
                if let items = p.items, !items.isEmpty {
                    Card { ForEach(items) { row($0) } }
                } else {
                    Card { EmptyNote(icon: games ? "gamecontroller" : "book", text: q.isEmpty && status.isEmpty ? "Nothing here yet. Import a file or connect a service." : "Nothing matches.") }
                }
                if p.hasMore == true || offset > 0 {
                    HStack {
                        if offset > 0 { Button("← Back") { offset = max(0, offset - 100) }.buttonStyle(GhostButtonStyle()) }
                        Spacer()
                        if p.hasMore == true { Button("More →") { offset += 100 }.buttonStyle(GhostButtonStyle()) }
                    }
                }
                if let recent = p.recent, !recent.isEmpty {
                    Card {
                        SectionTitle(text: "Recently")
                        ForEach(Array(recent.enumerated()), id: \.offset) { _, e in
                            HStack {
                                Text(Fmt.date(e.at)).font(.system(size: 12).monospacedDigit()).foregroundColor(Theme.muted).frame(width: 150, alignment: .leading)
                                Text(e.kind ?? "").font(.system(size: 12)).foregroundColor(Theme.accent)
                                if let id = e.itemId, id > 0 {
                                    Button { state.open(.page("/item/\(id)")) } label: {
                                        Text(e.title ?? "").font(.system(size: 13, weight: .medium)).lineLimit(1)
                                    }
                                    .buttonStyle(TextLinkButtonStyle(color: Theme.ink))
                                    .help("Open \(e.title ?? "")")
                                } else {
                                    Text(e.title ?? "").font(.system(size: 13, weight: .medium)).lineLimit(1)
                                }
                                Text(games ? (e.platform ?? "") : (e.creator ?? "")).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1)
                                Spacer()
                            }
                        }
                    }
                }
            }
        }
        .onChange(of: q) { _ in offset = 0 }
        .onChange(of: type) { _ in offset = 0 }
        .onChange(of: status) { _ in offset = 0 }
    }

    private func stats(_ p: ShelfPage) -> some View {
        let s = p.stats
        return LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
            StatCard(label: "Titles", value: Fmt.count(s?.titles))
            StatCard(label: "Finished", value: Fmt.count(s?.finished))
            StatCard(label: "This year", value: Fmt.count(s?.thisYear))
            if (s?.seconds ?? 0) > 0 { StatCard(label: games ? "Played" : "Listened", value: Fmt.hours(s?.seconds)) }
        }
    }

    private func row(_ it: ShelfItem) -> some View {
        Button { state.open(.page("/item/\(it.id)")) } label: {
            HStack(spacing: 10) {
                Tag(text: it.mediaType ?? "", color: it.mediaType == "game" ? Theme.movie : Theme.episode)
                VStack(alignment: .leading, spacing: 1) {
                    Text(it.title + ((it.year ?? 0) > 0 ? " (\(it.year ?? 0))" : "")).font(.system(size: 13, weight: .semibold)).lineLimit(1)
                    Text([games ? (it.platform ?? "") : (it.creator ?? ""), it.series ?? "", it.status ?? "", it.source ?? ""]
                            .filter { !$0.isEmpty }.joined(separator: " · "))
                        .font(.system(size: 11)).foregroundColor(Theme.muted).lineLimit(1)
                }
                Spacer()
                if games, let pt = it.playtimeS, pt > 0 { Text(durationText(pt)).font(.system(size: 12)).foregroundColor(Theme.muted) }
                if !games, let pr = it.progress, pr > 0, pr < 1 { Bar(value: pr).frame(width: 80) }
                if let r = it.rating, r > 0 { Tag(text: "★ " + score(r), color: Theme.warn) }
                if (it.finishes ?? 0) > 1 { Tag(text: "\(it.finishes ?? 0)×", color: Theme.ok) }
            }
            .padding(.vertical, 3).contentShape(Rectangle())
        }
        .buttonStyle(RowButtonStyle())
    }
}

// MARK: Comics

struct ComicIssue: Decodable, Hashable, Identifiable {
    let id: Int
    let series: String?; let issue: String?; let variant: String?; let title: String?; let publisher: String?
    let releaseDate: String?; let read: Bool?; let rating: Double?; let reads: Int?; let lastRead: Int?
}
struct ComicStats: Decodable {
    let comics: Int?; let series: Int?; let read: Int?; let reads: Int?; let rereads: Int?
    let publishers: [NameCountRow]?
}
struct ComicsPage: Decodable {
    let comics: [ComicIssue]?
    let stats: ComicStats?
    let next: Int?
    let hasMore: Bool?
    let jobs: [JobInfo]?
}

struct ComicsView: View {
    @ObservedObject var state = AppState.shared
    @State private var q = ""
    @State private var readOnly = false
    @State private var offset = 0

    var body: some View {
        PageLoaded(path: "/comics", query: [("q", q.isEmpty ? nil : q), ("read", readOnly ? "1" : nil), ("offset", offset > 0 ? String(offset) : nil)]) { (p: ComicsPage, reload) in
            PageBody {
                PageTitle(title: "Comics", subtitle: "From your CLZ Comics export") {
                    Button("Import a CLZ file…") { state.open(.page("/comics")) }.buttonStyle(AccentButtonStyle())
                        .help("Upload a CLZ Comics export on the website's page")
                }
                JobsCard(jobs: p.jobs ?? [], reload: reload)
                LazyVGrid(columns: [GridItem(.adaptive(minimum: 150), spacing: 12)], spacing: 12) {
                    StatCard(label: "Issues", value: Fmt.count(p.stats?.comics))
                    StatCard(label: "Series", value: Fmt.count(p.stats?.series))
                    StatCard(label: "Read", value: Fmt.count(p.stats?.read))
                    StatCard(label: "Re-reads", value: Fmt.count(p.stats?.rereads))
                }
                HStack(spacing: 12) {
                    PageSearchField(prompt: "Series, title, publisher or barcode", applied: $q)
                    Toggle("Read only", isOn: $readOnly).toggleStyle(.checkbox)
                }
                Card {
                    let list = p.comics ?? []
                    if list.isEmpty { EmptyNote(icon: "book.closed", text: q.isEmpty ? "No comics yet. Import a CLZ Comics export." : "Nothing matches.") }
                    ForEach(list) { c in
                        Button { state.open(.page("/comics/\(c.id)")) } label: {
                            HStack(spacing: 8) {
                                Image(systemName: c.read == true ? "checkmark.circle.fill" : "circle").foregroundColor(c.read == true ? Theme.ok : Theme.line)
                                Text((c.series ?? "") + (c.issue.map { " #\($0)" } ?? "")).font(.system(size: 13, weight: .semibold)).lineLimit(1)
                                if let v = c.variant, !v.isEmpty { Text(v).font(.system(size: 11)).foregroundColor(Theme.muted) }
                                if let t = c.title, !t.isEmpty { Text(t).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1) }
                                Spacer()
                                Text([c.publisher ?? "", c.releaseDate ?? ""].filter { !$0.isEmpty }.joined(separator: " · "))
                                    .font(.system(size: 11)).foregroundColor(Theme.muted)
                                if (c.reads ?? 0) > 1 { Tag(text: "\(c.reads ?? 0)×", color: Theme.ok) }
                            }
                            .padding(.vertical, 2).contentShape(Rectangle())
                        }
                        .buttonStyle(RowButtonStyle())
                    }
                }
                if p.hasMore == true || offset > 0 {
                    HStack {
                        if offset > 0 { Button("← Back") { offset = max(0, offset - 100) }.buttonStyle(GhostButtonStyle()) }
                        Spacer()
                        if p.hasMore == true { Button("More →") { offset = p.next ?? offset + 100 }.buttonStyle(GhostButtonStyle()) }
                    }
                }
            }
        }
        .onChange(of: q) { _ in offset = 0 }
        .onChange(of: readOnly) { _ in offset = 0 }
    }
}
