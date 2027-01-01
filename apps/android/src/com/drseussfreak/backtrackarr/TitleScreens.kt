package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.app.DatePickerDialog
import android.app.TimePickerDialog
import android.content.res.ColorStateList
import android.text.TextUtils
import android.text.format.DateFormat
import android.view.View
import android.widget.CheckBox
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.TextView
import org.json.JSONObject
import java.text.SimpleDateFormat
import java.util.Calendar
import java.util.Locale

/** The chips under a title on its banner: kind, score, date, length, rating. */
private fun heroChips(app: MainActivity, body: LinearLayout, kind: String, info: JSONObject?, extra: List<String> = emptyList()) {
    val ui = app.ui
    val chips = ui.flow(6).apply { setPadding(0, ui.dp(12), 0, 0) }
    if (kind.isNotEmpty()) chips.addView(ui.heroChip(kind.replaceFirstChar { it.uppercase() },
        if (kind == "movie") 0xFF7C3AED.toInt() else 0xFF0369A1.toInt(), 0xFFFFFFFF.toInt()))
    val score = info?.optDouble("score", 0.0) ?: 0.0
    if (score > 0) chips.addView(ui.heroChip(String.format(Locale.US, "★ %.1f TMDB", score), C.STAR, 0xFF1C1C1A.toInt()))
    if (info != null) {
        info.optString("released").let { if (it.isNotEmpty()) chips.addView(ui.heroChip(it)) }
        info.optInt("minutes").let { if (it > 0) chips.addView(ui.heroChip("$it min")) }
        listOf("rated", "network", "status").forEach { k -> info.optString(k).let { if (it.isNotEmpty()) chips.addView(ui.heroChip(it)) } }
        info.optInt("seasons").let { if (it > 0) chips.addView(ui.heroChip(Fmt.plural(it, "season"))) }
    }
    extra.forEach { chips.addView(ui.heroChip(it)) }
    if (chips.childCount > 0) body.addView(chips)
    info?.optString("tagline")?.let { if (it.isNotEmpty()) body.addView(ui.text(it, 14f, C.HERO_MUTED).apply {
        setTypeface(typeface, android.graphics.Typeface.ITALIC)
        setPadding(0, ui.dp(10), 0, 0)
    }) }
}

/** The site's "titledetails": the story, people, genres and what's next. */
private fun detailsBlock(app: MainActivity, page: LinearLayout, info: JSONObject?) {
    if (info == null) return
    val ui = app.ui
    val card = ui.card()
    val summary = info.optString("summary")
    if (summary.isNotEmpty()) {
        val t = ui.text(summary, 15f, C.INK).apply {
            maxLines = 6
            ellipsize = TextUtils.TruncateAt.END
        }
        t.setOnClickListener { t.maxLines = if (t.maxLines == 6) 200 else 6 }
        card.addView(t)
    }
    val next = info.optString("next_air")
    if (next.isNotEmpty()) card.addView(ui.text("Next episode: $next" + info.optString("next_name").let { if (it.isEmpty()) "" else ", “$it”" }, 14f, C.ACCENT, true).apply { setPadding(0, ui.dp(8), 0, 0) })
    val genres = info.strings("genres")
    if (genres.isNotEmpty()) card.addView(ui.text(genres.joinToString(" · "), 13f, C.MUTED).apply { setPadding(0, ui.dp(8), 0, 0) })
    info.strings("crew").forEach { card.addView(ui.text(it, 13f, C.MUTED).apply { setPadding(0, ui.dp(4), 0, 0) }) }
    val studio = info.optString("studio")
    if (studio.isNotEmpty()) card.addView(ui.text(studio, 13f, C.MUTED).apply { setPadding(0, ui.dp(4), 0, 0) })
    val people = info.list("people")
    val cast = if (people.isNotEmpty()) people.take(12).map { p ->
        p.optString("name") + p.optString("role").let { if (it.isEmpty()) "" else " as $it" }
    } else info.strings("cast").take(12)
    if (cast.isNotEmpty()) card.addView(ui.text("Cast: " + cast.joinToString(", "), 13f, C.MUTED).apply { setPadding(0, ui.dp(8), 0, 0) })
    if (card.childCount > 0) ui.add(page, card, 14)
}

/** Where it is (Plex, Sonarr, Radarr) and links elsewhere (IMDb, TMDB...). */
private fun linksBlock(app: MainActivity, page: LinearLayout, info: JSONObject?) {
    val ui = app.ui
    val library = info?.list("library") ?: emptyList()
    if (library.isNotEmpty()) {
        page.addView(ui.heading("In your library"))
        page.addView(ui.list(library.map { l ->
            val url = l.optString("url")
            ui.row(l.optString("where"), l.optString("note"), null, C.ACCENT, null, if (url.isEmpty()) null else ({ app.openLink(url) }))
        }))
    }
    val links = info?.list("links") ?: emptyList()
    if (links.isNotEmpty()) {
        page.addView(ui.heading("Links"))
        val row = ui.flow()
        links.forEach { l -> row.addView(ui.button(l.optString("name"), false) { app.openLink(l.optString("url")) }) }
        page.addView(row)
    }
}

