import SwiftUI

struct RecsView: View {
    @ObservedObject var state = AppState.shared
    /// "" is everything; the choice is remembered.
    @AppStorage("recsKind") private var kind = ""
    /// Cards marked watched or ignored here: they leave the list at once.
    @State private var gone: Set<Int> = []
    /// Ticked cards, for the bulk bar.
    @State private var picked: Set<Int> = []
    @AppStorage("recsWhere") private var place = ""   // the site's "Where": "", streaming, plex, not-in-plex
    @AppStorage("recsSort") private var sort = ""     // the site's "Sort by": "", rating, year, title
    @State private var movieTo = ""
    @State private var showTo = ""
    @State private var confirm: String? // "watched" | "ignore", waiting for a yes
    @State private var busy = false
    @State private var sheet: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            PageTitle(title: "For you", subtitle: "Recommendations, from what's been watched") {
                Button { sheet = "recommend" } label: { Label("Get recommendations…", systemImage: "sparkles") }
                    .buttonStyle(AccentButtonStyle())
                    .help("Ask for new recommendations: whose taste, which sources, how many, and whether Claude may be used")
                Button { sheet = "ignored" } label: { Label("Ignored titles", systemImage: "eye.slash") }
                    .buttonStyle(GhostButtonStyle())
                    .help("See titles you ignored, and bring them back")
            }
            .padding(.horizontal, 24).padding(.top, 20)
            HStack(spacing: 14) {
                Pills(options: [("", "All"), ("show", "TV"), ("movie", "Movies")], selection: $kind)
                Spacer()
                Picker("Where", selection: $place) {
                    Text("Anywhere").tag("")
                    Text("What I can watch now").tag("streaming")
                    Text("In Plex").tag("plex")
                    Text("Not in Plex").tag("not-in-plex")
                }
                .pickerStyle(.menu).fixedSize()
                .help("What I can watch now: in Plex or on one of your streaming services")
                Picker("Sort by", selection: $sort) {
                    Text("Newest added").tag("")
                    Text("Highest rated").tag("rating")
                    Text("Newest release").tag("year")
                    Text("Title").tag("title")
                }
                .pickerStyle(.menu).fixedSize()
            }
            .font(.system(size: 12))
            .padding(.horizontal, 24).padding(.vertical, 12)
            .frame(maxWidth: 1048, alignment: .leading)

