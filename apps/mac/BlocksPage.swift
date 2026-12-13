import AppKit
import SwiftUI
import UniformTypeIdentifiers

// Every website page without a native screen of its own (Settings, Setup,
// Health and the other Admin pages, shelf items, comics, library lists…) is
// drawn here natively. The server sends the page as blocks
// (internal/web/blocks.go): headings, text, tables, forms, fields, buttons.
// Forms post to the same routes as the website and answer with a message.

/// One piece of a page, as the server sends it.
final class Block: Decodable, Identifiable {
    var id = ""  // its place on the page ("0.3.1"), given after decoding
    let t: String
    let level: Int?
    let text: String?
    let runs: [Run]?
    let cls: String?
    let href: String?
    let src: String?
    let open: Bool?
    let children: [Block]?
    let head: [String]?
    let rows: [[Block]]?
    let items: [[Block]]?
    let formID: String?
    let action: String?
    let method: String?
    let multipart: Bool?
    let confirm: String?
    let form: String?
    let type: String?
    let name: String?
    let value: String?
    let label: String?
    let placeholder: String?
    let checked: Bool?
    let required: Bool?
    let disabled: Bool?
    let multiple: Bool?
    let max: String?
    let options: [Option]?
    let style: String?
    let act: String?

    struct Run: Decodable {
        let text: String
        let b: Bool?
        let i: Bool?
        let code: Bool?
        let href: String?
        let cls: String?
    }

    struct Option: Decodable, Hashable {
        let value: String
        let label: String
        let group: String?
        let selected: Bool?
    }

    enum CodingKeys: String, CodingKey {
        case t, level, text, runs, cls, href, src, open, children, head, rows, items
        case formID = "id"
        case action, method, multipart, confirm, form, type, name, value, label, placeholder
        case checked, required, disabled, multiple, max, options, style, act
    }

    var kids: [Block] { children ?? [] }
    var classes: String { cls ?? "" }
}

private struct BlocksReply: Decodable {
    let page: String?
    let Title: String?
    let Blocks: [Block]?
    let Hidden: [String]?
    let message: String?
}

/// The values of every field on a page, and which form each belongs to.
@MainActor
final class BlocksModel: ObservableObject {
    @Published var text: [String: String] = [:]
    @Published var on: [String: Bool] = [:]
    @Published var files: [String: [URL]] = [:]
    @Published var radio: [String: String] = [:] // group → the chosen field's id
    @Published var busy = false

    var fields: [String: [Block]] = [:]   // form block id → its fields
    var formOf: [String: Block] = [:]     // button id → its form
    var formsByID: [String: Block] = [:]  // the form's own id attribute → form

    func take(_ blocks: [Block]) {
        text = [:]; on = [:]; files = [:]; radio = [:]
        fields = [:]; formOf = [:]; formsByID = [:]
        var loose: [Block] = []
        func walk(_ list: [Block], _ prefix: String, _ form: Block?) {
            for (i, b) in list.enumerated() {
                b.id = prefix + String(i)
                var f = form
                if b.t == "form" {
                    f = b
                    fields[b.id] = []
                    if let id = b.formID, !id.isEmpty { formsByID[id] = b }
                }
                if b.t == "field" {
                    if let owner = b.form, !owner.isEmpty { loose.append(b) } else if let f { fields[f.id, default: []].append(b) }
                    switch b.type {
                    case "checkbox": on[b.id] = b.checked ?? false
                    case "radio": if b.checked == true { radio[groupKey(b, f)] = b.id }
                    case "select" where b.multiple == true:
                        text[b.id] = (b.options ?? []).filter { $0.selected == true }.map(\.value).joined(separator: "\u{1F}")
                    default: text[b.id] = b.value ?? ""
                    }
                }
                if b.t == "button" { if let owner = b.form, !owner.isEmpty {} else if let f { formOf[b.id] = f } }
                walk(b.kids, b.id + ".", f)
                for (r, row) in (b.rows ?? []).enumerated() { walk(row, b.id + ".r\(r).", f) }
                for (r, item) in (b.items ?? []).enumerated() { walk(item, b.id + ".i\(r).", f) }
            }
        }
        walk(blocks, "", nil)
        for b in loose { if let f = formsByID[b.form ?? ""] { fields[f.id, default: []].append(b) } }
    }

