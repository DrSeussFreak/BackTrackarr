package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.content.Context
import android.content.res.ColorStateList
import android.net.Uri
import android.text.Editable
import android.text.TextUtils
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

// ---------- Home: what's playing, the totals, and Continue watching ----------

class HomeData(val stats: JSONObject, val next: JSONObject, val playing: List<JSONObject>)

class DashboardScreen(app: MainActivity) : DataScreen<HomeData>(app) {
    override val title get() = "Home"

    override fun fetch(): HomeData {
        val stats = Api.json(app, "/api/stats" + Api.query("user" to app.userAll()))
        val next = Api.json(app, "/api/upnext" + Api.query("user" to app.userOne()))
        val playing = try { Api.json(app, "/api/now-playing").list("items") } catch (e: Exception) { emptyList() }
        return HomeData(stats, next, playing)
    }

    override fun render(d: HomeData): View {
        val stats = d.stats
        val next = d.next
        val (scroll, page) = ui.page()
        page.addView(ui.title(if (app.person == "all") "Everyone" else app.display(app.person)))

        if (d.playing.isNotEmpty()) {
            page.addView(ui.heading("Now playing"))
            page.addView(ui.list(d.playing.map { p ->
                val m = p.optJSONObject("media") ?: JSONObject()
                val paused = p.optString("state") == "pause"
                val who = listOf(p.optString("user").let { if (it.isEmpty()) it else app.display(it) }, playerLabel(p)).filter { it.isNotEmpty() }.joinToString(" · ")
                val pct = String.format(java.util.Locale.US, "%.0f%%", p.optDouble("progress", 0.0))
                ui.row(p.optString("display").ifEmpty { Fmt.mediaMain(m) }, "$who · $pct", if (paused) "Paused" else "Playing",
                    if (paused) C.MUTED else C.OK, ui.thumb(Fmt.mediaMain(m), m.optString("kind"))) { app.push(NowPlayingScreen(app)) }
            }))
        }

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
                line.addView(ui.stat(tiles[j].first, tiles[j].second), LinearLayout.LayoutParams(0, WRAP, 1f).apply {
                    if (j == i) marginEnd = ui.dp(6) else marginStart = ui.dp(6)
                })
            }
            ui.add(page, line, if (i == 0) 14 else 12)
        }

        val who = if (app.person == "all") " · " + app.display(app.userOne()) else ""
        page.addView(ui.heading("Continue watching$who"))
        val episodes = next.list("episodes")
        val movies = next.list("movies")
        val soon = next.list("coming_soon")
        if (episodes.isEmpty() && movies.isEmpty() && soon.isEmpty()) {
            page.addView(ui.empty("You're caught up", "Nothing new is due soon."))
        }
        if (episodes.isNotEmpty()) {
            page.addView(ui.list(episodes.map { e ->
                val show = e.optString("show")
                val more = e.optInt("more")
                val season = e.optInt("season")
                // Like the site's poster card: the show's name opens the show,
                // the rest of the row (the episode) opens its season.
                ui.row(link(show) { app.openShow(show) }, Fmt.ep(season, e.optInt("episode")) + e.optString("title").let { if (it.isEmpty()) "" else " · $it" },
                    if (more > 0) "+$more more" else null, C.ACCENT, ui.thumb(show, "episode")) { app.openShow(show, season) }
            }))
        }
        if (movies.isNotEmpty()) {
            page.addView(ui.heading("Sequels and prequels"))
            page.addView(ui.list(movies.map { m ->
                val year = m.optInt("year")
                val after = m.optString("after")
                ui.row(m.optString("title") + if (year > 0) " ($year)" else "",
                    if (after.isEmpty()) m.optString("series") else TextUtils.concat("After ", link(after) { app.openFind("movie", after) }),
                    m.optString("kind"), C.ACCENT, ui.thumb(m.optString("title"), "movie")) { app.openFind("movie", m.optString("title"), year) }
            }))
        }
        if (soon.isNotEmpty() && !app.isHidden("calendar")) { // calendar hidden: no Coming soon either
            page.addView(ui.heading("Coming soon"))
            if (next.optBoolean("coming_soon_pending")) page.addView(ui.text("Still asking Sonarr and Radarr…", 13f, C.MUTED))
            val now = System.currentTimeMillis() / 1000
            page.addView(ui.list(soon.map { s ->
                val at = s.optLong("at")
                val episode = s.optString("kind") == "episode"
                val whenText = if (s.optBoolean("date_only")) Fmt.day(at) else Fmt.whenText(at)
                val note = when {
                    episode && at <= now && s.optBoolean("here") -> "✓ Ready"
                    episode && at <= now -> "Aired, not here yet"
                    else -> s.optString("what")
                }
                val sub = listOf(s.optString("detail"), whenText).filter { it.isNotEmpty() }.joinToString(" · ")
                val name = s.optString("title")
                val lead = ui.thumb(name, if (episode) "episode" else "movie")
                // An episode: its show's name opens the show, the row its season. Anything else opens the movie.
                val season = if (s.has("season") && !s.isNull("season")) s.optInt("season", -1) else -1
                if (episode) ui.row(link(name) { app.openShow(name) }, sub, note, if (note == "✓ Ready") C.OK else C.ACCENT, lead) { app.openShow(name, season) }
                else ui.row(name, sub, note, C.ACCENT, lead) { app.openFind(s.optString("kind"), name) }
            }))
            ui.add(page, ui.button("Open the calendar", false) { app.selectTabIfOther(3) }, 10)
        } else if (next.optString("coming_soon_problem").isNotEmpty()) {
            page.addView(ui.text(next.optString("coming_soon_problem"), 13f, C.MUTED).apply { setPadding(ui.dp(4), ui.dp(14), ui.dp(4), 0) })
        }

        ui.add(page, ui.button("Your year in review", false) {
            app.openLink("/year" + Api.query("user" to app.userAll()))
        }, 14)
        ui.add(page, ui.button("Customize the Home cards", false) {
            app.push(BlocksScreen(app, "/home/customize"))
        }, 10)

        val top = stats.list("top_shows").take(5)
        if (top.isNotEmpty()) {
            page.addView(ui.heading("Most watched shows"))
            page.addView(ui.list(top.map { s ->
                val name = s.optString("name")
                ui.row(name, null, Fmt.plural(s.optInt("count"), "play"), C.MUTED, ui.thumb(name, "episode")) { app.push(ShowScreen(app, name)) }
            }))
        }
        val again = stats.list("rewatched").take(5)
        if (again.isNotEmpty()) {
            page.addView(ui.heading("Most rewatched"))
            page.addView(ui.list(again.map { s ->
                val name = s.optString("name")
                // "Show · S01E02" opens that season; anything else the movie.
                ui.row(name, null, Fmt.num(s.optLong("count")) + "×", C.MUTED) { app.openRanked(name) }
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
        val column = ui.vbox().apply { setPadding(ui.dp(16), ui.dp(12), ui.dp(16), 0) }
        val search = EditText(app).apply {
            hint = "Search your history"
            setHintTextColor(C.MUTED)
            setTextColor(C.INK)
            textSize = 17f
            isSingleLine = true
            imeOptions = EditorInfo.IME_ACTION_SEARCH
            background = ui.rounded(C.PANEL, 99, C.LINE)
            setPadding(ui.dp(18), 0, ui.dp(18), 0)
            minHeight = ui.dp(48)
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
        column.addView(search, LinearLayout.LayoutParams(MATCH, ui.dp(48)))
        chips = FrameLayout(app)
        column.addView(chips, LinearLayout.LayoutParams(MATCH, WRAP).apply { topMargin = ui.dp(6) })
        column.addView(ui.text("Press and hold a play to remove it.", 12f, C.MUTED).apply { setPadding(ui.dp(4), ui.dp(4), 0, 0) })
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
        // Pull down from the top to load the newest plays.
        column.addView(PullRefresh(app, ui) { done ->
            pullDone = done
            loadFirst()
        }.apply { setContent(scroll) }, LinearLayout.LayoutParams(MATCH, 0, 1f))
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
            pulled()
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
            pulled()
            if (count == 0) app.showProblem(footer, e) { loadFirst() }
            else {
                footer.removeAllViews()
                footer.addView(ui.button("Couldn't load more. Try again", false) { more() }, FrameLayout.LayoutParams(MATCH, WRAP).apply { topMargin = ui.dp(16) })
            }
        })
    }

    private var group: LinearLayout? = null
    private var pullDone: (() -> Unit)? = null

    private fun pulled() {
        pullDone?.invoke()
        pullDone = null
    }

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
            val via = playerLabel(p).ifEmpty { p.optString("source") }
            val show = m.optString("show_title")
            val episode = m.optString("kind") == "episode" && show.isNotEmpty()
            val season = m.optInt("season")
            val sub = TextUtils.concat(
                if (episode) link(Fmt.ep(season, m.optInt("episode"))) { app.openShow(show, season) } else Fmt.mediaSub(m),
                if (episode) m.optString("title").let { if (it.isEmpty()) "" else " · $it" } else "",
                "\n" + listOf(Fmt.time(at), who, via).filter { it.isNotEmpty() }.joinToString(" · "))
            val id = m.optLong("id")
            val row = ui.row(if (episode) link(show) { app.openShow(show) } else Fmt.mediaMain(m), sub, null, C.ACCENT, ui.thumb(Fmt.mediaMain(m), m.optString("kind")),
                if (id > 0) ({ app.push(TitleScreen(app, id)) }) else null)
            val playId = p.optLong("id")
            if (playId > 0) row.setOnLongClickListener {
                app.choose(Fmt.mediaMain(m), listOfNotNull(
                    if (id > 0) "Open" to { app.push(TitleScreen(app, id)) } else null,
                    "Remove this play from history…" to { app.removePlay(playId) { row.visibility = View.GONE } }))
                true
            }
            group?.addView(row)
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
            head.addView(ui.tag(if (paused) "Paused" else "Playing", if (paused) C.MUTED else C.OK, filled = !paused))
            card.addView(head)
            val m = p.optJSONObject("media") ?: JSONObject()
            val id = m.optLong("id")
            val name = ui.text(p.optString("display").ifEmpty { Fmt.mediaMain(m) }, 18f, C.INK, true).apply { setPadding(0, ui.dp(8), 0, ui.dp(2)) }
            if (id > 0 && m.optString("kind") != "track") {
                name.setTextColor(C.ACCENT)
                name.setOnClickListener { app.push(TitleScreen(app, id)) }
            }
            card.addView(name)
            val who = listOf(p.optString("user").let { if (it.isEmpty()) it else app.display(it) }, playerLabel(p).ifEmpty { p.optString("source") }).filter { it.isNotEmpty() }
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
        val who = listOf(p.optString("user").let { if (it.isEmpty()) it else app.display(it) }, playerLabel(p)).filter { it.isNotEmpty() }.joinToString(" on ")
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
    /** Movies and shows together ("") unless a kind was picked last time. */
    private var kind = Api.prefs(app).getString("recs_kind", "") ?: ""
    private var selecting = false
    private val picked = LinkedHashSet<Long>()
    private var last: JSONObject? = null
    private var countLabel: TextView? = null

    private fun redraw() {
        val d = last ?: return
        box.removeAllViews()
        box.addView(render(d))
    }

    /** For you's bulk buttons: the same as the site's "Select all" bar. */
    private fun bulk(d: JSONObject, what: String, button: View) {
        if (picked.isEmpty()) {
            app.toast("Tick at least one title first.")
            return
        }
        val form = ArrayList<Pair<String, String?>>()
        form.add("user" to app.userOne())
        picked.forEach { form.add("id" to it.toString()) }
        form.add("do" to what)
        d.optJSONObject("add_to")?.let { o ->
            o.optJSONArray("movie")?.optString(0)?.takeIf { it.isNotEmpty() }?.let { form.add("movie_instance" to it) }
            o.optJSONArray("show")?.optString(0)?.takeIf { it.isNotEmpty() }?.let { form.add("show_instance" to it) }
        }
        val n = Fmt.plural(picked.size, "title")
        val go = {
            app.press(button, "/recs/bulk", form, "Done") {
                picked.clear()
                selecting = false
                load(true)
            }
        }
        when (what) {
            "watched" -> app.confirm("Mark $n as already watched?", "They're added to your history on their release or air dates, and won't be recommended again.", "Already watched", go)
            "ignore" -> app.confirm("Ignore $n?", "They won't be recommended again. You can restore them from Ignored titles.", "Ignore", go)
            else -> go()
        }
    }

    private var where = ""
    private var sort = ""

    /**
     * The list, filtered and sorted as the site's Where and Sort by. A current
     * server does both (/api/recs?where=&sort=) and says so by echoing
     * "where"; for an older one the app does it here, and "What I can watch
     * now" asks the For you page (page JSON) which titles match.
     */
    override fun fetch(): JSONObject {
        val d = Api.json(app, "/api/recs" + Api.query("user" to app.userOne(), "kind" to kind,
            "where" to (mapOf("mine" to "streaming", "notplex" to "not-in-plex")[where] ?: where.ifEmpty { null }),
            "sort" to sort.ifEmpty { null }))
        if (d.has("where")) return d
        var items = d.list("items")
        when (where) {
            "plex" -> items = items.filter { it.optBoolean("in_plex") }
            "notplex" -> items = items.filter { !it.optBoolean("in_plex") }
            "mine" -> {
                val ids = HashSet<Long>()
                var p = 1
                while (p <= 40) {
                    val j = Api.page(app, "/recs" + Api.query("user" to app.userOne(), "kind" to kind, "where" to "mine", "page" to p.toString())).json
                        ?: throw ApiError(404, "Your BackTrackarr server needs updating for “What I can watch now”. Update it, or pick another filter.")
                    j.list("Recs").forEach { ids.add(it.optLong("id")) }
                    if (p >= j.optInt("Pages", 1)) break
                    p++
                }
                items = items.filter { it.optLong("id") in ids }
            }
        }
        fun rating(r: JSONObject) = r.optDouble("imdb_rating", 0.0).takeIf { it > 0 } ?: r.optDouble("tmdb_rating", 0.0)
        items = when (sort) {
            "rating" -> items.sortedByDescending { rating(it) }
            "year" -> items.sortedByDescending { it.optInt("year") }
            "title" -> items.sortedBy { it.optString("title").lowercase() }
            else -> items
        }
        d.put("items", org.json.JSONArray(items))
        return d
    }

    override fun render(d: JSONObject): View {
        last = d
        val (scroll, page) = ui.page()
        page.addView(ui.button("✨ Get new recommendations", true) {
            app.push(RecommendScreen(app, app.userOne()) { load(true) })
        }, LinearLayout.LayoutParams(MATCH, WRAP).apply { bottomMargin = ui.dp(10) })
        page.addView(ui.chips(listOf("" to "All", "show" to "TV", "movie" to "Movies"), kind) {
            kind = it
            Api.prefs(app).edit().putString("recs_kind", it).apply()
            picked.clear()
            load(false)
        })
        page.addView(ui.chips(listOf("" to "Anywhere", "mine" to "What I can watch now", "plex" to "In Plex", "notplex" to "Not in Plex"), where) {
            where = it
            picked.clear()
            load(false)
        })
        page.addView(ui.chips(listOf("" to "Newest added", "rating" to "Highest rated", "year" to "Newest release", "title" to "Title"), sort) {
            sort = it
            load(false)
        })
        val who = app.display(d.optString("user").ifEmpty { app.userOne() })
        page.addView(ui.text("Picked for $who from what they've watched.", 14f, C.MUTED).apply { setPadding(ui.dp(4), ui.dp(8), ui.dp(4), 0) })
        val items = d.list("items")
        if (items.isEmpty()) {
            ui.add(page, ui.card().apply {
                addView(ui.text(if (where.isNotEmpty()) "Nothing matches this filter. Try Anywhere." else "Nothing to suggest yet. Press “Get new recommendations” to make a list.", 16f, C.MUTED).apply { setPadding(0, ui.dp(8), 0, ui.dp(8)) })
            }, 12)
        } else {
            // Select several, then act on them all at once.
            val bar = ui.flow().apply { setPadding(0, ui.dp(10), 0, 0) }
            if (!selecting) bar.addView(ui.button("Select several…", false) { selecting = true; redraw() })
            else {
                bar.addView(ui.text("${picked.size} ticked", 15f, C.INK, true).apply { minHeight = ui.dp(46); gravity = Gravity.CENTER_VERTICAL; countLabel = this })
                bar.addView(ui.button(if (picked.size == items.size) "Untick all" else "Tick all", false) {
                    if (picked.size == items.size) picked.clear() else items.forEach { picked.add(it.optLong("id")) }
                    redraw()
                })
                val addTo = d.optJSONObject("add_to")
                if ((addTo?.optJSONArray("movie")?.length() ?: 0) + (addTo?.optJSONArray("show")?.length() ?: 0) > 0) {
                    val add = ui.button("Add ticked", false) {}
                    add.setOnClickListener { bulk(d, "add", add) }
                    bar.addView(add)
                }
                val seen = ui.button("Already watched", false) {}
                seen.setOnClickListener { bulk(d, "watched", seen) }
                bar.addView(seen)
                val ign = ui.button("Ignore ticked", false) {}
                ign.setOnClickListener { bulk(d, "ignore", ign) }
                bar.addView(ign)
                bar.addView(ui.button("Done", false) { selecting = false; picked.clear(); redraw() })
            }
            page.addView(bar)
        }
        for (r in items) {
            val card = ui.card().apply { setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(14)) }
            val year = r.optInt("year")
            val head = ui.hbox().apply { gravity = Gravity.TOP }
            if (selecting) {
                val rid = r.optLong("id")
                head.addView(ui.check("", rid in picked) { on ->
                    if (on) picked.add(rid) else picked.remove(rid)
                    countLabel?.text = "${picked.size} ticked"
                })
            }
            head.addView(ui.thumb(r.optString("title"), r.optString("kind"), 44), LinearLayout.LayoutParams(ui.dp(44), ui.dp(66)).apply { marginEnd = ui.dp(12) })
            val recTitle = r.optString("title")
            val nameView = ui.text(r.optString("title") + if (year > 0) " ($year)" else "", 17f, C.ACCENT, true).apply {
                // Like the site: in Plex opens its page here; otherwise its IMDb page.
                background = ui.pressable(android.graphics.drawable.ColorDrawable(0), 6)
                setOnClickListener {
                    if (r.optBoolean("in_plex")) app.openFind(r.optString("kind"), recTitle, year)
                    else app.openOutside(Uri.parse(r.optString("imdb").let {
                        if (it.isNotEmpty()) "https://www.imdb.com/title/$it/" else "https://www.imdb.com/find/?s=tt&q=" + Uri.encode(recTitle)
                    }))
                }
            }
            head.addView(nameView, LinearLayout.LayoutParams(0, WRAP, 1f))
            card.addView(head)
            val tags = ui.hbox().apply { setPadding(0, ui.dp(6), 0, ui.dp(2)) }
            val isShow = r.optString("kind") == "show"
            tags.addView(ui.kindTag(if (isShow) "show" else "movie"))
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
            val actions = ui.flow().apply { setPadding(0, ui.dp(10), 0, 0) }
            if (app.isHidden("watchlist")) {
                // no watchlist buttons while the watchlist is hidden
            } else if (r.optBoolean("on_watchlist")) {
                actions.addView(ui.button("★ On watchlist", false, on = true) { app.refreshTab(2) })
            } else {
                val want = ui.button("☆ Want to watch", false) {}
                want.setOnClickListener { addToWatchlist(r, want) }
                actions.addView(want)
            }
            val id = r.optLong("id")
            if (id > 0) {
                // Add to Radarr/Sonarr: one button per instance the server offers (default first).
                val addTo = d.optJSONObject("add_to")?.let { o -> o.optJSONArray(if (isShow) "show" else "movie") }
                if (addTo != null && r.optString("added_to").isEmpty()) {
                    for (i in 0 until addTo.length()) {
                        val inst = addTo.optString(i)
                        if (inst.isEmpty()) continue
                        val b = ui.button("Add to $inst", false) {}
                        b.setOnClickListener { recAction(b, "/recs/$id/arr", mapOf("instance" to inst), "Added to $inst", null) }
                        actions.addView(b)
                    }
                }
                if (d.optBoolean("seerr") && !r.optBoolean("in_plex")) {
                    val b = ui.button("Request", false) {}
                    b.setOnClickListener { recAction(b, "/recs/$id/seerr", emptyMap(), "Requested", null) }
                    actions.addView(b)
                }
                val seen = ui.button("Already watched", false) {}
                seen.setOnClickListener {
                    android.app.AlertDialog.Builder(app)
                        .setTitle("Already watched ${r.optString("title")}?")
                        .setMessage(if (isShow) "Its episodes are added to your history on their air dates, and it won't be recommended again." else "It's added to your history on its release date, and won't be recommended again.")
                        .setPositiveButton("Already watched") { _, _ -> recAction(seen, "/recs/$id/watched", emptyMap(), "Watched", card) }
                        .setNegativeButton("Cancel", null)
                        .show()
                }
                actions.addView(seen)
                val ignore = ui.button("Ignore", false) {}
                ignore.setOnClickListener { recAction(ignore, "/recs/$id/ignore", emptyMap(), "Ignored", card) }
                actions.addView(ignore)
            }
            if (!selecting) card.addView(actions)
            // Tapping the title finds it, with ratings and where to watch.
            head.setOnClickListener { app.openLink("/search" + Api.query("q" to r.optString("title"))) }
            ui.add(page, card, 12)
        }
        ui.add(page, ui.list(listOf(
            ui.row("Ignored titles", "Restore ones you ignored", null) { app.push(SetAsideScreen(app, app.userOne()) { load(true) }) },
            ui.row("Request history", "Past requests", null) { app.push(BlocksScreen(app, "/recs" + Api.query("user" to app.userOne()))) })), 18)
        return scroll
    }
}

