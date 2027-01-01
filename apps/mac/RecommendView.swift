import SwiftUI

// For you's Recommend form and Ignored list, from GET /recs as JSON.

struct AIModelInfo: Decodable, Hashable {
    let id: String
    let name: String?
}

struct ModelPicker: Decodable, Hashable {
    let provider: String
    let label: String?
    let choice: String?
    let setting: String?
    let recommended: String?
    let models: [AIModelInfo]?
}

struct RecSourceInfo: Decodable, Hashable {
    let id: String
    let label: String?
    let adult: Bool?
    let checked: Bool?
}

struct RecSourceGroup: Decodable, Hashable {
    let name: String?
    let sources: [RecSourceInfo]?
}

struct IgnoredRec: Decodable, Hashable {
    let kind: String
    let title: String
    let norm: String
    let year: Int?
    let at: Int?
    let watched: Bool?
}

struct RecRunInfo: Decodable {
    let createdAt: Int?
    let provider: String?
    let model: String?
    let error: String?
    let errorDetail: String?
}

struct RecsPage: Decodable {
    let users: [PageUser]?
    let user: String?
    let providers: [String]?
    let hasClaude: Bool?
    let hasGemini: Bool?
    let hasOpenAI: Bool?
    let orderLabel: String?
    let sourceGroups: [RecSourceGroup]?
    let sourcesChecked: Int?
    let sourcesTotal: Int?
    let ignored: [IgnoredRec]?
    let pickers: [ModelPicker]?
    let lastRun: Int?
    let refreshHours: Int?
    let problem: RecRunInfo?
    // The form's own settings (newer servers): the request limit, the last
    // request's count, the adult default, your streaming services and when
    // the automatic refresh runs next.
    let recMax: Int?
    let lastCount: Int?
    let aiIncludeAdult: Bool?
    let myServices: [String]?
    let nextRun: Int?
}

/// "✨ Get recommendations": the website's Recommend form, natively.
struct RecommendSheet: View {
    @ObservedObject var state = AppState.shared
    let close: () -> Void
    @State private var user: String

    init(user: String, close: @escaping () -> Void) {
        _user = State(initialValue: user)
        self.close = close
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Label("Get recommendations", systemImage: "sparkles").font(.system(size: 17, weight: .semibold))
                Spacer()
                Button("Close", action: close).buttonStyle(GhostButtonStyle()).keyboardShortcut(.cancelAction)
            }
            .padding(16)
            Rectangle().fill(Theme.line).frame(height: 1)
            PageLoaded(path: "/recs", query: [("user", user)]) { (p: RecsPage, _) in
                RecommendForm(page: p, user: $user, close: close).id(user)
            }
        }
        .frame(width: 660, height: 660)
        .background(Theme.bg)
    }
}

private struct RecommendForm: View {
    @ObservedObject var state = AppState.shared
    let page: RecsPage
    @Binding var user: String
    let close: () -> Void

    @State private var provider = ""
    @State private var kind = "any"
    @State private var count = 20
    @State private var note = ""
    @State private var adult = false
    @State private var onlyMine = false
    @State private var allowClaude = false
    @State private var models: [String: String] = [:]
    @State private var sources: Set<String> = []
    @State private var showSources = false
    @State private var askClaude = false
    @State private var busy = false
    @State private var problem: String?

    private var providers: [(String, String)] {
        let names = ["gemini": "Gemini", "openai": "OpenAI", "claude": "Claude"]
        var out: [(String, String)] = [("auto", "In order: " + (page.orderLabel ?? ""))]
        for p in page.providers ?? [] { out.append((p, (names[p] ?? p) + " first")) }
        return out
    }