    func groupKey(_ b: Block, _ form: Block?) -> String { (b.form ?? form?.id ?? "") + "|" + (b.name ?? "") }

    func form(for button: Block) -> Block? {
        if let owner = button.form, !owner.isEmpty { return formsByID[owner] }
        return formOf[button.id]
    }

    /// The name=value pairs a form sends, as a browser would.
    func values(of form: Block) -> (pairs: [(String, String)], files: [(String, URL)], missing: String?) {
        var pairs: [(String, String)] = [], up: [(String, URL)] = [], missing: String?
        for f in fields[form.id] ?? [] {
            guard let name = f.name, !name.isEmpty else { continue }
            switch f.type {
            case "checkbox":
                if on[f.id] == true { pairs.append((name, f.value ?? "on")) }
            case "radio":
                if radio[(f.form ?? form.id) + "|" + name] == f.id { pairs.append((name, f.value ?? "")) }
            case "file":
                let picked = files[f.id] ?? []
                if picked.isEmpty, f.required == true, missing == nil { missing = f.label ?? "a file" }
                up += picked.map { (name, $0) }
            case "select" where f.multiple == true:
                let chosen = Set((text[f.id] ?? "").split(separator: "\u{1F}").map(String.init))
                for o in f.options ?? [] where chosen.contains(o.value) { pairs.append((name, o.value)) }
            case "progress":
                continue
            default:
                let v = text[f.id] ?? ""
                if v.trimmingCharacters(in: .whitespaces).isEmpty, f.required == true, missing == nil {
                    missing = (f.label?.isEmpty == false ? f.label : f.placeholder) ?? name
                }
                pairs.append((name, v))
            }
        }
        return (pairs, up, missing)
    }
}

/// A website page, drawn natively from its blocks.
struct BlocksPage: View {
    @ObservedObject var state = AppState.shared
    let path: String

    @StateObject private var model = BlocksModel()
    @State private var address = ""
    @State private var title = ""
    @State private var blocks: [Block]?
    @State private var problem: String?
    @State private var message: String?
    @State private var again = 0
    @State private var ask: Confirm?
    /// Set after a form is sent: some saves restart the server, so the page waits for it to come back.
    @State private var afterSend = false

    private var here: String { address.isEmpty ? path : address }

    var body: some View {
        Group {
            if let blocks {
                ScrollView {
                    VStack(alignment: .leading, spacing: 12) {
                        HStack {
                            Spacer()
                            Button { again += 1 } label: { Label("Refresh", systemImage: "arrow.clockwise") }
                                .buttonStyle(GhostButtonStyle()).controlSize(.small).help("Load the page again (⌘R)")
                        }
                        if let message { FlashLine(text: message) }
                        BlockList(blocks: blocks, run: run)
                    }
                    .padding(.horizontal, 24).padding(.vertical, 16)
                    .frame(maxWidth: 1100, alignment: .leading)
                    .frame(maxWidth: .infinity)
                }
                .environmentObject(model)
            } else if let problem {
                ProblemView(message: problem) { again += 1 }
            } else {
                LoadingView()
            }
        }
        .confirm($ask)
        .task(id: here + "|\(state.loadKey)#\(again)") { await load() }
        .onChange(of: path) { _ in address = ""; blocks = nil; message = nil }
    }

    /// The page's blocks; after a form was sent, waits up to a minute for a restarting server.
    private func fetch() async throws -> API.PageAnswer {
        var tries = afterSend ? 40 : 1
        afterSend = false
        while true {
            do { return try await API.shared.blocks(here) } catch APIError.network(let m) {
                tries -= 1
                if tries <= 0 { throw APIError.network(m) }
            } catch APIError.server(let m) where m.contains("restarting") {
                tries -= 1
                if tries <= 0 { throw APIError.server(m) }
            }
            try await Task.sleep(nanoseconds: 1_500_000_000)
        }
    }

