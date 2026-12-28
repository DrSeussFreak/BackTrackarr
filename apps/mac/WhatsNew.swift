import SwiftUI

/// The "What's new" card shown once after the app is updated.
///
/// For every release: add an entry at the top whose version is
/// CFBundleShortVersionString in build.sh (the build stops if they differ), in
/// plain words, most useful first. Someone who skipped a few updates sees each
/// one they missed.
@MainActor
final class WhatsNew: ObservableObject {
    static let shared = WhatsNew()

    struct Release: Identifiable {
        let version: String
        let items: [String]
        var id: String { version }
    }

    private let releases = [
        Release(version: "2.5", items: [
            "Counts read properly, such as 1 play and 1 episode",
        ]),
        Release(version: "2.4", items: [
            "Admin now has every page the website has: App updates, People, Downloads, Requests, Frontarr and the Notification center", "The desktop widgets start again on macOS 27.3",
        ]),
        Release(version: "2.3", items: [
            "This card, so you can see what changed after each update",
            "What's New in the BackTrackarr menu shows it again, with earlier updates",
            "Auto-delete choices on a show's or movie's own page",
            "The name you chose for each person, everywhere",
        ]),
        Release(version: "2.2", items: [
            "Every page is drawn by the app itself: Setup, Connections, Appearance and the rest",
            "Hide sections you don't use",
        ]),
    ]

    /// What the card shows; empty means no card.
    @Published private(set) var showing: [Release] = []
    private var afterUpdate = false
    private let seenKey = "seenRelease"

    /// At launch: the updates this Mac hasn't been told about; none on a new install.
    func check() {
        let saved = UserDefaults.standard
        guard let last = saved.string(forKey: seenKey) else {
            // Apps before 2.3 never saved this, but they saved where the window was.
            if saved.object(forKey: "NSWindow Frame BackTrackarrMain") != nil {
                open(Array(releases.prefix(1)), afterUpdate: true)
            } else {
                markSeen()
            }
            return
        }
        let n = releases.firstIndex { $0.version == last } ?? 1
        open(Array(releases.prefix(n)), afterUpdate: true)
    }

    /// From the menus: every update listed here.
    func showAll() { open(releases, afterUpdate: false) }

    func close() {
        if afterUpdate { markSeen() }
        afterUpdate = false
        showing = []
    }

    private func open(_ list: [Release], afterUpdate update: Bool) {
        showing = list
        afterUpdate = afterUpdate || (update && !list.isEmpty)
    }

    private func markSeen() { UserDefaults.standard.set(releases[0].version, forKey: seenKey) }
}

/// The card over a dimmed window. A click anywhere, Return or Escape closes it.
struct WhatsNewLayer: View {
    @ObservedObject private var news = WhatsNew.shared
    @State private var listHeight: CGFloat = 0

    var body: some View {
        if !news.showing.isEmpty {
            GeometryReader { window in
                ZStack {
                    Color.black.opacity(0.6)
                        .contentShape(Rectangle())
                        .onTapGesture { news.close() }
                        .accessibilityHidden(true)
                    card(maxList: max(120, window.size.height - 230))
                }
                .frame(width: window.size.width, height: window.size.height)
            }
        }
    }

    private func card(maxList: CGFloat) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            if news.showing.count == 1 {
                Text("Update \(news.showing[0].version)").font(.system(size: 13, weight: .semibold)).foregroundColor(Theme.muted)
            }
            Text("What's new").font(.system(size: 24, weight: .bold)).accessibilityAddTraits(.isHeader)
            ScrollView {
                VStack(alignment: .leading, spacing: 10) {
                    ForEach(news.showing) { r in
                        if news.showing.count > 1 {
                            Text("Update \(r.version)").font(.system(size: 13, weight: .semibold)).foregroundColor(Theme.muted)
                                .padding(.top, r.id == news.showing[0].id ? 0 : 6)
                                .accessibilityAddTraits(.isHeader)
                        }
                        ForEach(r.items, id: \.self) { item in
                            HStack(alignment: .top, spacing: 12) {
                                Circle().fill(Theme.accent).frame(width: 8, height: 8).padding(.top, 5)
                                Text(item).font(.system(size: 14)).fixedSize(horizontal: false, vertical: true)
                            }
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(GeometryReader { g in
                    Color.clear
                        .onAppear { listHeight = g.size.height }
                        .onChange(of: g.size.height) { listHeight = $0 }
                })
            }
            .frame(height: min(listHeight, maxList))
            .padding(.top, 14).padding(.bottom, 20)
            Button { news.close() } label: { Text("Got it").frame(maxWidth: .infinity).padding(.vertical, 4) }
                .buttonStyle(AccentButtonStyle())
                .keyboardShortcut(.defaultAction)
        }
        .padding(22)
        .frame(width: 440)
        .background(RoundedRectangle(cornerRadius: 16).fill(Theme.panel))
        .overlay(RoundedRectangle(cornerRadius: 16).stroke(Theme.line))
        .shadow(color: .black.opacity(0.35), radius: 24, y: 8)
        .contentShape(Rectangle())
        .onTapGesture { news.close() }
        .background(Button("Close") { news.close() }.keyboardShortcut(.cancelAction).opacity(0).accessibilityHidden(true))
        .accessibilityElement(children: .contain)
        .accessibilityAddTraits(.isModal)
    }
}
