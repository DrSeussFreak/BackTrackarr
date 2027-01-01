import AppKit
import SwiftUI

// The site's colours (internal/web/static/app.css), light and dark, so the
// app and the website look like one thing. They follow the system setting,
// as the website does.
enum Theme {
    static let bg = dyn(0xF6F6F4, 0x161615)
    static let panel = dyn(0xFFFFFF, 0x222220)
    static let raised = dyn(0xFBFBFA, 0x2A2A27)   // --panel-2
    static let ink = dyn(0x1C1C1A, 0xEFEEE9)
    static let muted = dyn(0x62625D, 0xA8A8A0)
    static let line = dyn(0xE4E3DF, 0x36362F)
    static let accent = dyn(0xC2410C, 0xFB923C)
    static let accentInk = dyn(0xFFFFFF, 0x1C1C1A)
    static let ok = dyn(0x15803D, 0x4ADE80)
    static let warn = dyn(0xB45309, 0xFBBF24)
    static let bad = dyn(0xB91C1C, 0xF87171)
    static let movie = dyn(0x7C3AED, 0xA78BFA)
    static let episode = dyn(0x0369A1, 0x38BDF8)
    static let star = Color(hex: 0xF59E0B)
    /// The hero band at the top of title and show pages is dark in both modes.
    static let heroBG = Color(hex: 0x1B1B1A)
    static let heroInk = Color(hex: 0xF4F3EF)

    static let nsBackground = dynNS(0xF6F6F4, 0x161615)

    static func kindColor(_ kind: String) -> Color {
        switch kind {
        case "movie": return movie
        case "episode", "show": return episode
        default: return muted
        }
    }

    private static func ns(_ hex: UInt32) -> NSColor {
        NSColor(srgbRed: CGFloat((hex >> 16) & 0xFF) / 255, green: CGFloat((hex >> 8) & 0xFF) / 255,
                blue: CGFloat(hex & 0xFF) / 255, alpha: 1)
    }

    static func dynNS(_ light: UInt32, _ dark: UInt32) -> NSColor {
        NSColor(name: nil) { a in
            a.bestMatch(from: [.darkAqua, .aqua]) == .darkAqua ? ns(dark) : ns(light)
        }
    }

    private static func dyn(_ light: UInt32, _ dark: UInt32) -> Color { Color(nsColor: dynNS(light, dark)) }
}

extension Color {
    init(hex: UInt32) {
        self.init(.sRGB, red: Double((hex >> 16) & 0xFF) / 255, green: Double((hex >> 8) & 0xFF) / 255,
                  blue: Double(hex & 0xFF) / 255, opacity: 1)
    }
}

/// The site's soft card shadow.
extension View {
    func cardShadow() -> some View {
        shadow(color: Color.black.opacity(0.06), radius: 4, x: 0, y: 2)
    }
}

// MARK: Buttons (button, .btn and .btn.ghost on the site)

extension View {
    /// The pointing-hand cursor while the pointer is over this (cursor: pointer).
    func pointerCursor(_ enabled: Bool = true) -> some View { modifier(PointerCursor(enabled: enabled)) }
}

private struct PointerCursor: ViewModifier {
    let enabled: Bool
    @State private var pushed = false
    func body(content: Content) -> some View {
        content
            .onHover { inside in
                if inside && enabled && !pushed { NSCursor.pointingHand.push(); pushed = true }
                else if !inside && pushed { NSCursor.pop(); pushed = false }
            }
            // A card that leaves the list while under the pointer must not leave the hand behind.
            .onDisappear { if pushed { NSCursor.pop(); pushed = false } }
    }
}

struct AccentButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        AccentBody(configuration: configuration)
    }
    private struct AccentBody: View {
        let configuration: Configuration
        @Environment(\.isEnabled) private var enabled
        @State private var hover = false
        var body: some View {
            configuration.label
                .font(.system(size: 13, weight: .medium))
                .padding(.horizontal, 12).padding(.vertical, 6)
                .foregroundColor(Theme.accentInk)
                .background(RoundedRectangle(cornerRadius: 6).fill(Theme.accent))
                .brightness(configuration.isPressed ? -0.06 : hover ? 0.06 : 0)
                .opacity(enabled ? 1 : 0.45)
                .contentShape(Rectangle())
                .onHover { hover = $0 }
                .pointerCursor(enabled)
        }
    }
}