    /// Only Claude is set up, so asking at all needs Claude. Otherwise a
    /// service that fails passes to the next, and Claude is skipped without the OK.
    private var needsClaude: Bool { (page.providers ?? []) == ["claude"] }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                if (page.providers ?? []).isEmpty {
                    FlashLine(text: "Set GEMINI_API_KEY (Gemini), OPENAI_API_KEY (OpenAI) and/or ANTHROPIC_API_KEY (Claude) on the server to get recommendations.", bad: true)
                } else {
                    form
                }
            }
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .onAppear(perform: setUp)
        .alert("Use Claude for this request?", isPresented: $askClaude) {
            Button("Use Claude") { Task { await send() } }
            Button("Cancel", role: .cancel) {}
        } message: {
            Text("You ticked Allow Claude. This request may be sent to Claude, which uses your Claude usage. Your titles and ratings are sent to it.")
        }
    }

    @ViewBuilder private var form: some View {
        grid {
            row("Whose taste") {
                Picker("", selection: $user) {
                    Text("Everyone").tag("")
                    ForEach(page.users ?? [], id: \.self) { Text(state.displayName($0.name)).tag($0.name) }
                }
                .labelsHidden().pickerStyle(.menu).fixedSize()
            }
            row("Ask") {
                Picker("", selection: $provider) { ForEach(providers, id: \.0) { Text($0.1).tag($0.0) } }
                    .labelsHidden().pickerStyle(.menu).fixedSize()
            }
            row("Kind") {
                Picker("", selection: $kind) {
                    Text("Movies & shows").tag("any"); Text("Movies").tag("movie"); Text("Shows").tag("show")
                }
                .labelsHidden().pickerStyle(.segmented).fixedSize()
            }
            row("How many") {
                HStack(spacing: 6) {
                    Text("Add")
                    TextField("", value: $count, format: .number).textFieldStyle(.roundedBorder).frame(width: 64)
                    Stepper("", value: $count, in: 5...maxCount, step: 5).labelsHidden()
                    Text("titles (up to \(maxCount))").foregroundColor(Theme.muted)
                }
                .help("How many new titles to add to your list" + ((page.lastCount ?? 0) > 0 ? ". Last time: \(page.lastCount ?? 0)." : ""))
            }
            row("Note") {
                TextField("Optional: “something light”, “80s sci-fi”…", text: $note).textFieldStyle(.roundedBorder)
            }
        }
        Toggle("Include adult titles", isOn: $adult).toggleStyle(.checkbox)
        if let mine = page.myServices, !mine.isEmpty {
            VStack(alignment: .leading, spacing: 2) {
                Toggle("Only what I can watch", isOn: $onlyMine).toggleStyle(.checkbox)
                Text("In Plex or on " + mine.joined(separator: ", ") + ".")
                    .font(.system(size: 12)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
            }
        }

        if page.hasClaude == true {
            VStack(alignment: .leading, spacing: 4) {
                Toggle(isOn: $allowClaude) { Text("Allow Claude").font(.system(size: 13, weight: .semibold)) }
                    .toggleStyle(.checkbox)
                Text("This uses Claude. Claude is never used unless you tick this for this request, and the automatic refresh never uses it. Gemini is asked first when it's set up.")
                    .font(.system(size: 12)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
                if needsClaude && !allowClaude {
                    Text("“\(providers.first { $0.0 == provider }?.1 ?? provider)” needs Claude: tick Allow Claude, or pick a Gemini choice.")
                        .font(.system(size: 12, weight: .medium)).foregroundColor(Theme.warn)
                }
            }
            .padding(10)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.warn.opacity(0.08)))
            .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.warn.opacity(0.3)))
        }

        if let pickers = page.pickers, !pickers.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                ForEach(pickers, id: \.self) { p in
                    Picker((p.label ?? p.provider.capitalized) + " model", selection: Binding(get: { models[p.provider] ?? "" }, set: { models[p.provider] = $0 })) {
                        Text(p.setting?.isEmpty == false ? "From Settings (\(p.setting ?? ""))" : "Recommended — \(p.recommended ?? "")").tag("")
                        ForEach(p.models ?? [], id: \.self) { m in
                            Text((m.name ?? m.id) + (m.name != nil && m.name != m.id ? " (\(m.id))" : "")).tag(m.id)
                        }
                    }
                    .pickerStyle(.menu).fixedSize()
                }
            }
            .font(.system(size: 12))
        }

        if let groups = page.sourceGroups, !groups.isEmpty {
            DisclosureGroup(isExpanded: $showSources) {
                VStack(alignment: .leading, spacing: 10) {
                    ForEach(groups, id: \.self) { g in
                        VStack(alignment: .leading, spacing: 4) {
                            if let n = g.name, !n.isEmpty { Text(n).font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.muted) }
                            ForEach(g.sources ?? [], id: \.self) { s in
                                Toggle(isOn: Binding(get: { sources.contains(s.id) }, set: { if $0 { sources.insert(s.id) } else { sources.remove(s.id) } })) {
                                    HStack(spacing: 6) {
                                        Text(s.label ?? s.id).font(.system(size: 12))
                                        if s.adult == true { Tag(text: "adult", color: Theme.bad) }
                                    }
                                }
                                .toggleStyle(.checkbox)
                            }
                        }
                    }
                    Text("Your choice is saved when you press Recommend. Adult sources start unchecked. Nothing adult is recommended unless you tick one, or tick “include adult”.")
                        .font(.system(size: 11)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
                }
                .padding(.top, 6)
            } label: {
                Text("Sources used\(user.isEmpty ? "" : " for " + state.displayName(user)): \(sources.count) of \(page.sourcesTotal ?? sources.count)")
                    .font(.system(size: 13))
            }
        }

        if let problem { FlashLine(text: problem, bad: true) }
        if let p = page.problem, let e = p.error, !e.isEmpty {
            Text("No new titles last time (\(Fmt.dateIn(p.createdAt))): none of the AI services answered. It tries again at the next refresh.")
                .font(.system(size: 12)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
                .help(e)
        }

        HStack {
            Text(lastLine).font(.system(size: 11)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
            Spacer()
            Button(busy ? "Sending…" : "Recommend") { submit() }
                .buttonStyle(AccentButtonStyle())
                .keyboardShortcut(.defaultAction)
                .disabled(busy || (needsClaude && !allowClaude) || sources.isEmpty && !(page.sourceGroups ?? []).isEmpty)
        }
        Text("A long list is built over several requests, about one for every 20 titles, and keeps filling in the background. New titles appear on For you as they arrive. Your titles and ratings are sent to the service that's asked.")
            .font(.system(size: 11)).foregroundColor(Theme.muted).fixedSize(horizontal: false, vertical: true)
    }

    private var lastLine: String {
        var s = page.lastRun.map { $0 > 0 ? "Last added to \(Fmt.dateIn($0))." : "" } ?? ""
        if s.isEmpty { s = "No recommendations yet." }
        if let h = page.refreshHours, h > 0 {
            s += " Refreshes on its own every " + (h == 1 ? "hour" : "\(h) hours")
            s += (page.nextRun ?? 0) > 0 ? ", adding up to 25 titles; next after \(Fmt.dateIn(page.nextRun))." : "."
        } else { s += " Automatic refresh is off." }
        return s
    }

    /// The server's request limit (500 on servers too old to say).
    private var maxCount: Int { max(5, page.recMax ?? 500) }

    private func grid<C: View>(@ViewBuilder _ c: () -> C) -> some View { VStack(alignment: .leading, spacing: 10, content: c) }

    private func row<C: View>(_ label: String, @ViewBuilder _ c: () -> C) -> some View {
        HStack(spacing: 10) {
            Text(label).font(.system(size: 13)).foregroundColor(Theme.muted).frame(width: 90, alignment: .trailing)
            c()
            Spacer(minLength: 0)
        }
    }

    private func setUp() {
        if provider.isEmpty {
            provider = providers.first?.0 ?? "auto"
            // Start from the website's defaults: last request's size, the adult setting.
            if let n = page.lastCount, n > 0 { count = min(maxCount, max(5, n)) }
            adult = page.aiIncludeAdult == true
        }
        for p in page.pickers ?? [] where models[p.provider] == nil { models[p.provider] = p.choice ?? "" }
        if sources.isEmpty {
            sources = Set((page.sourceGroups ?? []).flatMap { $0.sources ?? [] }.filter { $0.checked == true }.map(\.id))
        }
    }

    private func submit() {
        problem = nil
        if allowClaude { askClaude = true } else { Task { await send() } }
    }

    private func send() async {
        busy = true
        defer { busy = false }
        var form: [(String, String)] = [("user", user), ("provider", provider), ("kind", kind),
                                        ("count", String(min(maxCount, max(5, count)))), ("note", note)]
        if adult { form.append(("adult", "1")) }
        if onlyMine && !(page.myServices ?? []).isEmpty { form.append(("mine", "1")) }
        if allowClaude { form.append(("allow_claude", "1")) }
        for p in page.pickers ?? [] { form.append((p.provider + "_model", models[p.provider] ?? "")) }
        if !(page.sourceGroups ?? []).isEmpty {
            form.append(("src_shown", "1"))
            form += sources.sorted().map { ("src", $0) }
        }
        do {
            let msg = try await API.shared.act("/recs", form: form)
            // The form's refusals arrive as messages too.
            if msg.hasPrefix("Nothing was sent") || msg.hasPrefix("Choose ") {
                problem = msg
                return
            }
            state.say(msg == "Done." ? "Asked for recommendations. New titles appear on For you as they arrive." : msg)
            close()
            state.reloadToken += 1
        } catch APIError.signIn {
        } catch {
            problem = error.localizedDescription
        }
    }
}

