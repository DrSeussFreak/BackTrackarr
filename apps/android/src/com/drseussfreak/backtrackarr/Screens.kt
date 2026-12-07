package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.content.Context
import android.content.res.ColorStateList
import android.text.Editable
import android.text.TextWatcher
import android.view.Gravity
import android.view.KeyEvent
import android.view.View
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.Switch
import android.widget.TextView
import org.json.JSONArray
import org.json.JSONObject

private fun JSONArray?.objects(): List<JSONObject> {
    if (this == null) return emptyList()
    return (0 until length()).mapNotNull { optJSONObject(it) }
}

fun JSONObject.list(key: String): List<JSONObject> = optJSONArray(key).objects()

fun JSONObject.strings(key: String): List<String> {
    val a = optJSONArray(key) ?: return emptyList()
    return (0 until a.length()).map { a.optString(it) }.filter { it.isNotEmpty() }
}

// ---------- Home: stats and Continue watching ----------

class DashboardScreen(app: MainActivity) : DataScreen<Pair<JSONObject, JSONObject>>(app) {
    override val title get() = "BackTrackarr"

    override fun fetch(): Pair<JSONObject, JSONObject> {
        val stats = Api.json(app, "/api/stats" + Api.query("user" to app.userAll()))
        val next = Api.json(app, "/api/upnext" + Api.query("user" to app.userOne()))
        return stats to next
    }

    override fun render(d: Pair<JSONObject, JSONObject>): View {
        val (stats, next) = d
        val (scroll, page) = ui.page()

        page.addView(ui.heading(if (app.person == "all") "Everyone" else app.display(app.person)))
        val tiles = listOf(
            Fmt.num(stats.optLong("plays")) to "Plays",
            Fmt.num(stats.optLong("this_year")) to "This year",
            Fmt.num(stats.optLong("movies")) to "Movies",
            Fmt.num(stats.optLong("episodes")) to "Episodes",
            Fmt.num(stats.optLong("shows")) to "Shows",
            Fmt.hours(stats.optLong("seconds")) to "Watched")
        for (i in tiles.indices step 2) {
            val line = ui.hbox()
            for (j in i..minOf(i + 1, tiles.size - 1)) {
                val tile = ui.card().apply { setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(14)) }
                tile.addView(ui.text(tiles[j].first, 26f, C.INK, true))
                tile.addView(ui.text(tiles[j].second, 14f, C.MUTED))
                line.addView(tile, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                    if (j == i) marginEnd = ui.dp(5) else marginStart = ui.dp(5)
                })
            }
            ui.add(page, line, if (i == 0) 0 else 10)
        }

        val who = if (app.person == "all") " · " + app.display(app.userOne()) else ""
        page.addView(ui.heading("Continue watching$who"))
        val episodes = next.list("episodes")
        val movies = next.list("movies")
        val soon = next.list("coming_soon")
        if (episodes.isEmpty() && movies.isEmpty() && soon.isEmpty()) {
            page.addView(ui.card().apply {
                addView(ui.text("You're caught up, and nothing is due soon.", 16f, C.MUTED).apply { setPadding(0, ui.dp(8), 0, ui.dp(8)) })
            })
        }
        if (episodes.isNotEmpty()) {
            page.addView(ui.list(episodes.map { e ->
                val show = e.optString("show")
                val more = e.optInt("more")
                ui.row(show, Fmt.ep(e.optInt("season"), e.optInt("episode")) + e.optString("title").let { if (it.isEmpty()) "" else " · $it" },
                    if (more > 0) "+$more more" else null) { app.push(ShowScreen(app, show)) }
            }))
        }
        if (movies.isNotEmpty()) {
            page.addView(ui.heading("Sequels and prequels"))
            page.addView(ui.list(movies.map { m ->
                val year = m.optInt("year")
                ui.row(m.optString("title") + if (year > 0) " ($year)" else "",
                    m.optString("after").let { if (it.isEmpty()) m.optString("series") else "After $it" },
                    m.optString("kind"))
            }))
        }
        if (soon.isNotEmpty()) {
            page.addView(ui.heading("Coming soon"))
            if (next.optBoolean("coming_soon_pending")) page.addView(ui.text("Still asking Sonarr and Radarr…", 14f, C.MUTED))
            val now = System.currentTimeMillis() / 1000
            page.addView(ui.list(soon.map { s ->
                val at = s.optLong("at")
                val episode = s.optString("kind") == "episode"
                val whenText = if (s.optBoolean("date_only")) Fmt.day(at) else Fmt.whenText(at)
                val note = when {
                    episode && at <= now && s.optBoolean("here") -> "Ready to watch"
                    episode && at <= now -> "Aired, not here yet"
                    else -> s.optString("what")
                }
                val sub = listOf(s.optString("detail"), whenText).filter { it.isNotEmpty() }.joinToString(" · ")
                if (episode) ui.row(s.optString("title"), sub, note, if (note == "Ready to watch") C.OK else C.ACCENT) { app.push(ShowScreen(app, s.optString("title"))) }
                else ui.row(s.optString("title"), sub, note)
            }))
        } else if (next.optString("coming_soon_problem").isNotEmpty()) {
            page.addView(ui.text(next.optString("coming_soon_problem"), 14f, C.MUTED).apply { setPadding(ui.dp(4), ui.dp(14), ui.dp(4), 0) })
        }

        val top = stats.list("top_shows").take(5)
        if (top.isNotEmpty()) {
            page.addView(ui.heading("Most watched shows"))
            page.addView(ui.list(top.map { s ->
                val name = s.optString("name")
                ui.row(name, null, Fmt.plural(s.optInt("count"), "play")) { app.push(ShowScreen(app, name)) }
            }))
        }
        return scroll
    }
}

