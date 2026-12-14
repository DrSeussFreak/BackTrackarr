import Combine
import SwiftUI

struct NowPlayingView: View {
    @ObservedObject var state = AppState.shared
    @State private var rows: [NowPlayingRow]?
    @State private var problem: String?
    @State private var ending: NowPlayingRow?
    @State private var flash: String?
    @State private var tick = 0

    private let timer = Timer.publish(every: 10, on: .main, in: .common).autoconnect()

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                PageTitle(title: "Now playing", subtitle: "Updates by itself every 10 seconds") {
                    Button { tick += 1 } label: { Label("Refresh", systemImage: "arrow.clockwise") }
                        .buttonStyle(GhostButtonStyle())
                }
                if let flash { FlashLine(text: flash) }
                if let rows {
                    if rows.isEmpty {
                        Card { EmptyNote(icon: "pause.circle", text: "Nobody is watching anything right now.") }
                    }
                    ForEach(rows) { row in
                        NowPlayingCard(row: row) { ending = row }
                    }
                } else if let problem {
                    ProblemView(message: problem) { tick += 1 }
                } else {
                    LoadingView().frame(height: 200)
                }
            }
            .padding(24)
            .frame(maxWidth: 1100, alignment: .leading)
            .frame(maxWidth: .infinity)
        }
        .task(id: "\(state.loadKey)|\(tick)") { await load() }
        .onReceive(timer) { _ in Task { await load() } }
        .sheet(item: $ending) { row in
            EndSessionSheet(row: row) { message in
                ending = nil
                if let message { flash = message; tick += 1 }
            }
        }
    }

    private func load() async {
        do {
            let list: NowPlayingList = try await API.shared.get("/api/now-playing")
            rows = list.items ?? []
            problem = nil
        } catch is CancellationError {
        } catch APIError.signIn {
        } catch {
            if (error as NSError).code == NSURLErrorCancelled { return }
            if rows == nil { problem = error.localizedDescription }
        }
    }
}

private struct NowPlayingCard: View {
    @ObservedObject var state = AppState.shared
    let row: NowPlayingRow
    let end: () -> Void

    var body: some View {
        Card {
            HStack(alignment: .top, spacing: 12) {
                Image(systemName: icon).font(.system(size: 22)).foregroundColor(Theme.accent).frame(width: 28)
                VStack(alignment: .leading, spacing: 4) {
                    if row.media.isEpisode, let show = row.media.showTitle, !show.isEmpty {
                        // Show → show page, S01E02 → season, episode name → episode.
                        ShowLinks(show: show, font: .system(size: 15, weight: .semibold), showColor: Theme.ink)
                        HStack(spacing: 0) {
                            ShowLinks(show: show, season: row.media.season ?? 0, code: row.media.episodeCode, includeShow: false)
                            Text(" · ").font(.system(size: 12)).foregroundColor(Theme.muted)
                            Button {
                                if row.media.hasTitlePage, let id = row.media.id { state.open(.title(id)) }
                            } label: { Text(row.media.title).font(.system(size: 12)).lineLimit(1) }
                            .buttonStyle(TextLinkButtonStyle(color: Theme.muted))
                            .disabled(!row.media.hasTitlePage)
                        }
                    } else {
                        Button {
                            if row.media.hasTitlePage, let id = row.media.id { state.open(.title(id)) }
                        } label: {
                            Text(row.media.headline).font(.system(size: 15, weight: .semibold)).multilineTextAlignment(.leading)
                        }
                        .buttonStyle(TextLinkButtonStyle(color: Theme.ink))
                        .disabled(!row.media.hasTitlePage)
                        Text(row.media.subline).font(.system(size: 12)).foregroundColor(Theme.muted)
                    }
                    HStack(spacing: 8) {
                        Text(state.displayName(row.user)).font(.system(size: 12)).foregroundColor(Theme.accent)
                        if let player = playerLabel(row.player, row.product) {
                            Label(player, systemImage: "display").font(.system(size: 12)).foregroundColor(Theme.muted)
                        }
                        if let source = row.source, !source.isEmpty { Tag(text: source) }
                        Tag(text: stateText, color: row.state == "pause" ? Theme.warn : Theme.ok)
                        if row.counted == true { Tag(text: "counted as watched", color: Theme.ok) }
                    }
                }
                Spacer()
                Button(row.canStop == true ? "End Session…" : "Remove…", action: end)
                    .buttonStyle(GhostButtonStyle())
                    .help(row.canStop == true ? "Stop this playback" : "Take it off this list. The app can't stop playback on this source.")
            }
            // Both are percentages.
            let progress = (row.progress ?? 0) / 100
            let finish = row.finishAt.map { $0 / 100 }
            HStack(spacing: 10) {
                Bar(value: progress, mark: finish)
                Text("\(Int((progress * 100).rounded()))%").font(.system(size: 12, design: .monospaced)).foregroundColor(Theme.muted)
            }
        }
    }

    private var icon: String {
        switch row.state {
        case "pause": return "pause.circle.fill"
        case "watched", "scrobble": return "checkmark.circle.fill"
        default: return "play.circle.fill"
        }
    }

    private var stateText: String {
        switch row.state {
        case "pause": return "paused"
        case "start", "play", "resume": return "playing"
        default: return row.state
        }
    }
}

private struct EndSessionSheet: View {
    @ObservedObject var state = AppState.shared
    let row: NowPlayingRow
    let done: (String?) -> Void
    @State private var message = ""
    @State private var busy = false
    @State private var problem: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text(row.canStop == true ? "Stop playback?" : "Remove from Now Playing?").font(.system(size: 18, weight: .bold))
            Text((row.display ?? row.media.headline) + " · " + state.displayName(row.user)).foregroundColor(Theme.ink.opacity(0.85))
            if row.canStop == true {
                Text("Message to show in Plex (optional)").font(.system(size: 12)).foregroundColor(Theme.muted)
                TextField("Stopped from BackTrackarr", text: $message).textFieldStyle(.roundedBorder)
            } else {
                Text("BackTrackarr can't stop playback on \(row.source ?? "this source"). This only takes it off the list.")
                    .font(.system(size: 12)).foregroundColor(Theme.muted)
            }
            if let problem { Text(problem).font(.system(size: 12)).foregroundColor(Theme.bad) }
            HStack {
                Spacer()
                Button("Cancel") { done(nil) }.buttonStyle(GhostButtonStyle()).keyboardShortcut(.cancelAction)
                Button(row.canStop == true ? "Stop Playback" : "Remove") { Task { await end() } }
                    .buttonStyle(AccentButtonStyle())
                    .keyboardShortcut(.defaultAction)
                    .disabled(busy)
            }
        }
        .padding(22)
        .frame(width: 420)
        .background(Theme.bg)
    }

    private func end() async {
        busy = true
        defer { busy = false }
        do {
            let reply: OKReply = try await API.shared.post("/api/now-playing/end",
                                                           form: [("key", row.key), ("message", String(message.trimmingCharacters(in: .whitespaces).prefix(200)))])
            done(reply.stopped == true ? "Playback stopped." : "Removed from Now Playing.")
        } catch {
            problem = error.localizedDescription
        }
    }
}