/// Titles set aside (ignored), with Restore.
struct IgnoredSheet: View {
    @ObservedObject var state = AppState.shared
    let user: String
    let close: () -> Void
    @State private var restored: Set<String> = []

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Label("Ignored titles", systemImage: "eye.slash").font(.system(size: 17, weight: .semibold))
                Spacer()
                Button("Close", action: close).buttonStyle(GhostButtonStyle()).keyboardShortcut(.cancelAction)
            }
            .padding(16)
            Rectangle().fill(Theme.line).frame(height: 1)
            PageLoaded(path: "/recs", query: [("user", user)]) { (p: RecsPage, _) in
                let list = (p.ignored ?? []).filter { !restored.contains($0.kind + "|" + $0.norm) }
                ScrollView {
                    VStack(alignment: .leading, spacing: 8) {
                        Text("\(list.count) \(list.count == 1 ? "title" : "titles") set aside, which won't be recommended\(user.isEmpty ? "" : " to " + state.displayName(user)).")
                            .font(.system(size: 12)).foregroundColor(Theme.muted)
                        if list.isEmpty { EmptyNote(icon: "eye", text: "Nothing is ignored.") }
                        ForEach(list, id: \.self) { r in
                            HStack(spacing: 8) {
                                Tag(text: r.kind, color: Theme.kindColor(r.kind == "movie" ? "movie" : "episode"))
                                Button { state.openFind(r.kind, r.title, year: r.year) } label: {
                                    Text(r.title + (r.year.map { $0 > 0 ? " (\($0))" : "" } ?? "")).font(.system(size: 13, weight: .medium))
                                }
                                .buttonStyle(TextLinkButtonStyle(color: Theme.ink))
                                .help("Open \(r.title)")
                                Text((r.watched == true ? "already watched " : "ignored ") + Fmt.dateIn(r.at)).font(.system(size: 11)).foregroundColor(Theme.muted)
                                Spacer()
                                Button("Restore") { restore(r) }.buttonStyle(GhostButtonStyle())
                                    .help("Let it be recommended again")
                            }
                            Rectangle().fill(Theme.line).frame(height: 1)
                        }
                    }
                    .padding(16)
                }
            }
        }
        .frame(width: 560, height: 520)
        .background(Theme.bg)
    }

    private func restore(_ r: IgnoredRec) {
        Task {
            if await state.perform("/recs/unignore", [("user", user), ("kind", r.kind), ("norm", r.norm)]) {
                _ = withAnimation { restored.insert(r.kind + "|" + r.norm) }
            }
        }
    }
}