// ---------- History: every play, newest first, with search ----------

class HistoryScreen(app: MainActivity) : Screen(app) {
    override val title get() = "History"
    private var query = ""
    private var kind = ""
    private var next = ""
    private var loading = false
    private var gen = 0
    private var lastDay = ""
    private var count = 0
    private val list = ui.vbox()
    private val footer = FrameLayout(app)
    private lateinit var scroll: ScrollView
    private lateinit var chips: FrameLayout
    private val typing = Runnable { loadFirst() }

    override fun build(): View {
        val column = ui.vbox().apply { setPadding(ui.dp(14), ui.dp(8), ui.dp(14), 0) }
        val search = EditText(app).apply {
            hint = "Search titles and shows"
            setHintTextColor(C.MUTED)
            setTextColor(C.INK)
            textSize = 17f
            isSingleLine = true
            imeOptions = EditorInfo.IME_ACTION_SEARCH
            background = ui.rounded(C.PANEL2, 14)
            setPadding(ui.dp(16), 0, ui.dp(16), 0)
            minHeight = ui.dp(52)
            addTextChangedListener(object : TextWatcher {
                override fun beforeTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
                override fun onTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
                override fun afterTextChanged(s: Editable?) {
                    val q = s?.toString()?.trim() ?: ""
                    if (q == query) return
                    query = q
                    Api.main.removeCallbacks(typing)
                    Api.main.postDelayed(typing, 450)
                }
            })
            setOnEditorActionListener { v, action, event ->
                if (action == EditorInfo.IME_ACTION_SEARCH || event?.keyCode == KeyEvent.KEYCODE_ENTER) {
                    (app.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager).hideSoftInputFromWindow(v.windowToken, 0)
                    Api.main.removeCallbacks(typing)
                    loadFirst()
                    true
                } else false
            }
        }
        column.addView(search, LinearLayout.LayoutParams(MATCH, ui.dp(52)))
        chips = FrameLayout(app)
        column.addView(chips, LinearLayout.LayoutParams(MATCH, WRAP).apply { topMargin = ui.dp(6) })
        drawChips()
        val inner = ui.vbox().apply { setPadding(0, 0, 0, ui.dp(24)) }
        inner.addView(list)
        inner.addView(footer)
        scroll = ScrollView(app).apply {
            addView(inner, FrameLayout.LayoutParams(MATCH, WRAP))
            setOnScrollChangeListener { v, _, y, _, _ ->
                val child = (v as ScrollView).getChildAt(0)
                if (child != null && y + v.height >= child.height - ui.dp(600) && next.isNotEmpty() && !loading) more()
            }
        }
        column.addView(scroll, LinearLayout.LayoutParams(MATCH, 0, 1f))
        loadFirst()
        return column
    }