    private func load() async {
        problem = nil
        do {
            switch try await fetch() {
            case .page(let data):
                guard let r = try? JSONDecoder().decode(BlocksReply.self, from: data) else { throw APIError.badReply }
                if r.page == nil {
                    // A page that is really a button: it answers with a message.
                    message = r.message?.isEmpty == false ? r.message : "Done"
                    blocks = blocks ?? []
                    return
                }
                let list = r.Blocks ?? []
                model.take(list)
                title = r.Title ?? ""
                blocks = list
                if let h = r.Hidden { state.applyHidden(h) }
            case .file(let data, let name):
                blocks = blocks ?? []
                save(data, name)
            case .outside(let url):
                blocks = blocks ?? []
                Web.openOutside(url)
            case .html:
                problem = "This page needs a newer BackTrackarr server to show in the app. Update your server, then try again."
            }
        } catch is CancellationError {
        } catch APIError.signIn {
        } catch {
            if (error as NSError).code == NSURLErrorCancelled { return }
            problem = error.localizedDescription
        }
    }

    private func save(_ data: Data, _ name: String) {
        let panel = NSSavePanel()
        panel.nameFieldStringValue = name
        if panel.runModal() == .OK, let url = panel.url {
            do {
                try data.write(to: url)
                state.say("Saved \(url.lastPathComponent).")
            } catch {
                state.say("Couldn't save \(name): \(error.localizedDescription)", bad: true)
            }
        }
    }

    /// What a tap on the page does: follow a link, or press a button.
    private func run(_ act: BlockAct) {
        switch act {
        case .link(let href): follow(href)
        case .press(let button): press(button)
        }
    }

    private func resolve(_ href: String) -> String {
        if href.hasPrefix("?") { return (here.split(separator: "?").first.map(String.init) ?? here) + href }
        if href.hasPrefix("#") || href.isEmpty { return here }
        return href
    }

    private func pathOf(_ s: String) -> String { URLComponents(string: s)?.path ?? s }

    private func follow(_ href: String) {
        let to = resolve(href)
        if to.hasPrefix("mailto:") { return }
        if to.hasPrefix("/"), pathOf(to) == pathOf(here), to != here || to.contains("?") {
            address = to // this page's own filters and paging
            return
        }
        if let u = URL(string: to), u.scheme != nil {
            if let base = URL(string: state.server), u.host == base.host, u.port == base.port {
                state.openSite(u.path + (u.query.map { "?" + $0 } ?? ""))
            } else {
                Web.openOutside(u)
            }
            return
        }
        state.openSite(to)
    }

    private func press(_ button: Block) {
        if button.act == "plex" {
            Task { await plexSignIn() }
            return
        }
        if button.act == "copy" {
            NSPasteboard.general.clearContents()
            NSPasteboard.general.setString(button.value ?? "", forType: .string)
            message = "Copied."
            return
        }
        guard let form = model.form(for: button) else {
            state.say("This button only works on the website.", bad: true)
            return
        }
        let v = model.values(of: form)
        if let missing = v.missing {
            state.say("Fill in \(missing) first.", bad: true)
            return
        }
        var pairs = v.pairs
        if let n = button.name, !n.isEmpty { pairs.append((n, button.value ?? "")) }
        let action = resolve((button.action?.isEmpty == false ? button.action : form.action) ?? here)
        let question = (button.confirm?.isEmpty == false ? button.confirm : form.confirm) ?? ""
        let go = {
            if form.method != "post" {
                // A filter or search form: open its page with the choices.
                let q = API.formEncode(pairs.filter { !$0.1.isEmpty })
                let target = (action.split(separator: "?").first.map(String.init) ?? action) + (q.isEmpty ? "" : "?" + q)
                if pathOf(target) == pathOf(here) { address = target } else { state.openSite(target) }
                return
            }
            Task { await post(action, pairs, v.files, multipart: form.multipart == true) }
        }
        if question.isEmpty { go() } else {
            ask = Confirm(title: question, message: "", button: button.text ?? "OK",
                          destructive: (button.style ?? "").contains("bad")) { go() }
        }
    }

    /// Sends a form and reads its JSON answer.
    private func postJSON(_ path: String, _ form: [(String, String)] = []) async throws -> [String: Any] {
        if case .json(let data) = try await API.shared.submit(path, form: form, files: [], multipart: false),
           let j = try? JSONSerialization.jsonObject(with: data) as? [String: Any] { return j }
        throw APIError.badReply
    }