/** Everyone else's ratings, as the site lists them. */
private fun ratingsBlock(app: MainActivity, page: LinearLayout, ratings: List<JSONObject>, title: String = "Ratings") {
    if (ratings.isEmpty()) return
    val ui = app.ui
    page.addView(ui.heading(title))
    page.addView(ui.list(ratings.map { r ->
        ui.row(app.display(r.optString("User")) + "'s rating", Fmt.day(r.optLong("At")), "★ " + Fmt.score(r.optDouble("Rating", 0.0)) + " of 10", C.STAR)
    }))
}

/** Puts a movie or a show on the watchlist. The site adds a show for an episode. */
private fun addToWatchlist(app: MainActivity, m: JSONObject, button: TextView, after: () -> Unit) {
    val episode = m.optString("kind") == "episode"
    val ids = (if (episode) m.optJSONObject("show_ids") else m.optJSONObject("ids")) ?: JSONObject()
    val form = mapOf(
        "kind" to if (episode || m.optString("kind") == "show") "show" else "movie",
        "title" to if (episode) m.optString("show_title") else m.optString("title"),
        "year" to (if (episode) 0 else m.optInt("year")).takeIf { it > 0 }?.toString(),
        "imdb" to if (episode) null else ids.optString("imdb").ifEmpty { null },
        "tmdb" to if (episode) null else ids.optInt("tmdb").takeIf { it > 0 }?.toString(),
        "tvdb" to ids.optInt("tvdb").takeIf { it > 0 && (episode || m.optString("kind") == "show") }?.toString(),
        "back" to "/watchlist")
    button.isEnabled = false
    Api.async({ Api.action(app, "/watchlist/add", form) }, { msg ->
        app.toast(msg.ifEmpty { "Added to your watchlist" })
        after()
        app.refreshTab(2)
    }, { e ->
        button.isEnabled = true
        if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "Couldn't add it. Try again.")
    })
}

/** The site's rating card: ten stars for one person. */
private class Stars(val app: MainActivity, val id: Long, val user: String, var rating: Double) {
    val ui = app.ui
    val card = ui.card()
    private val row = ui.hbox()
    private val note = ui.text("", 13f, C.MUTED)
    private val stars = ArrayList<TextView>()

    init {
        val label = if (app.people.size > 1) app.display(user) + "'s rating" else "Your rating"
        card.addView(ui.text(label, 13f, C.MUTED))
        for (i in 1..10) {
            val star = ui.text("★", 26f, C.LINE).apply {
                gravity = android.view.Gravity.CENTER
                contentDescription = "Rate $i of 10"
                isClickable = true
                background = ui.pressable(null, 99)
                setOnClickListener { rate(i.toDouble()) }
            }
            stars.add(star)
            row.addView(star, LinearLayout.LayoutParams(0, ui.dp(42), 1f))
        }
        card.addView(row)
        note.setOnClickListener { if (rating > 0) rate(0.0) }
        card.addView(note)
        draw()
    }

    private fun draw() {
        stars.forEachIndexed { i, s -> s.setTextColor(if (i + 1 <= rating) C.STAR else C.LINE) }
        note.text = if (rating > 0) Fmt.score(rating) + " of 10 · tap here to clear" else "Tap a star to rate"
    }

    private fun rate(r: Double) {
        val before = rating
        rating = r
        draw()
        Api.async({ Api.post(app, "/title/$id/rate", mapOf("rating" to Fmt.score(r), "user" to user)) }, { d ->
            app.toast(d.optString("message").ifEmpty { if (r == 0.0) "Rating cleared" else "Rated " + Fmt.score(r) + " of 10" })
        }, { e ->
            rating = before
            draw()
            if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "Couldn't save the rating.")
        })
    }
}

// ---------- a movie or an episode ----------

class TitleScreen(app: MainActivity, private val id: Long) : DataScreen<JSONObject>(app) {
    private var name = "Title"
    override val title get() = name
    private var watchId = 0L
    private var checkinId = 0L
    private var wantButton: TextView? = null
    private var checkButton: TextView? = null
    private var plezy: TextView? = null
    private var wantLabel = ""

    override fun fetch(): JSONObject = Api.json(app, "/api/title/$id" + Api.query("user" to app.userTitle()))

