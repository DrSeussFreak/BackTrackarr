import SwiftUI

// The Calendar tab: GET /calendar as JSON. Prev/Next/Today/Month/Week are
// the website's own links; the app reads their query and loads that.

struct CalItem: Decodable, Hashable {
    let kind: String
    let title: String
    let detail: String?
    let what: String?
    let at: Int?
    let here: Bool?
    let from: String?
    let season: Int?
    let episode: Int?
    let dateOnly: Bool?
    let mine: Bool?
    let url: String?
}

struct CalDay: Decodable, Hashable {
    let date: String
    let inMonth: Bool?
    let today: Bool?
    let items: [CalItem]?

    /// The calendar day, read from the date part only: the server's time
    /// zone may differ from this Mac's.
    var day: Date? { CalDay.ymd.date(from: String(date.prefix(10))) }
    static let ymd: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd"
        return f
    }()
}

/// POST /calendar/link answers with the new link (newer servers).
struct CalLinkReply: Decodable {
    let ok: Bool?
    let message: String?
    let url: String?
}

struct CalendarPage: Decodable {
    let title: String?
    let view: String?
    let label: String?
    let days: [CalDay]?
    let shown: Int?
    let problem: String?
    let noArr: Bool?
    let mineOnly: Bool?
    let prev: String?
    let next: String?
    let today: String?
    let month: String?
    let week: String?
    let hasFeed: Bool?
}

struct CalendarView: View {
    @ObservedObject var state = AppState.shared
    /// The query the website's links carry (view, date, mine…).
    @AppStorage("calendarView") private var savedView = "month"
    @AppStorage("calendarMine") private var savedMine = false
    @State private var query: [(String, String?)]? = nil
    @State private var ask: Confirm?
    /// A new calendar link, shown once.
    @State private var feed: String?

    private var current: [(String, String?)] {
        query ?? [("view", savedView), ("mine", savedMine ? "1" : nil)]
    }

    var body: some View {
        PageLoaded(path: "/calendar", query: current + [("user", state.userParam(everyone: nil))]) { (p: CalendarPage, reload) in
            content(p, reload)
        }
        .confirm($ask)
        .alert("Your calendar link", isPresented: Binding(get: { feed != nil }, set: { if !$0 { feed = nil } })) {
            Button("Copy link") {
                NSPasteboard.general.clearContents()
                NSPasteboard.general.setString(feed ?? "", forType: .string)
                state.say("Copied. Paste it into your calendar app as a subscription.")
            }
            Button("Close", role: .cancel) {}
        } message: {
            Text((feed ?? "") + "\n\nAdd it to your phone or computer calendar as a subscription. It's shown only now: keep it private, anyone with it can see your calendar.")
        }
    }

    /// Makes a new private calendar link and shows it. An older server only
    /// shows it on its web page, so that opens instead.
    private func makeLink(_ reload: @escaping () -> Void) {
        Task {
            do {
                let r: CalLinkReply = try await API.shared.post("/calendar/link", form: [])
                if let u = r.url, !u.isEmpty { feed = u; reload() } else { state.open(.page("/calendar")) }
            } catch APIError.badReply {
                state.open(.page("/calendar"))
            } catch APIError.signIn {
            } catch {
                state.say(error.localizedDescription, bad: true)
            }
        }
    }

    /// Follows one of the website's calendar links.
    private func go(_ link: String?) {
        guard let link, let c = URLComponents(string: link) else { return }
        let items = (c.queryItems ?? []).filter { $0.name != "user" }.map { ($0.name, $0.value) }
        query = items
        savedView = (items.first(where: { $0.0 == "view" })?.1 ?? nil) ?? "month"
        savedMine = items.contains { $0.0 == "mine" && $0.1 == "1" }
    }

    private func toggleMine(_ p: CalendarPage) {
        var q = current.filter { $0.0 != "mine" }
        if p.mineOnly != true { q.append(("mine", "1")) }
        savedMine = p.mineOnly != true
        query = q
    }

