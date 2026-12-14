import SwiftUI

// A show's or movie's own auto-delete choice, on its page: the same choice
// as on the Auto-delete page, saved the moment a switch is flipped.

/// POST /api/autodelete's answer.
struct AutoDeleteReply: Decodable {
    let ok: Bool?
    let message: String?
}

/// The Auto-delete part of a title's details: one set of switches for each
/// Sonarr or Radarr that has the title.
struct AutoDeleteSection: View {
    @ObservedObject var state = AppState.shared
    let info: TitleInfo?
    var body: some View {
        if let ad = info?.autodelete, !ad.rules.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                Text("Auto-delete").font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.muted).padding(.top, 4)
                if !ad.on {
                    Text("Auto-delete is switched off, so nothing is deleted yet. Your choice here is saved for when it's on.")
                        .font(.system(size: 12)).foregroundColor(Theme.warn).fixedSize(horizontal: false, vertical: true)
                }
                ForEach(ad.rules, id: \.self) { rule in
                    AutoDeleteRule(rule: rule, people: ad.people, named: ad.rules.count > 1)
                }
            }
        }
    }
}

private struct AutoDeleteRule: View {
    @ObservedObject var state = AppState.shared
    let rule: TitleDeleteRule
    let people: [String]
    let named: Bool

    @State private var enabled: Bool
    @State private var whole: Bool
    @State private var users: Set<String>
    @State private var wait: String
    @State private var saved: Saved
    @State private var busy = false
    @State private var askWhole = false

    /// What the server last accepted, to go back to when a save fails.
    private struct Saved: Equatable {
        var enabled: Bool, whole: Bool, users: Set<String>, wait: String
    }

    init(rule: TitleDeleteRule, people: [String], named: Bool) {
        self.rule = rule
        self.people = people
        self.named = named
        // Names are matched to the list without regard to case.
        let chosen = Set(people.filter { p in rule.users.contains { $0.lowercased() == p.lowercased() } })
        let s = Saved(enabled: rule.enabled, whole: rule.wholeSeries ?? false, users: chosen, wait: String(rule.waitMinutes))
        _enabled = State(initialValue: s.enabled)
        _whole = State(initialValue: s.whole)
        _users = State(initialValue: s.users)
        _wait = State(initialValue: s.wait)
        _saved = State(initialValue: s)
    }

    private var isShow: Bool { rule.kind == "series" }
    private var anyOn: Bool { enabled || whole }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if named { Text(rule.instance).font(.system(size: 13, weight: .medium)) }
            Toggle(isOn: Binding(get: { enabled }, set: { on in enabled = on; changed() })) {
                Text(isShow ? "Delete each episode after it's watched" : "Delete after it's watched").font(.system(size: 13))
            }.toggleStyle(.switch).controlSize(.small)
            if isShow {
                Toggle(isOn: Binding(get: { whole }, set: { on in
                    if on { askWhole = true } else { whole = false; changed() }
                })) {
                    VStack(alignment: .leading, spacing: 1) {
                        Text("Delete the whole show when finished").font(.system(size: 13))
                        Text("Once every episode is watched and the show has ended, it's removed from Sonarr with all its files.")
                            .font(.system(size: 11)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
                    }
                }.toggleStyle(.switch).controlSize(.small)
            }
            HStack(spacing: 10) {
                Text("Watched by").font(.system(size: 12)).foregroundColor(Theme.muted)
                if people.isEmpty {
                    Text("Nobody to choose yet.").font(.system(size: 12)).foregroundColor(Theme.warn)
                }
                ForEach(people, id: \.self) { p in
                    Toggle(state.displayName(p), isOn: Binding(get: { users.contains(p) }, set: { on in
                        if on { users.insert(p) } else { users.remove(p) }
                        changed()
                    })).toggleStyle(.checkbox).font(.system(size: 12))
                }
                Text("then wait").font(.system(size: 12)).foregroundColor(Theme.muted)
                TextField("", text: $wait, onCommit: changed).frame(width: 52).textFieldStyle(.roundedBorder).font(.system(size: 12))
                    .accessibilityLabel("Minutes to wait")
                Text("minutes").font(.system(size: 12)).foregroundColor(Theme.muted)
                if wait != saved.wait && !busy {
                    Button("Save") { changed() }.buttonStyle(GhostButtonStyle())
                }
                if busy { ProgressView().controlSize(.small) }
            }
        }
        .disabled(busy)
        .alert("Delete the whole show when finished?", isPresented: $askWhole) {
            Button("Turn on") { whole = true; changed() }
            Button("Cancel", role: .cancel) { }
        } message: {
            Text("Once every episode has been watched and the show has ended, the show is removed from Sonarr with all of its files. It waits first, and you can keep it on the Auto-delete page.")
        }
    }

    /// Saves what the switches now say. A switch turned on with nobody
    /// chosen starts with the main person, like the Auto-delete page does.
    private func changed() {
        if anyOn && users.isEmpty, let main = people.first(where: { $0 == state.mainPerson }) ?? people.first {
            users.insert(main)
        }
        let now = Saved(enabled: enabled, whole: whole, users: users, wait: wait.trimmingCharacters(in: .whitespaces))
        guard now != saved else { return }
        Task { await save(now) }
    }

    private func save(_ now: Saved) async {
        busy = true
        defer { busy = false }
        var form = [("instance", rule.instance), ("arr_id", String(rule.arrId)), ("grace", now.wait)]
        if now.enabled { form.append(("enabled", "1")) }
        if now.whole { form.append(("whole", "1")) }
        for u in people where now.users.contains(u) { form.append(("users", u)) }
        do {
            let r: AutoDeleteReply = try await API.shared.post("/api/autodelete", form: form)
            saved = now
            state.say(r.message ?? "Saved.")
        } catch APIError.unsupported {
            back()
            state.say("Your BackTrackarr server is too old to set auto-delete from here. Update the server, or use the Auto-delete page.", bad: true)
        } catch is CancellationError {
            back()
        } catch APIError.signIn {
            back()
        } catch {
            back()
            state.say(error.localizedDescription, bad: true)
        }
    }

    private func back() {
        enabled = saved.enabled; whole = saved.whole; users = saved.users; wait = saved.wait
    }
}
