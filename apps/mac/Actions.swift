import SwiftUI

// The website's buttons, done natively. Each posts the site's own form route
// with "Accept: application/json"; the server then answers {"ok":true,
// "message":…} instead of redirecting. Failures arrive the same way, as a
// message starting "Couldn't…" or "Could not…".

extension API {
    /// Posts a website form and returns the server's message.
    /// Throws APIError.server(message) when the message reports a failure.
    func act(_ path: String, form: [(String, String)]) async throws -> String {
        let r: OKReply
        do {
            r = try await post(path, form: form)
        } catch APIError.badReply {
            // An older server redirects to a web page instead of answering JSON.
            // The action still happened; there's just no message.
            return "Done."
        }
        let msg = r.message ?? "Done."
        if msg.hasPrefix("Couldn't") || msg.hasPrefix("Could not") { throw APIError.server(msg) }
        return msg
    }
}

extension AppState {
    /// Runs one website action and says how it went. Returns true on success.
    @discardableResult
    func perform(_ path: String, _ form: [(String, String)], tooOld: String = "") async -> Bool {
        do {
            say(try await API.shared.act(path, form: form))
            return true
        } catch APIError.unsupported {
            say(tooOld.isEmpty ? "Your BackTrackarr server is too old for this button. Update the server, or do it on the website's page." : tooOld, bad: true)
        } catch is CancellationError {
        } catch APIError.signIn {
        } catch {
            say(error.localizedDescription, bad: true)
        }
        return false
    }
}

/// "☆ Want to watch", the watchlist button on title and show pages.
/// Right-click (or the ▾) offers the website's list picker.
struct WatchlistButton: View {
    @ObservedObject var state = AppState.shared
    let kind: String // movie | show
    let title: String
    var year: Int? = nil
    /// The website page with the list picker, for "Add to a list…".
    let listsPage: String
    var onDark = true

    @State private var added = false
    @State private var busy = false

    var body: some View {
        Button { Task { await add() } } label: {
            Text(added ? "★ On watchlist" : busy ? "☆ Want to watch…" : "☆ Want to watch").lineLimit(1).fixedSize()
        }
        .modifier(HeroOrGhost(onDark: onDark, on: added))
        .disabled(busy || added)
        .help("Put \(title) on your watchlist. Right-click to add it to a list instead.")
        .contextMenu {
            Button("Add to a list…") { state.open(.page(listsPage)) }
            Button("Open Watchlist") { state.select(.native("/watchlist")) }
        }
    }

    private func add() async {
        busy = true
        defer { busy = false }
        var form = [("kind", kind), ("title", title)]
        if let year, year > 0 { form.append(("year", String(year))) }
        if await state.perform("/watchlist/add", form) { added = true }
    }
}

/// "▶ I'm watching this now": a check-in that becomes a play when it ends.
struct CheckInButton: View {
    @ObservedObject var state = AppState.shared
    let mediaID: Int
    @State private var done = false
    @State private var busy = false

    var body: some View {
        Button { Task { await checkIn() } } label: {
            Text(done ? "▶ Checked in" : busy ? "▶ Checking in…" : "▶ Check in").lineLimit(1).fixedSize()
        }
        .buttonStyle(HeroGhostButtonStyle(on: done))
        .disabled(busy || done)
        .help("I'm watching this now. Checks in for \(state.displayName(state.markPerson)): it shows on Now playing (and Trakt or Simkl) and becomes a play when it ends. Finish or cancel it from Now playing.")
    }

    private func checkIn() async {
        busy = true
        defer { busy = false }
        if await state.perform("/checkin", [("id", String(mediaID)), ("user", state.markPerson)]) { done = true }
    }
}

struct HeroOrGhost: ViewModifier {
    let onDark: Bool
    let on: Bool
    func body(content: Content) -> some View {
        if onDark { content.buttonStyle(HeroGhostButtonStyle(on: on)) } else { content.buttonStyle(GhostButtonStyle(on: on)) }
    }
}