    override fun render(d: JSONObject): View {
        val m = d.optJSONObject("media") ?: JSONObject()
        val info = d.optJSONObject("info")
        val kind = m.optString("kind")
        val episode = kind == "episode"
        val show = m.optString("show_title")
        val code = Fmt.ep(m.optInt("season"), m.optInt("episode"))
        name = if (episode) "$show · $code" else Fmt.mediaMain(m)
        app.updateBars()

        val (scroll, page) = ui.page()
        val heading = if (episode) m.optString("title").ifEmpty { code } else Fmt.mediaMain(m)
        val eyebrow = if (episode) "$show · $code" else ""
        val (hero, body) = ui.hero(info?.optString("poster") ?: "", eyebrow, heading)
        heroChips(app, body, kind, info)

        val plays = d.list("plays")
        val canMark = d.optBoolean("can_mark")
        val actions = ui.flow().apply { setPadding(0, ui.dp(14), 0, 0) }
        val label = if (episode) "$show · $code" else heading
        if (kind == "movie" || episode) plezy = app.plezyButton().also { actions.addView(it) }
        if (canMark) {
            actions.addView(ui.heroButton(if (plays.isEmpty()) "✓ Mark as watched" else "✓ Watched again", primary = true) {
                app.push(MarkScreen(app, MarkTarget(kind, id = id, label = label)))
            })
            if (plays.isNotEmpty()) actions.addView(ui.heroButton("Mark as unwatched…") {
                app.push(UnmarkScreen(app, MarkTarget(kind, id = id, label = label)))
            })
        }
        var want: TextView? = null
        if ((kind == "movie" || (episode && show.isNotEmpty())) && !app.isHidden("watchlist")) {
            val w = ui.heroButton(if (episode) "☆ Want to watch the show" else "☆ Want to watch") {}
            w.setOnClickListener {
                if (watchId > 0) app.confirm("Take ${if (episode) show else heading} off your watchlist?", null, "Remove") {
                    app.press(w, "/watchlist/$watchId/remove", listOf("back" to "/title/$id"), "Removed from your watchlist") {
                        watchId = 0
                        heroState(w, false, if (episode) "☆ Want to watch the show" else "☆ Want to watch")
                        app.refreshTab(2)
                    }
                }
                else addToWatchlist(app, m, w) { probe() }
            }
            want = w
            actions.addView(w)
        }
        var check: TextView? = null
        if (canMark) {
            val c = ui.heroButton("▶ I'm watching this now") {}
            c.setOnClickListener { if (checkinId > 0) finishOrCancel(c) else checkIn(c) }
            check = c
            actions.addView(c)
        }
        if (episode && show.isNotEmpty()) {
            val drop = ui.heroButton("⊘ Drop show") {}
            var dropped = false
            drop.setOnClickListener {
                app.dropShow(show, app.userOne(), dropped) { now ->
                    dropped = now
                    heroState(drop, now, if (now) "⊘ Dropped · Undrop" else "⊘ Drop show")
                }
            }
            actions.addView(drop)
            Api.async({ Api.json(app, "/api/show" + Api.query("t" to show, "user" to app.userOne())).optBoolean("dropped") }, { now ->
                dropped = now
                if (now) heroState(drop, true, "⊘ Dropped · Undrop")
            }, {})
        }
        if (app.canAsk() && (kind == "movie" || episode)) actions.addView(ui.heroButton("＋ Ask for this") {
            app.askFor("title", if (episode) "$show $code" else heading, "library")
        })
        if (actions.childCount > 0) body.addView(actions)
        wantButton = want
        checkButton = check
        probe()
        page.addView(hero)

        if (episode && show.isNotEmpty()) {
            val line = ui.hbox()
            line.addView(ui.button("All seasons", false) { app.push(ShowScreen(app, show)) }, LinearLayout.LayoutParams(0, WRAP, 1f).apply { marginEnd = ui.dp(6) })
            line.addView(ui.button(Fmt.season(m.optInt("season")), false) { app.push(SeasonScreen(app, show, m.optInt("season"))) },
                LinearLayout.LayoutParams(0, WRAP, 1f).apply { marginStart = ui.dp(6) })
            ui.add(page, line, 12)
        }

        // The cards row: how often, and the stars.
        val who = app.userOne()
        val ratings = d.list("ratings")
        val mine = ratings.firstOrNull { it.optString("User") == who }?.optDouble("Rating", 0.0) ?: 0.0
        val user = d.optString("user")
        val watchedFor = if (user.isEmpty() || user == "all") "" else " · " + app.display(user)
        ui.add(page, ui.stat(if (plays.isEmpty()) "Not yet" else plays.size.toString() + "×", "Watched$watchedFor"), 14)
        if (canMark) ui.add(page, Stars(app, id, who, mine).card, 12)
        ratingsBlock(app, page, ratings.filter { it.optString("User") != who }, "Other ratings")

        detailsBlock(app, page, info)

        page.addView(ui.heading("Each time it was watched"))
        if (plays.isEmpty()) page.addView(ui.empty("Not watched yet", "Plays show up here as soon as someone finishes it."))
        else page.addView(ui.list(plays.map { p ->
            val via = playerLabel(p).ifEmpty { p.optString("source") }
            val r = ui.row(Fmt.whenText(p.optLong("watched_at")), listOf(app.display(p.optString("user")), via).filter { it.isNotEmpty() }.joinToString(" · "))
            val playId = p.optLong("id")
            if (playId > 0) r.addView(ui.rowLink("Remove") { app.removePlay(playId) { load(true); app.refreshTab(1) } })
            r
        }))
        linksBlock(app, page, info)
        autoDeleteBlock(app, page, info)
        return scroll
    }