            Loaded(key: "recs|\(kind)|\(place)|\(sort)|" + state.loadKey) { () -> RecList in
                try await API.shared.get("/api/recs", [("user", state.userParam(everyone: nil)), ("kind", kind.isEmpty ? nil : kind),
                                                       ("where", place.isEmpty ? nil : place), ("sort", sort.isEmpty ? nil : sort)])
            } content: { list, _ in
                let items = shown(list.items ?? [])
                VStack(spacing: 0) {
                    if !picked.isEmpty { bulkBar(list, items) }
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 10) {
                            if let user = list.user, state.viewer == .everyone {
                                Text("Showing \(state.displayName(user))'s recommendations").font(.system(size: 12)).foregroundColor(Theme.muted)
                            }
                            if items.isEmpty {
                                Card { EmptyNote(icon: "sparkles", text: (list.items ?? []).isEmpty
                                    ? "No recommendations yet. Press Get recommendations… to ask for some."
                                    : "Nothing matches. Try Anywhere.") }
                            }
                            ForEach(items) { rec in
                                HStack(alignment: .top, spacing: 8) {
                                    Toggle("", isOn: Binding(get: { picked.contains(rec.id) },
                                                             set: { if $0 { picked.insert(rec.id) } else { picked.remove(rec.id) } }))
                                        .toggleStyle(.checkbox).labelsHidden()
                                        .padding(.top, 18)
                                        .help("Select \(rec.title) for Add / Already watched / Ignore selected")
                                    RecCard(rec: rec, addTo: (rec.kind == "show" ? list.addTo?.show : list.addTo?.movie) ?? [],
                                            seerr: list.seerr == true, user: list.user ?? "") {
                                        withAnimation(.easeOut(duration: 0.2)) { _ = gone.insert(rec.id); _ = picked.remove(rec.id) }
                                    }
                                }
                                .transition(.opacity)
                            }
                        }
                        .padding(.horizontal, 24).padding(.bottom, 24)
                        .frame(maxWidth: 1048, alignment: .leading)
                    }
                }
                .alert(confirm == "watched" ? "Mark \(picked.count) as already watched?" : "Ignore \(Fmt.plural(picked.count, "title"))?",
                       isPresented: Binding(get: { confirm != nil }, set: { if !$0 { confirm = nil } })) {
                    Button(confirm == "watched" ? "Already watched" : "Ignore") {
                        let what = confirm ?? ""
                        Task { await bulk(what, list) }
                    }
                    Button("Cancel", role: .cancel) {}
                } message: {
                    Text(confirm == "watched"
                         ? "Movies go into the history on their release date, shows' episodes on their air dates. They won't be recommended again."
                         : "They won't be recommended again. You can bring them back under Ignored titles.")
                }
            }
        }
        .onChange(of: kind) { _ in picked = [] }
        .sheet(isPresented: Binding(get: { sheet != nil }, set: { if !$0 { sheet = nil } })) {
            let who = state.userParam(everyone: "") ?? ""
            if sheet == "recommend" {
                RecommendSheet(user: who) { sheet = nil }
            } else {
                IgnoredSheet(user: who) { sheet = nil; state.reloadToken += 1 }
            }
        }
    }

    /// The site's Where and Sort by. The server applies them; doing it here too
    /// keeps an older server's list right (it can't do "What I can watch now").
    private func shown(_ all: [Rec]) -> [Rec] {
        var r = all.filter { !gone.contains($0.id) }
        switch place {
        case "plex": r = r.filter { $0.inPlex == true }
        case "not-in-plex", "notplex": r = r.filter { $0.inPlex != true }
        default: break
        }
        switch sort {
        case "rating": r.sort { ($0.imdbRating ?? $0.tmdbRating ?? 0) > ($1.imdbRating ?? $1.tmdbRating ?? 0) }
        case "year": r.sort { ($0.year ?? 0) > ($1.year ?? 0) }
        case "title": r.sort { $0.title.localizedCaseInsensitiveCompare($1.title) == .orderedAscending }
        default: break
        }
        return r
    }

    /// The website's bulk bar: what to do with the ticked titles.
    private func bulkBar(_ list: RecList, _ items: [Rec]) -> some View {
        let movies = list.addTo?.movie ?? [], shows = list.addTo?.show ?? []
        return HStack(spacing: 10) {
            Text("\(picked.count) selected").font(.system(size: 13, weight: .semibold))
            Button(picked.count == items.count ? "Select none" : "Select all") {
                picked = picked.count == items.count ? [] : Set(items.map(\.id))
            }
            .buttonStyle(TextLinkButtonStyle(color: Theme.accent)).font(.system(size: 12))
            Spacer()
            if kind != "show" && movies.count > 1 {
                Picker("Movies go to", selection: Binding(get: { movieTo.isEmpty ? (movies.first ?? "") : movieTo }, set: { movieTo = $0 })) { ForEach(movies, id: \.self) { Text($0).tag($0) } }
                    .pickerStyle(.menu).fixedSize().font(.system(size: 12))
            }
            if kind != "movie" && shows.count > 1 {
                Picker("Shows go to", selection: Binding(get: { showTo.isEmpty ? (shows.first ?? "") : showTo }, set: { showTo = $0 })) { ForEach(shows, id: \.self) { Text($0).tag($0) } }
                    .pickerStyle(.menu).fixedSize().font(.system(size: 12))
            }
            if !(kind == "movie" ? movies : kind == "show" ? shows : movies + shows).isEmpty {
                Button("Add selected") { Task { await bulk("add", list) } }.buttonStyle(AccentButtonStyle())
                    .help(addHelp(movies, shows))
            }
            Button("Already watched…") { confirm = "watched" }.buttonStyle(GhostButtonStyle())
            Button("Ignore selected…") { confirm = "ignore" }.buttonStyle(GhostButtonStyle())
        }
        .disabled(busy)
        .padding(.horizontal, 14).padding(.vertical, 8)
        .background(RoundedRectangle(cornerRadius: 10).fill(Theme.accent.opacity(0.08)))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.accent.opacity(0.35)))
        .padding(.horizontal, 24).padding(.bottom, 10)
        .frame(maxWidth: 1048, alignment: .leading)
    }

    private func addHelp(_ movies: [String], _ shows: [String]) -> String {
        let m = (movieTo.isEmpty ? movies.first : movieTo) ?? "", t = (showTo.isEmpty ? shows.first : showTo) ?? ""
        switch kind {
        case "movie": return "Add the ticked titles to \(m)"
        case "show": return "Add the ticked titles to \(t)"
        default: return "Add the ticked titles: movies to \(m.isEmpty ? "nowhere" : m), shows to \(t.isEmpty ? "nowhere" : t)"
        }
    }

    private func bulk(_ what: String, _ list: RecList) async {
        busy = true
        defer { busy = false }
        let ids = picked
        var form = [("user", list.user ?? ""), ("do", what)]
        form += ids.sorted().map { ("id", String($0)) }
        if let m = movieTo.isEmpty ? list.addTo?.movie?.first : movieTo { form.append(("movie_instance", m)) }
        if let s = showTo.isEmpty ? list.addTo?.show?.first : showTo { form.append(("show_instance", s)) }
        if await state.perform("/recs/bulk", form) {
            if what != "add" { withAnimation(.easeOut(duration: 0.2)) { gone.formUnion(ids) } }
            picked = []
        }
    }
}