    /// Plex's own sign-in page opens in the browser; this page waits for the approval.
    private func plexSignIn() async {
        model.busy = true
        defer { model.busy = false }
        do {
            let s = try await postJSON("/setup/plex/start")
            guard let raw = s["auth_url"] as? String, let url = URL(string: raw) else { throw APIError.badReply }
            let id = "\(s["id"] ?? "")"
            Web.openOutside(url)
            message = "Approve BackTrackarr on Plex's page in your browser. This page waits for it."
            for _ in 0..<300 {
                try await Task.sleep(nanoseconds: 2_000_000_000)
                let st = try await postJSON("/setup/plex/status", [("id", id)])
                switch st["state"] as? String {
                case "done":
                    message = "Connected to \(st["server"] ?? "Plex"). Loading your users and libraries…"
                    afterSend = true
                    again += 1
                    return
                case "choose":
                    let servers = st["servers"] as? [[String: Any]] ?? []
                    let alert = NSAlert()
                    alert.messageText = "Which server should BackTrackarr use?"
                    for v in servers { alert.addButton(withTitle: "\(v["name"] ?? "Server")") }
                    alert.addButton(withTitle: "Cancel")
                    let pick = alert.runModal().rawValue - NSApplication.ModalResponse.alertFirstButtonReturn.rawValue
                    guard pick >= 0, pick < servers.count else { message = nil; return }
                    let r = try await postJSON("/setup/plex/choose", [("id", id), ("index", "\(servers[pick]["index"] ?? pick)")])
                    message = "Connected to \(r["server"] ?? servers[pick]["name"] ?? "Plex"). Loading your users and libraries…"
                    afterSend = true
                    again += 1
                    return
                default:
                    continue
                }
            }
            throw APIError.server("Sign-in timed out. Try again.")
        } catch APIError.signIn {
        } catch {
            message = nil
            state.say(error.localizedDescription, bad: true)
        }
    }

    private func post(_ action: String, _ pairs: [(String, String)], _ files: [(String, URL)], multipart: Bool) async {
        model.busy = true
        defer { model.busy = false }
        do {
            let answer = try await API.shared.submit(action, form: pairs, files: files, multipart: multipart || !files.isEmpty)
            switch answer {
            case .outside(let url):
                Web.openOutside(url)
            case .file(let data, let name):
                save(data, name)
            case .moved(let to, let flash):
                message = flash.isEmpty ? "Saved." : flash
                state.say(message ?? "")
                if !to.isEmpty, pathOf(to) != pathOf(here), !pathOf(to).hasPrefix("/login") { state.openSite(to) } else { afterSend = true; again += 1 }
            case .json(let data):
                let j = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] ?? [:]
                if j["page"] != nil, let r = try? JSONDecoder().decode(BlocksReply.self, from: data), let list = r.Blocks {
                    model.take(list) // a form that answers with a page (a preview)
                    title = r.Title ?? title
                    blocks = list
                    message = nil
                    return
                }
                let msg = (j["message"] as? String) ?? ""
                message = msg.isEmpty ? "Saved." : msg
                state.say(message ?? "")
                afterSend = true
                again += 1
            }
        } catch APIError.signIn {
        } catch {
            message = nil
            state.say(error.localizedDescription, bad: true)
        }
    }
}

enum BlockAct {
    case link(String)
    case press(Block)
}

/// A list of blocks, top to bottom; buttons and button-links side by side.
struct BlockList: View {
    let blocks: [Block]
    let run: (BlockAct) -> Void

    private var groups: [[Block]] {
        var out: [[Block]] = []
        for b in blocks {
            if b.t == "field", b.type == "hidden" { continue }
            let inline = b.t == "button" || b.t == "link"
            if inline, let last = out.last, let first = last.first, first.t == "button" || first.t == "link" {
                out[out.count - 1].append(b)
            } else {
                out.append([b])
            }
        }
        return out
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            ForEach(groups, id: \.first!.id) { g in
                if g.count > 1 || g[0].t == "button" || g[0].t == "link" {
                    WrapRow(items: g, run: run)
                } else {
                    BlockView(block: g[0], run: run)
                }
            }
        }
    }
}

