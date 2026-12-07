import SwiftUI

struct RecsView: View {
    @ObservedObject var state = AppState.shared
    @State private var kind = "movie"

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            PageTitle(title: "For You", subtitle: "Recommendations, from what's been watched") {
                Button { state.open(.web("/recs")) } label: { Label("More on the Website", systemImage: "globe") }
                    .buttonStyle(GhostButtonStyle())
                    .help("Filter, sort and add titles on the website")
            }
            .padding(.horizontal, 24).padding(.top, 24)
            Picker("", selection: $kind) {
                Text("Movies").tag("movie")
                Text("Shows").tag("show")
            }
            .pickerStyle(.segmented).labelsHidden().frame(width: 220)
            .padding(.horizontal, 24).padding(.vertical, 12)

            Loaded(key: "recs|\(kind)|" + state.loadKey) { () -> RecList in
                try await API.shared.get("/api/recs", [("user", state.userParam(everyone: nil)), ("kind", kind)])
            } content: { list, _ in
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 10) {
                        if let user = list.user, state.viewer == .everyone {
                            Text("Showing \(state.displayName(user))'s recommendations").font(.system(size: 12)).foregroundColor(Theme.muted)
                        }
                        let items = list.items ?? []
                        if items.isEmpty {
                            Card { EmptyNote(icon: "sparkles", text: "No recommendations yet. They are made on the website's For you page.") }
                        }
                        ForEach(items) { RecCard(rec: $0) }
                    }
                    .padding(.horizontal, 24).padding(.bottom, 24)
                    .frame(maxWidth: 1000, alignment: .leading)
                }
            }
        }
    }
}

private struct RecCard: View {
    let rec: Rec
    var body: some View {
        Card {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Text(rec.title + (rec.year.map { " (\($0))" } ?? "")).font(.system(size: 15, weight: .semibold))
                if rec.inPlex == true { Tag(text: "in Plex", color: Theme.ok) }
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
                    Text("Because of " + because.prefix(3).map(\.t).joined(separator: ", "))
                        .font(.system(size: 11)).foregroundColor(Theme.muted).lineLimit(1)
                }
                Spacer()
                ForEach((rec.providers ?? []).prefix(4), id: \.self) { Tag(text: $0, color: Theme.episode) }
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