    @ViewBuilder private func content(_ p: CalendarPage, _ reload: @escaping () -> Void) -> some View {
        let week = p.view == "week"
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                HStack(spacing: 8) {
                    Text(p.label ?? "Calendar").font(.system(size: 26, weight: .bold))
                    Spacer()
                    Button { go(p.prev) } label: { Image(systemName: "chevron.left") }
                        .buttonStyle(GhostButtonStyle()).help("Earlier").keyboardShortcut(.leftArrow, modifiers: [.command])
                    Button("Today") { go(p.today) }.buttonStyle(GhostButtonStyle())
                    Button { go(p.next) } label: { Image(systemName: "chevron.right") }
                        .buttonStyle(GhostButtonStyle()).help("Later").keyboardShortcut(.rightArrow, modifiers: [.command])
                    HStack(spacing: 4) {
                        PillButton(label: "Month", on: !week, small: true) { go(p.month) }
                        PillButton(label: "Week", on: week, small: true) { go(p.week) }
                    }
                    Button(p.mineOnly == true ? "★ Only mine" : "☆ Only mine") { toggleMine(p) }
                        .buttonStyle(GhostButtonStyle(on: p.mineOnly == true))
                        .help("Only shows you watch and titles on your watchlist")
                    Menu("📅 Add to my calendar") {
                        Button(p.hasFeed == true ? "Make a new link…" : "Get my calendar link…") {
                            if p.hasFeed == true {
                                ask = Confirm(title: "Make a new calendar link?", message: "The old link stops working, so calendars using it stop updating until you add the new one.", button: "Make new link") { makeLink(reload) }
                            } else { makeLink(reload) }
                        }
                        if p.hasFeed == true {
                            Button("Turn the link off…") {
                                ask = Confirm(title: "Turn the calendar link off?", message: "Calendars using it stop updating.", button: "Turn off") {
                                    Task { if await state.perform("/calendar/link/off", []) { reload() } }
                                }
                            }
                        }
                    }
                    .menuStyle(.borderlessButton).fixedSize()
                    .help("A private link your phone or computer calendar can subscribe to. The link is shown once.")
                }
                if let problem = p.problem, !problem.isEmpty { FlashLine(text: problem, bad: true) }
                if p.noArr == true {
                    Card {
                        EmptyNote(icon: "calendar", text: "Connect Sonarr or Radarr to fill the calendar. Upcoming episodes come from Sonarr and movie releases from Radarr.")
                        Button("Open Setup") { state.select(.page("/setup")) }.buttonStyle(AccentButtonStyle())
                    }
                } else {
                    grid(p.days ?? [], week: week)
                    if (p.shown ?? 0) == 0 {
                        Card {
                            EmptyNote(icon: "calendar", text: "Nothing \(p.mineOnly == true ? "you follow " : "")comes out in this \(week ? "week" : "month").")
                            if p.mineOnly == true { Button("Show everything") { toggleMine(p) }.buttonStyle(GhostButtonStyle()) }
                        }
                    }
                    HStack(spacing: 10) {
                        Tag(text: "Episode", color: Theme.episode)
                        Tag(text: "Movie release", color: Theme.movie)
                        Tag(text: "★ you follow it", color: Theme.accent)
                        Text("From Sonarr and Radarr.").font(.system(size: 12)).foregroundColor(Theme.muted)
                    }
                }
            }
            .padding(.horizontal, 24).padding(.vertical, 20)
            .frame(maxWidth: 1300, alignment: .leading)
            .frame(maxWidth: .infinity)
        }
    }

    private func grid(_ days: [CalDay], week: Bool) -> some View {
        let cols = Array(repeating: GridItem(.flexible(minimum: 90), spacing: 6, alignment: .top), count: 7)
        let names: [String] = days.prefix(7).map { d in d.day.map { CalendarView.dow.string(from: $0) } ?? "" }
        return VStack(spacing: 6) {
            LazyVGrid(columns: cols, spacing: 6) {
                ForEach(Array(names.enumerated()), id: \.offset) { _, n in
                    Text(n).font(.system(size: 12, weight: .semibold)).foregroundColor(Theme.muted).frame(maxWidth: .infinity)
                }
            }
            LazyVGrid(columns: cols, spacing: 6) {
                ForEach(days, id: \.date) { d in DayCell(day: d, week: week) }
            }
        }
    }

    static let dow: DateFormatter = { let f = DateFormatter(); f.setLocalizedDateFormatFromTemplate("EEE"); return f }()
}