/// Buttons in a row, wrapping onto more rows when there are many.
struct WrapRow: View {
    let items: [Block]
    let run: (BlockAct) -> Void
    var body: some View {
        let rows = stride(from: 0, to: items.count, by: 5).map { Array(items[$0..<Swift.min($0 + 5, items.count)]) }
        VStack(alignment: .leading, spacing: 8) {
            ForEach(rows.indices, id: \.self) { i in
                HStack(spacing: 8) {
                    ForEach(rows[i]) { b in BlockView(block: b, run: run) }
                }
            }
        }
    }
}

struct BlockView: View {
    let block: Block
    let run: (BlockAct) -> Void
    @EnvironmentObject var model: BlocksModel

    var body: some View {
        content
    }

    @ViewBuilder private var content: some View {
        switch block.t {
        case "h":
            let size: CGFloat = (block.level ?? 2) <= 1 ? 24 : (block.level ?? 2) == 2 ? 17 : 14
            Text(block.text ?? "").font(.system(size: size, weight: .semibold)).foregroundColor(Theme.ink)
                .padding(.top, (block.level ?? 2) == 2 ? 8 : 2)
        case "p":
            RunsText(block: block, run: run)
        case "panel":
            if block.classes.contains("flash") {
                VStack(alignment: .leading, spacing: 8) { BlockList(blocks: block.kids, run: run) }
                    .padding(14).frame(maxWidth: .infinity, alignment: .leading)
                    .background(RoundedRectangle(cornerRadius: 10).fill(Theme.accent.opacity(0.08)))
                    .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.accent.opacity(0.35)))
            } else {
                Card { BlockList(blocks: block.kids, run: run) }
            }
        case "details":
            Details(block: block, run: run)
        case "table":
            TableBlock(block: block, run: run)
        case "list":
            VStack(alignment: .leading, spacing: 6) {
                ForEach(Array((block.items ?? []).enumerated()), id: \.offset) { i, item in
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text(block.style == "ol" ? "\(i + 1)." : "•").foregroundColor(Theme.muted)
                        BlockList(blocks: item, run: run)
                    }
                }
            }
        case "form":
            BlockList(blocks: block.kids, run: run)
        case "field":
            FieldView(block: block)
        case "button":
            let style = block.style ?? ""
            Group {
                if style.contains("bad") {
                    Button(block.text ?? "Go") { run(.press(block)) }.buttonStyle(DangerButtonStyle())
                } else if style.contains("ghost") || style.contains("link") {
                    Button(block.text ?? "Go") { run(.press(block)) }.buttonStyle(GhostButtonStyle())
                } else {
                    Button(block.text ?? "Go") { run(.press(block)) }.buttonStyle(AccentButtonStyle())
                }
            }
            .disabled(block.disabled == true || model.busy)
            .help(block.label ?? "")
        case "link":
            if (block.style ?? "").isEmpty {
                Button(block.text ?? "") { run(.link(block.href ?? "")) }.buttonStyle(AccentButtonStyle())
            } else {
                Button(block.text ?? "") { run(.link(block.href ?? "")) }.buttonStyle(GhostButtonStyle())
            }
        case "img":
            if let src = block.src, src.hasPrefix("/") { ServerImage(path: src) }
        case "pre":
            Text(block.text ?? "").font(.system(size: 12, design: .monospaced)).textSelection(.enabled)
                .padding(10).frame(maxWidth: .infinity, alignment: .leading)
                .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raised))
        case "hr":
            Divider()
        case "cell":
            BlockList(blocks: block.kids, run: run)
        default:
            EmptyView()
        }
    }
}

/// A poster or picture from the server.
struct ServerImage: View {
    let path: String
    @State private var image: NSImage?
    var body: some View {
        Group {
            if let image { Image(nsImage: image).resizable().aspectRatio(contentMode: .fit).frame(maxWidth: 200, maxHeight: 300, alignment: .leading) }
        }
        .task(id: path) { image = await ImageStore.shared.image(path) }
    }
}

/// A paragraph: its runs of text, with links that can be followed.
struct RunsText: View {
    let block: Block
    let run: (BlockAct) -> Void

