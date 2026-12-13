import SwiftUI

// Native versions of the website's pages. Each GETs the page itself with
// "Accept: application/json" and draws the data. A server from before page
// JSON answers with HTML: then the page asks for a server update.

/// Loads a page's JSON and shows it.
struct PageLoaded<T: Decodable, Content: View>: View {
    @ObservedObject var state = AppState.shared
    /// The website address (path and query), also used for the fallback.
    let path: String
    var query: [(String, String?)] = []
    @ViewBuilder let content: (T, @escaping () -> Void) -> Content

    @State private var value: T?
    @State private var problem: String?
    @State private var web = false
    @State private var shownKey = ""
    @State private var again = 0

    private var key: String {
        path + "?" + query.map { "\($0.0)=\($0.1 ?? "")" }.joined(separator: "&") + "|" + state.loadKey
    }

    /// The same address as the website uses.
    private var webAddress: String {
        let items = query.compactMap { k, v in v.map { (k, $0) } }
        return items.isEmpty ? path : path + (path.contains("?") ? "&" : "?") + API.formEncode(items)
    }

    var body: some View {
        Group {
            if web {
                WebFallback(address: webAddress)
            } else if let value {
                content(value) { again += 1 }
            } else if let problem {
                ProblemView(message: problem) { again += 1 }
            } else {
                LoadingView()
            }
        }
        .task(id: key + "#\(again)") {
            if shownKey != key { value = nil; shownKey = key }
            problem = nil
            do {
                value = try await API.shared.page(path, query)
                web = false
            } catch APIError.webOnly {
                web = true
            } catch is CancellationError {
            } catch APIError.signIn {
            } catch {
                if (error as NSError).code == NSURLErrorCancelled { return }
                if value == nil { problem = error.localizedDescription }
            }
        }
    }
}

/// A server from before page JSON: it needs updating for this page.
struct WebFallback: View {
    let address: String
    @State private var again = 0
    var body: some View {
        ProblemView(message: "This page needs a newer BackTrackarr server to show in the app. Update your server, then try again.") {
            AppState.shared.reloadToken += 1
        }
    }
}

/// A page's heading row, with the site's spacing.
struct PageHeader<Trailing: View>: View {
    let title: String
    var subtitle = ""
    @ViewBuilder var trailing: () -> Trailing
    var body: some View {
        PageTitle(title: title, subtitle: subtitle, trailing: trailing)
            .padding(.horizontal, 24).padding(.top, 20).padding(.bottom, 8)
    }
}

/// A scrolling page body at the site's width.
struct PageBody<Content: View>: View {
    var width: CGFloat = 1100
    @ViewBuilder let content: () -> Content
    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16, content: content)
                .padding(.horizontal, 24).padding(.bottom, 24).padding(.top, 8)
                .frame(maxWidth: width, alignment: .leading)
                .frame(maxWidth: .infinity)
        }
    }
}

/// Asks before something that can't be undone: the website's confirm().
struct Confirm: Identifiable {
    let id = UUID()
    let title: String
    let message: String
    let button: String
    var destructive = true
    var keep = "Cancel"
    let run: () -> Void
}

extension View {
    func confirm(_ c: Binding<Confirm?>) -> some View {
        alert(c.wrappedValue?.title ?? "", isPresented: Binding(get: { c.wrappedValue != nil }, set: { if !$0 { c.wrappedValue = nil } })) {
            if let x = c.wrappedValue {
                Button(x.button, role: x.destructive ? .destructive : nil) { x.run() }
            }
            Button(c.wrappedValue?.keep ?? "Cancel", role: .cancel) {}
        } message: {
            Text(c.wrappedValue?.message ?? "")
        }
    }
}

/// Free-form JSON, for fields whose shape varies.
enum JSONValue: Decodable, Hashable {
    case string(String), number(Double), bool(Bool), array([JSONValue]), object([String: JSONValue]), null