/// One recommendation, with the website's actions.
private struct RecCard: View {
    @ObservedObject var state = AppState.shared
    let rec: Rec
    /// Radarr or Sonarr instances for its kind, the default first.
    let addTo: [String]
    let seerr: Bool
    /// Whose recommendations these are.
    let user: String
    /// Called once it's marked watched or ignored.
    let leave: () -> Void

    private func openTitle() {
        if rec.inPlex == true { state.openFind(rec.kind, rec.title, year: rec.year); return }
        let address = (rec.imdb ?? "").isEmpty
            ? "https://www.imdb.com/find/?s=tt&q=" + (rec.title.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? "")
            : "https://www.imdb.com/title/\(rec.imdb ?? "")/"
        if let u = URL(string: address) { Web.openOutside(u) }
    }

    @State private var done: Set<String> = []
    @State private var busy: String?
    @State private var addedTo: String?
    @State private var onWatchlist: Bool?
    @State private var confirmWatched = false

    private var inWatchlist: Bool { onWatchlist ?? rec.onWatchlist ?? false }
    private var added: String? { addedTo ?? (rec.addedTo?.isEmpty == false ? rec.addedTo : nil) }

    var body: some View {
        Card {
          HStack(alignment: .top, spacing: 14) {
            Poster(path: nil, width: 64, initial: initialOf(rec.title), tint: Theme.kindColor(rec.kind == "show" ? "show" : "movie"))
            VStack(alignment: .leading, spacing: 8) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                // Like the site: a title in Plex opens its page here; one
                // that isn't opens its IMDb page.
                Button { openTitle() } label: {
                    Text(rec.title + (rec.year.map { " (\($0))" } ?? "")).font(.system(size: 15, weight: .semibold))
                        .multilineTextAlignment(.leading)
                }
                .buttonStyle(TextLinkButtonStyle(color: Theme.ink))
                .help(rec.inPlex == true ? "Open \(rec.title)" : "Open \(rec.title) on IMDb")
                if rec.inPlex == true { Tag(text: "in Plex", color: Theme.ok) }
                if let added { Tag(text: "Added to " + added, color: Theme.ok) }
                Spacer()
                ratings
            }
            if let reason = rec.reason, !reason.isEmpty {
                Text(reason).font(.system(size: 13)).foregroundColor(Theme.ink.opacity(0.9))
            }
            if let overview = rec.overview, !overview.isEmpty {
                Text(overview).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(3)
            }
            HStack(spacing: 6) {
                if let because = rec.because, !because.isEmpty {
                    HStack(spacing: 0) {
                        Text("Because of ").font(.system(size: 11)).foregroundColor(Theme.muted)
                        ForEach(Array(because.prefix(3).enumerated()), id: \.offset) { i, w in
                            if i > 0 { Text(", ").font(.system(size: 11)).foregroundColor(Theme.muted) }
                            Button { state.open(.search(w.t)) } label: { Text(w.t).font(.system(size: 11)).lineLimit(1) }
                                .buttonStyle(TextLinkButtonStyle(color: Theme.muted))
                                .help("Find \(w.t)")
                        }
                    }
                }
                Spacer()
                ForEach((rec.providers ?? []).prefix(4), id: \.self) { Tag(text: $0, color: Theme.episode) }
            }
            actions
            }
          }
        }
        .alert("Mark \(rec.title) as already watched?", isPresented: $confirmWatched) {
            Button("Already watched") { run("watched", "/api/recs/\(rec.id)/watched", leaves: true) }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text(rec.kind == "show"
                 ? "Its episodes go into \(state.displayName(user))'s history on their air dates. It won't be recommended again."
                 : "It goes into \(state.displayName(user))'s history on its release date. It won't be recommended again.")
        }
    }

    /// The website's buttons for a card.
    private var actions: some View {
        HStack(spacing: 8) {
            if state.isHidden("watchlist") {
                EmptyView() // no watchlist buttons while it is hidden
            } else if inWatchlist {
                Button {} label: { Text("★ On watchlist") }
                    .buttonStyle(GhostButtonStyle(on: true))
                    .allowsHitTesting(false)
                    .help("It's on your watchlist. Remove it on the Watchlist page.")
            } else {
                Button { addToWatchlist() } label: { Text(label("watchlist", "☆ Want to watch")) }
                    .buttonStyle(GhostButtonStyle())
                    .help("Put it on your watchlist")
            }
            if added == nil {
                ForEach(addTo, id: \.self) { name in
                    let key = "arr:" + name
                    Button { run(key, "/api/recs/\(rec.id)/arr", form: [("instance", name)]) { addedTo = name } } label: {
                        Text(label(key, "Add to " + name))
                    }
                    .buttonStyle(GhostButtonStyle(on: done.contains(key)))
                    .help("Add it to \(name), which downloads it")
                }
            }
            if seerr && rec.inPlex != true {
                Button { run("seerr", "/api/recs/\(rec.id)/seerr") } label: { Text(label("seerr", "Request")) }
                    .buttonStyle(GhostButtonStyle(on: done.contains("seerr")))
                    .help("Request it in Seerr")
            }
            Spacer()
            Button { confirmWatched = true } label: { Text(busy == "watched" ? "Already watched…" : "Already watched") }
                .buttonStyle(GhostButtonStyle())
                .help("Seen it already: put it in the history and stop recommending it")
            Button { run("ignore", "/api/recs/\(rec.id)/ignore", leaves: true) } label: { Text(busy == "ignore" ? "Ignore…" : "Ignore") }
                .buttonStyle(GhostButtonStyle())
                .help("Don't recommend this again")
        }
        .disabled(busy != nil)
        .padding(.top, 2)
    }

    private func label(_ key: String, _ text: String) -> String {
        if done.contains(key) { return "✓ " + text.replacingOccurrences(of: "☆ ", with: "") }
        if busy == key { return text + "…" }
        return text
    }

    private func addToWatchlist() {
        var form = [("kind", rec.kind), ("title", rec.title)]
        if let y = rec.year { form.append(("year", String(y))) }
        if let v = rec.imdb, !v.isEmpty { form.append(("imdb", v)) }
        if let v = rec.tmdb, v > 0 { form.append(("tmdb", String(v))) }
        if let v = rec.tvdb, v > 0 { form.append(("tvdb", String(v))) }
        run("watchlist", "/api/watchlist/add", form: form) { onWatchlist = true }
    }

    /// Posts one action and says how it went. `leaves` takes the card off the list.
    private func run(_ key: String, _ path: String, form: [(String, String)] = [], leaves: Bool = false, then: @escaping () -> Void = {}) {
        guard busy == nil else { return }
        busy = key
        Task { @MainActor in
            defer { busy = nil }
            do {
                let r: OKReply = try await API.shared.post(path, form: form + [("user", user)])
                let msg = r.message ?? "Done."
                // The add and request routes report their failures as a message.
                if msg.hasPrefix("Could not") || msg.hasPrefix("Couldn't") {
                    state.say(msg, bad: true)
                    return
                }
                state.say(msg)
                done.insert(key)
                then()
                if leaves { leave() }
            } catch APIError.unsupported {
                state.say("Your BackTrackarr server is too old for this button (or the recommendation has gone). Update the server, or use the website's For you page.", bad: true)
            } catch is CancellationError {
            } catch APIError.signIn {
            } catch {
                state.say(error.localizedDescription, bad: true)
            }
        }
    }

    @ViewBuilder private var ratings: some View {
        HStack(spacing: 6) {
            if let r = rec.imdbRating, r > 0 { Tag(text: String(format: "IMDb %.1f", r), color: Theme.warn) }
            if let r = rec.tmdbRating, r > 0 { Tag(text: String(format: "TMDB %.1f", r), color: Theme.episode) }
            if let rt = rec.rt, !rt.isEmpty { Tag(text: "RT " + rt, color: Theme.bad) }
        }
    }
}
