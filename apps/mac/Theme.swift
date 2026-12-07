import AppKit
import SwiftUI

// The site's dark colours, so the app and the website look like one thing.
enum Theme {
    static let bg = Color(hex: 0x141413)
    static let panel = Color(hex: 0x1D1D1B)
    static let raised = Color(hex: 0x262624)
    static let ink = Color(hex: 0xECEBE6)
    static let muted = Color(hex: 0x9A9A93)
    static let line = Color(hex: 0x2E2E2B)
    static let accent = Color(hex: 0xFB923C)
    static let accentInk = Color(hex: 0x1C1C1A)
    static let ok = Color(hex: 0x4ADE80)
    static let warn = Color(hex: 0xFBBF24)
    static let bad = Color(hex: 0xF87171)
    static let movie = Color(hex: 0xA78BFA)
    static let episode = Color(hex: 0x38BDF8)

    static let nsBackground = NSColor(calibratedRed: 0x14 / 255.0, green: 0x14 / 255.0, blue: 0x13 / 255.0, alpha: 1)

    static func kindColor(_ kind: String) -> Color {
        switch kind {
        case "movie": return movie
        case "episode", "show": return episode
        default: return muted
        }
    }
}

extension Color {
    init(hex: UInt32) {
        self.init(.sRGB, red: Double((hex >> 16) & 0xFF) / 255, green: Double((hex >> 8) & 0xFF) / 255,
                  blue: Double(hex & 0xFF) / 255, opacity: 1)
    }
}

// MARK: Buttons

struct AccentButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 13, weight: .semibold))
            .padding(.horizontal, 14).padding(.vertical, 7)
            .foregroundColor(Theme.accentInk)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.accent.opacity(configuration.isPressed ? 0.75 : 1)))
            .contentShape(Rectangle())
    }
}

struct GhostButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 13, weight: .medium))
            .padding(.horizontal, 12).padding(.vertical, 6)
            .foregroundColor(Theme.ink)
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.raised.opacity(configuration.isPressed ? 0.6 : 1)))
            .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
            .contentShape(Rectangle())
    }
}

/// A whole row or card that can be clicked; it lights up under the pointer.
struct RowButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        HoverHighlight(pressed: configuration.isPressed) { configuration.label }
    }
}

private struct HoverHighlight<Content: View>: View {
    let pressed: Bool
    @ViewBuilder let content: () -> Content
    @State private var hover = false
    var body: some View {
        content()
            .contentShape(Rectangle())
            .background(RoundedRectangle(cornerRadius: 8).fill(Color.white.opacity(pressed ? 0.09 : hover ? 0.05 : 0)))
            .onHover { hover = $0 }
    }
}

// MARK: Building blocks

struct Card<Content: View>: View {
    @ViewBuilder let content: () -> Content
    var body: some View {
        VStack(alignment: .leading, spacing: 10, content: content)
            .padding(16)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 12).fill(Theme.panel))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.line))
    }
}

struct SectionTitle: View {
    let text: String
    var note: String = ""
    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(text).font(.system(size: 17, weight: .semibold)).foregroundColor(Theme.ink)
            if !note.isEmpty { Text(note).font(.system(size: 12)).foregroundColor(Theme.muted) }
        }
    }
}

struct PageTitle<Trailing: View>: View {
    let title: String
    var subtitle: String = ""
    @ViewBuilder var trailing: () -> Trailing
    var body: some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 3) {
                Text(title).font(.system(size: 26, weight: .bold)).foregroundColor(Theme.ink)
                if !subtitle.isEmpty { Text(subtitle).font(.system(size: 13)).foregroundColor(Theme.muted) }
            }
            Spacer()
            trailing()
        }
    }
}

extension PageTitle where Trailing == EmptyView {
    init(title: String, subtitle: String = "") {
        self.init(title: title, subtitle: subtitle) { EmptyView() }
    }
}

struct Tag: View {
    let text: String
    var color: Color = Theme.muted
    var body: some View {
        Text(text)
            .font(.system(size: 11, weight: .medium))
            .padding(.horizontal, 7).padding(.vertical, 2)
            .foregroundColor(color)
            .background(Capsule().fill(color.opacity(0.14)))
    }
}

struct Bar: View {
    let value: Double // 0...1
    var color: Color = Theme.accent
    var mark: Double? = nil
    var body: some View {
        GeometryReader { g in
            ZStack(alignment: .leading) {
                Capsule().fill(Theme.line)
                Capsule().fill(color).frame(width: max(0, min(1, value)) * g.size.width)
                if let mark, mark > 0, mark < 1 {
                    Rectangle().fill(Theme.ink.opacity(0.6)).frame(width: 2).offset(x: mark * g.size.width - 1)
                }
            }
        }
        .frame(height: 6)
    }
}

