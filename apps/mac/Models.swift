import Foundation

// The JSON the server sends. Keys are decoded with .convertFromSnakeCase, and
// almost everything is optional: Go sends null for empty lists and leaves
// out empty fields.

struct Person: Decodable, Hashable {
    let name: String
    let display: String?
    let plays: Int?
    var shown: String { (display?.isEmpty == false ? display : nil) ?? name }
}

struct Me: Decodable {
    let people: [Person]?
    let `default`: String?
    let version: String?
    let hidden: [String]? // sections hidden on Appearance
    let names: [Person]? // every name chosen on Settings, People: name is the own name in lower case
    let can: [String]? // what the person may do; null is nothing
    let saysCan: Bool // false from an older server, which doesn't send it

    private enum Key: String, CodingKey { case people, `default`, version, hidden, names, can }
    init(from d: Decoder) throws {
        let c = try d.container(keyedBy: Key.self)
        people = try c.decodeIfPresent([Person].self, forKey: .people)
        `default` = try c.decodeIfPresent(String.self, forKey: .default)
        version = try c.decodeIfPresent(String.self, forKey: .version)
        hidden = try c.decodeIfPresent([String].self, forKey: .hidden)
        names = try c.decodeIfPresent([Person].self, forKey: .names)
        can = try c.decodeIfPresent([String].self, forKey: .can)
        saysCan = c.contains(.can)
    }
}

/// GET /api/sections and POST /sections.
struct SectionsReply: Decodable {
    let hidden: [String]?
}

struct NameCount: Decodable, Hashable {
    let name: String
    let count: Int?
    let last: Int?
}

struct YearCount: Decodable, Hashable {
    let year: Int
    let plays: Int?
}

struct Stats: Decodable {
    let plays: Int?
    let movies: Int?
    let episodes: Int?
    let shows: Int?
    let seconds: Int?
    let tracks: Int?
    let thisYear: Int?
    let years: [YearCount]?
    let topShows: [NameCount]?
    let topMovies: [NameCount]?
    let rewatched: [NameCount]?
}

struct NextEpisode: Decodable, Hashable {
    let show: String
    let season: Int
    let episode: Int
    let title: String?
    let more: Int?
    let lastWatched: Int?
    let added: Int?
    var key: String { "\(show)|\(season)|\(episode)" }
}

struct NextMovie: Decodable, Hashable {
    let title: String
    let year: Int?
    let series: String?
    let kind: String?
    let after: String?
}

struct ComingSoon: Decodable, Hashable {
    let kind: String
    let title: String
    let detail: String?
    let what: String?
    let at: Int
    let here: Bool?
    let from: String?
    let season: Int?
    let episode: Int?
    let dateOnly: Bool?

    var aired: Bool { TimeInterval(at) <= Date().timeIntervalSince1970 }
    /// "Aired, ready to watch" on the site: an episode that is out and in Plex.
    var readyToWatch: Bool { kind == "episode" && aired && here == true }
}

struct UpNext: Decodable {
    let user: String?
    let episodes: [NextEpisode]?
    let movies: [NextMovie]?
    let comingSoon: [ComingSoon]?
    let comingSoonPending: Bool?
    let comingSoonProblem: String?
}

struct Media: Decodable, Hashable {
    let id: Int?
    let kind: String
    let title: String
    let year: Int?
    let showTitle: String?
    let album: String?
    let season: Int?
    let episode: Int?
    let durationS: Int?

    var isEpisode: Bool { kind == "episode" }
    var isMovie: Bool { kind == "movie" }
    var episodeCode: String { String(format: "S%02dE%02d", season ?? 0, episode ?? 0) }

    /// The main line to show, like Media.Display on the server.
    var headline: String {
        switch kind {
        case "episode": return showTitle ?? title
        case "track": return showTitle.map { "\($0) · \(title)" } ?? title
        default: return year.map { "\(title) (\($0))" } ?? title
        }
    }
    /// The second line: the episode's code and name, or the album.
    var subline: String {
        switch kind {
        case "episode": return "\(episodeCode) · \(title)"
        case "track": return album ?? "Music"
        default: return "Movie"
        }
    }
    /// Whether a native title page can show it.
    var hasTitlePage: Bool { (isMovie || isEpisode) && (id ?? 0) > 0 }
}

struct PlayRow: Decodable, Hashable, Identifiable {
    let id: Int
    let watchedAt: Int
    let user: String
    let source: String?
    let player: String?
    let product: String?
    let `private`: Bool?
    let media: Media
}

struct HistoryPage: Decodable {
    let items: [PlayRow]?
    let next: String?
}

struct NowPlayingRow: Decodable, Hashable, Identifiable {
    let key: String
    let user: String
    let state: String
    let progress: Double?
    let updatedAt: Int?
    let player: String?
    let product: String?
    let source: String?
    let media: Media
    let display: String?
    let counted: Bool?
    let finishAt: Double?
    let canStop: Bool?
    var id: String { key }
}

struct NowPlayingList: Decodable {
    let items: [NowPlayingRow]?
}

struct RecWhy: Decodable, Hashable {
    let t: String
}