struct GhostButtonStyle: ButtonStyle {
    /// Lit, like .btn.ghost.on: something that is switched on.
    var on = false
    func makeBody(configuration: Configuration) -> some View {
        GhostBody(configuration: configuration, on: on)
    }
    private struct GhostBody: View {
        let configuration: Configuration
        let on: Bool
        @Environment(\.isEnabled) private var enabled
        @State private var hover = false
        var body: some View {
            configuration.label
                .font(.system(size: 13, weight: .medium))
                .padding(.horizontal, 12).padding(.vertical, 6)
                .foregroundColor(on ? Theme.accent : Theme.ink)
                .background(RoundedRectangle(cornerRadius: 6).fill(configuration.isPressed ? Theme.line : hover ? Theme.bg : Color.clear))
                .overlay(RoundedRectangle(cornerRadius: 6).stroke(on ? Theme.accent : Theme.line))
                .opacity(enabled ? 1 : 0.45)
                .contentShape(Rectangle())
                .onHover { hover = $0 }
                .pointerCursor(enabled)
        }
    }
}

/// Buttons on the dark hero band.
struct HeroGhostButtonStyle: ButtonStyle {
    var on = false
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: 13, weight: .medium))
            .padding(.horizontal, 12).padding(.vertical, 6)
            .foregroundColor(on ? Color(hex: 0xFED7AA) : .white)
            .background(RoundedRectangle(cornerRadius: 6).fill(on ? Color(hex: 0xFB923C).opacity(0.16) : Color.white.opacity(configuration.isPressed ? 0.18 : 0.06)))
            .overlay(RoundedRectangle(cornerRadius: 6).stroke(on ? Color(hex: 0xFDBA74) : Color.white.opacity(0.35)))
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
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.ink.opacity(pressed ? 0.09 : hover ? 0.05 : 0)))
            .onHover { hover = $0 }
    }
}

/// A link in running text, like `a` on the site: the pointing-hand cursor and
/// an underline under the pointer. `color` nil keeps the text's own colour.
struct TextLinkButtonStyle: ButtonStyle {
    var color: Color? = nil
    func makeBody(configuration: Configuration) -> some View { TextLink(configuration: configuration, color: color) }
    private struct TextLink: View {
        let configuration: Configuration
        let color: Color?
        @State private var hover = false
        var body: some View {
            configuration.label
                .foregroundColor(color)
                .opacity(configuration.isPressed ? 0.7 : 1)
                .overlay(alignment: .bottom) {
                    Rectangle().frame(height: 1).foregroundColor(color ?? Theme.ink).opacity(hover ? 0.8 : 0).offset(y: 1)
                }
                .contentShape(Rectangle())
                .onHover { hover = $0 }
                .pointerCursor()
        }
    }
}

extension View {
    /// Makes a whole row clickable and lit under the pointer, while buttons and
    /// links inside it still get their own clicks (a Button can't hold buttons).
    func rowClick(enabled: Bool = true, _ action: @escaping () -> Void) -> some View {
        modifier(RowClick(enabled: enabled, action: action))
    }
}

private struct RowClick: ViewModifier {
    let enabled: Bool
    let action: () -> Void
    @State private var hover = false
    func body(content: Content) -> some View {
        content
            .contentShape(Rectangle())
            .background(RoundedRectangle(cornerRadius: 8).fill(Theme.ink.opacity(enabled && hover ? 0.05 : 0)))
            .onHover { hover = $0 }
            .onTapGesture { if enabled { action() } }
            .accessibilityAddTraits(enabled ? .isButton : [])
    }
}

/// A show's name that opens the show, and optionally a season that opens the season.
struct ShowLinks: View {
    @ObservedObject var state = AppState.shared
    let show: String
    var season: Int? = nil
    /// Text after the season (or the show), e.g. " · Pilot". Not a link.
    var code: String? = nil
    var rest: String = ""
    var font: Font = .system(size: 12)
    var showColor: Color? = nil
    var color: Color = Theme.muted
    /// False leaves the show's name out (when it's already on the line above).
    var includeShow: Bool = true

