import SwiftUI

struct HistoryView: View {
    @ObservedObject var state = AppState.shared
    let initialSearch: String

    @State private var search: String
    @State private var kind = ""
    @State private var items: [PlayRow] = []
    @State private var next = ""
    @State private var loading = false
    @State private var loadingMore = false
    @State private var problem: String?
    @State private var started = false
    /// The play waiting for "Remove from history?" to be answered.
    @State private var removing: PlayRow?

    init(initialSearch: String) {
        self.initialSearch = initialSearch
        _search = State(initialValue: initialSearch)
    }

    private var key: String { "\(state.loadKey)|\(kind)|\(search)" }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            VStack(alignment: .leading, spacing: 14) {
                PageTitle(title: "History", subtitle: "Every play, newest first · \(state.viewerLabel)")
                HStack(spacing: 10) {
                    HStack(spacing: 6) {
                        Image(systemName: "magnifyingglass").foregroundColor(Theme.muted)
                        TextField("Search titles and shows", text: $search)
                            .textFieldStyle(.plain)
                            .font(.system(size: 14))
                        if !search.isEmpty {
                            Button { search = "" } label: { Image(systemName: "xmark.circle.fill").foregroundColor(Theme.muted) }
                                .buttonStyle(.plain).help("Clear the search")
                        }
                    }
                    .padding(.horizontal, 12).padding(.vertical, 6)
                    .background(Capsule().fill(Theme.panel))
                    .overlay(Capsule().stroke(Theme.line))
                    .frame(maxWidth: 360)

                    Pills(options: [("", "Everything"), ("movie", "Movies"), ("episode", "Episodes"), ("track", "Music")], selection: $kind)
                }
            }
            .padding(.horizontal, 24).padding(.top, 20).padding(.bottom, 12)
            .frame(maxWidth: 1200, alignment: .leading)
            .frame(maxWidth: .infinity)

            if let problem, items.isEmpty {
                ProblemView(message: problem) { Task { await loadFirst() } }
            } else if loading && items.isEmpty {
                LoadingView()
            } else if items.isEmpty {
                EmptyNote(icon: "tray", text: search.isEmpty ? "Nothing has been watched yet." : "Nothing matches “\(search)”.")
                    .padding(.horizontal, 24)
                Spacer()
            } else {
                list
            }
        }
        .task(id: key) {
            // After the first load, wait for typing to pause before searching.
            if started { try? await Task.sleep(nanoseconds: 300_000_000) }
            started = true
            if Task.isCancelled { return }
            await loadFirst()
        }
    }

    private var groups: [(String, [PlayRow])] {
        var out: [(String, [PlayRow])] = []
        for row in items {
            let day = Fmt.day(row.watchedAt)
            if out.last?.0 == day { out[out.count - 1].1.append(row) } else { out.append((day, [row])) }
        }
        return out
    }

    /// The website's confirmation for deleting one play.
    private var removalAlert: some View {
        Color.clear.frame(height: 0)
            .alert("Remove this play from history?", isPresented: Binding(get: { removing != nil }, set: { if !$0 { removing = nil } })) {
                Button("Remove", role: .destructive) {
                    guard let row = removing else { return }
                    Task {
                        if await state.perform("/plays/\(row.id)/delete", []) {
                            items.removeAll { $0.id == row.id }
                        }
                    }
                }
                Button("Cancel", role: .cancel) {}
            } message: {
                Text((removing.map { $0.media.headline + " · " + $0.media.subline + " · " + Fmt.date($0.watchedAt) + "\n\n" } ?? "")
                     + "It is also removed from connected services that keep watch history, such as Trakt. Imports won't add it back. Plex isn't changed.")
            }
    }

    private var list: some View {
        ScrollView {
            removalAlert
            LazyVStack(alignment: .leading, spacing: 4) {
                ForEach(groups, id: \.0) { day, rows in
                    Text(day.uppercased()).font(.system(size: 11, weight: .semibold)).foregroundColor(Theme.muted)
                        .padding(.top, 14).padding(.bottom, 2).padding(.horizontal, 6)
                    VStack(spacing: 0) {
                        ForEach(rows) { row in
                            PlayLine(row: row, showPerson: state.viewer == .everyone, remove: { removing = row })
                            .rowClick(enabled: row.media.hasTitlePage) {
                                if let id = row.media.id { state.open(.title(id)) }
                            }
                            .onAppear { if row.id == items.last?.id { Task { await loadMore() } } }
                            .contextMenu {
                                if row.media.hasTitlePage, let id = row.media.id { Button("Open") { state.open(.title(id)) } }
                                if row.media.isEpisode, let show = row.media.showTitle {
                                    Button("Open \(show)") { state.open(.show(show)) }
                                }
                                Divider()
                                Button("Remove from history…") { removing = row }
                            }
                        }
                    }
                    .padding(6)
                    .background(RoundedRectangle(cornerRadius: 14).fill(Theme.panel).cardShadow())
                    .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.line))
                }
                if !next.isEmpty {
                    HStack {
                        Spacer()
                        if loadingMore { ProgressView().controlSize(.small) } else {
                            Button("Show More") { Task { await loadMore() } }.buttonStyle(GhostButtonStyle())
                        }
                        Spacer()
                    }
                    .padding(.vertical, 16)
                }
            }
            .padding(.horizontal, 24).padding(.bottom, 24)
            .frame(maxWidth: 1200, alignment: .leading)
            .frame(maxWidth: .infinity)
        }
    }

    private func query(before: String?) -> [(String, String?)] {
        [("user", state.userParam(everyone: nil)), ("q", search.isEmpty ? nil : search),
         ("kind", kind.isEmpty ? nil : kind), ("limit", "60"), ("before", before)]
    }

    private func loadFirst() async {
        loading = true
        problem = nil
        defer { loading = false }
        do {
            let page: HistoryPage = try await API.shared.get("/api/history", query(before: nil))
            items = page.items ?? []
            next = page.next ?? ""
        } catch is CancellationError {
        } catch APIError.signIn {
        } catch {
            if (error as NSError).code == NSURLErrorCancelled { return }
            items = []
            problem = error.localizedDescription
        }
    }

    private func loadMore() async {
        guard !next.isEmpty, !loadingMore, !loading else { return }
        loadingMore = true
        defer { loadingMore = false }
        let cursor = next
        do {
            let page: HistoryPage = try await API.shared.get("/api/history", query(before: cursor))
            guard cursor == next else { return } // the search changed meanwhile
            let seen = Set(items.map(\.id))
            items += (page.items ?? []).filter { !seen.contains($0.id) }
            next = page.next ?? ""
        } catch {}
    }
}