/** Runs one of For you's buttons, as the site's does; [gone] leaves the list. */
private fun RecsScreen.recAction(button: TextView, path: String, form: Map<String, String?>, done: String, gone: View?) {
    button.isEnabled = false
    Api.async({ Api.action(app, path, form) }, { msg ->
        app.toast(msg.ifEmpty { done })
        if (Api.failed(msg)) {
            button.isEnabled = true
            return@async
        }
        if (gone != null) gone.visibility = View.GONE else {
            button.text = "✓ $done"
            button.setTextColor(C.ACCENT)
        }
    }, { e ->
        button.isEnabled = true
        if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "That didn't work. Try again.")
    })
}

/** Puts a suggestion on the watchlist, as the site's button does. */
private fun RecsScreen.addToWatchlist(r: JSONObject, button: TextView) {
    button.isEnabled = false
    val form = mapOf("kind" to r.optString("kind"), "title" to r.optString("title"),
        "year" to r.optInt("year").takeIf { it > 0 }?.toString(), "imdb" to r.optString("imdb").ifEmpty { null },
        "tmdb" to r.optInt("tmdb").takeIf { it > 0 }?.toString(), "tvdb" to r.optInt("tvdb").takeIf { it > 0 }?.toString(),
        "back" to "/watchlist")
    Api.async({ Api.action(app, "/watchlist/add", form) }, { msg ->
        button.text = "★ On watchlist"
        button.setTextColor(C.ACCENT)
        button.background = ui.rounded(C.PANEL, 8, C.ACCENT)
        app.toast(msg.ifEmpty { "Added to your watchlist" })
        app.refreshTab(2)
    }, { e ->
        button.isEnabled = true
        if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "Couldn't add it. Try again.")
    })
}