    var body: some View {
        HStack(spacing: 0) {
            if includeShow {
                Button { state.open(.show(show)) } label: { Text(show).font(font).lineLimit(1) }
                    .buttonStyle(TextLinkButtonStyle(color: showColor ?? color))
                    .help("Open \(show): all seasons")
            }
            if let season {
                if includeShow { Text(" · ").font(font).foregroundColor(color) }
                Button { state.open(.season(show, season)) } label: { Text(code ?? Fmt.seasonName(season)).font(font).lineLimit(1) }
                    .buttonStyle(TextLinkButtonStyle(color: color))
                    .help("Open \(show), \(Fmt.seasonName(season))")
            }
            if !rest.isEmpty { Text(rest).font(font).foregroundColor(color).lineLimit(1) }
        }
        .fixedSize(horizontal: false, vertical: true)
    }
}

/// A poster card that lifts under the pointer, like .poster-card on the site.
struct LiftButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View { Lift(configuration: configuration) }
    private struct Lift: View {
        let configuration: Configuration
        @State private var hover = false
        var body: some View {
            configuration.label
                .offset(y: hover ? -2 : 0)
                .opacity(configuration.isPressed ? 0.85 : 1)
                .animation(.easeOut(duration: 0.15), value: hover)
                .contentShape(Rectangle())
                .onHover { hover = $0 }
        }
    }
}

// MARK: Building blocks

/// .panel and .card on the site.
struct Card<Content: View>: View {
    var padding: CGFloat = 16
    @ViewBuilder let content: () -> Content
    var body: some View {
        VStack(alignment: .leading, spacing: 10, content: content)
            .padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(RoundedRectangle(cornerRadius: 14).fill(Theme.panel).cardShadow())
            .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.line))
    }
}

/// h2 on the site: a heading with an optional note and link on the right.
struct SectionTitle: View {
    let text: String
    var note: String = ""
    var more: String = ""
    var action: (() -> Void)? = nil
    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Text(text).font(.system(size: 17, weight: .semibold)).foregroundColor(Theme.ink)
            if !note.isEmpty { Text(note).font(.system(size: 13)).foregroundColor(Theme.muted) }
            Spacer(minLength: 0)
            if let action, !more.isEmpty {
                Button(more + " →", action: action).buttonStyle(.plain).font(.system(size: 13)).foregroundColor(Theme.accent)
            }
        }
    }
}

struct PageTitle<Trailing: View>: View {
    let title: String
    var subtitle: String = ""
    /// Makes the subtitle a link (e.g. a season page's show name).
    var subtitleAction: (() -> Void)? = nil
    var subtitleHelp: String = ""
    @ViewBuilder var trailing: () -> Trailing
    var body: some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 3) {
                Text(title).font(.system(size: 26, weight: .bold)).foregroundColor(Theme.ink)
                if !subtitle.isEmpty {
                    if let subtitleAction {
                        Button(action: subtitleAction) {
                            Text(subtitle).font(.system(size: 15, weight: .semibold))
                        }
                        .buttonStyle(TextLinkButtonStyle(color: Theme.accent))
                        .help(subtitleHelp)
                    } else {
                        Text(subtitle).font(.system(size: 13)).foregroundColor(Theme.muted)
                    }
                }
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

/// Filter pills, like nav.pills on the site: the chosen one is solid ink.
struct Pills: View {
    let options: [(String, String)] // (value, label)
    @Binding var selection: String
    var body: some View {
        HStack(spacing: 6) {
            ForEach(options, id: \.0) { value, label in
                PillButton(label: label, on: selection == value) { selection = value }
            }
        }
    }
}

struct PillButton: View {
    let label: String
    let on: Bool
    var small = false
    let action: () -> Void
    @State private var hover = false
    var body: some View {
        Button(action: action) {
            Text(label)
                .font(.system(size: small ? 12 : 13, weight: .medium))
                .padding(.horizontal, small ? 10 : 12).padding(.vertical, small ? 3 : 5)
                .foregroundColor(on ? Theme.panel : Theme.ink)
                .background(Capsule().fill(on ? Theme.ink : hover ? Theme.bg : Theme.panel))
                .overlay(Capsule().stroke(on ? Theme.ink : Theme.line))
                .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .onHover { hover = $0 }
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

/// .empty on the site: what's missing, in words, and what to do.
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

/// A short note after doing something, like the site's flash line.
struct FlashLine: View {
    let text: String
    var bad = false
    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: bad ? "exclamationmark.circle.fill" : "checkmark.circle.fill")
                .foregroundColor(bad ? Theme.bad : Theme.ok)
            Text(text).font(.system(size: 13)).foregroundColor(Theme.ink).fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14).padding(.vertical, 10)
        .background(RoundedRectangle(cornerRadius: 10).fill((bad ? Theme.bad : Theme.ok).opacity(0.10)))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke((bad ? Theme.bad : Theme.ok).opacity(0.35)))
    }
}