    private fun heroState(b: TextView, on: Boolean, label: String) {
        b.text = label
        b.setTextColor(if (on) C.HERO_LINK else 0xFFFFFFFF.toInt())
        b.background = ui.heroButton(label, on = on) {}.background
    }

    /** The watchlist item and open check-in, which only the title's web page shows so far. */
    private fun probe() {
        val w = wantButton
        val c = checkButton
        val pz = plezy
        if (w == null && c == null && pz == null) return
        if (wantLabel.isEmpty()) wantLabel = w?.text?.toString() ?: ""
        Api.async({ app.titleState("/title/$id" + Api.query("user" to app.userOne())) }, { st ->
            watchId = st.watchId
            checkinId = st.checkinId
            if (pz != null) app.showPlezy(pz, st.plezy)
            if (w != null) heroState(w, watchId > 0, if (watchId > 0) "★ On watchlist" else wantLabel)
            if (c != null) heroState(c, checkinId > 0, if (checkinId > 0) "▶ Watching now · finish or cancel" else "▶ I'm watching this now")
        }, {})
    }

    /** Starts a check-in, as the site's "I'm watching this now". */
    private fun checkIn(button: TextView) {
        app.press(button, "/checkin", listOf("id" to id.toString(), "user" to app.userOne(), "back" to "/title/$id"), "Checked in") {
            probe()
            app.refreshTab(0)
        }
    }

    /** The site's ✓ Finished and Cancel check-in. */
    private fun finishOrCancel(button: TextView) {
        val cid = checkinId
        val after: (String) -> Unit = {
            checkinId = 0
            heroState(button, false, "▶ I'm watching this now")
            load(true)
            app.refreshTab(0)
        }
        app.choose("You're watching this now", listOf(
            "✓ Finished: record it as watched now" to { app.press(button, "/checkin/$cid/finish", listOf("back" to "/title/$id"), "Recorded as watched", after) },
            "Cancel check-in (no play is added)" to {
                app.confirm("Cancel the check-in?", "It stops without adding a play.", "Cancel check-in") {
                    app.press(button, "/checkin/$cid/cancel", listOf("back" to "/title/$id"), "Check-in cancelled", after)
                }
            }))
    }
}

// ---------- a show: its seasons ----------

class ShowScreen(app: MainActivity, private val show: String) : DataScreen<JSONObject>(app) {
    override val title get() = show
    private var watchId = 0L

    override fun fetch(): JSONObject = Api.json(app, "/api/show" + Api.query("t" to show, "user" to app.userTitle()))

