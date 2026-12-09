import AppKit
import SwiftUI
import WebKit

/// The one web view the app has. It shows every page that isn't native,
/// and the site's sign-in page. It keeps what the old wrapper did:
/// downloads, file pickers, page dialogs, off-site links in the browser,
/// and an error screen when the server can't be reached.
@MainActor
final class Web: NSObject, ObservableObject, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate {
    static let shared = Web()

    let webView: WKWebView
    /// A page is loading: the toolbar shows a spinner.
    @Published var loading = false
    weak var window: NSWindow?
    private var destinations: [ObjectIdentifier: URL] = [:]
    private var showingError = false

    override init() {
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .default()
        if #available(macOS 12.3, *) { config.preferences.isElementFullscreenEnabled = true }
        config.applicationNameForUserAgent = "BackTrackarrApp/2.0 Safari/605.1.15"
        // The app's own top bar has the tabs, search and Admin menu, so the
        // site's header would only repeat them. The sign-in page keeps it.
        let css = "header.top{display:none!important}"
        let js = "if(!location.pathname.startsWith('/login')&&!location.pathname.startsWith('/mfa')){var s=document.createElement('style');s.textContent='\(css)';document.documentElement.appendChild(s);}"
        config.userContentController.addUserScript(WKUserScript(source: js, injectionTime: .atDocumentEnd, forMainFrameOnly: true))
        webView = WKWebView(frame: .zero, configuration: config)
        super.init()
        webView.navigationDelegate = self
        webView.uiDelegate = self
        webView.allowsBackForwardNavigationGestures = true
        webView.underPageBackgroundColor = Theme.nsBackground
    }

    func load(_ path: String) {
        guard let url = API.shared.url(path) else { return }
        webView.load(URLRequest(url: url))
    }

    func reload() {
        if webView.url == nil { load("/") } else { webView.reload() }
    }

    private var sheetWindow: NSWindow? { window ?? NSApp.keyWindow }

    func sameServer(_ url: URL?) -> Bool {
        guard let url, let home = URL(string: AppState.shared.server), let host = home.host else { return false }
        return host.caseInsensitiveCompare(url.host ?? "") == .orderedSame
            && home.scheme?.lowercased() == url.scheme?.lowercased()
            && effectivePort(home) == effectivePort(url)
    }

    private func effectivePort(_ url: URL) -> Int {
        url.port ?? (url.scheme?.lowercased() == "https" ? 443 : 80)
    }

    static func openOutside(_ url: URL) {
        // Pages can't launch other apps through custom links, apart from
        // Plezy's play links (Play in Plezy).
        if ["http", "https"].contains(url.scheme?.lowercased() ?? "") { NSWorkspace.shared.open(url); return }
        if isPlezyLink(url) {
            if NSWorkspace.shared.urlForApplication(toOpen: url) == nil {
                let alert = NSAlert()
                alert.messageText = "Plezy isn't installed"
                alert.informativeText = "Play in Plezy needs the Plezy app on this Mac. You can turn these buttons off in Settings."
                alert.runModal()
                return
            }
            NSWorkspace.shared.open(url)
        }
    }

    /// plezy://play?…, the only Plezy link the site makes.
    static func isPlezyLink(_ url: URL) -> Bool {
        url.scheme?.lowercased() == "plezy" && url.host?.lowercased() == "play"
    }

    /// A link on the site to a page this app shows natively.
    private func nativeRoute(_ url: URL) -> Route? {
        let path = url.path
        let parts = path.split(separator: "/")
        if parts.count == 2, parts[0] == "title", let id = Int(parts[1]) { return .title(id) }
        if path == "/show", let items = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems,
           let show = items.first(where: { $0.name == "t" })?.value, !show.isEmpty {
            if let s = items.first(where: { $0.name == "s" })?.value.flatMap(Int.init) { return .season(show, s) }
            return .show(show)
        }
        return nil
    }