    static func color(_ cls: String) -> Color {
        let c = cls.split(separator: " ")
        if c.contains("bad") || c.contains("error") { return Theme.bad }
        if c.contains("warn") { return Theme.warn }
        if c.contains("ok") || c.contains("good") { return Theme.ok }
        if c.contains("muted") { return Theme.muted }
        return Theme.ink
    }

    var body: some View {
        let cls = block.classes
        let small = cls.contains("small") || cls.contains("muted")
        var s = AttributedString()
        for (i, r) in (block.runs ?? []).enumerated() {
            var a = AttributedString(r.text)
            var font = Font.system(size: small ? 12.5 : 14)
            if r.code == true { font = .system(size: small ? 12 : 13, design: .monospaced) }
            if r.b == true { font = font.weight(.semibold) }
            if r.i == true { font = font.italic() }
            a.font = font
            if let k = r.cls, !k.isEmpty, k != cls { a.foregroundColor = Self.color(k) }
            if let h = r.href, !h.isEmpty {
                a.link = URL(string: "bt-run://\(i)")
                a.foregroundColor = Theme.accent
            }
            s += a
        }
        let alert = cls.contains("alert")
        let flash = cls.contains("flash") || alert
        return Text(s)
            .foregroundColor(Self.color(cls))
            .fixedSize(horizontal: false, vertical: true)
            .textSelection(.enabled)
            .environment(\.openURL, OpenURLAction { url in
                if url.scheme == "bt-run", let i = Int(url.host ?? ""), let h = block.runs?[i].href { run(.link(h)) }
                return .handled
            })
            .padding(flash ? 12 : 0)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(flash ? RoundedRectangle(cornerRadius: 10).fill((alert ? Theme.bad : Theme.accent).opacity(0.08)) : nil)
            .overlay(flash ? RoundedRectangle(cornerRadius: 10).stroke((alert ? Theme.bad : Theme.accent).opacity(0.35)) : nil)
    }
}