struct Rec: Decodable, Hashable, Identifiable {
    let id: Int
    let kind: String
    let title: String
    let year: Int?
    let reason: String?
    let inPlex: Bool?
    let providers: [String]?
    let overview: String?
    let because: [RecWhy]?
    let tmdbRating: Double?
    let imdbRating: Double?
    let rt: String?
    let provider: String?
    let imdb: String?
    let tmdb: Int?
    let tvdb: Int?
    /// The Radarr or Sonarr it was added to, if it was.
    let addedTo: String?
    let onWatchlist: Bool?
}

struct RecList: Decodable {
    let user: String?
    let items: [Rec]?
    /// Radarr and Sonarr instances a card can add to, the default first.
    let addTo: RecAddTo?
    /// Whether Seerr is set up, so cards can offer Request.
    let seerr: Bool?
}

struct RecAddTo: Decodable {
    let movie: [String]?
    let show: [String]?
}


struct CastMember: Decodable, Hashable {
    let name: String
    let role: String?
}

struct InfoLink: Decodable, Hashable {
    let name: String
    let url: String
}

struct LibraryEntry: Decodable, Hashable {
    let `where`: String
    let note: String?
    let url: String?
}

/// A title's auto-delete choice (info.autodelete), there when Sonarr or
/// Radarr has the title.
struct TitleDelete: Decodable {
    let on: Bool
    let people: [String]
    let defaultWait: Int?
    let rules: [TitleDeleteRule]
}

struct TitleDeleteRule: Decodable, Hashable {
    let instance: String
    let arrId: Int
    let kind: String
    let enabled: Bool
    let wholeSeries: Bool?
    let users: [String]
    let waitMinutes: Int
}

struct TitleInfo: Decodable {
    let summary: String?
    let tagline: String?
    let genres: [String]?
    let cast: [String]?
    let minutes: Int?
    let released: String?
    let rated: String?
    let studio: String?
    let poster: String?
    let from: String?
    let people: [CastMember]?
    let crew: [String]?
    let network: String?
    let status: String?
    let seasons: Int?
    let episodes: Int?
    let nextAir: String?
    let nextName: String?
    let score: Double?
    let votes: Int?
    let trailer: String?
    let homepage: String?
    let links: [InfoLink]?
    let library: [LibraryEntry]?
    let autodelete: TitleDelete?
}

/// A rating; the server sends these with Go's field names.
struct UserRating: Decodable, Hashable {
    let user: String
    let rating: Double
    let at: Int?
    enum CodingKeys: String, CodingKey { case user = "User", rating = "Rating", at = "At" }
}

struct TitleDetail: Decodable {
    let media: Media
    let user: String?
    let plays: [PlayRow]?
    let ratings: [UserRating]?
    let info: TitleInfo?
    let canMark: Bool?
}

struct SeasonRow: Decodable, Hashable {
    let number: Int
    let total: Int
    let watched: Int
    let plays: Int?
    let last: Int?
}

struct EpisodeRow: Decodable, Hashable {
    let season: Int
    let number: Int
    let title: String?
    let released: String?
    let mediaId: Int?
    let plays: Int
    let last: Int?
    let aired: Bool
}

struct ShowDetail: Decodable {
    let show: String
    let user: String?
    let seasons: [SeasonRow]?
    let info: TitleInfo?
    let ratings: [UserRating]?
    let season: Int?
    let episodes: [EpisodeRow]?
    let watched: Int?
    let total: Int?
    let plays: Int?
    let last: Int?
    /// Whether `user` dropped the show. Nil from servers older than Drop show.
    let dropped: Bool?
}

/// POST /api/show/drop's answer.
struct DropReply: Decodable {
    let ok: Bool?
    let dropped: Bool
    let message: String?
}

/// What Mark as watched would do. Go's field names, no JSON tags.
struct MarkPlan: Decodable {
    let title: String?
    let user: String?
    let here: Int?
    let already: Int?
    let unaired: Int?
    let noDate: Int?
    let services: [String]?
    let notSent: String?
    let `private`: Int?
    let plex: Int?
    let plexNote: String?
    let first: String?
    let last: String?
    enum CodingKeys: String, CodingKey {
        case title = "Title", user = "User", here = "Here", already = "Already", unaired = "Unaired"
        case noDate = "NoDate", services = "Services", notSent = "NotSent", `private` = "Private"
        case plex = "Plex", plexNote = "PlexNote", first = "First", last = "Last"
    }
}

struct MarkPlanReply: Decodable {
    let plan: MarkPlan
    let nothing: Bool?
}

struct OKReply: Decodable {
    let ok: Bool?
    let message: String?
    let stopped: Bool?
}

struct ErrorReply: Decodable {
    let error: String
}

/// What Mark as unwatched would remove (/api/unmark/plan).
struct UnmarkPlan: Decodable {
    let title: String?
    let user: String?
    let plays: Int?
    let items: Int?
    let first: String?
    let last: String?
}

/// The answer to rating a title (POST /title/{id}/rate, asking for JSON).
struct RateReply: Decodable {
    let ok: Bool?
    let rating: Double?
    let sentTo: [String]?
    let message: String?
}

/// "Office TV · Plezy": the device, and the player app when Plex named one
/// that isn't the device's own name.
func playerLabel(_ player: String?, _ product: String?) -> String? {
    let p = player ?? "", app = product ?? ""
    if app.isEmpty || app.caseInsensitiveCompare(p) == .orderedSame { return p.isEmpty ? nil : p }
    return p.isEmpty ? app : p + " · " + app
}