    init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if c.decodeNil() { self = .null }
        else if let b = try? c.decode(Bool.self) { self = .bool(b) }
        else if let n = try? c.decode(Double.self) { self = .number(n) }
        else if let s = try? c.decode(String.self) { self = .string(s) }
        else if let a = try? c.decode([JSONValue].self) { self = .array(a) }
        else { self = .object(try c.decode([String: JSONValue].self)) }
    }

    var string: String? {
        switch self {
        case .string(let s): return s
        case .number(let n): return n == n.rounded() ? String(Int(n)) : String(n)
        case .bool(let b): return b ? "yes" : "no"
        default: return nil
        }
    }
    var int: Int? { if case .number(let n) = self { return Int(n) }; return nil }
    subscript(_ k: String) -> JSONValue? { if case .object(let o) = self { return o[k] }; return nil }
}

extension AppState {
    /// Opens an address on the site: natively when the app has that page.
    func openSite(_ address: String) {
        guard address.hasPrefix("/"), let c = URLComponents(string: address) else {
            if let u = URL(string: address) { Web.openOutside(u) }
            return
        }
        let parts = c.path.split(separator: "/")
        let q = c.queryItems ?? []
        if parts.count == 2, parts[0] == "title", let id = Int(parts[1]) { open(.title(id)); return }
        if c.path == "/show", let t = q.first(where: { $0.name == "t" })?.value, !t.isEmpty {
            if let s = q.first(where: { $0.name == "s" })?.value.flatMap(Int.init), s >= 0 { open(.season(t, s)) } else { open(.show(t)) }
            return
        }
        if c.path == "/history" {
            open(.history(q.first(where: { $0.name == "q" })?.value ?? ""))
            return
        }
        if c.path == "/find" {
            let v = { (k: String) in q.first(where: { $0.name == k })?.value ?? "" }
            openFind(v("kind").isEmpty ? "movie" : v("kind"), v("title"), year: Int(v("year")))
            return
        }
        open(.page(address))
    }

    /// Opens a title known only by its name, like the site's findurl and
    /// kindurl: a show (or a season or episode of one) opens the show; a
    /// movie opens its own page when it's in the library, otherwise History
    /// searching for it. "Name (1999)" is read as the name and year.
    func openFind(_ kind: String, _ name: String, year: Int? = nil) {
        let name = name.trimmingCharacters(in: .whitespaces)
        guard !name.isEmpty else { return }
        switch kind.lowercased() {
        case "show", "series", "season", "tv", "episode":
            open(.show(name)); return
        default: break
        }
        var title = name, y = year.flatMap { $0 > 0 ? $0 : nil }
        if y == nil, let r = name.range(of: #" \((\d{4})\)$"#, options: .regularExpression) {
            y = Int(name[r].dropFirst(2).dropLast())
            title = String(name[..<r.lowerBound])
        }
        Task { @MainActor in
            var query: [(String, String?)] = [("kind", "movie"), ("title", title)]
            if let y { query.append(("year", String(y))) }
            if let to = try? await API.shared.resolve("/find", query), to != "/find" {
                openSite(to)
            } else {
                open(.history(title))
            }
        }
    }

    /// A name in a ranked list, like the site's rankurl: "Show · S01E02"
    /// opens that season of the show; anything else is a movie.
    func openRanked(_ name: String) {
        if let r = name.range(of: #" · S(\d+)E\d+$"#, options: .regularExpression) {
            let code = name[r].dropFirst(4)
            let season = Int(code.prefix { $0.isNumber }) ?? 0
            open(.season(String(name[..<r.lowerBound]), season))
            return
        }
        openFind("movie", name)
    }
}

/// A website page the app draws natively, by its path.
struct NativePage: View {
    let path: String
    var body: some View {
        let base = path.split(separator: "?").first.map(String.init) ?? path
        switch base {
        case "/watchlist": WatchlistView()
        case "/calendar": CalendarView()
        case "/streaming": StreamingView()
        case "/library": LibraryView()
        case "/books": ShelfView(path: "/books")
        case "/games": ShelfView(path: "/games")
        case "/comics": ComicsView()
        default:
            if base.hasPrefix("/year") { YearView(path: base) } else { BlocksPage(path: path) }
        }
    }
}