/// Whether a page is reloading, and when it last loaded. Loaded passes it
/// down so a RefreshButton can show a spinner and "Updated 3:42 PM".
struct LoadStatus: Equatable {
    var loading = false
    var updated: Date?
}

private struct LoadStatusKey: EnvironmentKey {
    static let defaultValue = LoadStatus()
}

extension EnvironmentValues {
    var loadStatus: LoadStatus {
        get { self[LoadStatusKey.self] }
        set { self[LoadStatusKey.self] = newValue }
    }
}

/// A plain Refresh button: spins while loading, says when it last loaded,
/// and answers ⌘R.
struct RefreshButton: View {
    let reload: () -> Void
    @Environment(\.loadStatus) private var status

    var body: some View {
        HStack(spacing: 10) {
            if let at = status.updated, !status.loading {
                Text("Updated " + at.formatted(date: .omitted, time: .shortened))
                    .font(.system(size: 12)).foregroundStyle(Theme.muted)
            }
            Button { reload() } label: {
                HStack(spacing: 6) {
                    if status.loading {
                        ProgressView().controlSize(.small)
                    } else {
                        Image(systemName: "arrow.clockwise")
                    }
                    Text(status.loading ? "Refreshing…" : "Refresh")
                }
            }
            .buttonStyle(AccentButtonStyle())
            .keyboardShortcut("r", modifiers: .command)
            .disabled(status.loading)
            .help("Load the latest (⌘R)")
        }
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
    @State private var status = LoadStatus()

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
        .environment(\.loadStatus, status)
        .task(id: key + "#\(again)") {
            if shownKey != key { value = nil; shownKey = key }
            problem = nil
            status.loading = true
            defer { status.loading = false }
            do {
                value = try await load()
                status.updated = Date()
            } catch is CancellationError {
            } catch APIError.signIn {
            } catch {
                if (error as NSError).code == NSURLErrorCancelled { return }
                if value == nil { problem = error.localizedDescription }
            }
        }
    }
}

/// A poster from the server (site paths such as /art/plex/123). Without a
/// picture it shows the title's first letter on the kind's colour, as the
/// site does.
struct Poster: View {
    let path: String?
    var width: CGFloat = 120
    var symbol = "film"
    var initial: String = ""
    var tint: Color = Theme.muted
    @State private var image: NSImage?

    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 10).fill(initial.isEmpty ? Theme.raised : tint.opacity(0.22))
            if let image {
                Image(nsImage: image).resizable().aspectRatio(contentMode: .fill)
            } else if !initial.isEmpty {
                Text(initial).font(.system(size: width / 3, weight: .bold)).foregroundColor(tint)
            } else {
                Image(systemName: symbol).font(.system(size: width / 4)).foregroundColor(Theme.muted.opacity(0.6))
            }
        }
        .frame(width: width, height: width * 1.5)
        .clipShape(RoundedRectangle(cornerRadius: 10))
        .overlay(RoundedRectangle(cornerRadius: 10).stroke(Theme.line.opacity(0.6)))
        .cardShadow()
        .task(id: path ?? "") {
            guard let path, !path.isEmpty else { image = nil; return }
            image = ImageStore.shared.cached(path)
            if image == nil { image = await ImageStore.shared.image(path) }
        }
    }
}

/// The first letter of a title, for a poster with no picture.
func initialOf(_ s: String) -> String {
    let t = s.hasPrefix("The ") ? String(s.dropFirst(4)) : s
    return t.first.map { String($0).uppercased() } ?? "?"
}

// MARK: The hero band (title and show pages)

