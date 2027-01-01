import SwiftUI

// The Watchlist tab and named lists: GET /watchlist and /lists/{id} as JSON.

struct WLList: Decodable, Hashable {
    let id: Int
    let name: String
    let count: Int?
}

struct WLItem: Decodable, Hashable, Identifiable {
    let id: Int
    let kind: String
    let title: String
    let year: Int?
    let mediaID: Int?
    let plays: Int?
    let source: String?

    // The server sends "media_id", which the page decoder reads as "mediaId".
    private enum CodingKeys: String, CodingKey {
        case id, kind, title, year, plays, source
        case mediaID = "mediaId"
    }
}

/// POST /lists answers with the new list's id, so the app can open it.
struct NewListReply: Decodable {
    let ok: Bool?
    let message: String?
    let id: Int?
}

struct WLPager: Decodable {
    let page: Int?
    let pages: Int?
    let total: Int?
    let prev: Int?
    let next: Int?
}

struct WLDropped: Decodable, Hashable {
    let title: String
    let droppedAt: Int?
}

struct PageUser: Decodable, Hashable {
    let name: String
}

struct WatchlistPage: Decodable {
    let title: String?
    let missing: Bool?
    let listID: Int?
    let list: WLList?
    let lists: [WLList]?
    let items: [WLItem]?
    /// Poster addresses (/art/…) by item id, for titles Plex has.
    let posters: [String: String]?
    let counts: [String: Int]?
    let filter: String?
    let user: String?
    let users: [PageUser]?
    let pager: WLPager?
    let dropped: [WLDropped]?
}

struct WatchlistView: View {
    @ObservedObject var state = AppState.shared
    /// 0 is the watchlist; otherwise a list's id.
    @State private var listID = 0
    @State private var filter = ""
    @State private var page = 1
    @State private var ticksFor = ""
    @State private var ask: Confirm?
    @State private var newList = ""
    @State private var showNewList = false
    @State private var renameTo = ""
    @State private var showRename = false
    @State private var addTitle = ""
    @State private var addKind = "movie"
    @State private var addYear = ""
    @State private var removed: Set<Int> = []

    private var path: String { listID == 0 ? "/watchlist" : "/lists/\(listID)" }

    var body: some View {
        PageLoaded(path: path, query: [("show", filter.isEmpty ? nil : filter), ("page", page > 1 ? String(page) : nil),
                                       ("user", ticksFor.isEmpty ? nil : ticksFor)]) { (p: WatchlistPage, reload) in
            content(p, reload)
        }
        .confirm($ask)
        .onChange(of: listID) { _ in filter = ""; page = 1; removed = [] }
        .onChange(of: filter) { _ in page = 1 }
    }

    @ViewBuilder private func content(_ p: WatchlistPage, _ reload: @escaping () -> Void) -> some View {
        PageBody {
            PageTitle(title: p.missing == true ? "List not found" : (p.title ?? "Watchlist")) {
                if (p.users ?? []).count > 1 {
                    Picker("", selection: Binding(get: { ticksFor.isEmpty ? (p.user ?? "") : ticksFor }, set: { ticksFor = $0 })) {
                        ForEach(p.users ?? [], id: \.self) { Text("Ticks for " + state.displayName($0.name)).tag($0.name) }
                    }
                    .pickerStyle(.menu).fixedSize()
                    .help("Whose watched ticks to show")
                }
            }
            listPills(p)
            if p.missing == true {
                Card {
                    EmptyNote(icon: "magnifyingglass", text: "That list is gone. It may have been deleted.")
                    Button("Back to the watchlist") { listID = 0 }.buttonStyle(GhostButtonStyle())
                }
            } else {
                addForm(p, reload)
                filterPills(p)
                items(p, reload)
                pager(p)
                dropped(p, reload)
                if listID != 0 {
                    HStack(spacing: 14) {
                    Button("Rename this list…") {
                        renameTo = p.list?.name ?? ""
                        showRename = true
                    }
                    .buttonStyle(TextLinkButtonStyle(color: Theme.accent)).font(.system(size: 12))
                    .popover(isPresented: $showRename, arrowEdge: .bottom) {
                        VStack(alignment: .leading, spacing: 10) {
                            TextField("New name", text: $renameTo).textFieldStyle(.roundedBorder)
                                .onSubmit { rename(reload) }
                            HStack { Spacer(); Button("Rename") { rename(reload) }.buttonStyle(AccentButtonStyle())
                                .disabled(renameTo.trimmingCharacters(in: .whitespaces).isEmpty) }
                        }
                        .padding(14).frame(width: 300)
                    }
                    Button("Delete this list…") {
                        let name = p.list?.name ?? "this list"
                        ask = Confirm(title: "Delete the list “\(name)”?",
                                      message: "The list and the titles on it are deleted. Your watchlist isn't changed.",
                                      button: "Delete list") {
                            Task {
                                if await state.perform("/lists/\(listID)/delete", []) { listID = 0 }
                            }
                        }
                    }
                    .buttonStyle(TextLinkButtonStyle(color: Theme.bad)).font(.system(size: 12))
                    }
                }
            }
        }
    }

