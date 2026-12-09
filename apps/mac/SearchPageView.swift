import SwiftUI

// The full search results: GET /search?q= as JSON.

struct SearchGroup: Decodable, Hashable {
    let name: String
    let items: [SearchHit]?
}

struct SearchPage: Decodable {
    let q: String?
    let groups: [SearchGroup]?
    let count: Int?
}

struct SearchPageView: View {
    @ObservedObject var state = AppState.shared
    let initial: String
    @State private var text = ""
    @State private var q = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                TextField("A movie, show, episode, book or game", text: $text)
                    .textFieldStyle(.roundedBorder).font(.system(size: 14))
                    .onSubmit { q = text.trimmingCharacters(in: .whitespaces) }
                Button("Search") { q = text.trimmingCharacters(in: .whitespaces) }.buttonStyle(AccentButtonStyle())
            }
            .padding(.horizontal, 24).padding(.top, 16)
            .frame(maxWidth: 1100)
            .frame(maxWidth: .infinity)
            if q.isEmpty {
                PageBody {
                    PageTitle(title: "Search")
                    Card { EmptyNote(icon: "magnifyingglass", text: "Type a few letters. ⌘F jumps to the search box on any page.") }
                }
            } else {
                PageLoaded(path: "/search", query: [("q", q)]) { (p: SearchPage, _) in results(p) }
                    .id(q)
            }
        }
        .onAppear { if q.isEmpty { text = initial; q = initial } }
    }

    @ViewBuilder private func results(_ p: SearchPage) -> some View {
        PageBody {
            PageTitle(title: "Results for “\(p.q ?? q)”")
            if (p.count ?? 0) == 0 {
                Card {
                    EmptyNote(icon: "magnifyingglass", text: "Nothing called “\(q)” here yet. Search looks at everything you've watched, read or played." +
                        (state.isHidden("watchlist") ? "" : " To keep something for later, add it to your watchlist."))
                    if !state.isHidden("watchlist") { HStack {
                        Button("☆ Add “\(q)” as a movie") { Task { await state.perform("/watchlist/add", [("title", q), ("kind", "movie")]) } }
                            .buttonStyle(GhostButtonStyle())
                        Button("☆ Add it as a show") { Task { await state.perform("/watchlist/add", [("title", q), ("kind", "show")]) } }
                            .buttonStyle(GhostButtonStyle())
                    } }
                }
            }
            ForEach((p.groups ?? []).filter { !($0.items ?? []).isEmpty }, id: \.self) { g in
                Card {
                    SectionTitle(text: g.name, note: "\(g.items?.count ?? 0)")
                    ForEach(g.items ?? [], id: \.self) { h in
                        Button { open(h) } label: {
                            HStack(alignment: .firstTextBaseline, spacing: 8) {
                                Tag(text: h.kind, color: Theme.kindColor(h.kind == "show" ? "episode" : h.kind))
                                Text(h.title).font(.system(size: 14, weight: .semibold))
                                if let y = h.year, y > 0 { Text(verbatim: "(\(y))").font(.system(size: 13)).foregroundColor(Theme.muted) }
                                Text(sub(h)).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1)
                                Spacer(minLength: 0)
                            }
                            .padding(.vertical, 4).padding(.horizontal, 6)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(RowButtonStyle())
                    }
                }
            }
        }
    }

    private func sub(_ h: SearchHit) -> String {
        var parts: [String] = []
        if h.kind == "episode", let l = h.label, !l.isEmpty { parts.append(l) } else if let s = h.sub, !s.isEmpty { parts.append(s) }
        if let n = h.plays, n > 0 { parts.append("watched \(n)×") }
        return parts.joined(separator: " · ")
    }

    private func open(_ h: SearchHit) {
        switch h.kind {
        case "movie", "episode": if let id = h.id, id > 0 { state.open(.title(id)); return }
        case "show": state.open(.show(h.title)); return
        default: break
        }
        if let u = h.url, !u.isEmpty { state.openSite(u) }
    }
}