    private fun drawChips() {
        chips.removeAllViews()
        chips.addView(ui.chips(listOf("" to "Everything", "movie" to "Movies", "episode" to "Episodes"), kind) {
            kind = it
            drawChips()
            loadFirst()
        })
    }

    override fun refresh() {
        if (built) loadFirst()
    }

    override fun hidden() {
        Api.main.removeCallbacks(typing)
    }

    private fun loadFirst() {
        gen++
        loading = false
        next = ""
        lastDay = ""
        count = 0
        group = null
        list.removeAllViews()
        footer.removeAllViews()
        more()
    }

    private fun more() {
        val my = gen
        loading = true
        footer.removeAllViews()
        footer.addView(ui.spinner(), FrameLayout.LayoutParams(MATCH, ui.dp(80)))
        val path = "/api/history" + Api.query("user" to app.userAll(), "q" to query, "kind" to kind, "before" to next, "limit" to "50")
        Api.async({ Api.json(app, path) }, { d ->
            if (my != gen) return@async
            loading = false
            next = d.optString("next")
            add(d.list("items"))
            footer.removeAllViews()
            val end = when {
                next.isNotEmpty() -> ui.button("Load more", false) { more() }
                count == 0 && query.isNotEmpty() -> ui.text("Nothing matches “$query”.", 16f, C.MUTED)
                count == 0 -> ui.text("No plays yet.", 16f, C.MUTED)
                else -> ui.text("That's everything.", 14f, C.MUTED)
            }
            if (next.isEmpty()) end.gravity = Gravity.CENTER
            footer.addView(end, FrameLayout.LayoutParams(MATCH, WRAP).apply { topMargin = ui.dp(16) })
        }, { e ->
            if (my != gen) return@async
            loading = false
            if (count == 0) app.showProblem(footer, e) { loadFirst() }
            else {
                footer.removeAllViews()
                footer.addView(ui.button("Couldn't load more. Try again", false) { more() }, FrameLayout.LayoutParams(MATCH, WRAP).apply { topMargin = ui.dp(16) })
            }
        })
    }

    private var group: LinearLayout? = null

    private fun add(items: List<JSONObject>) {
        for (p in items) {
            val at = p.optLong("watched_at")
            val day = Fmt.day(at)
            if (day != lastDay || group == null) {
                lastDay = day
                list.addView(ui.heading(day))
                group = ui.list(emptyList())
                list.addView(group)
            } else {
                group?.addView(View(app).apply { setBackgroundColor(C.LINE) }, LinearLayout.LayoutParams(MATCH, 1))
            }
            val m = p.optJSONObject("media") ?: JSONObject()
            val who = if (app.person == "all") app.display(p.optString("user")) else ""
            val via = p.optString("player").ifEmpty { p.optString("source") }
            val sub = Fmt.mediaSub(m) + "\n" + listOf(Fmt.time(at), who, via).filter { it.isNotEmpty() }.joinToString(" · ")
            val id = m.optLong("id")
            group?.addView(ui.row(Fmt.mediaMain(m), sub, null, C.ACCENT, if (id > 0) ({ app.push(TitleScreen(app, id)) }) else null))
            count++
        }
    }
}

// ---------- Now playing ----------

class NowPlayingScreen(app: MainActivity) : DataScreen<JSONObject>(app) {
    override val title get() = "Now playing"
    private var busy = false
    private val tick = object : Runnable {
        override fun run() {
            if (!busy) refresh()
            Api.main.postDelayed(this, 15000)
        }
    }

