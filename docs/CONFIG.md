# Settings worksheet

> **Settings live in the app.** Open **Settings** to change anything. Values
> are stored in the database, apply within seconds, and need no redeploy.
>
> - **Moving an existing install:** start this version once with your current
>   variables. It copies them into the app automatically, with the password
>   hashed. Then switch to
>   [stack-app-settings.yml](../deploy/portainer/stack-app-settings.yml), which
>   has no environment variables. After that, the app's values always win.
> - **New install:** start it, then set a password on **Settings** right away.
>   Until then, anyone who can reach the app can use it.
> - **Backups:** **Back up settings** downloads an encrypted file with every
>   setting and key. The daily database backups include them too, unencrypted unless you turn on encryption,
>   so keep `/data` private.
> - **Environment-only:** `DATA_DIR`, `LISTEN`, the recovery switches
>   `AUTH_RESET` and `SETTINGS_IGNORE`, and the alternate API addresses
>   (`*_BASE_URL`, `PLEXTV_URL`), which stay out of the UI so a saved key can't
>   be redirected to another host.
> - **Docker user:** BackTrackarr starts as root just long enough to make `/data`
>   its own, then runs as uid 65532 for good (`PUID`/`PGID` change it). No busybox
>   helper or `user:` line is needed; an old helper in a stack still works. A stack
>   that runs it as root on purpose (`user: "0:0"` with `cap_drop: ALL`) stays root
>   as before; `PUID=0` says so outright.
> - **Locked out by a saved value?** Start once with `SETTINGS_IGNORE=true` and
>   `ADMIN_PASSWORD` set. Saved values are kept but not used until you remove it.
>
> **Setup** in the menu is the easy way in: Sign in with Plex fills in the token, server, users and libraries, and Find my apps locates Sonarr, Radarr, Jellyseerr and others. The rest of this page describes each setting. Its names match the small
> labels on the Settings page.