    override fun render(d: JSONObject): View {
        val (scroll, page) = ui.page()
        val info = d.optJSONObject("info")
        val (hero, body) = ui.hero(info?.optString("poster") ?: "", "", show)
        heroChips(app, body, "show", info)
        val actions = ui.flow().apply { setPadding(0, ui.dp(14), 0, 0) }
        val plezy = app.plezyButton()
        actions.addView(plezy)
        actions.addView(ui.heroButton("✓ Mark the show as watched", primary = true) {
            app.push(MarkScreen(app, MarkTarget("show", show = show, label = show)))
        })
        if (d.optInt("plays") > 0) actions.addView(ui.heroButton("Mark as unwatched…") {
            app.push(UnmarkScreen(app, MarkTarget("show", show = show, label = show)))
        })
        val want = ui.heroButton("☆ Want to watch") {}
        fun showWatch() {
            want.text = if (watchId > 0) "★ On watchlist" else "☆ Want to watch"
            want.setTextColor(if (watchId > 0) C.HERO_LINK else 0xFFFFFFFF.toInt())
            want.background = ui.heroButton("", on = watchId > 0) {}.background
        }
        fun probe() = Api.async({ app.titleState("/show" + Api.query("t" to show, "user" to app.userOne())) }, { st ->
            watchId = st.watchId
            showWatch()
            app.showPlezy(plezy, st.plezy)
        }, {})
        want.setOnClickListener {
            if (watchId > 0) app.confirm("Take $show off your watchlist?", null, "Remove") {
                app.press(want, "/watchlist/$watchId/remove", listOf("back" to "/watchlist"), "Removed from your watchlist") {
                    watchId = 0
                    showWatch()
                    app.refreshTab(2)
                }
            }
            else {
                val m = JSONObject().put("kind", "show").put("title", show).put("ids", info?.optJSONObject("ids") ?: JSONObject())
                    .put("show_ids", info?.optJSONObject("ids") ?: JSONObject())
                addToWatchlist(app, m, want) { probe() }
            }
        }
        if (!app.isHidden("watchlist")) actions.addView(want) // a hidden watchlist takes its button too
        probe()
        // Drop / undrop: for the person picked, or the main person for Everyone.
        val dropUser = app.userOne()
        var dropped = d.optBoolean("dropped") && d.optString("user") == dropUser
        val drop = ui.heroButton(if (dropped) "⊘ Dropped · Undrop" else "⊘ Drop show", on = dropped) {}
        drop.setOnClickListener {
            app.dropShow(show, dropUser, dropped) { now ->
                dropped = now
                drop.text = if (now) "⊘ Dropped · Undrop" else "⊘ Drop show"
                drop.setTextColor(if (now) C.HERO_LINK else 0xFFFFFFFF.toInt())
                drop.background = ui.heroButton("", on = now) {}.background
            }
        }
        actions.addView(drop)
        if (app.canAsk()) actions.addView(ui.heroButton("＋ Ask for this") { app.askFor("title", show, "library") })
        if (d.optString("user") != dropUser) Api.async({ Api.json(app, "/api/show" + Api.query("t" to show, "user" to dropUser)).optBoolean("dropped") }, { now ->
            if (now && !dropped) {
                dropped = true
                drop.text = "⊘ Dropped · Undrop"
                drop.setTextColor(C.HERO_LINK)
                drop.background = ui.heroButton("", on = true) {}.background
            }
        }, {})
        body.addView(actions)
        page.addView(hero)
        progress(app, page, d)

        page.addView(ui.heading("Seasons"))
        page.addView(ui.list(d.list("seasons").map { s ->
            val n = s.optInt("number")
            val watched = s.optInt("watched")
            val total = s.optInt("total")
            val done = total > 0 && watched >= total
            ui.row(Fmt.season(n), "$watched of $total watched" + s.optLong("last").let { if (it > 0) " · last " + Fmt.dayIn(it) else "" },
                if (done) "✓ Done" else null, C.OK) { app.push(SeasonScreen(app, show, n)) }
        }))
        val ratings = d.list("ratings")
        ratingsBlock(app, page, ratings, "Ratings (average of the episodes)")
        detailsBlock(app, page, info)
        linksBlock(app, page, info)
        autoDeleteBlock(app, page, info)
        return scroll
    }
}

/** "Watched 12 of 40 episodes" with a bar, for whose plays are shown. */
private fun progress(app: MainActivity, page: LinearLayout, d: JSONObject) {
    val ui = app.ui
    val watched = d.optInt("watched")
    val total = d.optInt("total")
    val card = ui.card().apply { setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(14)) }
    card.addView(ui.text("Watched · " + app.display(d.optString("user")), 13f, C.MUTED))
    card.addView(ui.text("$watched of ${Fmt.plural(total, "episode")}", 22f, C.INK, true))
    card.addView(ProgressBar(app, null, android.R.attr.progressBarStyleHorizontal).apply {
        max = maxOf(total, 1)
        this.progress = watched
        progressTintList = ColorStateList.valueOf(C.ACCENT)
        progressBackgroundTintList = ColorStateList.valueOf(C.LINE)
    }, LinearLayout.LayoutParams(MATCH, ui.dp(14)).apply { topMargin = ui.dp(8) })
    ui.add(page, card, 14)
}

// ---------- one season's episodes ----------

class SeasonScreen(app: MainActivity, private val show: String, private val season: Int) : DataScreen<JSONObject>(app) {
    override val title get() = Fmt.season(season)

    override fun fetch(): JSONObject =
        Api.json(app, "/api/show" + Api.query("t" to show, "s" to season.toString(), "user" to app.userTitle()))

    override fun render(d: JSONObject): View {
        val (scroll, page) = ui.page()
        page.addView(ui.text(show, 14f, C.MUTED))
        page.addView(ui.title(Fmt.season(season)))
        progress(app, page, d)
        val actions = ui.flow().apply { setPadding(0, ui.dp(14), 0, 0) }
        val target = MarkTarget("season", show = show, season = season, label = "$show · " + Fmt.season(season))
        val plezy = app.plezyButton(hero = false)
        actions.addView(plezy)
        app.plezyFor(plezy, "/show" + Api.query("t" to show, "s" to season.toString()))
        actions.addView(ui.button("✓ Mark ${Fmt.season(season).lowercase(Locale.getDefault())} as watched") { app.push(MarkScreen(app, target)) })
        if (d.optInt("plays") > 0) actions.addView(ui.button("Mark as unwatched…", false) { app.push(UnmarkScreen(app, target)) })
        page.addView(actions)
        page.addView(ui.heading("Episodes"))
        page.addView(ui.list(d.list("episodes").map { e ->
            val n = e.optInt("number")
            val plays = e.optInt("plays")
            val aired = e.optBoolean("aired")
            val mediaId = e.optLong("media_id")
            val sub = listOf(e.optString("released"), e.optLong("last").let { if (it > 0) "watched " + Fmt.dayIn(it) else "" })
                .filter { it.isNotEmpty() }.joinToString(" · ")
            val (note, color) = when {
                plays > 0 -> (if (plays > 1) "✓ ×$plays" else "✓ Watched") to C.OK
                !aired -> "Not out yet" to C.MUTED
                else -> "Mark" to C.ACCENT
            }
            val open: (() -> Unit)? = when {
                mediaId > 0 -> ({ app.push(TitleScreen(app, mediaId)) })
                aired -> ({ app.push(MarkScreen(app, MarkTarget("season", show = show, season = season, episode = n, label = "$show · " + Fmt.ep(season, n)))) })
                else -> null
            }
            ui.row("$n. " + e.optString("title").ifEmpty { "Episode $n" }, sub, note, color, null, open)
        }))
        return scroll
    }
}

