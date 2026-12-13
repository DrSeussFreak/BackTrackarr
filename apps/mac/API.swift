import AppKit
import UniformTypeIdentifiers
import WebKit

enum APIError: LocalizedError {
    case noServer
    case signIn
    case server(String)
    case network(String)
    case badReply
    /// The server has no such route: it's older than this app.
    case unsupported
    /// The page has no app view on this server (HTML or 406): show the web page.
    case webOnly
    case notAcceptable

    var errorDescription: String? {
        switch self {
        case .noServer: return "Enter your server's address to get started."
        case .signIn: return "Sign in to your BackTrackarr server."
        case .server(let m): return m
        case .network(let m): return "Can't reach your BackTrackarr server. " + m
        case .badReply: return "Your server sent something this app doesn't understand. It may need updating."
        case .unsupported: return "Your server doesn't know this yet. It may need updating."
        case .webOnly, .notAcceptable: return "This page opens as a web page."
        }
    }
}

/// Talks to the server's JSON API with the session the sign-in page made.
///
/// The app never sees a password. The window signs in on the site's own
/// login page; the session cookie lands in WebKit's cookie store, and every
/// request here copies it from there. Renewed cookies the server sends back
/// are copied into the same store, so the window and the API share one
/// session.
@MainActor
final class API {
    static let shared = API()

    private let session: URLSession = {
        let c = URLSessionConfiguration.ephemeral
        c.httpShouldSetCookies = false
        c.httpCookieAcceptPolicy = .never
        c.requestCachePolicy = .reloadIgnoringLocalCacheData
        c.timeoutIntervalForRequest = 30
        return URLSession(configuration: c)
    }()