Answer the questions you need. Every answer becomes one `NAME=value` line,
either in your `.env` file (Docker Compose) or in Portainer's environment
variables (see [Portainer](#portainer) at the end).

- Only the **Basics** section is required. Leave anything else blank and
  BackTrackarr uses the default shown.
- Write lists comma-separated, with no quotes: `Netflix,Hulu`.
- `true`/`false` settings also accept `yes`/`no` and `1`/`0`.
- Keep the file private: it holds passwords and keys.

---

## 1. Basics (required)

**`ADMIN_USER`**: What username do you want to sign in with?
Default `admin`.

**`ADMIN_PASSWORD`**: What password do you want? Use a long one, e.g. from
your password manager. After first sign-in you can add an authenticator app
and passkeys on the **Security** page.

**`TZ`**: What time zone are you in? Use the
[tz database name](https://en.wikipedia.org/wiki/List_of_tz_database_time_zones),
e.g. `America/Chicago`, `America/New_York`, `Europe/London`. Default `UTC`.

**`BASE_URL`**: What address will you open BackTrackarr at, and will Plex
use to reach it? Include `http://` or `https://`, and no trailing slash.
- On your home network, e.g. `http://192.168.1.10:8787`.
- Behind a reverse proxy, e.g. `https://backtrackarr.example.com`.
  Passkeys need this HTTPS form.

**`PRIVATE_URL`**: How do other apps on your network reach BackTrackarr?
Optional. Use it when the address above is a public one behind a reverse
proxy: webhooks from Plex, Jellyfin, Emby, Sonarr and Radarr then stay on
your network instead of going out and back in.
- e.g. `http://<server IP>:8787`, or `http://backtrackarr:8787` when the apps
  share a Docker network.
- Blank uses `BASE_URL`. Setup suggests a value and can test it.

**`APP_CONFIG_DIR`**: Where are your other apps' config folders mounted?
Optional. Default `/configs`. Mount the folder that holds them read-only, for
example `- /opt/appdata:/configs:ro`, and Setup connects Sonarr, Radarr,
Whisparr, Lidarr, Readarr, Prowlarr, Bazarr, Mylar3, Jellyseerr or Overseerr,
and Tautulli in one click, reading each
key from that app's own config file (`config.xml`, `settings.json`,
`config.ini`). Nothing there is ever written, and a key is only sent to the
app it belongs to. Other apps still need their key pasted once.

**`TRUST_PROXY`**: Is BackTrackarr behind a reverse proxy (Caddy, Nginx
Proxy Manager, Traefik, a Cloudflare tunnel) that every request goes
through? `true` or `false`. Default `false`.

**`PORT`** (Docker/Portainer only): Which port on the host should
BackTrackarr use? Default `8787`.

Optional, rarely changed:
- **`SESSION_DAYS`**: How many days should a sign-in last since your last
  visit? Default `30`.
- **`WEBHOOK_TOKEN`**: Leave blank. A random token is made for you and shown
  on the Sync page.
- **`LOG_LEVEL`**: `debug`, `info`, `warn` or `error`. Default `info`.
- **`AUTH_RESET`**: Leave `false`. Set it to `true` for one start only if you
  lose your authenticator and all recovery codes.

---

## 2. Plex

**`PLEX_URL`**: What's your Plex server's address *as BackTrackarr sees it*?
For example `http://192.168.1.10:32400`, or `http://plex:32400` if both run
in the same Docker network.

**`PLEX_TOKEN`**: What's your Plex token? To find it, open any movie in Plex
Web → **⋯ → Get Info → View XML**. The token is the value after
`X-Plex-Token=` in the address bar.
[Plex's guide](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/).

**`PLEX_POLL_SECONDS`**: Do you have Plex Pass?
- Yes: leave this `0`, and paste the webhook URL from BackTrackarr's Sync
  page into Plex → Settings → Webhooks.
- No: set `10`, so BackTrackarr checks what's playing every 10 seconds.

**`SCROBBLE_USERS`**: Whose plays should go to Trakt, Simkl and the other
services? Give Plex usernames, comma-separated. Blank means only you, the
server owner. Everyone's plays are still saved in BackTrackarr.

**`PRIVATE_LIBRARIES`**: Which Plex libraries should stay private, saved here
but never sent anywhere? Use exact library names, comma-separated, e.g.
`Adult,Home Videos`. These are also left out of AI recommendations unless
you tick "include adult".

**`WATCHED_PERCENT`**: At what percent does a movie or episode count as
watched? Default `90`. Music, books, audiobooks and comics have
their own, also `90` by default:
`MUSIC_FINISHED_PERCENT`, `BOOK_FINISHED_PERCENT`,
`AUDIOBOOK_FINISHED_PERCENT` and `COMIC_FINISHED_PERCENT`.

Optional:
- **`PLEX_ARCHIVE_MINUTES`**: How often should BackTrackarr back up your
  library's metadata, playlists and collections? In minutes, `0` = off.
  Default `60`.
- **`PLEX_WATCH_SCAN_SECONDS`**: How often should it check for "Mark as
  watched"? In seconds, `0` = off. Default `300`.
- **`PLEX_ALL_USERS`**: Also cover shared and managed users' playlists and
  watch marks? Default `true`.
- **`PLEX_ALLOW_WRITES`**: Allow restoring to a new Plex server and copying
  playlists between users? These only run when you press a button. Default
  `false`, meaning BackTrackarr never changes your Plex data. Pressing **End
  session** on a live stream doesn't need this setting.
- **`PLEX_WATCHLIST_PUSH`**: Add your watchlist's movies and shows to your Plex
  watchlist? It only adds, and needs `PLEX_ALLOW_WRITES=true`. Default `false`.
- **`PLEZY_BUTTONS`**: Show a **Play in Plezy** button on title pages? Default
  `false`.

---

## 3. Trakt and Simkl

**`TRAKT_CLIENT_ID`** and **`TRAKT_CLIENT_SECRET`**: Do you use Trakt? If
so, create an app at <https://trakt.tv/oauth/applications/new>:
- Name: anything, e.g. BackTrackarr.
- Redirect URI: `urn:ietf:wg:oauth:2.0:oob`.

Copy its **Client ID** and **Client Secret** here. Afterwards, click
**Connect** on BackTrackarr's Sync page.

**`SIMKL_CLIENT_ID`**: Do you use Simkl? Create an app at
<https://simkl.com/settings/developer/new/> (redirect URI
`urn:ietf:wg:oauth:2.0:oob`), and copy its **Client ID**. Then **Connect**
on the Sync page.

Optional:
- **`TRACKER_PULL_MINUTES`**: How often should BackTrackarr pull new plays
  from Trakt and Simkl, such as what their apps recorded from Netflix? In
  minutes, `0` = off. Default `60`.
- **`TRACKER_PULL_USER`**: Which BackTrackarr user should pulled and
  streaming plays belong to? Default: the Plex owner.

---

## 4. Other places to send plays (optional)

**`FLOPPY_URL`** and **`FLOPPY_TOKEN`**: Do you use Floppy? Give its
address, e.g. `http://floppy:8000`, and the API token from Floppy →
Settings → Integrations.

**`RELAY_URLS`**: Which services should get a copy of every Plex webhook?
Comma-separated URLs, for example:
- CrossWatch's Plex webhook URL.
- Floppy's `/webhook/plex/<token>` URL.
- Trakt's own Plex scrobbler URL (Trakt VIP).

**`WEBHOOK_URLS`**: Any other tools (n8n, Home Assistant, your own scripts)
that should get each play as JSON? Comma-separated URLs.

---

## 5. Streaming services (Netflix, Disney+, Hulu, Prime Video…)

**`TMDB_API_KEY`**: Get a free key at
<https://www.themoviedb.org/settings/api>: create an account, request an
API key, choose "Developer". Paste the **API Key**, or the longer **API Read
Access Token**. Either works. With it, BackTrackarr can:
- match streaming titles to IMDb/TMDb ids;
- find episode numbers;
- show where recommendations stream, with each one's plot and TMDB rating.

**`OMDB_API_KEY`** (optional): Adds IMDb and Rotten Tomatoes ratings to
recommendations. Get a free key at <https://www.omdbapi.com/apikey.aspx>.

**`STREAMING_REGION`**: Which country's streaming catalog applies to you?
Two letters, e.g. `US`, `CA`, `GB`, `AU`. Default `US`.

**`MY_STREAMING_SERVICES`**: Which services do you pay for?
Comma-separated, written the way TMDB names them, e.g.
`Netflix,Disney Plus,Hulu,Amazon Prime Video,Max,Paramount Plus,Peacock,Apple TV Plus`.

Optional:
- **`STREAMING_IMPORT_DIR`**: Folder BackTrackarr watches for history
  exports. Default `/data/import/streaming`.

---

## 6. Jellyfin and Emby (optional)

These are for copying Plex playlists to Jellyfin or Emby, for example for
Pleazy. To scrobble *from* Jellyfin or Emby, you don't need these: use the
webhook URLs on BackTrackarr's Streaming page.

**`JELLYFIN_URL`** and **`JELLYFIN_API_KEY`**: Your Jellyfin address, e.g.
`http://192.168.1.10:8096`. For the key, go to Dashboard → API Keys → **+**.

**`EMBY_URL`** and **`EMBY_API_KEY`**: Your Emby address, and a key from
Settings → Advanced → API Keys.

More servers: add `JELLYFIN_2_URL`/`JELLYFIN_2_API_KEY`, and so on, up to 9.

---

## 7. Sonarr, Radarr, Whisparr (optional, any number)

For each instance, answer: what's its address, and what's its API key
(Settings → General → Security → API Key)?

| | Address | API key |
|---|---|---|
| First Sonarr | `SONARR_URL` | `SONARR_API_KEY` |
| First Radarr | `RADARR_URL` | `RADARR_API_KEY` |
| First Whisparr | `WHISPARR_URL` | `WHISPARR_API_KEY` |
| More of each | `SONARR_2_URL`, `RADARR_2_URL`, `RADARR_3_URL`… (up to 9) | same with `_API_KEY` |

Per instance, optional (use the same prefix, e.g. `RADARR_2_`):
- **`_NAME`**: what to call it, e.g. `radarr-4k`.
- **`_ADULT`**: is it for adult content? `true`/`false`. Whisparr is always
  adult.
- **`_ROOT_FOLDER`**: where recommended titles get added. Default: its first
  root folder.
- **`_QUALITY_PROFILE`**: which quality profile, by name or id. Default:
  its first profile.
- **`_LINK_URL`**: the address your browser opens it at, for the "Open in
  Sonarr/Radarr" links on title pages, e.g. `https://sonarr.example.com`.
  Default: the `_URL` above.

**`ARR_ARCHIVE_HOURS`**: How often should their libraries and settings be
backed up? In hours. Default `12`.

**Instant updates.** Each instance can also tell BackTrackarr the moment a
title is added, imported, renamed or deleted, so nothing waits for the next
scan. On the **Setup** page, under *Instant updates from Sonarr and Radarr*,
press **Turn on** for an instance. That adds a connection named
`BackTrackarr` in that app (Settings → Connect) and changes nothing else
there. The app tests the address before saving, so set `PRIVATE_URL` first
if it can't reach `BASE_URL`. To add it by hand, create a Webhook connection
with the address Setup shows. The scheduled scan keeps running as a backup.

### Lidarr, Readarr, Mylar3, Prowlarr and Bazarr (optional)

BackTrackarr only reads these. Setup's **Find my apps** finds them, and with
`APP_CONFIG_DIR` mounted it reads their keys too (`config.xml`, Bazarr's
`config.yaml`, Mylar3's `config.ini`).

| Setting | What it does |
|---|---|
| `LIDARR_URL`, `LIDARR_API_KEY` | Album releases on the Calendar. |
| `READARR_URL`, `READARR_API_KEY` | Book releases on the Calendar. |
| `MYLAR_URL`, `MYLAR_API_KEY` | New comic issues on the Calendar. Turn the API on in Mylar3's Settings, Web Interface. |
| `PROWLARR_URL`, `PROWLARR_API_KEY` | Indexer problems on the Health page. |
| `BAZARR_URL`, `BAZARR_API_KEY` | What's missing subtitles, on the Health page. |
| `PORTAINER_URL`, `PORTAINER_API_KEY` | Shows every stack and container with its versions, and updates them, on App updates. Each one updates by itself unless you set it to Ask me first or Off there. A database is backed up first, into `backups/databases` in the data folder. A stack is updated as one: all its images are downloaded, then Portainer redeploys it from its own file and variables. The token needs an account that may manage stacks. The token is made in Portainer under My account, Access tokens. Private images also need a sign-in under Registries in Portainer, which downloads their newest image to compare it. |
| `SABNZBD_URL`, `SABNZBD_API_KEY` | SABnzbd's download notices, sent to Discord from Notifications. The key is only used to test the connection. |

Frontarr uses the same connections through BackTrackarr.

### Jellyseerr or Overseerr, Frontarr, and history imports (optional)

| Setting | What it does |
|---|---|
| `SEERR_URL`, `SEERR_API_KEY` | The **Request** button on recommendations, through Jellyseerr or Overseerr. The key is under its Settings, General. |
| `FRONTARR_URL`, `FRONTARR_AWAY_URL`, `FRONTARR_API_KEY` | Frontarr's home and away addresses and its key. Pairing on **Admin → Frontarr** fills these in. |
| `TAUTULLI_URL`, `TAUTULLI_API_KEY` | Imports Plex history from Tautulli. The key is under Settings, Web Interface, API. |
| `CROSSWATCH_URL`, `CROSSWATCH_TOKEN` | Imports history and ratings from CrossWatch. |
| `PLEKT_URL`, `PLEKT_API_KEY` | Imports watch history from Plekt. |

---

## 8. AI recommendations (optional)

Your titles and ratings are sent to whichever AI provider you use.

**`ANTHROPIC_API_KEY`**: Want Claude recommendations? Create a key at
<https://console.anthropic.com/settings/keys>.
- **`CLAUDE_MODEL`**: Default `auto` ("Recommended"), which uses the newest
  full-size Claude model your key can use. Pick another from the dropdown in
  Settings or on the Recommendations page.

**`GEMINI_API_KEY`**: Want Gemini recommendations? Create a key at
<https://aistudio.google.com/apikey>.
- **`GEMINI_MODEL`**: Default `auto` ("Recommended"), which uses the newest
  stable Pro model your key can use, or the newest Pro preview when there is no
  stable one. If a model fails, the next one is tried.

**`OPENAI_API_KEY`**: Want OpenAI recommendations? Create a key at
<https://platform.openai.com/api-keys>.
- **`OPENAI_MODEL`**: Default `auto` ("Recommended"), which uses the newest
  full-size model your key can use.

For all three:
- **`AI_ORDER`**: Which service is asked first, and which next if it fails.
  Default `gemini,openai,claude`.
- The model dropdowns are filled from each service's own list, checked daily
  and when a key changes. **Refresh list** checks right away. A saved model
  that's no longer listed counts as Recommended.
- **`REC_REFRESH_HOURS`**: How often recommendations refresh on their own.
  Default `24`, `0` = off. Each refresh adds up to 25 titles, with Gemini
  or OpenAI.

Claude is used only when you tick **Allow Claude** for a request, and never by
the automatic refresh.

Recommendations build one running list per person. You can ask for up to 500
titles at a time: the list is built over several requests, about one for
every 20 titles, and fills in the background. Sort it by rating, year or
title, filter it, tick several titles to add them to Radarr or Sonarr at
once, and choose which instance movies and shows go to by default.

**`AI_INCLUDE_ADULT`**: Should "include adult" be ticked by default?
Default `false`.

---

## 9. Comics and backups (optional)

**`CLZ_IMPORT_DIR`**: Folder BackTrackarr watches for CLZ Comics XML or CSV
exports. Default `/data/import/clz`.

**`BACKUP_EVERY`**: How often to back up: `1 hour`, `6 hours`, `12 hours`,
`1 day`, `2 days`, `3 days`, `1 week`, `2 weeks` or `30 days`. Default `1 day`.

**`BACKUP_KEEP`**: How many backups should be kept? Default `7`. The
**Health** page lists them, shows whether each passed its check, and turns on
standard 7z backups when encryption is on. See Backups in
[INSTALL](INSTALL.md).

**`ENCRYPTION_KEY_FILE`**: Path to a key file outside the data volume. Setting
it encrypts the database and backups. See Encryption in [INSTALL](INSTALL.md).
This must stay in the environment.

**`GDRIVE_CLIENT_ID`, `GDRIVE_CLIENT_SECRET`, `GDRIVE_FOLDER`, `GDRIVE_KEEP`**:
Encrypted backups to your Google Drive. Set them in Settings. `GDRIVE_FOLDER`
is a path from My Drive with `/` between folders; the default is
`App Backups/BackTrackarr`. Changing it moves existing backups to the new
folder. See Encryption and Google Drive backups in [INSTALL](INSTALL.md).

**`BACKUP_COMPRESS`**: Compress unencrypted backups with zstd? Default `true`.
Leave it on: a database typically shrinks 3–8×. Encrypted and standard
backups are always compressed, whatever this says.

---

## 10. Books, audiobooks and games (optional)

All of these are on the **Settings** page. See
[MEDIA_SOURCES.md](MEDIA_SOURCES.md) for what each source provides and its
limits. BackTrackarr only reads from them.

| Source | Settings |
|---|---|
| Audiobookshelf | `AUDIOBOOKSHELF_URL`, `AUDIOBOOKSHELF_TOKEN`. Its notices (new podcast episodes, backups) reach Discord too: on **Notifications** it gives the address to paste as Audiobookshelf's Apprise API URL. |
| Komga | `KOMGA_URL`, `KOMGA_API_KEY` |
| Kavita | `KAVITA_URL`, `KAVITA_API_KEY` |
| Hardcover | `HARDCOVER_TOKEN` |
| Open Library | `OPENLIBRARY_USER` (reading log must be public) |
| Steam | `STEAM_API_KEY`, `STEAM_ID` (the 17-digit id) |
| RetroAchievements | `RETROACHIEVEMENTS_USER`, `RETROACHIEVEMENTS_API_KEY` |
| RomM | `ROMM_URL`, `ROMM_TOKEN` |

Covers and details, shown on each item's own page (click its title):

| For | Setting |
|---|---|
| Comics | `COMICVINE_API_KEY`: a free key from comicvine.gamespot.com/api |
| Books and audiobooks | Nothing needed. `GOOGLE_BOOKS_API_KEY` is optional and raises the daily limit |

They are looked up when a page is opened and kept for a month. Covers are
kept in the data folder's `art/` folder.

Optional:
- **`SHELF_SYNC_MINUTES`**: How often to read these sources. `0` = off.
  Default `180`.
- **`SHELF_USER`**: Which BackTrackarr user reads and plays belong to.
  Default: the Plex owner.
- **`BOOKS_IMPORT_DIR`**: Folder watched for Goodreads, StoryGraph and other
  book CSVs. Default `/data/import/books`.
- **`GAMES_IMPORT_DIR`**: Folder watched for Playnite and other game exports.
  Default `/data/import/games`.

---

## Portainer

1. Create the stack with the **Web editor** (not Repository; see
   [INSTALL.md](INSTALL.md#portainer)), then open **Environment variables**
   and click **Advanced mode**.
2. Paste the list from
   [deploy/portainer/stack.env.example](../deploy/portainer/stack.env.example).
   It has the main settings, one per line, already in the format Portainer
   wants.
3. Replace the values in `<angle brackets>` with your answers. Clear any
   line you don't use, or leave it ending in `=` for the default.

Portainer saves these as `stack.env`, and the BackTrackarr stack hands
every line to the container. That covers numbered extras like
`RADARR_2_URL` too, so you can add any setting from this page as a new
line.