// ---------- Mark as watched: the plan first, then confirm ----------

class MarkTarget(val kind: String, val id: Long = 0, val show: String = "", val season: Int = 0, val episode: Int = 0, val label: String)

class MarkScreen(app: MainActivity, private val t: MarkTarget) : Screen(app) {
    override val title get() = "Mark as watched"
    private var who = app.userOne()
    private var mode = "now"
    private var at: Calendar? = null
    private var plex = true
    private var gen = 0
    private val options = FrameLayout(app)
    private val planBox = FrameLayout(app)

    override fun build(): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title(t.label))
        page.addView(options)
        page.addView(planBox)
        drawOptions()
        loadPlan()
        return scroll
    }

    override fun refresh() {
        if (built) loadPlan()
    }

    private fun fields(): Map<String, String?> = mapOf(
        "kind" to t.kind,
        "id" to (if (t.id > 0) t.id.toString() else null),
        "show" to t.show.ifEmpty { null },
        "season" to t.season.toString(),
        "episode" to (if (t.episode > 0) t.episode.toString() else null),
        "user" to who.ifEmpty { null },
        "when" to mode,
        "at" to at?.let { SimpleDateFormat("yyyy-MM-dd'T'HH:mm", Locale.US).format(it.time) })

    private fun drawOptions() {
        options.removeAllViews()
        val box = ui.vbox()
        box.addView(ui.heading("For"))
        val choosePerson: (() -> Unit)? = if (app.people.size > 1) ({ choosePerson() }) else null
        box.addView(ui.list(listOf(ui.row(app.display(who), null, if (choosePerson != null) "Change" else null, C.ACCENT, null, choosePerson))))
        box.addView(ui.heading("Watched"))
        box.addView(ui.chips(listOf("now" to "Now", "release" to "When it came out", "at" to "On a date I pick"), mode) { pick ->
            if (pick == "at") pickDate() else {
                mode = pick
                at = null
                drawOptions()
                loadPlan()
            }
        })
        val chosen = at
        if (mode == "at" && chosen != null) {
            box.addView(ui.row(Fmt.whenText(chosen.timeInMillis / 1000), null, "Change", C.ACCENT) { pickDate() })
        }
        options.addView(box)
    }

    private fun choosePerson() {
        val names = app.people.map { it.display }.toTypedArray()
        AlertDialog.Builder(app)
            .setTitle("Mark as watched for")
            .setSingleChoiceItems(names, app.people.indexOfFirst { it.name == who }) { d, which ->
                d.dismiss()
                who = app.people[which].name
                drawOptions()
                loadPlan()
            }
            .setNegativeButton("Cancel", null)
            .show()
    }

    private fun pickDate() {
        val start = at ?: Calendar.getInstance()
        val dialog = DatePickerDialog(app, { _, y, m, day ->
            TimePickerDialog(app, { _, h, min ->
                val c = Calendar.getInstance()
                c.set(y, m, day, h, min, 0)
                if (c.timeInMillis > System.currentTimeMillis()) c.timeInMillis = System.currentTimeMillis()
                at = c
                mode = "at"
                drawOptions()
                loadPlan()
            }, start.get(Calendar.HOUR_OF_DAY), start.get(Calendar.MINUTE), DateFormat.is24HourFormat(app)).show()
        }, start.get(Calendar.YEAR), start.get(Calendar.MONTH), start.get(Calendar.DAY_OF_MONTH))
        dialog.datePicker.maxDate = System.currentTimeMillis()
        dialog.show()
    }

    private fun loadPlan() {
        val my = ++gen
        planBox.removeAllViews()
        planBox.addView(ui.spinner(), FrameLayout.LayoutParams(MATCH, ui.dp(120)))
        val path = "/api/mark/plan" + Api.query(*fields().map { it.key to it.value }.toTypedArray())
        Api.async({ Api.json(app, path) }, { d -> if (my == gen) showPlan(d) }, { e ->
            if (my == gen) app.showProblem(planBox, e) { loadPlan() }
        })
    }

    private fun kv(card: LinearLayout, label: String, value: String, note: String = "") {
        val line = ui.hbox().apply { setPadding(0, ui.dp(8), 0, ui.dp(8)) }
        line.addView(ui.text(label, 15f, C.MUTED), LinearLayout.LayoutParams(0, WRAP, 1f))
        val right = ui.vbox().apply { gravity = android.view.Gravity.END }
        right.addView(ui.text(value, 16f, C.INK, true).apply { gravity = android.view.Gravity.END })
        if (note.isNotEmpty()) right.addView(ui.text(note, 13f, C.MUTED).apply { gravity = android.view.Gravity.END })
        line.addView(right, LinearLayout.LayoutParams(0, WRAP, 1.2f))
        card.addView(line)
    }

    private fun showPlan(d: JSONObject) {
        planBox.removeAllViews()
        val plan = d.optJSONObject("plan") ?: JSONObject()
        val box = ui.vbox()
        box.addView(ui.heading("What will happen"))
        val card = ui.card().apply { setPadding(ui.dp(16), ui.dp(12), ui.dp(16), ui.dp(12)) }
        val planTitle = plan.optString("Title")
        if (planTitle.isNotEmpty()) card.addView(ui.text(planTitle, 17f, C.INK, true).apply { setPadding(0, 0, 0, ui.dp(4)) })
        val here = plan.optInt("Here")
        val already = plan.optInt("Already")
        val unaired = plan.optInt("Unaired")
        val plexCount = plan.optInt("Plex")
        val person = app.display(plan.optString("User").ifEmpty { who })

        if (d.optBoolean("nothing")) {
            val why = StringBuilder("Nothing to do. ")
            if (already > 0) why.append(person + " already has " + (if (already == 1) "this" else "all $already of these") + " recorded.")
            else why.append("There is nothing here to mark.")
            if (unaired > 0) why.append(" $unaired not out yet.")
            card.addView(ui.text(why.toString(), 16f, C.INK))
            plan.optString("PlexNote").let { if (it.isNotEmpty()) card.addView(ui.text(it, 14f, C.MUTED).apply { setPadding(0, ui.dp(8), 0, 0) }) }
            box.addView(card)
            ui.add(box, ui.button("Back", false) { app.pop() }, 16)
            planBox.addView(box)
            return
        }

        val whenText = when (mode) {
            "release" -> "on the day each one came out"
            "at" -> at?.let { Fmt.whenIn(it.timeInMillis / 1000) } ?: "now"
            else -> "now"
        }
        card.addView(ui.text("For $person, watched $whenText.", 15f, C.MUTED))
        val first = plan.optString("First")
        val last = plan.optString("Last")
        kv(card, "Recorded here", here.toString(), if (here > 1 && first.isNotEmpty()) "$first to $last" else "")
        if (already > 0) kv(card, "Already recorded, left alone", already.toString())
        if (unaired > 0) kv(card, "Not out yet, skipped", unaired.toString())
        val services = plan.strings("Services")
        if (services.isNotEmpty()) kv(card, "Sent to other services", services.joinToString(", "))
        else kv(card, "Sent to other services", "None", plan.optString("NotSent"))
        kv(card, "Marked watched in Plex", plexCount.toString())
        val noDate = plan.optInt("NoDate")
        if (noDate > 0) card.addView(ui.text("$noDate " + (if (noDate == 1) "has" else "have") +
            " no exact release date, so the best date known is used (the start of its year, or today).", 14f, C.WARN).apply { setPadding(0, ui.dp(6), 0, 0) })
        val privateCount = plan.optInt("Private")
        if (privateCount > 0 && services.isNotEmpty()) card.addView(ui.text("$privateCount from a private library stay here and are not sent.", 14f, C.MUTED).apply { setPadding(0, ui.dp(6), 0, 0) })
        plan.optString("PlexNote").let { if (it.isNotEmpty()) card.addView(ui.text(it, 14f, C.MUTED).apply { setPadding(0, ui.dp(6), 0, 0) }) }
        box.addView(card)

        if (plexCount > 0) {
            val check = CheckBox(app).apply {
                text = "Also mark " + (if (plexCount == 1) "it" else "these $plexCount") + " watched in Plex"
                textSize = 16f
                setTextColor(C.INK)
                buttonTintList = ColorStateList.valueOf(C.ACCENT)
                isChecked = plex
                minHeight = ui.dp(56)
                setOnCheckedChangeListener { _, on -> plex = on }
            }
            ui.add(box, check, 10)
        }
        val go = ui.button("Yes, mark as watched") {}
        go.setOnClickListener { confirm(go) }
        ui.add(box, go, 14)
        ui.add(box, ui.button("Cancel", false) { app.pop() }, 10)
        ui.add(box, ui.text("Changed your mind later? Use Mark as unwatched on its page.", 13f, C.MUTED), 14)
        planBox.addView(box)
    }

    private fun confirm(button: android.widget.TextView) {
        button.isEnabled = false
        button.text = "Marking…"
        val form = HashMap(fields())
        if (plex) form["plex"] = "1"
        Api.async({ Api.post(app, "/api/mark", form) }, { d ->
            app.toast(d.optString("message").ifEmpty { "Marked as watched" })
            app.pop()
            app.refreshAll()
        }, { e ->
            button.isEnabled = true
            button.text = "Yes, mark as watched"
            if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "Mark as watched didn't finish.")
        })
    }
}

