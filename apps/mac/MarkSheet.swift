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
                    Text("Changed your mind later? Use Mark as unwatched on the title's page.")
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

/// Mark as unwatched: it shows which plays would go first, then asks.
/// Plays leave BackTrackarr's history (and services that keep watch
/// history); Plex is never changed.
struct UnmarkSheet: View {
    @ObservedObject var state = AppState.shared
    let target: MarkTarget
    let close: () -> Void

    @State private var person = ""
    @State private var plan: UnmarkPlan?
    @State private var problem: String?
    @State private var busy = false
    @State private var result: String?

    private var request: [(String, String)] { target.fields + [("user", person)] }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack {
                Image(systemName: "arrow.uturn.backward.circle.fill").foregroundColor(Theme.bad).font(.system(size: 22))
                Text("Mark as unwatched").font(.system(size: 20, weight: .bold))
            }
            Text(plan?.title ?? target.label).font(.system(size: 15, weight: .semibold))

            if let result {
                FlashLine(text: result)
                HStack { Spacer(); Button("Done") { state.reloadToken += 1; close() }.buttonStyle(AccentButtonStyle()).keyboardShortcut(.defaultAction) }
            } else {
                if state.people.count > 1 {
                    HStack {
                        Text("Whose history").font(.system(size: 12)).foregroundColor(Theme.muted)
                        Picker("", selection: $person) {
                            ForEach(state.people, id: \.self) { Text($0.shown).tag($0.name) }
                        }
                        .labelsHidden().frame(width: 220)
                    }
                }
                planView
                if let problem { Text(problem).font(.system(size: 12)).foregroundColor(Theme.bad) }
                HStack {
                    Text("Plex isn't changed. Marking it watched again later still works.")
                        .font(.system(size: 11)).foregroundColor(Theme.muted)
                    Spacer()
                    Button(nothing ? "Close" : "Cancel") { close() }
                        .buttonStyle(GhostButtonStyle()).keyboardShortcut(.cancelAction)
                    if plan != nil && !nothing {
                        Button(busy ? "Removing…" : "Yes, Remove \(plays == 1 ? "1 Play" : "\(plays) Plays")") { Task { await unmark() } }
                            .buttonStyle(DangerButtonStyle())
                            .keyboardShortcut(.defaultAction)
                            .disabled(busy)
                    }
                }
            }
        }
        .padding(24)
        .frame(width: 520)
        .background(Theme.bg)
        .onAppear { if person.isEmpty { person = state.markPerson } }
        .task(id: person) { if !person.isEmpty { await loadPlan() } }
    }

    private var plays: Int { plan?.plays ?? 0 }
    private var nothing: Bool { plan != nil && plays == 0 }

    @ViewBuilder private var planView: some View {
        if let plan {
            VStack(alignment: .leading, spacing: 8) {
                if plays == 0 {
                    Text("Nothing to remove. \(state.displayName(plan.user ?? person)) has no plays of this.").font(.system(size: 13))
                } else {
                    Text("For **\(state.displayName(plan.user ?? person))**").font(.system(size: 13))
                    row("Plays removed", "\(plays)", bold: true)
                    if let items = plan.items, items > 1 {
                        row("Of", "\(items) titles" + (plan.first.map { "  (\($0) to \(plan.last ?? ""))" } ?? ""))
                    }
                    Text("They're also removed from connected services that keep watch history, such as Trakt. Imports won't add them back.")
                        .font(.system(size: 11)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
                }
            }
            .padding(14)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 10).fill(Theme.panel))
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line))
        } else if problem == nil {
            HStack { ProgressView().controlSize(.small); Text("Working out what would be removed…").foregroundColor(Theme.muted) }
        }
    }

    private func row(_ label: String, _ value: String, bold: Bool = false) -> some View {
        HStack(alignment: .firstTextBaseline) {
            Text(label).font(.system(size: 12)).foregroundColor(Theme.muted).frame(width: 120, alignment: .leading)
            Text(value).font(.system(size: 13, weight: bold ? .bold : .regular)).fixedSize(horizontal: false, vertical: true)
        }
    }

    private func loadPlan() async {
        problem = nil
        plan = nil
        do {
            plan = try await API.shared.get("/api/unmark/plan", request.map { ($0.0, Optional($0.1)) })
        } catch is CancellationError {
        } catch {
            if (error as NSError).code == NSURLErrorCancelled { return }
            problem = error.localizedDescription
        }
    }

    private func unmark() async {
        busy = true
        problem = nil
        defer { busy = false }
        do {
            let r: OKReply = try await API.shared.post("/api/unmark", form: request)
            result = r.message ?? "Marked as unwatched."
        } catch {
            problem = error.localizedDescription
        }
    }
}

/// button.danger on the site.
struct DangerButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 13, weight: .medium))
            .padding(.horizontal, 12).padding(.vertical, 6)
            .foregroundColor(.white)
            .background(RoundedRectangle(cornerRadius: 6).fill(Theme.bad))
            .brightness(configuration.isPressed ? -0.08 : 0)
            .contentShape(Rectangle())
    }
}
