<p align="center"><img src="internal/web/static/logo.svg" alt="BackTrackarr logo" width="180"></p>

# BackTrackarr

A complete, self-hosted home for everything you watch, listen to and read. It
records every play from Plex and your streaming services and keeps it for
decades on your own server, with the history, the features and who can see
what under your control. It can also send each play on to other services, or
to anything that accepts Plex webhooks.

- **Small footprint:** one static Go binary on distroless (~20 MB image). It
  uses about 15–50 MB of RAM and almost no CPU when idle.
- **Long-term storage:** SQLite in WAL mode, with a pure-Go driver (no CGO).
  Compressed snapshots go to `/data/backups` daily, and you can export
  everything as NDJSON.
- **Delivery that survives outages:** every outgoing event goes into a
  durable per-service queue. Events are delivered in order, retried with
  backoff, and rate-limited for Trakt. If a service is down for a day,
  nothing is lost: completed plays are sent later as history entries with
  the original timestamp.

## Install

Docker, Docker Compose, Portainer, Linux (systemd) and Windows are all
covered step by step in **[docs/INSTALL.md](docs/INSTALL.md)**. Every setting is
explained as a question to answer in **[docs/CONFIG.md](docs/CONFIG.md)**. The quickest
way:

```bash
git clone https://github.com/DrSeussFreak/BackTrackarr.git && cd BackTrackarr
cp .env.example .env    # then edit it
docker compose up -d
```

Open `http://<host>:8787`. Then go to **Sync**:

1. **Plex.** Copy the webhook URL into Plex under *Settings → Webhooks*.
   This needs Plex Pass. Without Plex Pass, set `PLEX_URL`, `PLEX_TOKEN` and
   `PLEX_POLL_SECONDS=10` instead.
2. **Trakt / Simkl.** Click **Connect** and enter the code shown on the
   service's site.
3. **Back-fill.** Click **Import Plex watch history**, and/or **Import Trakt
   history**. Then use **Push history** to send your full history to each
   service.
4. **Streaming services.** See the **Streaming** page (below).

## Sign-in, two-step verification and passkeys

Set `ADMIN_PASSWORD` and BackTrackarr asks you to sign in. Then turn on more
protection on the **Security** page:

- **Authenticator app (TOTP).** After the password, enter a 6-digit code
  from 1Password, Google or Microsoft Authenticator, Authy, Bitwarden or a
  similar app. Scan the QR code to set it up. Each code works once.
- **Passkeys.** Sign in with Face ID, Touch ID, Windows Hello, your phone
  or a security key. A passkey works on its own, or as the second step
  after the password. With a passkey you don't even need a password.
- **Recovery codes.** Ten one-time codes, made when you add your first
  second factor and shown once.
- **API tokens** for scripts. With two-step sign-in on, the password alone
  no longer opens `/api/…` (old HTTP basic auth stops working there). Use
  `Authorization: Bearer <token>`. Webhook and scrobble URLs keep using
  their own token in the URL.
- **Sessions.** See where you're signed in and sign out other devices.
  Sign-ins last `SESSION_DAYS` days from the last visit.

Repeated wrong passwords or codes lock that address out for 15 minutes.

**Passkeys need HTTPS on a domain name.** Browsers only allow passkeys on a
secure address like `https://backtrackarr.example.com`, or on `localhost`.
They don't work on `http://192.168.x.x`, where you can use the
authenticator app instead. Put BackTrackarr behind a reverse proxy with a
certificate (Caddy, Nginx Proxy Manager, Traefik, a Cloudflare tunnel…).
Set `TRUST_PROXY=true` so it sees the real client address and HTTPS. A
passkey belongs to the address it was made on, so sign in at that same
address.

**Locked out?** Lost your authenticator and every recovery code? Start
BackTrackarr once with `AUTH_RESET=true`. That removes two-step sign-in and
passkeys. Sign in with the password, set it back to `false`, and set up
again. Anyone who can change BackTrackarr's settings can already read its
database, so this gives nothing away.

## Why SQLite, and how big it gets

