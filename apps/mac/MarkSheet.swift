import SwiftUI

/// What to mark as watched.
struct MarkTarget: Identifiable {
    var kind: String // movie | episode | season | show
    var mediaID = 0  // movie or episode
    var show = ""
    var season = 0
    var episode = 0  // with kind season: just this one
    var label: String

    var id: String { "\(kind)|\(mediaID)|\(show)|\(season)|\(episode)" }
    var fields: [(String, String)] {
        var f = [("kind", kind)]
        if mediaID > 0 { f.append(("id", String(mediaID))) }
        if !show.isEmpty { f.append(("show", show)) }
        if kind == "season" || episode > 0 { f.append(("season", String(season))) }
        if episode > 0 { f.append(("episode", String(episode))) }
        return f
    }
}

/// Mark as watched: it always shows what will happen first, then asks.
struct MarkSheet: View {
    @ObservedObject var state = AppState.shared
    let target: MarkTarget
    let close: () -> Void

    @State private var when = "now"
    @State private var at = Date()
    @State private var reply: MarkPlanReply?
    @State private var problem: String?
    @State private var alsoPlex = true
    @State private var busy = false
    @State private var result: String?

    private var atText: String {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd'T'HH:mm"
        return f.string(from: at)
    }

    private var request: [(String, String)] {
        var f = target.fields + [("user", state.markPerson), ("when", when)]
        if when == "at" { f.append(("at", atText)) }
        return f
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                Image(systemName: "checkmark.circle.fill").foregroundColor(Theme.accent).font(.system(size: 22))
                Text("Mark as watched").font(.system(size: 20, weight: .bold))
            }
            Text(reply?.plan.title ?? target.label).font(.system(size: 15, weight: .semibold))

            if let result {
                Text(result).foregroundColor(Theme.ok)
                HStack { Spacer(); Button("Done") { finish() }.buttonStyle(AccentButtonStyle()).keyboardShortcut(.defaultAction) }
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    Text("When was it watched?").font(.system(size: 12)).foregroundColor(Theme.muted)
                    Picker("", selection: $when) {
                        Text("Just now").tag("now")
                        Text("When it came out").tag("release")
                        Text("Pick a time").tag("at")
                    }
                    .pickerStyle(.segmented).labelsHidden()
                    if when == "at" {
                        DatePicker("", selection: $at, in: ...Date()).labelsHidden().datePickerStyle(.field)
                    }
                }
                planView
                if let problem { Text(problem).font(.system(size: 12)).foregroundColor(Theme.bad) }
                HStack {
                    Text("Nothing is ever un-watched. To undo a play, delete it from the title's page on the website.")
                        .font(.system(size: 11)).foregroundColor(Theme.muted)
                    Spacer()
                    Button(reply?.nothing == true ? "Close" : "Cancel") { close() }
                        .buttonStyle(GhostButtonStyle()).keyboardShortcut(.cancelAction)
                    if reply != nil && reply?.nothing != true {
                        Button(busy ? "Marking…" : "Yes, Mark as Watched") { Task { await mark() } }
                            .buttonStyle(AccentButtonStyle())
                            .keyboardShortcut(.defaultAction)
                            .disabled(busy)
                    }
                }
            }
        }
        .padding(24)
        .frame(width: 520)
        .background(Theme.bg)
        .preferredColorScheme(.dark)
        .task(id: when == "at" ? "at|" + atText : when) { await loadPlan() }
    }

    @ViewBuilder private var planView: some View {
        if let plan = reply?.plan {
            if reply?.nothing == true {
                VStack(alignment: .leading, spacing: 6) {
                    Text("Nothing to do.").font(.system(size: 14, weight: .semibold))
                    if (plan.already ?? 0) > 0 {
                        Text("\(state.displayName(plan.user ?? state.markPerson)) already has \(plan.already == 1 ? "this" : "all \(plan.already ?? 0) of these") recorded.")
                    } else {
                        Text("There is nothing here to mark.")
                    }
                    if let u = plan.unaired, u > 0 { Text("\(u) not out yet.").foregroundColor(Theme.muted) }
                }
                .font(.system(size: 13))
            } else {
                VStack(alignment: .leading, spacing: 8) {
                    Text("For **\(state.displayName(plan.user ?? state.markPerson))**").font(.system(size: 13))
                    planRow("Recorded here", "\(plan.here ?? 0)" + ((plan.here ?? 0) > 1 && plan.first != nil ? "  (\(plan.first ?? "") to \(plan.last ?? ""))" : ""), bold: true)
                    if let a = plan.already, a > 0 { planRow("Already recorded, left alone", "\(a)") }
                    if let u = plan.unaired, u > 0 { planRow("Not out yet, skipped", "\(u)") }
                    planRow("Sent to other services", (plan.services ?? []).isEmpty
                            ? "None. " + (plan.notSent ?? "")
                            : "\(plan.here ?? 0) each to " + (plan.services ?? []).joined(separator: ", "))
                    planRow("Marked watched in Plex", alsoPlex ? "\(plan.plex ?? 0)" : "0")
                    if let n = plan.noDate, n > 0 {
                        Text("\(n) \(n == 1 ? "has" : "have") no exact release date, so the best date known is used (the start of its year, or today).")
                            .font(.system(size: 11)).foregroundColor(Theme.warn)
                    }
                    if let p = plan.private, p > 0, !(plan.services ?? []).isEmpty {
                        Text("\(p) from a private library stay here and are not sent.").font(.system(size: 11)).foregroundColor(Theme.muted)
                    }
                    if let note = plan.plexNote, !note.isEmpty {
                        Text(note).font(.system(size: 11)).foregroundColor(Theme.muted)
                    }
                    if let plex = plan.plex, plex > 0 {
                        Toggle("Also mark \(plex == 1 ? "it" : "these \(plex)") watched in Plex", isOn: $alsoPlex)
                    }
                }
                .padding(14)
                .background(RoundedRectangle(cornerRadius: 10).fill(Theme.panel))
                .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
            }
        } else if problem == nil {
            HStack { ProgressView().controlSize(.small); Text("Working out what would be marked…").foregroundColor(Theme.muted) }
        }
    }

    private func planRow(_ label: String, _ value: String, bold: Bool = false) -> some View {
        HStack(alignment: .firstTextBaseline) {
            Text(label).font(.system(size: 12)).foregroundColor(Theme.muted).frame(width: 190, alignment: .leading)
            Text(value).font(.system(size: 13, weight: bold ? .bold : .regular)).fixedSize(horizontal: false, vertical: true)
        }
    }

    private func loadPlan() async {
        problem = nil
        reply = nil
        do {
            reply = try await API.shared.get("/api/mark/plan", request.map { ($0.0, Optional($0.1)) })
        } catch is CancellationError {
        } catch {
            if (error as NSError).code == NSURLErrorCancelled { return }
            problem = error.localizedDescription
        }
    }

    private func mark() async {
        busy = true
        problem = nil
        defer { busy = false }
        var form = request
        if alsoPlex && (reply?.plan.plex ?? 0) > 0 { form.append(("plex", "1")) }
        do {
            let r: OKReply = try await API.shared.post("/api/mark", form: form)
            result = r.message ?? "Marked as watched."
        } catch {
            problem = error.localizedDescription
        }
    }

    private func finish() {
        state.reloadToken += 1
        close()
    }
}