struct LoadingView: View {
    var body: some View {
        VStack(spacing: 10) {
            ProgressView().controlSize(.small)
            Text("Loading…").font(.system(size: 12)).foregroundColor(Theme.muted)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

struct ProblemView: View {
    let message: String
    let retry: () -> Void
    var body: some View {
        VStack(spacing: 14) {
            Image(systemName: "exclamationmark.triangle").font(.system(size: 30)).foregroundColor(Theme.warn)
            Text(message).font(.system(size: 14)).foregroundColor(Theme.ink).multilineTextAlignment(.center).frame(maxWidth: 420)
            HStack {
                Button("Try Again", action: retry).buttonStyle(AccentButtonStyle())
                Button("Change Server…") { (NSApp.delegate as? AppDelegate)?.changeServer(nil) }.buttonStyle(GhostButtonStyle())
            }
        }
        .padding(30)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

struct EmptyNote: View {
    let icon: String
    let text: String
    var body: some View {
        HStack(spacing: 10) {
            Image(systemName: icon).foregroundColor(Theme.muted)
            Text(text).font(.system(size: 13)).foregroundColor(Theme.muted)
        }
        .padding(.vertical, 6)
    }
}

/// Loads something for a page and shows it, a spinner, or what went wrong.
struct Loaded<T, Content: View>: View {
    let key: String
    let load: () async throws -> T
    @ViewBuilder let content: (T, @escaping () -> Void) -> Content

    @State private var value: T?
    @State private var problem: String?
    @State private var shownKey = ""
    @State private var again = 0

    var body: some View {
        Group {
            if let value {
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
                value = try await load()
            } catch is CancellationError {
            } catch APIError.signIn {
            } catch {
                if (error as NSError).code == NSURLErrorCancelled { return }
                if value == nil { problem = error.localizedDescription }
            }
        }
    }
}

/// A poster from the server (site paths such as /art/plex/123).
struct Poster: View {
    let path: String?
    var width: CGFloat = 120
    var symbol = "film"
    @State private var image: NSImage?

    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 8).fill(Theme.raised)
            if let image {
                Image(nsImage: image).resizable().aspectRatio(contentMode: .fill)
            } else {
                Image(systemName: symbol).font(.system(size: width / 4)).foregroundColor(Theme.muted.opacity(0.6))
            }
        }
        .frame(width: width, height: width * 1.5)
        .clipShape(RoundedRectangle(cornerRadius: 8))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(Theme.line))
        .task(id: path ?? "") {
            guard let path, !path.isEmpty else { image = nil; return }
            image = ImageStore.shared.cached(path)
            if image == nil { image = await ImageStore.shared.image(path) }
        }
    }
}

// MARK: Words for numbers and times

enum Fmt {
    static func count(_ n: Int?) -> String {
        NumberFormatter.localizedString(from: NSNumber(value: n ?? 0), number: .decimal)
    }

    static func hours(_ seconds: Int?) -> String {
        let h = (seconds ?? 0) / 3600
        if h >= 48 { return "\(count(h / 24)) days" }
        return "\(count(h)) h"
    }

    private static func formatter(_ date: DateFormatter.Style, _ time: DateFormatter.Style) -> DateFormatter {
        let f = DateFormatter()
        f.doesRelativeDateFormatting = true
        f.dateStyle = date
        f.timeStyle = time
        return f
    }
    private static let dateTime = formatter(.medium, .short)
    private static let dateOnly = formatter(.medium, .none)
    private static let fullDay = formatter(.full, .none)
    private static let timeOnly = formatter(.none, .short)
    private static let relative: RelativeDateTimeFormatter = {
        let f = RelativeDateTimeFormatter()
        f.unitsStyle = .full
        return f
    }()

    private static func when(_ unix: Int) -> Date { Date(timeIntervalSince1970: TimeInterval(unix)) }

    static func date(_ unix: Int?) -> String {
        guard let unix, unix > 0 else { return "" }
        return dateTime.string(from: when(unix))
    }

    static func day(_ unix: Int?) -> String {
        guard let unix, unix > 0 else { return "" }
        return fullDay.string(from: when(unix))
    }

    static func time(_ unix: Int) -> String { timeOnly.string(from: when(unix)) }

    static func ago(_ unix: Int?) -> String {
        guard let unix, unix > 0 else { return "" }
        return relative.localizedString(for: when(unix), relativeTo: Date())
    }

    static func soon(_ unix: Int, dateOnly isDay: Bool) -> String {
        (isDay ? dateOnly : dateTime).string(from: when(unix))
    }

    static func seasonName(_ n: Int) -> String { n == 0 ? "Specials" : "Season \(n)" }
}