    private var seen = false

    override fun shown() {
        Api.main.removeCallbacks(tick)
        Api.main.postDelayed(tick, 15000)
        if (seen) refresh() // coming back to it: show what is playing now
        seen = true
    }

    override fun hidden() {
        Api.main.removeCallbacks(tick)
    }

    override fun destroy() {
        Api.main.removeCallbacks(tick)
    }

    override fun fetch(): JSONObject = Api.json(app, "/api/now-playing")

    override fun render(d: JSONObject): View {
        val items = d.list("items")
        if (items.isEmpty()) return ui.message("Nothing is playing", "Anything that starts playing shows up here.")
        val (scroll, page) = ui.page()
        for (p in items) {
            val card = ui.card().apply { setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(14)) }
            val paused = p.optString("state") == "pause"
            val head = ui.hbox()
            head.addView(ui.tag(if (paused) "Paused" else "Playing", if (paused) C.MUTED else C.OK))
            card.addView(head)
            val m = p.optJSONObject("media") ?: JSONObject()
            val id = m.optLong("id")
            val name = ui.text(p.optString("display").ifEmpty { Fmt.mediaMain(m) }, 18f, C.INK, true).apply { setPadding(0, ui.dp(8), 0, ui.dp(2)) }
            if (id > 0 && m.optString("kind") != "track") {
                name.setTextColor(C.ACCENT)
                name.setOnClickListener { app.push(TitleScreen(app, id)) }
            }
            card.addView(name)
            val who = listOf(p.optString("user"), p.optString("player").ifEmpty { p.optString("source") }).filter { it.isNotEmpty() }
            card.addView(ui.text(who.joinToString(" · "), 15f, C.MUTED))
            val progress = p.optDouble("progress", 0.0).coerceIn(0.0, 100.0)
            card.addView(ProgressBar(app, null, android.R.attr.progressBarStyleHorizontal).apply {
                max = 1000
                this.progress = (progress * 10).toInt()
                progressTintList = ColorStateList.valueOf(C.ACCENT)
                progressBackgroundTintList = ColorStateList.valueOf(C.LINE)
            }, LinearLayout.LayoutParams(MATCH, ui.dp(16)).apply { topMargin = ui.dp(8) })
            val finish = p.optDouble("finish_at", 90.0).let { if (it <= 0) 90.0 else it }
            card.addView(ui.text(String.format(java.util.Locale.US, "%.0f%% · ", progress) +
                (if (p.optBoolean("counted")) "Counted" else String.format(java.util.Locale.US, "Counts at %.0f%%", finish)), 14f, C.MUTED))
            card.addView(ui.button("End session", false) { end(p) }, LinearLayout.LayoutParams(MATCH, WRAP).apply { topMargin = ui.dp(12) })
            ui.add(page, card, 10)
        }
        return scroll
    }

    /** Stops the stream where BackTrackarr can, or only takes it off the list. */
    private fun end(p: JSONObject) {
        busy = true
        val canStop = p.optBoolean("can_stop")
        val who = listOf(p.optString("user"), p.optString("player")).filter { it.isNotEmpty() }.joinToString(" on ")
        val input = EditText(app).apply {
            hint = "Stopped from BackTrackarr"
            isSingleLine = true
        }
        val body = ui.vbox().apply { setPadding(ui.dp(22), ui.dp(4), ui.dp(22), 0) }
        if (canStop) {
            body.addView(ui.text("Message to show in Plex (optional)", 14f, C.MUTED))
            body.addView(input)
        }
        val source = p.optString("source").ifEmpty { "this source" }
        AlertDialog.Builder(app)
            .setTitle(if (canStop) "Stop playback?" else "Remove from Now playing?")
            .setMessage(p.optString("display") + (if (who.isEmpty()) "" else " · $who") +
                (if (canStop) "" else "\n\nBackTrackarr can't stop playback on $source, so this only takes it off the list."))
            .setView(body)
            .setNegativeButton("Cancel", null)
            .setPositiveButton(if (canStop) "Stop playback" else "Remove") { _, _ ->
                val form = mapOf("key" to p.optString("key"), "message" to input.text.toString().trim())
                Api.async({ Api.post(app, "/api/now-playing/end", form) }, {
                    busy = false
                    app.toast(if (canStop) "Playback stopped" else "Removed from Now playing")
                    refresh()
                }, { e ->
                    busy = false
                    if (e is ApiError && e.code == 404) refresh()
                    else if (e is ApiError && e.code == Api.AUTH) app.signIn()
                    else app.toast(e.message ?: "Couldn't end this session. Try again.")
                })
            }
            .setOnDismissListener { busy = false }
            .show()
    }
}