    private func rename(_ reload: @escaping () -> Void) {
        let name = renameTo.trimmingCharacters(in: .whitespaces)
        guard !name.isEmpty else { return }
        showRename = false
        Task {
            if await state.perform("/lists/\(listID)/rename", [("name", String(name.prefix(100)))],
                                   tooOld: "Your BackTrackarr server is too old to rename lists. Update the server.") {
                state.reloadToken += 1
            }
        }
    }

    private func listPills(_ p: WatchlistPage) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                PillButton(label: "Watchlist", on: listID == 0) { listID = 0 }
                ForEach(p.lists ?? [], id: \.self) { l in
                    PillButton(label: l.name + ((l.count ?? 0) > 0 ? "  \(l.count ?? 0)" : ""), on: listID == l.id) { listID = l.id }
                }
                Button("+ New list") { showNewList = true }
                    .buttonStyle(GhostButtonStyle())
                    .popover(isPresented: $showNewList, arrowEdge: .bottom) {
                        VStack(alignment: .leading, spacing: 10) {
                            Text("A list is a named set of titles, like “Halloween” or “Watch with Sam”.")
                                .font(.system(size: 12)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
                            TextField("Name, e.g. Halloween", text: $newList).textFieldStyle(.roundedBorder)
                                .onSubmit { makeList() }
                            HStack { Spacer(); Button("Make the list") { makeList() }.buttonStyle(AccentButtonStyle())
                                .disabled(newList.trimmingCharacters(in: .whitespaces).isEmpty) }
                        }
                        .padding(14).frame(width: 300)
                    }
            }
            .padding(.vertical, 2)
        }
    }

    private func makeList() {
        let name = newList.trimmingCharacters(in: .whitespaces)
        guard !name.isEmpty else { return }
        showNewList = false
        Task {
            do {
                let r: NewListReply = try await API.shared.post("/lists", form: [("name", String(name.prefix(100)))])
                state.say(r.message ?? "Made the list.")
                newList = ""
                state.reloadToken += 1
                if let id = r.id, id > 0 { listID = id }
            } catch APIError.badReply {
                // An older server answers with the new list's web page: it was made.
                newList = ""
                state.reloadToken += 1
            } catch APIError.signIn {
            } catch {
                state.say(error.localizedDescription, bad: true)
            }
        }
    }

    private func addForm(_ p: WatchlistPage, _ reload: @escaping () -> Void) -> some View {
        Card {
            HStack(spacing: 8) {
                TextField("Add a movie or show by name", text: $addTitle).textFieldStyle(.roundedBorder)
                    .onSubmit { add(reload) }
                Picker("", selection: $addKind) { Text("Movie").tag("movie"); Text("Show").tag("show") }
                    .pickerStyle(.menu).labelsHidden().fixedSize()
                TextField("Year", text: $addYear).textFieldStyle(.roundedBorder).frame(width: 64)
                Button("Add") { add(reload) }.buttonStyle(AccentButtonStyle())
                    .disabled(addTitle.trimmingCharacters(in: .whitespaces).isEmpty)
            }
            Text("Tip: every movie, show and recommendation has a ☆ Want to watch button too. Titles from a Trakt, Simkl or MDBList import show up here on their own.")
                .font(.system(size: 12)).foregroundColor(Theme.muted)
        }
    }

    private func add(_ reload: @escaping () -> Void) {
        let t = addTitle.trimmingCharacters(in: .whitespaces)
        guard !t.isEmpty else { return }
        var form = [("list", String(listID)), ("title", t), ("kind", addKind)]
        let y = addYear.trimmingCharacters(in: .whitespaces)
        if y.count == 4, Int(y) != nil { form.append(("year", y)) }
        Task {
            if await state.perform("/watchlist/add", form) { addTitle = ""; addYear = ""; reload() }
        }
    }

    private func filterPills(_ p: WatchlistPage) -> some View {
        let c = p.counts ?? [:]
        let opts: [(String, String, String)] = [("", "All", "all"), ("unwatched", "Not watched yet", "unwatched"),
                                                ("watched", "Watched", "watched"), ("movie", "Movies", "movie"), ("show", "Shows", "show")]
        return HStack(spacing: 6) {
            ForEach(opts, id: \.0) { v, label, k in
                PillButton(label: label + "  \(c[k] ?? 0)", on: filter == v || (v == "" && filter == "all"), small: true) { filter = v }
            }
        }
    }

    @ViewBuilder private func items(_ p: WatchlistPage, _ reload: @escaping () -> Void) -> some View {
        let list = (p.items ?? []).filter { !removed.contains($0.id) }
        if list.isEmpty {
            Card {
                if filter.isEmpty || filter == "all" {
                    EmptyNote(icon: "popcorn", text: "Nothing here yet. Type a title above, or press ☆ Want to watch on any movie, show or recommendation.")
                    HStack {
                        Button("Get recommendations") { state.select(.recs) }.buttonStyle(GhostButtonStyle())
                        Button("Browse history") { state.select(.history) }.buttonStyle(GhostButtonStyle())
                    }
                } else {
                    EmptyNote(icon: "line.3.horizontal.decrease.circle", text: "Nothing matches. Try another filter.")
                    Button("Show all") { filter = "" }.buttonStyle(GhostButtonStyle())
                }
            }
        } else {
            LazyVGrid(columns: [GridItem(.adaptive(minimum: 140, maximum: 170), spacing: 16, alignment: .top)], alignment: .leading, spacing: 18) {
                ForEach(list) { item in
                    WatchCard(item: item, poster: p.posters?[String(item.id)]) {
                        ask = Confirm(title: "Take \(item.title) off this list?", message: "You can add it again any time.", button: "Remove") {
                            Task {
                                if await state.perform("/watchlist/\(item.id)/remove", [("title", item.title)]) {
                                    withAnimation { _ = removed.insert(item.id) }
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    @ViewBuilder private func pager(_ p: WatchlistPage) -> some View {
        if let pg = p.pager, (pg.pages ?? 1) > 1 {
            let cur = pg.page ?? page
            HStack(spacing: 12) {
                if cur > 1 { Button("← Newer") { page = cur - 1 }.buttonStyle(GhostButtonStyle()) }
                Text("Page \(cur) of \(pg.pages ?? 1) · \(Fmt.plural(pg.total, "title"))").font(.system(size: 12)).foregroundColor(Theme.muted)
                if cur < (pg.pages ?? 1) { Button("Older →") { page = cur + 1 }.buttonStyle(GhostButtonStyle()) }
            }
            .frame(maxWidth: .infinity)
        }
    }

    @ViewBuilder private func dropped(_ p: WatchlistPage, _ reload: @escaping () -> Void) -> some View {
        if let d = p.dropped, !d.isEmpty {
            let who = p.user ?? state.markPerson
            Card {
                SectionTitle(text: "Dropped shows", note: "\(d.count)")
                Text("\(state.displayName(who)) gets no reminders about these: not in Continue watching, coming soon or the calendar, and new episodes aren't announced. Anything watched is still recorded.")
                    .font(.system(size: 12)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
                ForEach(d, id: \.self) { s in
                    HStack {
                        Button(s.title) { state.open(.show(s.title)) }
                            .buttonStyle(TextLinkButtonStyle(color: Theme.ink)).font(.system(size: 13, weight: .semibold))
                        Text("dropped " + Fmt.dateIn(s.droppedAt)).font(.system(size: 12)).foregroundColor(Theme.muted)
                        Spacer()
                        Button("Undrop") {
                            Task {
                                if await state.perform("/show/drop", [("title", s.title), ("user", who), ("undo", "1")]) {
                                    reload()
                                    (NSApp.delegate as? AppDelegate)?.refreshUpNext()
                                }
                            }
                        }
                        .buttonStyle(GhostButtonStyle())
                        .help("Get reminders about \(s.title) again")
                    }
                    Rectangle().fill(Theme.line).frame(height: 1)
                }
            }
        }
    }
}

/// A poster card on the watchlist.
private struct WatchCard: View {
    @ObservedObject var state = AppState.shared
    let item: WLItem
    var poster: String? = nil
    let remove: () -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Button { open() } label: {
                ZStack(alignment: .topTrailing) {
                    Poster(path: poster, width: 140, initial: initialOf(item.title), tint: Theme.kindColor(item.kind == "show" ? "episode" : "movie"))
                    if (item.plays ?? 0) > 0 {
                        Tag(text: "✓ Watched", color: Theme.ok).background(Capsule().fill(Theme.panel)).padding(6)
                    }
                }
            }
            .buttonStyle(LiftButtonStyle())
            .opacity((item.plays ?? 0) > 0 ? 0.75 : 1)
            Button { open() } label: {
                Text(item.title).font(.system(size: 13, weight: .semibold)).lineLimit(2).multilineTextAlignment(.leading)
            }
            .buttonStyle(TextLinkButtonStyle(color: Theme.ink))
            Text([item.kind == "show" ? "Show" : "Movie", item.year.map(String.init) ?? "",
                  (item.source ?? "web") != "web" && !(item.source ?? "").isEmpty ? "from " + (item.source ?? "") : ""]
                    .filter { !$0.isEmpty }.joined(separator: " · "))
                .font(.system(size: 11)).foregroundColor(Theme.muted).lineLimit(1)
            Button("Remove", action: remove)
                .buttonStyle(TextLinkButtonStyle(color: Theme.muted)).font(.system(size: 11))
                .help("Take \(item.title) off this list")
        }
        .frame(width: 140, alignment: .leading)
        .contextMenu {
            Button("Open") { open() }
            Button("Remove from this list…", action: remove)
        }
    }

    private func open() {
        if item.kind == "show" { state.open(.show(item.title)); return }
        if let id = item.mediaID, id > 0 { state.open(.title(id)); return }
        state.openFind("movie", item.title, year: item.year)
    }
}