private struct DayCell: View {
    @ObservedObject var state = AppState.shared
    let day: CalDay
    let week: Bool

    private static let num: DateFormatter = { let f = DateFormatter(); f.dateFormat = "d"; return f }()
    private static let mon: DateFormatter = { let f = DateFormatter(); f.setLocalizedDateFormatFromTemplate("MMM"); return f }()

    var body: some View {
        let items = day.items ?? []
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 4) {
                if let d = day.day {
                    Text(DayCell.num.string(from: d)).font(.system(size: 13, weight: day.today == true ? .bold : .medium))
                    if week || DayCell.num.string(from: d) == "1" {
                        Text(DayCell.mon.string(from: d)).font(.system(size: 11)).foregroundColor(Theme.muted)
                    }
                }
                if day.today == true { Tag(text: "today", color: Theme.accent) }
                Spacer(minLength: 0)
            }
            ForEach(Array(items.enumerated()), id: \.offset) { _, it in
                Button { open(it) } label: { ItemChip(item: it, week: week) }
                    .buttonStyle(.plain).pointerCursor()
                    .help("\(it.title) \(it.detail ?? "")\(it.kind == "movie" ? " · " + (it.what ?? "") : "") · from \(it.from ?? "")")
            }
            Spacer(minLength: 0)
        }
        .padding(6)
        .frame(maxWidth: .infinity, minHeight: week ? 320 : 96, alignment: .topLeading)
        .background(RoundedRectangle(cornerRadius: 8).fill(day.inMonth == false ? Theme.bg : Theme.panel))
        .overlay(RoundedRectangle(cornerRadius: 8).stroke(day.today == true ? Theme.accent : Theme.line, lineWidth: day.today == true ? 2 : 1))
        .opacity(day.inMonth == false ? 0.6 : 1)
    }

    private func open(_ it: CalItem) {
        if it.kind == "episode", let s = it.season, s > 0 { state.open(.season(it.title, s)); return }
        if let u = it.url, !u.isEmpty { state.openSite(u); return }
        if it.kind == "episode" { state.open(.show(it.title)) }
    }
}

private struct ItemChip: View {
    let item: CalItem
    let week: Bool
    var body: some View {
        let color = item.kind == "episode" ? Theme.episode : Theme.movie
        VStack(alignment: .leading, spacing: 1) {
            Text((item.mine == true ? "★ " : "") + item.title).font(.system(size: 11, weight: .semibold)).lineLimit(week ? 3 : 1)
            Text(sub).font(.system(size: 10)).foregroundColor(Theme.muted).lineLimit(1)
        }
        .padding(.horizontal, 5).padding(.vertical, 3)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 5).fill(color.opacity(item.here == true ? 0.22 : 0.12)))
        .overlay(alignment: .leading) { Rectangle().fill(item.mine == true ? Theme.accent : color).frame(width: 3) }
        .clipShape(RoundedRectangle(cornerRadius: 5))
    }

    private var sub: String {
        var s: String
        if item.kind == "episode" {
            s = String(format: "S%02dE%02d", item.season ?? 0, item.episode ?? 0)
            if item.dateOnly != true, let at = item.at, at > 0 { s += " · " + Fmt.time(at) }
        } else {
            s = item.what ?? ""
        }
        if item.here == true { s += " · ✓ ready" }
        return s
    }
}