// ---------- Mark as unwatched: what would be removed first, then confirm ----------

class UnmarkScreen(app: MainActivity, private val t: MarkTarget) : Screen(app) {
    override val title get() = "Mark as unwatched"
    private var who = app.userOne()
    private var gen = 0
    private val options = FrameLayout(app)
    private val planBox = FrameLayout(app)

    override fun build(): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title(t.label))
        page.addView(ui.text("Removes every play of it from one person's history here and from services that keep watch history, such as Trakt. Plex isn't changed.", 14f, C.MUTED))
        page.addView(options)
        page.addView(planBox)
        drawOptions()
        loadPlan()
        return scroll
    }

    override fun refresh() {
        if (built) loadPlan()
    }

    private fun fields(): Map<String, String?> = mapOf(
        "kind" to t.kind,
        "id" to (if (t.id > 0) t.id.toString() else null),
        "show" to t.show.ifEmpty { null },
        "season" to t.season.toString(),
        "episode" to (if (t.episode > 0) t.episode.toString() else null),
        "user" to who)

    private fun drawOptions() {
        options.removeAllViews()
        val box = ui.vbox()
        box.addView(ui.heading("For"))
        val choose: (() -> Unit)? = if (app.people.size > 1) ({
            AlertDialog.Builder(app)
                .setTitle("Mark as unwatched for")
                .setSingleChoiceItems(app.people.map { it.display }.toTypedArray(), app.people.indexOfFirst { it.name == who }) { dlg, which ->
                    dlg.dismiss()
                    who = app.people[which].name
                    drawOptions()
                    loadPlan()
                }
                .setNegativeButton("Cancel", null)
                .show()
        }) else null
        box.addView(ui.list(listOf(ui.row(app.display(who), null, if (choose != null) "Change" else null, C.ACCENT, null, choose))))
        options.addView(box)
    }

    private fun loadPlan() {
        val my = ++gen
        planBox.removeAllViews()
        planBox.addView(ui.spinner(), FrameLayout.LayoutParams(MATCH, ui.dp(120)))
        val path = "/api/unmark/plan" + Api.query(*fields().map { it.key to it.value }.toTypedArray())
        Api.async({ Api.json(app, path) }, { d -> if (my == gen) showPlan(d) }, { e ->
            if (my == gen) app.showProblem(planBox, e) { loadPlan() }
        })
    }

    private fun showPlan(d: JSONObject) {
        planBox.removeAllViews()
        val box = ui.vbox()
        box.addView(ui.heading("What will be removed"))
        val plays = d.optInt("plays")
        val items = d.optInt("items")
        val person = app.display(d.optString("user").ifEmpty { who })
        if (plays == 0) {
            box.addView(ui.empty("Nothing to remove", "$person has no plays of this recorded."))
            ui.add(box, ui.button("Back", false) { app.pop() }, 16)
            planBox.addView(box)
            return
        }
        val card = ui.card()
        d.optString("title").let { if (it.isNotEmpty()) card.addView(ui.text(it, 16f, C.INK, true)) }
        card.addView(ui.text(Fmt.plural(plays, "play") + (if (items > 1) " of " + Fmt.plural(items, "title") else "") + " from $person's history", 15f, C.INK).apply { setPadding(0, ui.dp(4), 0, 0) })
        val first = d.optString("first")
        val last = d.optString("last")
        if (first.isNotEmpty()) card.addView(ui.text(if (first == last || last.isEmpty()) "Watched $first" else "Watched from $first to $last", 13f, C.MUTED).apply { setPadding(0, ui.dp(4), 0, 0) })
        box.addView(card)
        val go = ui.button("Yes, mark as unwatched") {}
        go.background = ui.pressable(ui.rounded(C.BAD, 8), 8)
        go.setTextColor(0xFFFFFFFF.toInt())
        go.setOnClickListener { confirm(go) }
        ui.add(box, go, 14)
        ui.add(box, ui.button("Cancel", false) { app.pop() }, 10)
        planBox.addView(box)
    }

    private fun confirm(button: TextView) {
        button.isEnabled = false
        button.text = "Removing…"
        Api.async({ Api.post(app, "/api/unmark", fields()) }, { d ->
            app.toast(d.optString("message").ifEmpty { "Marked as unwatched" })
            app.pop()
            app.refreshAll()
        }, { e ->
            button.isEnabled = true
            button.text = "Yes, mark as unwatched"
            if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "Mark as unwatched didn't finish.")
        })
    }
}