// ---------- Search: every title, show, book and game ----------

class SearchScreen(app: MainActivity, private val initial: String = "", private val checkIn: Boolean = false) : Screen(app) {
    override val title get() = if (checkIn) "Check in" else "Search"
    override val refreshable get() = false
    private var query = ""
    private var gen = 0
    private val results = ui.vbox()
    private lateinit var input: EditText
    private val typing = Runnable { search() }

    override fun build(): View {
        val column = ui.vbox().apply { setPadding(ui.dp(16), ui.dp(12), ui.dp(16), 0) }
        input = EditText(app).apply {
            hint = "Search movies, shows, books and games"
            setHintTextColor(C.MUTED)
            setTextColor(C.INK)
            textSize = 17f
            isSingleLine = true
            imeOptions = EditorInfo.IME_ACTION_SEARCH
            background = ui.rounded(C.PANEL, 99, C.ACCENT)
            setPadding(ui.dp(18), 0, ui.dp(18), 0)
            setText(initial)
            addTextChangedListener(object : TextWatcher {
                override fun beforeTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
                override fun onTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
                override fun afterTextChanged(s: Editable?) {
                    Api.main.removeCallbacks(typing)
                    Api.main.postDelayed(typing, 300)
                }
            })
            setOnEditorActionListener { v, action, event ->
                if (action == EditorInfo.IME_ACTION_SEARCH || event?.keyCode == KeyEvent.KEYCODE_ENTER) {
                    (app.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager).hideSoftInputFromWindow(v.windowToken, 0)
                    Api.main.removeCallbacks(typing)
                    search()
                    true
                } else false
            }
        }
        column.addView(input, LinearLayout.LayoutParams(MATCH, ui.dp(48)))
        val inner = ui.vbox().apply { setPadding(0, ui.dp(4), 0, ui.dp(24)) }
        inner.addView(results)
        column.addView(ScrollView(app).apply { addView(inner, FrameLayout.LayoutParams(MATCH, WRAP)) }, LinearLayout.LayoutParams(MATCH, 0, 1f))
        hint()
        if (initial.isNotBlank()) search()
        return column
    }