/// One play in a list.
struct PlayLine: View {
    @ObservedObject var state = AppState.shared
    let row: PlayRow
    var showPerson = true
    var showDay = false
    /// Offers "Remove from history…" (the website's delete button) when set.
    var remove: (() -> Void)? = nil

    var body: some View {
        HStack(spacing: 12) {
            Poster(path: nil, width: 26, initial: initialOf(row.media.isEpisode ? (row.media.showTitle ?? row.media.title) : row.media.title),
                   tint: Theme.kindColor(row.media.kind))
            VStack(alignment: .leading, spacing: 2) {
                if row.media.isEpisode, let show = row.media.showTitle, !show.isEmpty {
                    // The show and season are links; the rest of the row opens the episode.
                    ShowLinks(show: show, font: .system(size: 13, weight: .medium), showColor: Theme.ink)
                    ShowLinks(show: show, season: row.media.season ?? 0, code: row.media.episodeCode,
                              rest: " · " + row.media.title, includeShow: false)
                } else {
                    Text(row.media.headline).font(.system(size: 13, weight: .medium)).lineLimit(1)
                    Text(row.media.subline).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1)
                }
            }
            Spacer(minLength: 12)
            if showPerson {
                Text(state.displayName(row.user)).font(.system(size: 13)).foregroundColor(Theme.accent)
            }
            if let source = row.source, !source.isEmpty { Tag(text: source) }
            Text(showDay ? Fmt.date(row.watchedAt) : Fmt.time(row.watchedAt))
                .font(.system(size: 12, design: .monospaced)).foregroundColor(Theme.muted)
                .frame(minWidth: 64, alignment: .trailing)
            if let remove {
                Button(action: remove) { Image(systemName: "trash").font(.system(size: 11)) }
                    .buttonStyle(TextLinkButtonStyle(color: Theme.muted))
                    .help("Remove this play from history…")
                    .accessibilityLabel("Remove this play from history")
            }
            if row.media.hasTitlePage {
                Image(systemName: "chevron.right").font(.system(size: 10)).foregroundColor(Theme.muted)
            }
        }
        .padding(.horizontal, 8).padding(.vertical, 7)
    }
}