    private let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        return d
    }()

    /// Page data uses Go's field names (ListID, NextURL) and, inside, some
    /// snake_case JSON tags: both become Swift names (listID, nextURL, addedTo).
    static let pageDecoder: JSONDecoder = {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .custom { path in
            let raw = path.last!.stringValue
            return PageKey(stringValue: pageKeyName(raw))!
        }
        return d
    }()

    nonisolated static func pageKeyName(_ raw: String) -> String {
        if raw.contains("_") {
            let parts = raw.split(separator: "_", omittingEmptySubsequences: true)
            guard let first = parts.first else { return raw }
            return ([first.lowercased()] + parts.dropFirst().map { $0.prefix(1).uppercased() + $0.dropFirst() }).joined()
        }
        let chars = Array(raw)
        var n = 0
        while n < chars.count, chars[n].isUppercase { n += 1 }
        if n == 0 { return raw }
        // "ListID" → listID, "IQ" → iq, "NextURL" → nextURL, "TMDBRating" → tmdbRating
        let cut = (n == chars.count || n == 1) ? n : n - 1
        return String(chars[..<cut]).lowercased() + String(chars[cut...])
    }

    struct PageKey: CodingKey {
        var stringValue: String
        var intValue: Int? { nil }
        init?(stringValue: String) { self.stringValue = stringValue }
        init?(intValue: Int) { nil }
    }

    var base: URL? {
        let s = AppState.shared.server
        return s.isEmpty ? nil : URL(string: s)
    }

    /// An address on the server, with query items; nil values are left out.
    func url(_ path: String, _ query: [(String, String?)] = []) -> URL? {
        guard let base, var c = URLComponents(url: base, resolvingAgainstBaseURL: false) else { return nil }
        let prefix = c.path.hasSuffix("/") ? String(c.path.dropLast()) : c.path
        if let q = path.firstIndex(of: "?") {
            c.path = prefix + String(path[..<q])
            c.percentEncodedQuery = String(path[path.index(after: q)...])
        } else {
            c.path = prefix + path
        }
        let items = query.compactMap { k, v in v.map { URLQueryItem(name: k, value: $0) } }
        if !items.isEmpty {
            let mine = Self.formEncode(items.map { ($0.name, $0.value ?? "") })
            c.percentEncodedQuery = [c.percentEncodedQuery, mine].compactMap { $0?.isEmpty == false ? $0 : nil }.joined(separator: "&")
        }
        return c.url
    }

    /// Encodes name=value pairs the way Go reads them: "+" means a space
    /// there, so a real "+" has to be sent as %2B.
    static func formEncode(_ pairs: [(String, String)]) -> String {
        var allowed = CharacterSet.alphanumerics
        allowed.insert(charactersIn: "-._~")
        func enc(_ s: String) -> String { s.addingPercentEncoding(withAllowedCharacters: allowed) ?? "" }
        return pairs.map { enc($0.0) + "=" + enc($0.1) }.joined(separator: "&")
    }

    func get<T: Decodable>(_ path: String, _ query: [(String, String?)] = []) async throws -> T {
        guard let url = url(path, query) else { throw APIError.noServer }
        var req = URLRequest(url: url)
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        return try decode(await send(req))
    }

    /// A website page as JSON (the page's own data). Throws .webOnly when
    /// the server answers with the HTML page (an older server) or 406.
    func page<T: Decodable>(_ path: String, _ query: [(String, String?)] = []) async throws -> T {
        guard let url = url(path, query) else { throw APIError.noServer }
        var req = URLRequest(url: url)
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        let data: Data
        do { data = try await send(req) } catch APIError.notAcceptable { throw APIError.webOnly }
        guard data.first(where: { !($0 == 32 || $0 == 10 || $0 == 13 || $0 == 9) }) == UInt8(ascii: "{") else { throw APIError.webOnly }
        do { return try Self.pageDecoder.decode(T.self, from: data) } catch {
            if ProcessInfo.processInfo.environment["BT_DEBUG"] != nil { NSLog("page decode %@ %@", path, String(describing: error)) }
            throw APIError.badReply
        }
    }

    func post<T: Decodable>(_ path: String, form: [(String, String)]) async throws -> T {
        guard let url = url(path) else { throw APIError.noServer }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        req.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
        req.httpBody = Self.formEncode(form).data(using: .utf8)
        return try decode(await send(req))
    }

    /// Raw bytes of a site address, such as a poster under /art/. A missing
    /// sign-in here doesn't open the sign-in page: the pages around it will.
    func bytes(_ path: String) async throws -> Data {
        guard let url = url(path) else { throw APIError.noServer }
        return try await send(URLRequest(url: url), quietAuth: true)
    }

    private func decode<T: Decodable>(_ data: Data) throws -> T {
        do { return try decoder.decode(T.self, from: data) } catch { throw APIError.badReply }
    }

    /// Where a site address leads after its redirects, as a path and query.
    /// Used for /find, which sends a name on to the title's page.
    func resolve(_ path: String, _ query: [(String, String?)] = []) async throws -> String {
        guard let url = url(path, query) else { throw APIError.noServer }
        var req = URLRequest(url: url)
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        let (_, final) = try await sendFull(req, quietAuth: false)
        guard let final, let c = URLComponents(url: final, resolvingAgainstBaseURL: false) else { throw APIError.badReply }
        return c.path + (c.percentEncodedQuery.map { "?" + $0 } ?? "")
    }

    private func send(_ request: URLRequest, quietAuth: Bool = false) async throws -> Data {
        try await sendFull(request, quietAuth: quietAuth).0
    }

    private func sendFull(_ request: URLRequest, quietAuth: Bool = false) async throws -> (Data, URL?) {
        var req = request
        guard let url = req.url else { throw APIError.noServer }
        let store = WKWebsiteDataStore.default().httpCookieStore
        let cookies = await Self.cookies(in: store, for: url)
        for (name, value) in HTTPCookie.requestHeaderFields(with: cookies) { req.setValue(value, forHTTPHeaderField: name) }

        let data: Data, response: URLResponse
        do {
            (data, response) = try await session.data(for: req)
        } catch {
            // A page that moved on cancels its request: that's not a failure.
            if (error as? URLError)?.code == .cancelled || Task.isCancelled { throw CancellationError() }
            throw APIError.network((error as NSError).localizedDescription)
        }
        guard let http = response as? HTTPURLResponse else { throw APIError.badReply }

        // The session renews itself on use: keep the renewed cookie.
        var fields: [String: String] = [:]
        for (k, v) in http.allHeaderFields { if let k = k as? String, let v = v as? String { fields[k] = v } }
        for c in HTTPCookie.cookies(withResponseHeaderFields: fields, for: url) where c.name != "flash" {
            await withCheckedContinuation { (done: CheckedContinuation<Void, Never>) in store.setCookie(c) { done.resume() } }
        }

        switch http.statusCode {
        case 200..<300:
            return (data, http.url)
        case 401:
            if !quietAuth { AppState.shared.requireSignIn() }
            throw APIError.signIn
        case 406:
            throw APIError.notAcceptable
        case 502...504:
            throw APIError.server("Your BackTrackarr server is restarting or offline. Try again in a moment.")
        case 404 where (try? decoder.decode(ErrorReply.self, from: data)) == nil,
             405 where (try? decoder.decode(ErrorReply.self, from: data)) == nil:
            // An older server: no such route (Go answers 405 when only a GET route matches the path).
            throw APIError.unsupported
        default:
            if let e = try? decoder.decode(ErrorReply.self, from: data) { throw APIError.server(e.error) }
            let text = String(decoding: data.prefix(300), as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            throw APIError.server(text.isEmpty ? "Your server answered with an error (\(http.statusCode))." : text)
        }
    }

    // MARK: Any website page, drawn natively (BlocksPage.swift)

    enum PageAnswer {
        case page(Data)       // page JSON: blocks, or a message
        case file(Data, String)
        case outside(URL)     // a page on another site, for the browser
        case html             // an older server: no blocks yet
    }

    enum FormAnswer {
        case json(Data)
        case file(Data, String)
        case moved(String, String) // where the form went back to, and its message
        case outside(URL)
    }

    private final class NoRedirects: NSObject, URLSessionTaskDelegate {
        func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                        newRequest request: URLRequest) async -> URLRequest? { nil }
    }

    private func sameServer(_ u: URL) -> Bool {
        guard let base else { return false }
        return u.host?.lowercased() == base.host?.lowercased() && u.port == base.port
    }

    /// A website page as blocks, following its redirects on the server.
    func blocks(_ path: String) async throws -> PageAnswer {
        guard let url = url(path) else { throw APIError.noServer }
        var req = URLRequest(url: url)
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        req.setValue("blocks", forHTTPHeaderField: "X-View")
        let (data, http) = try await exchange(req, follow: true)
        if let final = http.url, !sameServer(final) { return .outside(final) }
        try check(http, data)
        return Self.classify(data, http).map { .file($0.0, $0.1) } ?? (Self.isJSON(http) ? .page(data) : .html)
    }

    /// Sends one of the site's forms as its page would, files and all.
    func submit(_ path: String, form: [(String, String)], files: [(String, URL)], multipart: Bool) async throws -> FormAnswer {
        guard let url = url(path) else { throw APIError.noServer }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        req.setValue("blocks", forHTTPHeaderField: "X-View") // a form whose answer is a page answers with blocks
        var upload: URL?
        if multipart {
            let boundary = "----BackTrackarr\(UUID().uuidString)"
            req.setValue("multipart/form-data; boundary=\(boundary)", forHTTPHeaderField: "Content-Type")
            let tmp = FileManager.default.temporaryDirectory.appendingPathComponent("bt-upload-\(UUID().uuidString)")
            FileManager.default.createFile(atPath: tmp.path, contents: nil)
            let out = try FileHandle(forWritingTo: tmp)
            func put(_ s: String) { out.write(Data(s.utf8)) }
            for (k, v) in form {
                put("--\(boundary)\r\nContent-Disposition: form-data; name=\"\(k.replacingOccurrences(of: "\"", with: ""))\"\r\n\r\n\(v)\r\n")
            }
            for (k, f) in files {
                let type = UTType(filenameExtension: f.pathExtension)?.preferredMIMEType ?? "application/octet-stream"
                put("--\(boundary)\r\nContent-Disposition: form-data; name=\"\(k.replacingOccurrences(of: "\"", with: ""))\"; filename=\"\(f.lastPathComponent.replacingOccurrences(of: "\"", with: ""))\"\r\nContent-Type: \(type)\r\n\r\n")
                let input = try FileHandle(forReadingFrom: f)
                while let chunk = try input.read(upToCount: 1 << 20), !chunk.isEmpty { out.write(chunk) }
                try input.close()
                put("\r\n")
            }
            put("--\(boundary)--\r\n")
            try out.close()
            upload = tmp
        } else {
            req.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
            req.httpBody = Self.formEncode(form).data(using: .utf8)
        }
        defer { if let upload { try? FileManager.default.removeItem(at: upload) } }
        let (data, http) = try await exchange(req, follow: false, file: upload)
        if (300..<400).contains(http.statusCode) {
            let to = http.value(forHTTPHeaderField: "Location") ?? ""
            if let u = URL(string: to), u.scheme != nil, !sameServer(u) { return .outside(u) }
            let path = URLComponents(string: to)?.path ?? to
            if path.hasPrefix("/login") {
                AppState.shared.requireSignIn()
                throw APIError.signIn
            }
            var flash = ""
            if let set = http.value(forHTTPHeaderField: "Set-Cookie"), let r = set.range(of: "flash=") {
                var v = String(set[r.upperBound...].prefix { $0 != ";" })
                if v.hasPrefix("e:") { v.removeFirst(2) }
                flash = v.replacingOccurrences(of: "+", with: " ").removingPercentEncoding ?? v
            }
            return .moved(to, flash)
        }
        try check(http, data)
        if let f = Self.classify(data, http) { return .file(f.0, f.1) }
        if let j = try? JSONSerialization.jsonObject(with: data) as? [String: Any], let ok = j["ok"] as? Bool, !ok {
            throw APIError.server((j["message"] as? String) ?? (j["error"] as? String) ?? "That didn't work. Try again.")
        }
        return .json(data)
    }

    private static func isJSON(_ http: HTTPURLResponse) -> Bool {
        (http.value(forHTTPHeaderField: "Content-Type") ?? "").contains("json")
    }

    /// A download: the file and its name. nil for a page or a JSON answer.
    private static func classify(_ data: Data, _ http: HTTPURLResponse) -> (Data, String)? {
        let type = http.value(forHTTPHeaderField: "Content-Type") ?? ""
        let disp = http.value(forHTTPHeaderField: "Content-Disposition") ?? ""
        guard disp.contains("attachment") || !(type.contains("json") || type.contains("text/html")) else { return nil }
        var name = http.url?.lastPathComponent ?? "download"
        if let r = disp.range(of: #"filename\*?=\"?(UTF-8'')?[^\";]+"#, options: .regularExpression) {
            var v = String(disp[r])
            v = String(v[v.index(after: v.firstIndex(of: "=")!)...]).replacingOccurrences(of: "\"", with: "")
            if v.hasPrefix("UTF-8''") { v = String(v.dropFirst(7)) }
            name = v.removingPercentEncoding ?? v
        }
        return (data, name)
    }

    /// One request with the session's cookies, the renewed cookies kept.
    private func exchange(_ request: URLRequest, follow: Bool, file: URL? = nil) async throws -> (Data, HTTPURLResponse) {
        var req = request
        guard let url = req.url else { throw APIError.noServer }
        let store = WKWebsiteDataStore.default().httpCookieStore
        for (name, value) in HTTPCookie.requestHeaderFields(with: await Self.cookies(in: store, for: url)) { req.setValue(value, forHTTPHeaderField: name) }
        if file != nil { req.timeoutInterval = 600 }
        let data: Data, response: URLResponse
        do {
            let delegate: URLSessionTaskDelegate? = follow ? nil : NoRedirects()
            if let file { (data, response) = try await session.upload(for: req, fromFile: file, delegate: delegate) }
            else { (data, response) = try await session.data(for: req, delegate: delegate) }
        } catch {
            if (error as? URLError)?.code == .cancelled || Task.isCancelled { throw CancellationError() }
            throw APIError.network((error as NSError).localizedDescription)
        }
        guard let http = response as? HTTPURLResponse else { throw APIError.badReply }
        var fields: [String: String] = [:]
        for (k, v) in http.allHeaderFields { if let k = k as? String, let v = v as? String { fields[k] = v } }
        for c in HTTPCookie.cookies(withResponseHeaderFields: fields, for: url) where c.name != "flash" {
            await withCheckedContinuation { (done: CheckedContinuation<Void, Never>) in store.setCookie(c) { done.resume() } }
        }
        return (data, http)
    }

    /// Turns an error status into the error the pages show.
    private func check(_ http: HTTPURLResponse, _ data: Data) throws {
        switch http.statusCode {
        case 200..<400: return
        case 401:
            AppState.shared.requireSignIn()
            throw APIError.signIn
        case 502...504:
            throw APIError.server("Your BackTrackarr server is restarting or offline. Try again in a moment.")
        default:
            if let e = try? decoder.decode(ErrorReply.self, from: data) { throw APIError.server(e.error) }
            if let j = try? JSONSerialization.jsonObject(with: data) as? [String: Any], let m = j["message"] as? String, !m.isEmpty {
                throw APIError.server(m)
            }
            throw APIError.server("Your server answered with an error (\(http.statusCode)).")
        }
    }

    static func cookies(in store: WKHTTPCookieStore, for url: URL) async -> [HTTPCookie] {
        let all = await withCheckedContinuation { (done: CheckedContinuation<[HTTPCookie], Never>) in
            store.getAllCookies { done.resume(returning: $0) }
        }
        guard let host = url.host?.lowercased() else { return [] }
        let https = url.scheme?.lowercased() == "https"
        return all.filter { c in
            let d = c.domain.lowercased()
            let domainOK = host == d || host.hasSuffix(d.hasPrefix(".") ? d : "." + d)
            let notExpired = c.expiresDate.map { $0 > Date() } ?? true
            return domainOK && notExpired && (!c.isSecure || https)
        }
    }
}

/// Posters and other pictures from the server, which need the session.
@MainActor
final class ImageStore {
    static let shared = ImageStore()
    private let cache = NSCache<NSString, NSImage>()
    private var running: [String: Task<Data?, Never>] = [:]

    func cached(_ path: String) -> NSImage? { cache.object(forKey: path as NSString) }

    func image(_ path: String) async -> NSImage? {
        if let hit = cached(path) { return hit }
        let task: Task<Data?, Never>
        if let running = running[path] {
            task = running
        } else {
            task = Task { try? await API.shared.bytes(path) }
            running[path] = task
        }
        let data = await task.value
        running[path] = nil
        if let hit = cached(path) { return hit }
        guard let data, let image = NSImage(data: data) else { return nil }
        cache.setObject(image, forKey: path as NSString)
        return image
    }

    func clear() { cache.removeAllObjects() }
}