    override fun shown() {
        if (initial.isBlank() && query.isEmpty()) input.post {
            input.requestFocus()
            (app.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager).showSoftInput(input, 0)
        }
    }

    override fun hidden() {
        Api.main.removeCallbacks(typing)
        (app.getSystemService(Context.INPUT_METHOD_SERVICE) as InputMethodManager).hideSoftInputFromWindow(input.windowToken, 0)
    }

    private fun hint() {
        results.removeAllViews()
        results.addView(ui.text(if (checkIn) "What are you watching? Find it, open it, then tap ▶ I'm watching this now."
            else "Type a title, a show or an author. Tap a result to open it.", 14f, C.MUTED).apply { setPadding(ui.dp(4), ui.dp(16), ui.dp(4), 0) })
    }

    private fun search() {
        val q = input.text.toString().trim()
        query = q
        val my = ++gen
        if (q.isEmpty()) {
            hint()
            return
        }
        results.removeAllViews()
        results.addView(ui.spinner(), LinearLayout.LayoutParams(MATCH, ui.dp(80)))
        Api.async({ Api.json(app, "/api/search" + Api.query("q" to q)) }, { d ->
            if (my != gen) return@async
            results.removeAllViews()
            val items = d.list("items")
            if (items.isEmpty()) {
                ui.add(results, ui.empty("Nothing matches “$q”", "Check the spelling, or try part of the title."), 14)
            } else {
                ui.add(results, ui.list(items.map { h -> app.searchHit(h) }), 14)
            }
            ui.add(results, ui.button("All results for “$q”", false) { app.push(SearchResultsScreen(app, q)) }, 12)
        }, { e -> if (my == gen) {
            val box = FrameLayout(app)
            results.removeAllViews()
            results.addView(box)
            app.showProblem(box, e) { search() }
        } })
    }
}