// ---------- For you: recommendations ----------

class RecsScreen(app: MainActivity) : DataScreen<JSONObject>(app) {
    override val title get() = "For you"
    private var kind = "movie"

    override fun fetch(): JSONObject = Api.json(app, "/api/recs" + Api.query("user" to app.userOne(), "kind" to kind))

    override fun render(d: JSONObject): View {
        val (scroll, page) = ui.page()
        page.addView(ui.chips(listOf("movie" to "Movies", "show" to "Shows", "" to "Both"), kind) {
            kind = it
            load(false)
        })
        val who = app.display(d.optString("user").ifEmpty { app.userOne() })
        page.addView(ui.text("Picked for $who from what they've watched.", 14f, C.MUTED).apply { setPadding(ui.dp(4), ui.dp(8), ui.dp(4), 0) })
        val items = d.list("items")
        if (items.isEmpty()) {
            ui.add(page, ui.card().apply {
                addView(ui.text("Nothing to suggest yet. The website can make a new list.", 16f, C.MUTED).apply { setPadding(0, ui.dp(8), 0, ui.dp(8)) })
            }, 12)
        }
        for (r in items) {
            val card = ui.card().apply { setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(14)) }
            val year = r.optInt("year")
            card.addView(ui.text(r.optString("title") + if (year > 0) " ($year)" else "", 18f, C.INK, true))
            val tags = ui.hbox().apply { setPadding(0, ui.dp(6), 0, ui.dp(2)) }
            val isShow = r.optString("kind") == "show"
            tags.addView(ui.tag(if (isShow) "Show" else "Movie", if (isShow) C.EPISODE else C.MOVIE))
            if (r.optBoolean("in_plex")) tags.addView(ui.tag("In Plex", C.OK), LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(6) })
            if (r.optString("added_to").isNotEmpty()) tags.addView(ui.tag("Added to " + r.optString("added_to"), C.ACCENT), LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(6) })
            card.addView(tags)
            val scores = ArrayList<String>()
            if (r.optDouble("imdb_rating", 0.0) > 0) scores.add(String.format(java.util.Locale.US, "IMDb %.1f", r.optDouble("imdb_rating")))
            if (r.optDouble("tmdb_rating", 0.0) > 0) scores.add(String.format(java.util.Locale.US, "TMDB %.1f", r.optDouble("tmdb_rating")))
            if (r.optString("rt").isNotEmpty()) scores.add("Rotten Tomatoes " + r.optString("rt"))
            if (scores.isNotEmpty()) card.addView(ui.text(scores.joinToString(" · "), 14f, C.ACCENT, true).apply { setPadding(0, ui.dp(4), 0, 0) })
            val reason = r.optString("reason")
            if (reason.isNotEmpty()) card.addView(ui.text(reason, 15f, C.INK).apply { setPadding(0, ui.dp(6), 0, 0) })
            val overview = r.optString("overview")
            if (overview.isNotEmpty()) {
                val t = ui.text(overview, 15f, C.MUTED).apply {
                    setPadding(0, ui.dp(6), 0, 0)
                    maxLines = 3
                    ellipsize = android.text.TextUtils.TruncateAt.END
                }
                t.setOnClickListener { t.maxLines = if (t.maxLines == 3) 100 else 3 }
                card.addView(t)
            }
            val because = r.optJSONArray("because")
            if (because != null && because.length() > 0) {
                val names = (0 until because.length()).mapNotNull { because.optJSONObject(it)?.optString("t") }.filter { it.isNotEmpty() }
                if (names.isNotEmpty()) card.addView(ui.text("Because you watched " + names.joinToString(", "), 14f, C.MUTED).apply { setPadding(0, ui.dp(6), 0, 0) })
            }
            val providers = r.strings("providers")
            if (providers.isNotEmpty()) card.addView(ui.text("Streams on " + providers.joinToString(", "), 14f, C.MUTED).apply { setPadding(0, ui.dp(6), 0, 0) })
            ui.add(page, card, 12)
        }
        ui.add(page, ui.button("Open For you on the website", false) {
            app.openLink("/recs" + Api.query("user" to app.userOne()))
        }, 18)
        return scroll
    }
}