SQLite is the right database here even at many gigabytes. It handles
databases up to 281 TB, and multi-GB files are routine for it. What matters
for speed is indexes, not file size. Every page here uses an index: history
uses keyset pagination, so paging back to 1998 is as fast as loading today,
and the dashboard's totals are cached.

Postgres or MySQL would only help with things this app doesn't do: many
programs writing at once over a network, or several BackTrackarr copies
sharing one database. The cost would be a second container, 50–100 MB more
RAM, and harder backups.

Rough sizes:

- **Watch history:** 50 years of heavy use (400k plays) is about 45 MB.
- **Library archive:** compressed full metadata is a few KB per item, so a
  large Plex library (50k movies and episodes, with music) is a few hundred
  MB to a couple of GB, growing slowly as versions are kept.

**At 5 GB or more, mind the disk space for backups.** Each daily snapshot is
a full copy, so every backup is compressed before it is encrypted (zstd for
`.btbak` and plain backups, LZMA2 for standard `.7z` ones, typically 3–8×
smaller), and saved lookups that BackTrackarr can fetch again (TMDB, OMDb,
Comic Vine and Google Books details, AI model lists) are left out of the
copy. Backups made before compression are shrunk once, a few minutes after
the update starts (or with **Compress older backups** on Health): each is
rewritten, checked, and only then replaces the original, keeping its date.
`BACKUP_KEEP` controls how many are kept. Memory use
doesn't grow with the file: SQLite reads pages from disk. In a small
container (the image's default) each of its 8 database connections keeps a
2 MB page cache; with `GOMEMLIMIT` at 512MiB or more the caches are bigger.

## Streaming services (Netflix, Disney+, Hulu, Prime Video…)

None of the big streaming services offers a public API for your watch
history, so there's no account to connect. The **Streaming** page offers
four ways in instead. Use any or all of them; duplicates are dropped.

1. **History exports.** Upload or drop in a folder:
   - Netflix's *Viewing activity* download (`NetflixViewingHistory.csv`), or
     the fuller `ViewingActivity.csv` from *Download your personal
     information*. Profiles become users; trailers and previews are skipped.
   - Amazon's *Request My Data* (Prime Video).
   - Any CSV or JSON from Disney+, Hulu, Max, Paramount+, Peacock, Apple TV+,
     Crunchyroll and others. Columns are matched by name.

   Titles like *"Stranger Things: Season 1: Chapter One"* are split into
   show, season and episode. IMDb/TMDb/TVDB ids and episode numbers are
   looked up via TMDB (`TMDB_API_KEY`) or Trakt.
2. **Live in your browser.** A one-click userscript (Tampermonkey or
   Violentmonkey) reports what you play on about 25 streaming sites, live,
   to `POST /api/scrobble/{token}`. Anything else can use that API too.
3. **Jellyfin and Emby** webhooks, live.
4. **Trakt and Simkl pulls.** Plays that their apps, imports and browser
   extensions recorded are pulled in every hour.

Recommendations show **where each title streams** in your region (TMDB
watch providers). **Only what I can watch** limits picks to what's in your
Plex or on `MY_STREAMING_SERVICES`.

## Supported services

| Service | How | Live scrobble | History | Ratings |
|---|---|---|---|---|
| **Trakt** | API v2, device-code OAuth with auto refresh | ✓ start/pause/stop | ✓ push and import | ✓ |
| **Simkl** | API, PIN auth | ✓ start/pause/stop | ✓ push | movies |
| **Floppy** | `POST /api/v1/scrobble` with an API token | ✓ | ✓ push (one per item) | – |
| **Floppy/Yamtrack, CrossWatch, Trakt's own Plex scrobbler, Scrob…** | Plex webhook relay (`RELAY_URLS`) | ✓ (raw Plex events) | – | ✓ (as `media.rate`) |
| **Anything else** | Generic JSON webhook (`WEBHOOK_URLS`) | ✓ | ✓ | ✓ |
| **MDBList** | API key (`apikey`) | – | ✓ push, per-play removal | ✓ (1–10, half steps) |
| **ListenBrainz** | User token, music only | ✓ playing now | ✓ import, removal | – |
| **AniList** | GraphQL, access token from the pin page | – | ✓ progress, removal | movies |
| **MyAnimeList** | API v2, OAuth with PKCE | – | ✓ progress, removal | movies |

**Plekt and WeTrakr:** I couldn't find a public API for either one. When
they publish one, adding a sink is about 80 lines in
`internal/sinks/`. Until then, if either accepts Plex webhooks, put its URL
in `RELAY_URLS`.

**CrossWatch** is a sync engine itself. Point a relay at its Plex webhook,
or let CrossWatch pull from Trakt/Simkl after BackTrackarr has pushed to them.

## More connections: MDBList, Kodi, ListenBrainz, AniList, MyAnimeList

Each one is off until its switch is on in **Settings**, and each has a
**Test** button on Connections. Every request is paced (see
`internal/throttle`), and keys are never shown in errors or logs.

- **MDBList** (*Settings, MDBList*). Paste your API key from mdblist.com,
  Preferences, API. Finished plays go to MDBList's watch history with their
  real time, ratings go to its ratings (1–10 in half steps), and a play
  removed here is removed there too: only that play, found by its time
  (MDBList keeps one play per title per 12 hours). Removal needs a TMDB
  id. Your MDBList watchlist and your own lists are read once a day, or from
  *Import* with the other history sources, and kept as watchlist and list
  records. Free accounts get 1,000 requests a day, shared with every app
  using the key.
- **Kodi** (*Settings, Kodi*). In Kodi, turn on *Settings, Services,
  Control, Allow remote control via HTTP* and set a username and password.
  Enter the address with the web server port, e.g.
  `http://localhost:8080`. BackTrackarr reads watched movies and episodes
  through JSON-RPC (`VideoLibrary.GetMovies`, `GetEpisodes`, `GetTVShows`),
  with their TMDB, IMDb and TVDB ids. Kodi keeps a play count and the last
  time played, not each play, so one play per title is imported at its
  last-played time. Nothing in Kodi is changed.
- **ListenBrainz** (*Settings, ListenBrainz*). Paste your user token from
  listenbrainz.org, Settings. Only music is sent: a starting track as
  *playing now*, a finished one as a listen, and older ones as imports of
  up to 1,000. A removed play is found by its time and track name and
  deleted; ListenBrainz applies deletions within the hour.
- **AniList and MyAnimeList** (*Settings, Anime*). Both keep progress per
  show and season, not dated plays. Titles are matched by name through
  AniList's search (which also gives the MyAnimeList id), and only an exact
  match of one of AniList's titles counts, so shows that aren't anime are
  skipped. Season 2 and later are matched as "Show Season 2" and similar.
  Progress only moves forward, and watching the last episode marks the
  entry completed. A removal is sent only when nothing of that title is
  left here, and it takes progress back by one only if the removed episode
  is the last one counted (a movie's entry is deleted). Movie ratings are
  copied too.
  - *AniList:* create a client at anilist.co/settings/developer with the
    redirect URL `https://anilist.co/api/v2/oauth/pin`, open
    `https://anilist.co/api/v2/oauth/authorize?client_id=YOUR_ID&response_type=token`,
    and paste the token shown into Settings. It lasts a year.
  - *MyAnimeList:* create an app at myanimelist.net/apiconfig with the
    redirect URL set to your public address followed by
    `/sync/myanimelist/callback` (e.g.
    `https://backtrackarr.example.com/sync/myanimelist/callback`). Paste
    the client ID (and secret, if it has one) into Settings, then click
    **Connect** next to MyAnimeList on Sync and approve. The token renews
    on its own.

## How scrobbling works

```
Plex webhook ─┐                       ┌─► plays (deduped, all users)
              ├─► normalize ─► session ┤
Plex poller ──┘    + resolve IDs       └─► outbox ─► worker ─► Trakt / Simkl / Floppy / relays / webhooks
```

- **Events:** `media.play` and `media.resume` map to *start*,
  `media.pause` to *pause*, and `media.stop` to *stop*. `media.scrobble` (or
  a stop at or above `WATCHED_PERCENT`) maps to *watched*, and `media.rate`
  to *rate*.
- **After a play counts as watched:** BackTrackarr ignores that session's later
  pause, resume, and stop events (for example, the credits), so services
  don't see a second watch.
- **Duplicates:** a second play of the same item by the same user within 3
  hours is treated as a duplicate. This covers webhook + poller + import
  overlap.
- **ID lookup:** Plex webhooks carry episode IDs but not show IDs. When
  `PLEX_URL`/`PLEX_TOKEN` are set, BackTrackarr asks Plex once per show and caches
  the result. Simkl and Floppy match episodes by show ID, so setting these
  is recommended.
- **Who gets sent:** all users' plays are stored locally. Only `SCROBBLE_USERS`
  (default: the server owner) are sent to external services.
- **Stale events:** queued live events (start/pause/stop) older than 15
  minutes are dropped. Queued *watched* events older than 1 hour are sent
  as history entries with the original `watched_at`.

## Plex archive: never lose your library work

BackTrackarr keeps a **read-only** copy of your Plex server in its database:

- **Every item:** movies, shows, seasons, episodes, artists, albums and
  tracks, with full metadata.
- **Hand-edited fields:** sort title, original title, edition, labels,
  collections, user rating, and which fields are locked.
- **Every user's playlists,** regular and smart (smart playlists keep their
  filter), and **every collection**.
- **Earlier versions** of anything that changes. A bad edit or a metadata
  refresh never loses what was there.
- **Deleted items** are marked, never removed.

BackTrackarr listens to Plex and copies what is added, changed or removed
within seconds. Underneath, incremental archives run every `PLEX_ARCHIVE_MINUTES`, with a full sweep
daily. **Library → Export archive** downloads everything as NDJSON.

**Restoring after Plex dies:** point BackTrackarr at the new server and let it
archive once. Then open **Library → Restore**, pick the old server, preview
the changes, and apply. This recreates every user's playlists and puts back
sort titles, labels, collections and ratings. Restored fields are locked so a
refresh won't undo them.

**BackTrackarr never changes your library in Plex** unless you set
`PLEX_ALLOW_WRITES=true`. Even then, it only writes when you press a button
(restore, copy). It only ever creates playlists or fills in fields; it never
deletes anything.

**End session** on the home page is the one separate Plex action. It stops
that one live stream when you press it and confirm (Plex requires Plex Pass),
and it changes no library data.

## Copying playlists

From any archived playlist or collection (**Library → a playlist**):

- **To another Plex user.** Smart playlists stay smart. A collection becomes
  a playlist of its items. Needs `PLEX_ALLOW_WRITES=true`.
- **To Jellyfin or Emby** (`JELLYFIN_URL`/`EMBY_URL`), for example for
  [Pleazy](https://github.com/MasterTroll650/plezy) connected to those
  servers. Items are matched by IMDb/TMDb/TVDB/MusicBrainz id, then by file
  name. Smart playlists are copied as their current items.
- **As M3U.**

Pleazy connected to Plex already shows your Plex playlists, so there's
nothing to copy in that case. If Pleazy scrobbles to Trakt or Simkl itself,
turn that off in Pleazy *or* here, or you'll get double plays.

## "Mark as watched" and rewatches

Pressing **Mark as watched** in Plex sends no webhook. BackTrackarr notices it from
Plex's `lastViewedAt` and records the play at that moment, the time of the
press. Every play is its own row, so rewatches are always kept. The
dashboard shows your most rewatched titles.

**Ratings: Plex is the source of truth.** A movie or episode rating in Plex is
copied here, and on to your connected services, whenever it differs. That
happens right away when Plex sends a rating, and once a day as a catch-up
(**Sync**, *Ratings*). The daily run starts after you press **Sync ratings
now** once, because the first run can change many ratings. Each rating records where it came from.

A rating you give here goes to your own Plex account at once, and clearing it
clears it there. If Plex is away it waits, and is sent when Plex is back.
Nobody's Plex account is changed by someone else rating for them.

For titles you rated elsewhere that Plex has no rating for, **Fill missing
Plex ratings** on the Sync page shows the list, then adds them to Plex when
you confirm. It only changes the server owner's own Plex account, and never
replaces a rating Plex already has. Whole-show and season ratings aren't
included. This doesn't need `PLEX_ALLOW_WRITES`.

**Title pages.** Every title in History, Now playing and the dashboard's top
lists is a link. A show opens its seasons, a season its episodes, and an
episode or movie its own page with each time it was watched and its rating.
Pages show a poster, description, genres, cast, runtime and release date,
taken from your Plex library first and TMDB (with a TMDB key) for anything
Plex doesn't have. Nothing is fetched until a page is opened. Pictures are
then kept in the data folder's `art/` folder, which is safe to delete and
isn't part of backups.

**Mark as watched here.** Each of those pages has **Mark as watched**, for a
whole show, a season, one episode or a movie. Choose who it's for and when:
now, the day it came out (each episode at its own air date), or a date you
pick. A preview shows exactly what will happen before anything changes.

- Plays already recorded are left alone, and episodes that aren't out yet are
  skipped.
- The plays go to your connected services like any other play. Plays from a
  private library stay here.
- **Plex is changed only where it disagrees:** an item Plex still shows as
  unwatched is marked watched, and one it already has as watched keeps its
  date and play count. Only the server owner's own account is ever marked,
  and you can untick the Plex box in the preview. This doesn't need
  `PLEX_ALLOW_WRITES`.
- The episode list comes from your Plex library, or from TMDB (with a TMDB
  key) for a show Plex doesn't have.

**Mark as unwatched, and removing plays.** The same pages have **Mark as
unwatched**, for a movie, one episode, a season or a whole show, and every
row of History and of a title's page has **Remove** for a single play. Mark
as unwatched shows how many plays will go before anything changes, and works
on one person's history at a time.

- The plays are also removed from the connected services that keep watch
  history, wherever they would have been sent: Trakt, Simkl and generic JSON
  webhooks. The Mark as unwatched page lists them before anything changes.
  Plays from a private library, or from people whose plays aren't sent, were
  never sent, so nothing is removed elsewhere. Plex is never changed.
  - Trakt: only the removed plays go. BackTrackarr finds each one in your
    Trakt history by title and time (within 3 hours), so other plays of the
    same title stay.
  - Simkl keeps whether a title was watched, not separate plays, so a title
    is unmarked there only once that person has no play of it left in
    BackTrackarr. Removing one of several plays leaves Simkl as it is.
  - JSON webhooks get `{"event":"removed","items":[...]}`.
  - Floppy and Plex webhook relays have no way to remove a play, so they keep
    theirs.
  - Removals wait in the same delivery queue as plays sent, with the same
    retries, shown on the Sync page.
- A removed play stays removed: imports and scans don't add it back. Marking
  the title watched again still records a new play.

## Music

Track plays from webhooks, the session poller and the history import are
stored. A track counts as played at 90% (`MUSIC_FINISHED_PERCENT`). The
dashboard shows listening time and top artists. Trakt, Simkl and Floppy
don't take music, so tracks go only to ListenBrainz, relays and generic
webhooks.

## Comics (CLZ)

Upload or drag in a **CLZ Comics** XML or CSV export on the **Comics** page, or drop it into
`/data/import/clz`. Every column is kept. Re-importing is safe: a later
read date is stored as a reread, and fields missing from a smaller export
are not wiped.

## Books, audiobooks and games

The **Books** and **Games** pages track every read, listen and play as its
own row, with the source's raw data kept. BackTrackarr only reads from these
services. Connect them on the **Settings** page:

- **Books and audiobooks:** Audiobookshelf, Komga, Kavita, Hardcover, Open
  Library, plus Goodreads and StoryGraph CSV exports.
- **Games:** Steam, RetroAchievements, RomM, plus Playnite exports, which are
  the route for GOG, PlayStation, Xbox and Epic.

See [docs/MEDIA_SOURCES.md](docs/MEDIA_SOURCES.md) for each source's limits,
and for why Audible, Calibre and the consoles have no direct connection.

## Settings and backups

Everything is configured on the **Settings** page and stored in the database,
so a stack needs no environment variables. Each setting says which app it is
for, and **Connected apps** at the top lists every app in use, with a
**Remove** button that clears all of its settings, its sign-in, its webhook
relay and anything still queued for it. History it brought in stays. **Back up settings** downloads an
encrypted file with every key. Daily database backups are integrity-checked
before older ones are rotated out. Outbound calls are throttled per site to
avoid rate limits and lockouts.

## Now Playing and auto-delete

The dashboard shows what's playing right now from Plex, Jellyfin, Emby and the
browser scrobbler. **Auto-delete** can remove an episode or movie through Sonarr
or Radarr after every user you assign has watched it. It deletes nothing unless
you turn it on. Its preview also lists files that have been watched but are
still inside their wait, so you can delete one early, and **Auto-Delete
History** on the same page lists everything it has deleted. A show can also be
set to go as a whole: once every episode is watched and the show has ended, it
is removed from Sonarr with all its files. See
[docs/MEDIA_SOURCES.md](docs/MEDIA_SOURCES.md).

## Refreshing chosen libraries

On the Library page, tick one or more Plex libraries, then either **Read them
again here** (BackTrackarr goes through every item in them; Plex is only
read) or **Have Plex scan them** (Plex looks through those libraries' folders
for new and removed files, as its own Scan Library Files does). The scan is
one of the few things that makes Plex act; it changes nobody's watch history.

## Notifications

The Notifications page sends messages when things happen: a watch, a new
episode, an alert, a failed job. It has a section for each place they can go:

- **BackTrackarr**: its own notification center and the Android app. This is
  where notices go with nothing set up; tick there which ones you want. The
  other places are extras, and one of them failing never marks a notice as
  not sent when BackTrackarr has it.
- **Webhooks**: JSON to any address by POST or PUT, with a user name and
  password or your own headers. It has the fields Sonarr's and Radarr's
  webhook sends (`eventType`, `instanceName`, `applicationUrl`, and for their
  events everything they sent), plus `notice` with the title, message and link.
- **Apprise**: your own Apprise API server, with a configuration key and tags,
  or with stateless URLs.
- **Discord**: each kind goes to the channel you choose.
- **Telegram**: a bot of your own, to a chat, group or topic.

**Add connection** has more: Custom Script, Email, Gotify, IFTTT, Join,
Mailgun, Notifiarr, ntfy.sh, Prowl, Pushbullet, Pushcut, Pushover, SendGrid,
Signal, Simplepush, Slack, Tasker, Trakt and Twitter.

Every connection has its own switches for every app: it sends everything, or
only what you tick. Each has a **Test** button. One that is switched off keeps
its settings and leaves the menu.

A few work differently:

- **IFTTT** starts an applet, with the title, message and link as its values.
- **Tasker** starts a profile on an Android phone, through AutoRemote.
- **Trakt** keeps your Trakt collection in step with files added and deleted.
- **Custom Script** runs a program from the `scripts` folder in the data
  folder, with the notice in `BackTrackarr_EventType`, `_Title`, `_Message`,
  `_From` and `_Link`, and as JSON on its standard input. The Docker image has
  no shell, so there it has to be a self-contained program.

Sonarr, Radarr and Whisparr can report through BackTrackarr rather than each
having connections of its own. They send their events to
BackTrackarr's webhook, and BackTrackarr passes them on: grabs, imports,
upgrades, titles added or deleted, files deleted, renames, downloads that
need you, health problems and recoveries, and app updates. Any one kind can
be switched off for each place it goes; in Discord each app can also have its
own channel. **Connect it** under **Your apps** on that page adds the webhook to the app with
everything switched on. A file auto-delete removes through one of these apps
is announced by the app's own event, once.

Discord is in the menu at the top only while it has a channel or a bot, and
otherwise under **Add connection**. Its channels are added by pasting a Discord webhook address, or, with a Discord
bot of your own, picked from your server's channel list: BackTrackarr then
makes the webhook itself. The bot needs only *View Channels* and *Manage
Webhooks*; it reads no messages.
Every channel picker on the page also lists the Discord channels not added
yet; choosing one adds it when you save.

Every other app reports the same way, each to its own channel: Lidarr,
Readarr and Prowlarr through a webhook connection, Bazarr through its JSON
notifier, Jellyseerr, Overseerr and Tautulli through their webhooks, and
anything else that can call a webhook or uses Apprise, at
`/webhook/app/<name>/<token>`. The Notifications page shows each connected
app with the address to paste and where to paste it. Plex's own events (its
database backup, a damaged database, a new device, something new in a
library) come through the webhook Plex already sends. BackTrackarr's own
backups can be announced too, when one finishes and when one fails.

A paired Frontarr uses the same channels through BackTrackarr and holds no
Discord token or webhook address of its own:
`GET /api/frontarr/notify/channels` lists them,
`POST /api/frontarr/notify/channels` adds a Discord channel, and
`POST /api/frontarr/notify` posts a message to one.

## Frontarr

Frontarr is a Plex front end that works with BackTrackarr as one. Pair them once on **Frontarr → Pair and
addresses** (or from Frontarr's Connections page): each gives the other a key,
and both keep a home and an away address for the other and find it again by
themselves if it moves.

- Frontarr shows BackTrackarr's history, calendar, year in review,
  suggestions, requests, notices and auto-delete rules, and uses its Sonarr,
  Radarr and other connections, so they are entered once.
- BackTrackarr shows **Play in Frontarr** on title and show pages, on
  suggestions already in Plex, and **Open in Frontarr** on Now playing.
- **Health** has a Frontarr panel: whether it answers and at which address,
  what it is playing, and when it last called. After three checks in a row
  without an answer (about 45 minutes) the alert at the top of every page says
  so, and it clears by itself when Frontarr is back. Frontarr reads the same
  status at `GET /api/frontarr/status` and shows both directions.
- `POST /api/frontarr/refresh` has BackTrackarr read Plex and the *arr apps
  again (nothing is scanned or changed there). It answers 202 at once, or 200
  with `"started": false` when both were already being read; `GET` on the same
  address gives `running`, `finished_at` and how each reading went.
- Either works alone when the other is off, and catches up afterwards.

## Recommendations (Gemini, OpenAI and Claude)

**For you** sends a taste profile to an AI service, using your own keys
(`GEMINI_API_KEY`, `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`), and keeps every
run. Gemini is asked first, then OpenAI if that fails, then Claude; **Order to
ask in** (`AI_ORDER`) changes that. Claude is used only when you tick **Allow
Claude** for that request, and never by the automatic refresh.

The profile covers your best and worst rated titles, from both plays and Plex
ratings, plus your most rewatched and recent titles. Titles you've seen are
filtered out, and ones already in Plex are marked. **Add** sends a pick to any
Sonarr, Radarr or Whisparr instance.

## Sonarr, Radarr, Whisparr

Configure any number of each (`SONARR_URL`, `SONARR_2_URL`, …). BackTrackarr
archives each instance's library and settings: quality profiles, custom
formats, root folders, tags and naming. Credentials such as download clients
and indexers are not archived.

## Adult content

Adult content is supported, and kept private:

- List adult libraries in `PRIVATE_LIBRARIES`. Their plays are stored and
  archived like everything else, but never sent to Trakt, Simkl, relays or
  webhooks.
- They are left out of AI recommendations unless you tick
  **include adult**.
- Whisparr instances are always treated as adult.

## Watching: ratings, watchlist, calendar, year in review

The top bar has **Watchlist**, **Calendar** and a **search box** on every page.
Only your ratings go to Plex; the rest writes nothing there.

- **Rate a title.** Each movie and episode page has ten stars. Tap one to
  rate it 1 to 10 (tap *clear* to remove it). The rating is kept in
  BackTrackarr and sent to every connected service that takes ratings: Trakt
  (movies and episodes), Simkl (movies), MDBList (movies and episodes),
  AniList and MyAnimeList (anime movies). It is never sent to Plex. Titles
  from a private library keep their rating here only. Clearing a rating only
  clears it here.
- **Watchlist and lists** (`/watchlist`). Press **☆ Want to watch** on a
  movie, show, episode (adds its show) or recommendation, or type a title at
  the top of the page. **+ List** puts a title on a named list, like
  "Halloween". Watchlist and list records from a Trakt, Simkl or MDBList
  import appear here by themselves; one you remove stays removed. Titles you
  have watched get a ✓, and the filters show what's left.
- **Drop a show.** **⊘ Drop show** on a show's page stops the reminders for
  that person: it leaves Continue watching, coming soon, the calendar's
  "yours" and the morning digest, and new episodes aren't announced. Anything
  watched is still recorded, and watching it again doesn't undrop it. Undrop
  it from the show's page or from **Dropped shows** on the Watchlist page.
- **Calendar** (`/calendar`). Upcoming episodes from Sonarr and movie
  releases (in cinemas, digital, physical) from Radarr, by month or week.
  ★ marks shows you watch and titles on your watchlist; **Only mine** hides
  the rest. **Add to my calendar** makes a private link
  (`/ical/<secret>.ics`) for Google, Apple or Outlook calendars. It is shown
  once, only its hash is stored, and making a new link turns the old one
  off. Adult instances are never included.
- **Year in review** (`/year/2026`, or **Year in review** on Home): hours
  watched, month by month, every day of the year, top movies and shows,
  biggest binge, busiest day and movies by decade, for everyone or one person.
- **Search.** Press `/` anywhere, type, and pick a suggestion, or press
  Enter for every movie, show, episode, book and game that matches.
- **Check in** ("I'm watching this now") on a movie or episode page. It
  shows on Now playing and on Trakt or Simkl, and is recorded as a play when
  its running time has passed. **✓ Finished** records it now; **Cancel**
  drops it with no play.
- **Install as an app.** BackTrackarr has a web app manifest and a service
  worker, so phones and desktop browsers offer *Add to Home Screen* or
  *Install* (over HTTPS, or on localhost). The service worker only keeps the
  public files under `/static/`. Pages and API answers always come from the
  server and are never cached, and when the server can't be reached you see
  an offline page.
- **Keyboard shortcuts.** Press `?` for the list: `/` search, `g h` Home,
  `g i` History, `g w` Watchlist, `g c` Calendar, `g f` For you, `g y` Year in
  review, and on a title page `w` (want to watch), `c` (check in) and `1`…`0`
  (rate 1 to 10).

## API

All API routes need you to be signed in: a browser session, an API token
(`Authorization: Bearer bt_…`, made on the Security page), or HTTP basic auth
with the admin password while two-step sign-in is off.

Exceptions: the webhook and scrobble endpoints below use the webhook token in the URL instead.

- `GET /api/stats?user=`
- `GET /api/history?user=&kind=movie|episode&q=&limit=&before=<cursor>`
  returns `{items, next}`
- `GET /api/export` streams every play as NDJSON
- `GET /api/search?q=` returns `{items}`: up to 8 movies, shows, episodes, albums,
  books and games whose title matches, each with a `url`. What is in Plex counts
  even when nobody watched it (`in_plex`)
- `POST /title/{id}/rate` with `rating=1..10` (`0` clears) and optional
  `user`; send `Accept: application/json` for a JSON answer
- `GET /ical/{secret}.ics` is the calendar feed. Like the webhooks, it needs
  no sign-in: the secret link is its key.
- `POST /webhook/plex/{token}` takes a Plex multipart webhook, or a raw JSON
  payload for testing. It needs no basic auth; the token protects it.
- `POST /webhook/jellyfin/{token}` and `POST /webhook/emby/{token}` take
  Jellyfin (webhook plugin, Generic destination) and Emby webhooks.
- `POST /api/scrobble/{token}` takes a play from anywhere:
  `{"action":"start|pause|stop|watched","service":"Netflix","raw_title":"Show: Season 1: Episode","progress":42}`,
  or structured `title`/`show`/`season`/`episode`/`ids` fields.

## Configuration

Set things up on the **Settings** page. Every setting there can also be given
as an environment variable: [docs/CONFIG.md](docs/CONFIG.md) explains them,
and [.env.example](.env.example) is a file to start from. The
[wiki](https://github.com/DrSeussFreak/BackTrackarr/wiki/Settings-reference)
lists every one with its default.

## Development

```bash
go test ./...
DATA_DIR=./data go run .
```

Layout:

- `internal/plex` parses webhooks and talks to the Plex server
- `internal/store` holds the SQLite schema and queries
- `internal/core` has ingest, sessions, the delivery worker, the poller, and
  imports
- `internal/sinks` has one file per destination
- `internal/web` has the UI, API, and webhook handler