struct Details: View {
    let block: Block
    let run: (BlockAct) -> Void
    @State private var open: Bool?
    var body: some View {
        let isOpen = open ?? (block.open ?? false)
        VStack(alignment: .leading, spacing: 8) {
            Button { open = !isOpen } label: {
                HStack(spacing: 6) {
                    Image(systemName: isOpen ? "chevron.down" : "chevron.right").font(.system(size: 11, weight: .semibold))
                    Text(block.text?.isEmpty == false ? block.text! : "More").font(.system(size: 14, weight: .semibold))
                }
                .foregroundColor(Theme.ink)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            if isOpen { BlockList(blocks: block.kids, run: run).padding(.leading, 16) }
        }
    }
}

/// The site's table: a header row and rows of cells.
struct TableBlock: View {
    let block: Block
    let run: (BlockAct) -> Void
    var body: some View {
        let head = block.head ?? []
        let rows = block.rows ?? []
        let cols = Swift.max(head.count, rows.map(\.count).max() ?? 0)
        VStack(alignment: .leading, spacing: 0) {
            if head.contains(where: { !$0.isEmpty }) {
                HStack(alignment: .top, spacing: 12) {
                    ForEach(0..<cols, id: \.self) { i in
                        Text(i < head.count ? head[i] : "").font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.muted)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
                .padding(.vertical, 6)
                Divider()
            }
            ForEach(Array(rows.enumerated()), id: \.offset) { _, row in
                HStack(alignment: .top, spacing: 12) {
                    ForEach(0..<cols, id: \.self) { i in
                        Group {
                            if i < row.count { BlockList(blocks: row[i].kids, run: run) } else { Color.clear.frame(height: 1) }
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
                .padding(.vertical, 8)
                Divider()
            }
        }
    }
}

/// One field of a form, kept in the page's model.
struct FieldView: View {
    let block: Block
    @EnvironmentObject var model: BlocksModel

    private var label: String { block.label ?? "" }

    private func textBinding() -> Binding<String> {
        Binding(get: { model.text[block.id] ?? "" }, set: { model.text[block.id] = $0 })
    }

    var body: some View {
        switch block.type ?? "text" {
        case "checkbox":
            Toggle(isOn: Binding(get: { model.on[block.id] ?? false }, set: { model.on[block.id] = $0 })) {
                Text(label.isEmpty ? (block.value ?? "") : label).font(.system(size: 13))
            }
            .toggleStyle(.checkbox)
            .disabled(block.disabled == true)
        case "radio":
            let key = (block.form ?? groupForm) + "|" + (block.name ?? "")
            Button {
                model.radio[key] = block.id
            } label: {
                HStack(spacing: 6) {
                    Image(systemName: model.radio[key] == block.id ? "largecircle.fill.circle" : "circle")
                        .foregroundColor(model.radio[key] == block.id ? Theme.accent : Theme.muted)
                    Text(label.isEmpty ? (block.value?.isEmpty == false ? block.value! : "Default") : label).font(.system(size: 13))
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
        case "select":
            labeled {
                if block.multiple == true {
                    MultiSelect(block: block)
                } else {
                    Picker("", selection: textBinding()) {
                        ForEach(block.options ?? [], id: \.self) { o in
                            Text((o.group.map { $0 + " · " } ?? "") + o.label).tag(o.value)
                        }
                    }
                    .labelsHidden()
                    .frame(maxWidth: 420, alignment: .leading)
                }
            }
        case "file":
            labeled {
                HStack(spacing: 10) {
                    Button(block.multiple == true ? "Choose Files…" : "Choose a File…") { pick() }.buttonStyle(GhostButtonStyle())
                    let picked = model.files[block.id] ?? []
                    Text(picked.isEmpty ? "No file chosen" : picked.map(\.lastPathComponent).joined(separator: ", "))
                        .font(.system(size: 12)).foregroundColor(Theme.muted).lineLimit(2)
                }
            }
        case "textarea":
            labeled {
                TextEditor(text: textBinding())
                    .font(.system(size: 13, design: .monospaced))
                    .frame(minHeight: 90, maxHeight: 240)
                    .overlay(RoundedRectangle(cornerRadius: 6).stroke(Theme.line))
            }
        case "progress":
            ProgressView(value: Double(block.value ?? "") ?? 0, total: Double(block.max ?? "") ?? 100)
        case "password":
            labeled {
                SecureField(block.placeholder ?? "", text: textBinding()).textFieldStyle(.roundedBorder).frame(maxWidth: 420)
            }
        default:
            labeled {
                TextField(block.placeholder ?? "", text: textBinding()).textFieldStyle(.roundedBorder)
                    .frame(maxWidth: (block.type == "number") ? 160 : 520)
                    .disabled(block.disabled == true)
            }
        }
    }

    /// Radios outside a form="…" belong to the form drawn around them.
    private var groupForm: String {
        model.fields.first { $0.value.contains { $0 === block } }?.key ?? ""
    }

    @ViewBuilder private func labeled<C: View>(@ViewBuilder _ c: () -> C) -> some View {
        VStack(alignment: .leading, spacing: 4) {
            if !label.isEmpty { Text(label).font(.system(size: 12)).foregroundColor(Theme.muted) }
            c()
        }
    }

    private func pick() {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = block.multiple == true
        panel.canChooseDirectories = false
        if panel.runModal() == .OK { model.files[block.id] = panel.urls }
    }
}

/// A select that takes several choices: a menu of ticks.
struct MultiSelect: View {
    let block: Block
    @EnvironmentObject var model: BlocksModel
    private var chosen: Set<String> { Set((model.text[block.id] ?? "").split(separator: "\u{1F}").map(String.init)) }
    var body: some View {
        Menu {
            ForEach(block.options ?? [], id: \.self) { o in
                Button {
                    var c = chosen
                    if c.contains(o.value) { c.remove(o.value) } else { c.insert(o.value) }
                    model.text[block.id] = c.joined(separator: "\u{1F}")
                } label: {
                    if chosen.contains(o.value) { Label(o.label, systemImage: "checkmark") } else { Text(o.label) }
                }
            }
        } label: {
            let names = (block.options ?? []).filter { chosen.contains($0.value) }.map(\.label)
            Text(names.isEmpty ? "None" : names.joined(separator: ", "))
        }
        .frame(maxWidth: 420, alignment: .leading)
    }
}