// ---------- More: the rest of the site, and the app's settings ----------

class MoreScreen(app: MainActivity) : Screen(app) {
    override val title get() = "More"
    override val refreshable get() = false
    private val box = FrameLayout(app)

    override fun build(): View {
        draw()
        return box
    }

    override fun refresh() {
        if (built) draw()
    }

    private fun draw() {
        box.removeAllViews()
        val (scroll, page) = ui.page()
        page.addView(ui.heading("On the website"))
        val pages = listOf(
            "Library" to "/library", "Books" to "/books", "Comics" to "/comics", "Games" to "/games",
            "Streaming" to "/streaming", "Import" to "/import", "Sync" to "/sync", "Connections" to "/connections",
            "Auto-delete" to "/autodelete", "Jobs" to "/jobs", "Health" to "/health", "Notifications" to "/notifications",
            "Settings" to "/settings", "Security" to "/security", "Setup" to "/setup", "Full website" to "/")
        page.addView(ui.list(pages.map { (label, path) -> ui.row(label, null, null) { app.openLink(path) } }))

        page.addView(ui.heading("This app"))
        val alerts = ui.vbox()
        val on = Alerts.enabled(app)
        val switchRow = ui.hbox().apply { minimumHeight = ui.dp(64) }
        val texts = ui.vbox()
        texts.addView(ui.text("New episode alerts", 16f, C.INK, true))
        texts.addView(ui.text("A notification when the next episode of a show ${app.display(app.defaultPerson)} is watching is ready. Checks about once an hour.", 14f, C.MUTED))
        switchRow.addView(texts, LinearLayout.LayoutParams(0, WRAP, 1f))
        val toggle = Switch(app).apply {
            isChecked = on
            setOnCheckedChangeListener { _, checked ->
                Alerts.setEnabled(app, checked)
                if (checked && !Alerts.allowed(app)) app.requestNotifications()
                draw()
            }
        }
        switchRow.addView(toggle, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(12) })
        switchRow.setOnClickListener { toggle.toggle() }
        alerts.addView(switchRow)
        if (on && !Alerts.allowed(app)) {
            alerts.addView(ui.button("Allow notifications", true) { app.requestNotifications() }, LinearLayout.LayoutParams(MATCH, WRAP).apply { bottomMargin = ui.dp(10) })
        }
        page.addView(ui.card().apply {
            setPadding(ui.dp(16), ui.dp(6), ui.dp(16), ui.dp(6))
            addView(alerts)
        })
        ui.gap(page, 10)
        page.addView(ui.list(listOf(
            ui.row("Change server", app.server().ifEmpty { "Not set" }, null) { app.askForServer() },
            ui.row("Sign out", null, null) { app.signOut() })))
        val version = app.me?.optString("version") ?: ""
        page.addView(ui.text("App 2.0.0" + if (version.isNotEmpty()) " · Server $version" else "", 13f, C.MUTED).apply {
            gravity = Gravity.CENTER
            setPadding(0, ui.dp(20), 0, 0)
        })
        box.addView(scroll)
    }
}