    // MARK: Navigation

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
        guard let url = action.request.url else { decisionHandler(.cancel); return }
        if action.shouldPerformDownload && sameServer(url) { decisionHandler(.download); return }
        if action.navigationType == .linkActivated, action.targetFrame?.isMainFrame == true, sameServer(url),
           !AppState.shared.needsSignIn, url.path == "/find",
           let c = URLComponents(url: url, resolvingAgainstBaseURL: false) {
            // A title linked by name: open its native page.
            AppState.shared.openSite(c.path + (c.percentEncodedQuery.map { "?" + $0 } ?? ""))
            decisionHandler(.cancel)
            return
        }
        if action.navigationType == .linkActivated, action.targetFrame?.isMainFrame == true, sameServer(url),
           !AppState.shared.needsSignIn, let route = nativeRoute(url) {
            AppState.shared.open(route)
            decisionHandler(.cancel)
            return
        }
        if action.targetFrame?.isMainFrame == false || sameServer(url) || url.scheme == "about" {
            decisionHandler(.allow)
            return
        }
        Self.openOutside(url)
        decisionHandler(.cancel)
    }

    func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse,
                 decisionHandler: @escaping @MainActor (WKNavigationResponsePolicy) -> Void) {
        let http = response.response as? HTTPURLResponse
        let disposition = http?.value(forHTTPHeaderField: "Content-Disposition")?.lowercased() ?? ""
        if response.isForMainFrame, let code = http?.statusCode, (502...504).contains(code) {
            decisionHandler(.cancel)
            showFailure("Your BackTrackarr server is restarting or offline. Try again in a moment.")
            return
        }
        decisionHandler(disposition.hasPrefix("attachment") || !response.canShowMIMEType ? .download : .allow)
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) { loading = true }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        loading = false
        // Signed in: the login page has moved on to a page of the site.
        let state = AppState.shared
        if state.needsSignIn, let url = webView.url, sameServer(url), !url.path.hasPrefix("/login") {
            state.signedIn()
        } else if let url = webView.url, sameServer(url) {
            state.webMoved(to: url.path)
        }
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) { download.delegate = self }
    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) { download.delegate = self }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation nav: WKNavigation!, withError error: Error) { handle(error) }
    func webView(_ webView: WKWebView, didFail nav: WKNavigation!, withError error: Error) { handle(error) }

    private func handle(_ error: Error) {
        loading = false
        let e = error as NSError
        // Cancelled loads and pages turned into downloads are not failures.
        if e.domain == NSURLErrorDomain && e.code == NSURLErrorCancelled { return }
        if e.domain == "WebKitErrorDomain" && (e.code == 102 || e.code == 101) { return }
        showFailure("Can't reach your BackTrackarr server. Check your connection and the server address.")
    }

    private func showFailure(_ message: String) {
        guard !showingError, AppState.shared.showingWeb else { return }
        showingError = true
        DispatchQueue.main.async { [self] in
            let alert = NSAlert()
            alert.messageText = "BackTrackarr"
            alert.informativeText = message
            alert.addButton(withTitle: "Try Again")
            alert.addButton(withTitle: "Change Server")
            alert.addButton(withTitle: "Cancel")
            let choice = alert.runModal()
            showingError = false
            switch choice {
            case .alertFirstButtonReturn: reload()
            case .alertSecondButtonReturn: (NSApp.delegate as? AppDelegate)?.changeServer(nil)
            default: break
            }
        }
    }

    // MARK: Page dialogs, new windows and file picking

    func webView(_ webView: WKWebView, createWebViewWith config: WKWebViewConfiguration, for action: WKNavigationAction,
                 windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = action.request.url {
            if sameServer(url) { webView.load(action.request) } else { Self.openOutside(url) }
        }
        return nil
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping @MainActor () -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        alert.addButton(withTitle: "OK")
        guard let w = sheetWindow else { alert.runModal(); completionHandler(); return }
        alert.beginSheetModal(for: w) { _ in completionHandler() }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping @MainActor (Bool) -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        alert.addButton(withTitle: "OK")
        alert.addButton(withTitle: "Cancel")
        guard let w = sheetWindow else { completionHandler(alert.runModal() == .alertFirstButtonReturn); return }
        alert.beginSheetModal(for: w) { completionHandler($0 == .alertFirstButtonReturn) }
    }

    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String, defaultText: String?,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping @MainActor (String?) -> Void) {
        let alert = NSAlert()
        alert.messageText = prompt
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 320, height: 24))
        field.stringValue = defaultText ?? ""
        alert.accessoryView = field
        alert.addButton(withTitle: "OK")
        alert.addButton(withTitle: "Cancel")
        guard let w = sheetWindow else {
            completionHandler(alert.runModal() == .alertFirstButtonReturn ? field.stringValue : nil)
            return
        }
        alert.beginSheetModal(for: w) { completionHandler($0 == .alertFirstButtonReturn ? field.stringValue : nil) }
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping @MainActor ([URL]?) -> Void) {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.canChooseFiles = true
        guard let w = sheetWindow else { completionHandler(panel.runModal() == .OK ? panel.urls : nil); return }
        panel.beginSheetModal(for: w) { completionHandler($0 == .OK ? panel.urls : nil) }
    }

    // MARK: Downloads

    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String,
                  completionHandler: @escaping @MainActor (URL?) -> Void) {
        let folder = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask)[0]
        let safe = (suggestedFilename as NSString).lastPathComponent
        let name = safe.isEmpty || safe == "." || safe == ".." ? "BackTrackarr-download" : safe
        let base = (name as NSString).deletingPathExtension
        let ext = (name as NSString).pathExtension
        var target = folder.appendingPathComponent(name)
        var n = 2
        while FileManager.default.fileExists(atPath: target.path) {
            target = folder.appendingPathComponent(ext.isEmpty ? "\(base) \(n)" : "\(base) \(n).\(ext)")
            n += 1
        }
        destinations[ObjectIdentifier(download)] = target
        completionHandler(target)
    }

    func downloadDidFinish(_ download: WKDownload) {
        if let url = destinations.removeValue(forKey: ObjectIdentifier(download)) {
            NSWorkspace.shared.activateFileViewerSelecting([url])
        }
    }

    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        destinations.removeValue(forKey: ObjectIdentifier(download))
        let alert = NSAlert()
        alert.messageText = "Download failed"
        alert.informativeText = error.localizedDescription
        alert.runModal()
    }
}

/// Puts the shared web view into a SwiftUI page.
struct WebPane: NSViewRepresentable {
    func makeNSView(context: Context) -> NSView {
        let holder = NSView()
        attach(to: holder)
        return holder
    }

    func updateNSView(_ holder: NSView, context: Context) {
        if Web.shared.webView.superview !== holder { attach(to: holder) }
    }

    private func attach(to holder: NSView) {
        let web = Web.shared.webView
        web.removeFromSuperview()
        web.frame = holder.bounds
        web.autoresizingMask = [.width, .height]
        holder.addSubview(web)
    }
}
