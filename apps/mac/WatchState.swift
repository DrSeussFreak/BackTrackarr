import SwiftUI

// Watchlist and check-in state on title and show pages. The native pages
// load /api/title or /api/show; this asks the website's own page (as JSON)
// for what those don't say: whether it's on the watchlist, the lists, and an
// open check-in. An older server answers with HTML: then the buttons work
// as before, without knowing the state.

struct OpenCheckin: Decodable, Hashable {
    let id: Int
    let user: String?
    let endsAt: Int?
}

struct WatchExtras: Decodable {
    let watchID: Int?
    let watchKind: String?
    let watchTitle: String?
    let watchYear: Int?
    var lists: [WLList]?
    let checkin: OpenCheckin?
    /// plezy://play?… when the site shows Play in Plezy for this page.
    let plezy: String?
}

@MainActor
final class WatchStateModel: ObservableObject {
    @Published var extras: WatchExtras?
    @Published var known = false
    private var address = ""
    private var query: [(String, String?)] = []

    func load(_ path: String, _ query: [(String, String?)]) async {
        address = path
        self.query = query
        do {
            var e: WatchExtras = try await API.shared.page(path, query)
            if e.lists == nil, let w: WatchlistPage = try? await API.shared.page("/watchlist", [("show", "show")]) {
                // The show page doesn't carry the lists; the watchlist page does.
                e.lists = w.lists
            }
            extras = e
            known = true
        } catch {
            known = false
        }
    }

    func reload() async { await load(address, query) }
}

/// ☆ Want to watch / ★ On watchlist, + List ▾, and the check-in buttons.
struct WatchControls: View {
    @ObservedObject var state = AppState.shared
    @StateObject private var model = WatchStateModel()
    /// The website page that has the state: /title/{id} or /show.
    let page: String
    var pageQuery: [(String, String?)] = []
    let kind: String // movie | show
    let title: String
    var year: Int? = nil
    /// Set on a title page whose title can be checked in.
    var checkInID: Int? = nil
    var onDark = true

    @State private var busy = false
    @State private var addedHere = false
    @State private var showLists = false
    @State private var pickedList = 0
    @State private var newList = ""
    @State private var ask: Confirm?

    private var watchID: Int { model.extras?.watchID ?? 0 }
    private var onList: Bool { watchID > 0 || addedHere }

    var body: some View {
        HStack(spacing: 8) {
            if let link = model.extras?.plezy {
                PlezyButton(link: link, onDark: onDark)
            }
            if !state.isHidden("watchlist") { // a hidden watchlist takes its buttons too
                Button { Task { await toggle() } } label: {
                    Text(onList ? "★ On watchlist" : busy ? "☆ Want to watch…" : "☆ Want to watch").lineLimit(1).fixedSize()
                }
                .modifier(HeroOrGhost(onDark: onDark, on: onList))
                .disabled(busy || (onList && watchID == 0))
                .help(onList ? (watchID > 0 ? "On your watchlist. Press to take it off." : "On your watchlist.") : "Put \(title) on your watchlist")

                Button { showLists = true } label: { Text("+ List ▾").lineLimit(1).fixedSize() }
                    .modifier(HeroOrGhost(onDark: onDark, on: false))
                    .help("Put it on one of your lists")
                    .popover(isPresented: $showLists, arrowEdge: .bottom) { listPicker }
            }

            if let id = checkInID {
                if let c = model.extras?.checkin {
                    HStack(spacing: 4) {
                        Text("▶ Watching now").font(.system(size: 13, weight: .semibold)).foregroundColor(onDark ? Color(hex: 0x86EFAC) : Theme.ok)
                        if let e = c.endsAt, e > 0 {
                            Text("until " + Fmt.time(e)).font(.system(size: 12)).foregroundColor(onDark ? Theme.heroInk.opacity(0.7) : Theme.muted)
                        }
                    }
                    .fixedSize()
                    Button { Task { await checkinDone(c, "finish") } } label: { Text("✓ Finished").fixedSize() }
                        .buttonStyle(AccentButtonStyle())
                        .help("Record it as watched now")
                    Button { cancel(c) } label: { Text("Cancel check-in").fixedSize() }
                        .modifier(HeroOrGhost(onDark: onDark, on: false))
                        .help("Stop the check-in without adding a play")
                } else if model.known {
                    Button { Task { await checkIn(id) } } label: { Text(busy ? "▶ Checking in…" : "▶ Check in").lineLimit(1).fixedSize() }
                        .modifier(HeroOrGhost(onDark: onDark, on: false))
                        .disabled(busy)
                        .help("I'm watching this now. Checks in for \(state.displayName(state.markPerson)): it shows on Now playing (and Trakt or Simkl) and becomes a play when it ends.")
                } else {
                    CheckInButton(mediaID: id)
                }
            }
        }
        .confirm($ask)
        .task(id: page + pageQuery.map { "\($0.0)=\($0.1 ?? "")" }.joined() + state.loadKey) {
            await model.load(page, pageQuery)
        }
    }