/// The dark band at the top of a title or show page: the poster, blurred
/// behind, and the poster itself beside the title. Like .hero on the site.
struct Hero<Body: View>: View {
    let poster: String?
    var symbol = "film"
    @ViewBuilder let content: () -> Body
    @State private var image: NSImage?

    var body: some View {
        HStack(alignment: .bottom, spacing: 24) {
            if poster?.isEmpty == false {
                Poster(path: poster, width: 168, symbol: symbol)
                    .shadow(color: .black.opacity(0.5), radius: 15, x: 0, y: 10)
            }
            VStack(alignment: .leading, spacing: 8, content: content)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(.horizontal, 24).padding(.top, 32).padding(.bottom, 24)
        .frame(maxWidth: .infinity, minHeight: 260, alignment: .bottomLeading)
        .foregroundColor(Theme.heroInk)
        .background(
            ZStack {
                if let image {
                    Image(nsImage: image).resizable().aspectRatio(contentMode: .fill)
                        .blur(radius: 28).saturation(1.3).opacity(0.75).scaleEffect(1.15)
                } else {
                    LinearGradient(colors: [Color(hex: 0x26211C), Theme.heroBG], startPoint: .topLeading, endPoint: .bottomTrailing)
                }
                LinearGradient(stops: [.init(color: Color(hex: 0x0C0C0B).opacity(0.92), location: 0),
                                       .init(color: Color(hex: 0x0C0C0B).opacity(0.7), location: 0.55),
                                       .init(color: Color(hex: 0x0C0C0B).opacity(0.45), location: 1)],
                               startPoint: .leading, endPoint: .trailing)
                LinearGradient(colors: [Color(hex: 0x0C0C0B).opacity(0.6), .clear], startPoint: .bottom, endPoint: .center)
            }
            .background(Theme.heroBG)
            .clipped()
        )
        .clipShape(RoundedRectangle(cornerRadius: 14))
        .cardShadow()
        .environment(\.colorScheme, .dark)
        .task(id: poster ?? "") {
            guard let poster, !poster.isEmpty else { image = nil; return }
            image = ImageStore.shared.cached(poster)
            if image == nil { image = await ImageStore.shared.image(poster) }
        }
    }
}

/// A chip on the hero band.
struct Chip: View {
    let text: String
    var fill: Color? = nil
    var ink: Color = Theme.heroInk
    var body: some View {
        Text(text)
            .font(.system(size: 12, weight: fill == nil ? .regular : .bold))
            .padding(.horizontal, 10).padding(.vertical, 3)
            .foregroundColor(ink)
            .background(Capsule().fill(fill ?? Color.white.opacity(0.12)))
            .overlay(Capsule().stroke(fill == nil ? Color.white.opacity(0.16) : Color.clear))
    }
}

/// Ten stars, like the rating card on the site. Clicking a star rates.
struct StarRow: View {
    let rating: Double
    var size: CGFloat = 22
    let rate: (Int) -> Void
    @State private var hover: Int?

    var body: some View {
        HStack(spacing: 1) {
            ForEach(1...10, id: \.self) { n in
                Button { rate(n) } label: {
                    Image(systemName: "star.fill")
                        .font(.system(size: size))
                        .foregroundColor(lit(n) ? Theme.star : Theme.line)
                }
                .buttonStyle(.plain)
                .onHover { inside in
                    if inside { hover = n } else if hover == n { hover = nil }
                }
                .help("Rate \(n) of 10")
                .accessibilityLabel("Rate \(n) of 10")
            }
        }
    }

    private func lit(_ n: Int) -> Bool {
        if let hover { return n <= hover }
        return Double(n) <= rating
    }
}

// MARK: Words for numbers and times

enum Fmt {
    /// "1 play", "2,310 plays".
    static func plural(_ n: Int?, _ one: String) -> String {
        count(n) + " " + one + ((n ?? 0) == 1 ? "" : "s")
    }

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

    /// `date` inside a sentence: "today at 20:20", not "Today at 20:20".
    static func dateIn(_ unix: Int?) -> String {
        let s = date(unix)
        for w in ["Today", "Yesterday", "Tomorrow"] where s.hasPrefix(w) { return s.prefix(1).lowercased() + s.dropFirst() }
        return s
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