/** One search result as a row: opens its page here, or the site's page for books and games. */
fun MainActivity.searchHit(h: JSONObject): View {
    val kind = h.optString("kind")
    val year = h.optInt("year")
    val name = h.optString("title") + if (year > 0) " ($year)" else ""
    val plays = h.optInt("plays")
    val sub = listOf(h.optString("label"), h.optString("sub").takeIf { kind != "episode" } ?: "").filter { it.isNotEmpty() }.joinToString(" · ")
    val open: () -> Unit = when {
        (kind == "movie" || kind == "episode") && h.optLong("id") > 0 -> ({ push(TitleScreen(this, h.optLong("id"))) })
        kind == "show" -> ({ push(ShowScreen(this, h.optString("title"))) })
        else -> ({ openLink(h.optString("url")) })
    }
    return ui.row(name, sub, if (plays > 0) "Watched" else null, C.OK, ui.thumb(h.optString("title"), kind), open)
}

// ---------- Admin: the site's gear menu, and the app's own settings ----------

class AdminScreen(app: MainActivity) : Screen(app) {
    override val title get() = "Admin"
    override val refreshable get() = false
    private val box = FrameLayout(app)

    override fun build(): View {
        draw()
        return box
    }

    override fun refresh() {
        if (built) draw()
    }