    private var listPicker: some View {
        let lists = model.extras?.lists ?? []
        return VStack(alignment: .leading, spacing: 10) {
            Text("Put \(kind == "show" ? title : "this movie") on a list.").font(.system(size: 13, weight: .semibold))
            if !lists.isEmpty {
                Picker("List", selection: Binding(get: { pickedList == 0 ? lists[0].id : pickedList }, set: { pickedList = $0 })) {
                    ForEach(lists, id: \.id) { Text($0.name).tag($0.id) }
                }
                .pickerStyle(.menu)
            }
            TextField(lists.isEmpty ? "New list, e.g. Halloween" : "…or a new list, e.g. Halloween", text: $newList)
                .textFieldStyle(.roundedBorder)
                .onSubmit { Task { await addToList() } }
            HStack {
                if !model.known && lists.isEmpty {
                    Text("Lists show here once the server is updated.").font(.system(size: 11)).foregroundColor(Theme.muted)
                }
                Spacer()
                Button("Add") { Task { await addToList() } }.buttonStyle(AccentButtonStyle())
                    .disabled(lists.isEmpty && newList.trimmingCharacters(in: .whitespaces).isEmpty)
            }
        }
        .padding(14).frame(width: 300)
    }

    private func baseForm() -> [(String, String)] {
        var f = [("kind", kind), ("title", model.extras?.watchTitle ?? title)]
        if let y = model.extras?.watchYear ?? year, y > 0 { f.append(("year", String(y))) }
        return f
    }

    private func toggle() async {
        busy = true
        defer { busy = false }
        if watchID > 0 {
            if await state.perform("/watchlist/\(watchID)/remove", [("title", title)]) {
                addedHere = false
                await model.reload()
            }
        } else if await state.perform("/watchlist/add", baseForm()) {
            addedHere = true
            await model.reload()
        }
    }

    private func addToList() async {
        let lists = model.extras?.lists ?? []
        var form = baseForm()
        let name = newList.trimmingCharacters(in: .whitespaces)
        if !name.isEmpty { form.append(("newlist", String(name.prefix(100)))) }
        else if let first = lists.first { form.append(("list", String(pickedList == 0 ? first.id : pickedList))) }
        else { return }
        showLists = false
        if await state.perform("/watchlist/add", form) { newList = ""; await model.reload() }
    }

    private func checkIn(_ id: Int) async {
        busy = true
        defer { busy = false }
        if await state.perform("/checkin", [("id", String(id)), ("user", state.markPerson)]) { await model.reload() }
    }

    private func cancel(_ c: OpenCheckin) {
        ask = Confirm(title: "Cancel the check-in?", message: "It stops without adding a play.", button: "Cancel check-in", keep: "Keep watching") {
            Task { await checkinDone(c, "cancel") }
        }
    }

    private func checkinDone(_ c: OpenCheckin, _ what: String) async {
        if await state.perform("/checkin/\(c.id)/\(what)", []) {
            await model.reload()
            (NSApp.delegate as? AppDelegate)?.refreshUpNext()
            if what == "finish" { state.reloadToken += 1 }
        }
    }
}

/// ▶ Play in Plezy: opens the Plezy app, which starts playing the item from
/// the Plex server. Shown only when the site says so (the setting is on and
/// the item is in Plex).
struct PlezyButton: View {
    let link: String
    var onDark = true

    var body: some View {
        if let url = URL(string: link), Web.isPlezyLink(url) {
            Button { Web.openOutside(url) } label: { Text("▶ Play in Plezy").lineLimit(1).fixedSize() }
                .modifier(HeroOrGhost(onDark: onDark, on: false))
                .help("Opens Plezy and starts playing. Needs the Plezy app on this Mac.")
        }
    }
}

/// The Play in Plezy button for a page that has no WatchControls (a season):
/// it asks the website's page for the link.
struct PagePlezyButton: View {
    let page: String
    var query: [(String, String?)] = []
    var onDark = false
    @State private var link: String?

    private struct Found: Decodable { let plezy: String? }

    var body: some View {
        Group {
            if let link { PlezyButton(link: link, onDark: onDark) }
        }
        .task {
            let f: Found? = try? await API.shared.page(page, query)
            link = f?.plezy
        }
    }
}
