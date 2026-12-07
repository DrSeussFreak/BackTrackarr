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
                    .padding(.horizontal, 10).padding(.vertical, 7)
                    .background(RoundedRectangle(cornerRadius: 8).fill(Theme.panel))
                    .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
                    .frame(maxWidth: 420)

                    Picker("", selection: $kind) {
                        Text("Everything").tag("")
                        Text("Movies").tag("movie")
                        Text("Episodes").tag("episode")
                        Text("Music").tag("track")
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                    .frame(width: 320)
                }
            }
            .padding(.horizontal, 24).padding(.top, 24).padding(.bottom, 12)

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

    private var list: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 4) {
                ForEach(groups, id: \.0) { day, rows in
                    Text(day).font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.muted)
                        .padding(.top, 14).padding(.bottom, 2).padding(.horizontal, 6)
                    ForEach(rows) { row in
                        Button {
                            if row.media.hasTitlePage, let id = row.media.id { state.open(.title(id)) }
                        } label: { PlayLine(row: row, showPerson: state.viewer == .everyone) }
                        .buttonStyle(RowButtonStyle())
                        .disabled(!row.media.hasTitlePage)
                        .onAppear { if row.id == items.last?.id { Task { await loadMore() } } }
                    }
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
            .padding(.horizontal, 18).padding(.bottom, 24)
            .frame(maxWidth: 1100, alignment: .leading)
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

    var body: some View {
        HStack(spacing: 12) {
            Circle().fill(Theme.kindColor(row.media.kind)).frame(width: 8, height: 8)
            VStack(alignment: .leading, spacing: 2) {
                Text(row.media.headline).font(.system(size: 13, weight: .medium)).lineLimit(1)
                Text(row.media.subline).font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(1)
            }
            Spacer(minLength: 12)
            if showPerson {
                Label(state.displayName(row.user), systemImage: "person").font(.system(size: 12)).foregroundColor(Theme.ink.opacity(0.8))
            }
            if let source = row.source, !source.isEmpty { Tag(text: source) }
            Text(showDay ? Fmt.date(row.watchedAt) : Fmt.time(row.watchedAt))
                .font(.system(size: 12, design: .monospaced)).foregroundColor(Theme.muted)
                .frame(minWidth: 64, alignment: .trailing)
            if row.media.hasTitlePage {
                Image(systemName: "chevron.right").font(.system(size: 10)).foregroundColor(Theme.muted)
            }
        }
        .padding(.horizontal, 8).padding(.vertical, 7)
    }
}