    /** A website page in the Admin menu, and what someone must be allowed to do to see it. */
    private class Place(val label: String, val sub: String, val path: String, val perm: String?)

    private fun draw() {
        box.removeAllViews()
        val (scroll, page) = ui.page()
        page.addView(ui.title("Admin"))
        page.addView(ui.text("Settings, imports and upkeep.", 14f, C.MUTED).apply { setPadding(ui.dp(2), 0, ui.dp(2), 0) })
        // The same groups as the site's Admin menu (layout.html).
        val groups = listOf(
            "Connect" to listOf(Place("Setup", "connect Plex and more", "/setup", "settings"), Place("Sync", "send plays out", "/sync", "sync"),
                Place("Import", "files and services", "/import", "import"), Place("Connections", "test each service", "/connections", "settings"),
                Place("Frontarr", "pair and addresses", "/frontarr/pair", "frontarr")),
            "Upkeep" to listOf(Place("Auto-delete", "", "/autodelete", "autodelete"), Place("Jobs", "", "/jobs", "jobs"), Place("Health", "", "/health", "health"),
                Place("App updates", "everything in Portainer", "/updates", "appupdates")),
            "People" to listOf(Place("People", "invites, roles and access", "/people", "people"),
                Place("Downloads", "who has what, on which device", "/downloads", null), Place("Requests", "what people ask for", "/requests", "requests")),
            "Preferences" to listOf(Place("Settings", "", "/settings", "settings"), Place("Appearance", "", "/appearance", "appearance"),
                Place("Notifications", "", "/notifications", "notifications"), Place("Notification center", "", "/notices", "notifications"),
                Place("Security", "", "/security", null)))
        for ((group, all) in groups) {
            val pages = all.filter { it.perm == null || app.allowed(it.perm) }
            if (pages.isEmpty()) continue
            page.addView(ui.heading(group))
            page.addView(ui.list(pages.map { ui.row(it.label, it.sub.ifEmpty { null }, null) { app.openLink(it.path) } }))
        }

        // Sections: the same switches as the website's Appearance page, saved to your sign-in.
        page.addView(ui.heading("Sections"))
        page.addView(ui.text("Turn off what you don't use. It leaves the tabs, Home and search, here and on the website. " +
            "Nothing is deleted. You can also long-press a tab to hide it.", 14f, C.MUTED).apply { setPadding(ui.dp(2), 0, ui.dp(2), ui.dp(6)) })
        val secs = ui.vbox()
        for (t in app.tabs) {
            val key = t.key ?: continue
            if (!app.allowed(key)) continue // not theirs to show: it stays hidden whatever the switch says
            val row = ui.hbox().apply { minimumHeight = ui.dp(52) }
            row.addView(ui.text(t.label, 16f, C.INK, true), LinearLayout.LayoutParams(0, WRAP, 1f))
            val sw = Switch(app).apply {
                isChecked = !app.isHidden(key)
                contentDescription = "Show ${t.label}"
                setOnCheckedChangeListener { b, checked ->
                    b.isEnabled = false
                    Api.async({ Api.post(app, "/sections", mapOf("key" to key, "hide" to if (checked) "0" else "1")) }, { r ->
                        b.isEnabled = true
                        app.applyHidden(r.optJSONArray("hidden"))
                    }, { e ->
                        b.isEnabled = true
                        app.toast("Couldn't save: ${e.message ?: "try again"}")
                        refresh()
                    })
                }
            }
            row.addView(sw, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(12) })
            row.setOnClickListener { sw.toggle() }
            secs.addView(row)
        }
        page.addView(ui.card().apply {
            setPadding(ui.dp(16), ui.dp(6), ui.dp(16), ui.dp(6))
            addView(secs)
        })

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
        // BackTrackarr's own notices, the ones that go to Discord.
        val noticesOn = Notices.enabled(app)
        val noticeRow = ui.hbox().apply { minimumHeight = ui.dp(64) }
        val noticeTexts = ui.vbox()
        noticeTexts.addView(ui.text("BackTrackarr notices", 16f, C.INK, true))
        noticeTexts.addView(ui.text("What your apps report (grabs, imports, problems and the rest), here as well as on Discord. Checks about every 15 minutes. Mute a kind on the Notifications page.", 14f, C.MUTED))
        noticeRow.addView(noticeTexts, LinearLayout.LayoutParams(0, WRAP, 1f))
        val noticeToggle = Switch(app).apply {
            isChecked = noticesOn
            setOnCheckedChangeListener { _, checked ->
                Notices.setEnabled(app, checked)
                if (checked && !Alerts.allowed(app)) app.requestNotifications()
                draw()
            }
        }
        noticeRow.addView(noticeToggle, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(12) })
        noticeRow.setOnClickListener { noticeToggle.toggle() }
        alerts.addView(noticeRow)
        // Answers to your own requests: off unless switched on.
        val requestsOn = Requests.enabled(app)
        if (app.canAsk()) {
            val reqRow = ui.hbox().apply { minimumHeight = ui.dp(64) }
            val reqTexts = ui.vbox()
            reqTexts.addView(ui.text("Answers to my requests", 16f, C.INK, true))
            reqTexts.addView(ui.text("A notification when something you asked for is approved or turned down. Checks about every 15 minutes.", 14f, C.MUTED))
            reqRow.addView(reqTexts, LinearLayout.LayoutParams(0, WRAP, 1f))
            val reqToggle = Switch(app).apply {
                isChecked = requestsOn
                setOnCheckedChangeListener { _, checked ->
                    Requests.setEnabled(app, checked)
                    if (checked && !Alerts.allowed(app)) app.requestNotifications()
                    draw()
                }
            }
            reqRow.addView(reqToggle, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(12) })
            reqRow.setOnClickListener { reqToggle.toggle() }
            alerts.addView(reqRow)
        }
        if ((on || noticesOn || (requestsOn && app.canAsk())) && !Alerts.allowed(app)) {
            alerts.addView(ui.button("Allow notifications", true) { app.requestNotifications() }, LinearLayout.LayoutParams(MATCH, WRAP).apply { bottomMargin = ui.dp(10) })
        }
        page.addView(ui.card().apply {
            setPadding(ui.dp(16), ui.dp(6), ui.dp(16), ui.dp(6))
            addView(alerts)
        })
        ui.gap(page, 10)
        page.addView(ui.list(listOf(
            ui.row("Now playing", "What is playing right now, and stop it", null) { app.push(NowPlayingScreen(app)) },
            ui.row("Year in review", "Hours, top titles and more, by year", null) { app.openLink("/year" + Api.query("user" to app.userAll())) },
            ui.row("What's new", "What changed in each app update", null) { WhatsNew.showAll(app) },
            ui.row("Change server", app.server().ifEmpty { "Not set" }, null) { app.askForServer() },
            ui.row("Sign out", null, null) { app.signOut() })))
        val version = app.me?.optString("version") ?: ""
        page.addView(ui.text("App " + appVersion(app) + if (version.isNotEmpty()) " · Server $version" else "", 13f, C.MUTED).apply {
            gravity = Gravity.CENTER
            setPadding(0, ui.dp(20), 0, 0)
        })
        box.addView(scroll)
    }
}

/** This app's version, as installed. */
fun appVersion(app: MainActivity): String = try {
    app.packageManager.getPackageInfo(app.packageName, 0).versionName ?: ""
} catch (e: Exception) { "" }
