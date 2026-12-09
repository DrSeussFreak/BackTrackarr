package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.net.Uri
import android.text.InputType
import android.text.TextUtils
import android.view.Gravity
import android.view.View
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import org.json.JSONObject
import java.text.SimpleDateFormat
import java.util.Calendar
import java.util.Locale

// The website's main pages drawn natively from their "page JSON" (the page
// asked with Accept: application/json). A server from before page JSON sends
// HTML instead; then the page shows the website itself, as before.

/** A native page fed by a website page's JSON, or that web page on an older server. */
abstract class PageScreen(app: MainActivity) : DataScreen<Api.Page>(app) {
    private var web: WebScreen? = null

    /** The site path this page reads now, with its filters. */
    abstract fun path(): String

    protected abstract fun draw(j: JSONObject): View

    override fun fetch(): Api.Page = Api.page(app, path())

    override fun render(d: Api.Page): View {
        val j = d.json
        if (j != null) {
            web?.destroy()
            web = null
            return draw(j)
        }
        // An older server: the website's own page, signed in, as before.
        val w = web ?: WebScreen(app, path()).also { web = it }
        (w.view().parent as? FrameLayout)?.removeView(w.view())
        return w.view()
    }

    override fun refresh() {
        val w = web
        if (w != null) w.refresh() else super.refresh()
    }

    override fun back(): Boolean = web?.back() ?: false

    override fun destroy() {
        web?.destroy()
        web = null
    }
}

/** Presses a site button and reloads the page when it worked. */
private fun PageScreen.pressAndReload(button: View?, path: String, form: List<Pair<String, String?>>, fallback: String, then: () -> Unit = {}) {
    app.press(button, path, form, fallback) {
        load(true)
        then()
    }
}

// ---------- small shared bits ----------

private fun Ui.muted(s: String, top: Int = 0): TextView = text(s, 14f, C.MUTED).apply { setPadding(dp(2), dp(top), dp(2), 0) }

private fun Ui.tiles(page: LinearLayout, tiles: List<Pair<String, String>>) {
    for (i in tiles.indices step 2) {
        val line = hbox()
        for (j in i until minOf(i + 2, tiles.size)) {
            line.addView(stat(tiles[j].first, tiles[j].second), LinearLayout.LayoutParams(0, WRAP, 1f).apply {
                if (j > i) marginStart = dp(10)
            })
        }
        if (tiles.size - i == 1) line.addView(View(c), LinearLayout.LayoutParams(0, 1, 1f).apply { marginStart = dp(10) })
        add(page, line, 10)
    }
}

/** A one-line text box with a Search button; Enter searches too. */
private fun Ui.searchBox(hint: String, value: String, go: (String) -> Unit): View {
    val row = hbox().apply { gravity = Gravity.CENTER_VERTICAL }
    val input = EditText(c).apply {
        this.hint = hint
        setHintTextColor(C.MUTED)
        setTextColor(C.INK)
        textSize = 16f
        isSingleLine = true
        imeOptions = android.view.inputmethod.EditorInfo.IME_ACTION_SEARCH
        background = rounded(C.PANEL, 99, C.LINE)
        setPadding(dp(16), 0, dp(16), 0)
        setText(value)
        setOnEditorActionListener { v, _, _ ->
            (c.getSystemService(android.content.Context.INPUT_METHOD_SERVICE) as android.view.inputmethod.InputMethodManager)
                .hideSoftInputFromWindow(v.windowToken, 0)
            go(text.toString().trim())
            true
        }
    }
    row.addView(input, LinearLayout.LayoutParams(0, dp(46), 1f))
    if (value.isNotEmpty()) row.addView(button("Clear", false) { go("") }, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = dp(8) })
    return row
}

/** "← Newer  Page 2 of 5  Older →" */
private fun Ui.pager(page: Int, pages: Int, prevLabel: String = "← Previous", nextLabel: String = "Next →", go: (Int) -> Unit): View {
    val row = hbox().apply { gravity = Gravity.CENTER_VERTICAL }
    if (page > 1) row.addView(button(prevLabel, false) { go(page - 1) })
    row.addView(text("Page $page of $pages", 14f, C.MUTED).apply { gravity = Gravity.CENTER }, LinearLayout.LayoutParams(0, WRAP, 1f))
    if (page < pages) row.addView(button(nextLabel, false) { go(page + 1) })
    return row
}

private fun MainActivity.ask(title: String, hint: String, yes: String, number: Boolean = false, value: String = "", go: (String) -> Unit) {
    val input = EditText(this).apply {
        this.hint = hint
        isSingleLine = true
        if (value.isNotEmpty()) { setText(value); setSelection(value.length) }
        if (number) inputType = InputType.TYPE_CLASS_NUMBER
    }
    val box = FrameLayout(this).apply { setPadding(ui.dp(20), ui.dp(8), ui.dp(20), 0); addView(input) }
    val send = { input.text.toString().trim().takeIf { it.isNotEmpty() }?.let(go) }
    val dialog = AlertDialog.Builder(this).setTitle(title).setView(box)
        .setPositiveButton(yes) { _, _ -> send() }
        .setNegativeButton("Cancel", null).show()
    input.imeOptions = android.view.inputmethod.EditorInfo.IME_ACTION_DONE
    input.setOnEditorActionListener { _, _, _ ->
        dialog.dismiss()
        send()
        true
    }
    input.requestFocus()
}

private fun dayOf(iso: String): Calendar? = try {
    Calendar.getInstance().apply { time = SimpleDateFormat("yyyy-MM-dd", Locale.US).parse(iso.take(10))!! }
} catch (e: Exception) { null }

/** Opens a title the way the site links it: its page here, a show's page, or a search. */
fun MainActivity.openTitle(kind: String, title: String, mediaId: Long = 0, year: Int = 0) {
    when {
        kind == "show" || kind == "episode" && mediaId == 0L -> push(ShowScreen(this, title))
        mediaId > 0 -> push(TitleScreen(this, mediaId))
        else -> openFind(kind, title, year)
    }
}

/** A show's page, or one season of it when [season] is known (0 is Specials). */
fun MainActivity.openShow(show: String, season: Int = -1) {
    if (show.isBlank()) return
    push(if (season >= 0) SeasonScreen(this, show, season) else ShowScreen(this, show))
}

/**
 * Opens a title known only by its name, like the site's findurl and kindurl:
 * a show (or a season or episode of one) opens the show; a movie opens its
 * own page when it's in the library, otherwise a search for it.
 * "Name (1999)" is read as the name and year.
 */
fun MainActivity.openFind(kind: String, name: String, year: Int = 0) {
    val n = name.trim()
    if (n.isEmpty()) return
    if (kind.lowercase(Locale.US) in setOf("show", "series", "season", "tv", "episode")) { openShow(n); return }
    var title = n
    var y = year
    if (y <= 0) Regex("^(.*) \\((\\d{4})\\)$").find(n)?.let { title = it.groupValues[1]; y = it.groupValues[2].toInt() }
    val fallback = { push(SearchResultsScreen(this, title + if (y > 0) " $y" else "")) }
    Api.pool.execute {
        val to = try {
            Api.resolve(this, "/find" + Api.query("kind" to "movie", "title" to title, "year" to if (y > 0) y.toString() else null))
        } catch (e: Exception) { "" }
        Api.main.post {
            val id = Regex("^/title/(\\d+)/?$").find(to.substringBefore('?'))?.groupValues?.get(1)?.toLongOrNull()
            if (id != null) push(TitleScreen(this, id)) else fallback()
        }
    }
}

/** A name in a ranked list, like the site's rankurl: "Show · S01E02" opens that season, anything else the movie. */
fun MainActivity.openRanked(name: String) {
    val m = Regex("^(.*) · S(\\d+)E\\d+$").find(name)
    if (m != null) openShow(m.groupValues[1], m.groupValues[2].toInt()) else openFind("movie", name)
}

// ---------- Watchlist and lists ----------

class WatchlistScreen(app: MainActivity, private var listId: Long = 0) : PageScreen(app) {
    private var name = "Watchlist"
    override val title get() = name
    private var filter = ""
    private var pageNo = 1

    override fun path(): String = (if (listId > 0) "/lists/$listId" else "/watchlist") +
        Api.query("show" to filter.takeIf { it != "all" }, "page" to pageNo.takeIf { it > 1 }?.toString(), "user" to app.userOne())

    private fun go(list: Long = listId, f: String = filter, p: Int = 1) {
        listId = list
        filter = f
        pageNo = p
        load(false)
    }

    override fun draw(j: JSONObject): View {
        val (scroll, page) = ui.page()
        val list = j.optJSONObject("List")
        name = if (listId > 0) list?.optString("name")?.ifEmpty { null } ?: "List" else "Watchlist"
        app.updateBars()
        page.addView(ui.title(name))

        // Watchlist and each list, as the site's tabs.
        val lists = j.list("Lists")
        val tabs = ArrayList<Pair<String, String>>()
        tabs.add("0" to "Watchlist")
        lists.forEach { tabs.add(it.optLong("id").toString() to it.optString("name") + "  " + it.optInt("count")) }
        tabs.add("new" to "＋ New list")
        page.addView(ui.chips(tabs, listId.toString()) { v ->
            if (v == "new") app.ask("Make a list", "e.g. Halloween", "Make the list") { n ->
                app.pressFor(null, "/lists", listOf("name" to n), "Made the list $n") { r ->
                    val id = r.optLong("id")
                    if (id > 0) go(list = id, f = "") else load(true) // an older server doesn't say which
                }
            } else go(list = v.toLong(), f = "")
        })
        if (j.optBoolean("Missing")) {
            ui.add(page, ui.empty("That list is gone", "It may have been deleted."), 12)
            ui.add(page, ui.button("Back to the watchlist", false) { go(list = 0) }, 10)
            return scroll
        }

        ui.add(page, ui.button("＋ Add a movie or show", true) { addTitle() }, 10)

        val counts = j.optJSONObject("Counts") ?: JSONObject()
        val f = j.optString("Filter").ifEmpty { "all" }
        page.addView(ui.chips(listOf("all" to "All", "unwatched" to "Not watched yet", "watched" to "Watched", "movie" to "Movies", "show" to "Shows")
            .map { (k, l) -> k to "$l  ${counts.optInt(k)}" }, f) { go(f = it) })

        val items = j.list("Items")
        if (items.isEmpty()) {
            if (f == "all") ui.add(page, ui.empty("Nothing here yet", "Tap ＋ Add, or press ☆ Want to watch on any movie, show or recommendation."), 12)
            else ui.add(page, ui.empty("Nothing matches", "Try another filter."), 12)
        } else {
            val posters = j.optJSONObject("Posters")
            val rows = items.map { it -> itemRow(it, posters?.optString(it.optLong("id").toString()).orEmpty()) }
            ui.add(page, ui.list(rows), 10)
        }
        val pager = j.optJSONObject("Pager")
        val pages = pager?.optInt("Pages") ?: 1
        if (pages > 1) ui.add(page, ui.pager(pager!!.optInt("Page", 1), pages, "← Newer", "Older →") { go(p = it) }, 12)

        // Dropped shows, with Undrop (the plain watchlist only).
        val dropped = j.list("Dropped")
        if (listId == 0L && dropped.isNotEmpty()) {
            ui.add(page, ui.heading("Dropped shows"), 18)
            page.addView(ui.muted("Shows ${app.display(j.optString("User"))} stopped watching. They stay out of Continue watching and the calendar."))
            val who = j.optString("User").ifEmpty { app.userOne() }
            ui.add(page, ui.list(dropped.map { d ->
                val show = d.optString("Title")
                val r = ui.row(show, d.optLong("DroppedAt").let { if (it > 0) "dropped " + Fmt.day(it) else null }, null) { app.push(ShowScreen(app, show)) }
                val undrop = ui.button("Undrop", false) {}
                undrop.setOnClickListener { app.dropShow(show, who, true) { now -> if (!now) load(true) } }
                r.addView(undrop, r.childCount - 1, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(8) })
                r
            }), 8)
        }
        if (listId > 0) {
            val ren = ui.rowLink("Rename this list") {}
            ren.setOnClickListener {
                app.ask("Rename “$name”", "New name", "Rename", value = name) { n ->
                    app.press(ren, "/lists/$listId/rename", listOf("name" to n), "Renamed the list") { load(true) }
                }
            }
            ui.add(page, ren, 18)
            val del = ui.rowLink("Delete this list", C.BAD) {}
            del.setOnClickListener {
                app.confirm("Delete the list “$name”?", "The titles on it go too. Your watchlist isn't changed.", "Delete list") {
                    app.press(del, "/lists/$listId/delete", emptyList(), "Deleted the list") {
                        go(list = 0, f = "")
                    }
                }
            }
            ui.add(page, del, 18)
        }
        return scroll
    }

    private fun itemRow(it: JSONObject, poster: String = ""): View {
        val kind = it.optString("kind")
        val t = it.optString("title")
        val year = it.optInt("year")
        val source = it.optString("source")
        val sub = (if (kind == "show") "Show" else "Movie") + (if (year > 0) " · $year" else "") +
            (if (source.isNotEmpty() && source != "web") " · from $source" else "")
        val watched = it.optInt("plays") > 0
        val r = ui.row(t, sub, if (watched) "✓ Watched" else null, C.OK, ui.thumb(t, kind, poster = poster)) {
            app.openTitle(kind, t, it.optLong("media_id"), year)
        }
        val id = it.optLong("id")
        val remove = ui.rowLink("Remove") {}
        remove.setOnClickListener { _ ->
            app.confirm("Take $t off ${if (listId > 0) "this list" else "your watchlist"}?", null, "Remove") {
                app.press(remove, "/watchlist/$id/remove", listOf("title" to t, "back" to "/watchlist"), "Removed $t") {
                    r.visibility = View.GONE
                    load(true)
                }
            }
        }
        r.addView(remove, r.childCount - 1)
        return r
    }

    /** The site's "Add a movie or show by name": title, movie or show, and year. */
    private fun addTitle() {
        val box = ui.vbox().apply { setPadding(ui.dp(20), ui.dp(8), ui.dp(20), 0) }
        val name = EditText(app).apply { hint = "Title"; isSingleLine = true }
        val year = EditText(app).apply { hint = "Year (optional)"; isSingleLine = true; inputType = InputType.TYPE_CLASS_NUMBER }
        var kind = "movie"
        val kinds = ui.hbox()
        fun drawKinds() {
            kinds.removeAllViews()
            kinds.addView(ui.chips(listOf("movie" to "Movie", "show" to "Show"), kind) { kind = it; drawKinds() })
        }
        drawKinds()
        box.addView(name)
        box.addView(kinds)
        box.addView(year)
        val send = {
            val t = name.text.toString().trim()
            if (t.isNotEmpty()) app.press(null, "/watchlist/add", listOf("title" to t, "kind" to kind, "year" to year.text.toString().trim().ifEmpty { null },
                "list" to listId.toString(), "back" to "/watchlist"), "Added $t") { load(true) }
        }
        val dialog = AlertDialog.Builder(app).setTitle(if (listId > 0) "Add to $title" else "Add to your watchlist").setView(box)
            .setPositiveButton("Add") { _, _ -> send() }
            .setNegativeButton("Cancel", null).show()
        for (f in listOf(name, year)) {
            f.imeOptions = android.view.inputmethod.EditorInfo.IME_ACTION_DONE
            f.setOnEditorActionListener { _, _, _ ->
                dialog.dismiss()
                send()
                true
            }
        }
        name.post { name.requestFocus() }
    }
}

// ---------- Calendar ----------

class CalendarScreen(app: MainActivity) : PageScreen(app) {
    override val title get() = "Calendar"
    private var at = "/calendar"

    override fun path(): String {
        val u = Uri.parse(at).buildUpon().clearQuery()
        val old = Uri.parse(at)
        for (k in old.queryParameterNames) if (k != "user") u.appendQueryParameter(k, old.getQueryParameter(k))
        if (app.userOne().isNotEmpty()) u.appendQueryParameter("user", app.userOne())
        return u.build().toString()
    }

    private fun go(to: String) {
        if (to.isEmpty()) return
        at = to
        load(false)
    }

    private fun withMine(on: Boolean): String {
        val old = Uri.parse(at)
        val u = old.buildUpon().clearQuery()
        for (k in old.queryParameterNames) if (k != "mine") u.appendQueryParameter(k, old.getQueryParameter(k))
        if (on) u.appendQueryParameter("mine", "1")
        return u.build().toString()
    }

    override fun draw(j: JSONObject): View {
        val (scroll, page) = ui.page()
        val view = j.optString("View", "month")
        val mine = j.optBoolean("MineOnly")
        page.addView(ui.title(j.optString("Label", "Calendar")))
        page.addView(ui.chips(listOf("month" to "Month", "week" to "Week"), view) { v ->
            go(if (v == "week") j.optString("Week") else j.optString("Month"))
        })
        page.addView(ui.chips(listOf("all" to "Everything coming", "mine" to "Only mine"), if (mine) "mine" else "all") { v ->
            go(withMine(v == "mine"))
        })
        val nav = ui.hbox().apply { gravity = Gravity.CENTER_VERTICAL }
        nav.addView(ui.button("←", false) { go(j.optString("Prev")) })
        nav.addView(ui.button("Today", false) { go(j.optString("Today")) }, LinearLayout.LayoutParams(0, WRAP, 1f).apply { marginStart = ui.dp(8); marginEnd = ui.dp(8) })
        nav.addView(ui.button("→", false) { go(j.optString("Next")) })
        ui.add(page, nav, 6)

        j.optString("Problem").takeIf { it.isNotEmpty() }?.let { ui.add(page, ui.text(it, 14f, C.BAD), 8) }
        if (j.optBoolean("NoArr")) ui.add(page, ui.muted("Connect Sonarr or Radarr in Setup to see what's coming."), 8)

        val dayFmt = SimpleDateFormat("EEEE, MMM d", Locale.getDefault())
        var any = false
        for (d in j.list("Days")) {
            val items = d.list("Items")
            if (items.isEmpty() || !d.optBoolean("InMonth", true)) continue
            any = true
            val cal = dayOf(d.optString("Date"))
            val label = (if (d.optBoolean("Today")) "Today · " else "") + (cal?.let { dayFmt.format(it.time) } ?: d.optString("Date").take(10))
            ui.add(page, ui.heading(label).apply { if (d.optBoolean("Today")) setTextColor(C.ACCENT) }, 14)
            ui.add(page, ui.list(items.map { it -> calRow(it) }), 4)
        }
        if (!any) ui.add(page, ui.empty(if (mine) "Nothing of yours coming" else "Nothing coming",
            if (mine) "Try Everything coming, or another " + (if (view == "week") "week." else "month.") else "Try another " + (if (view == "week") "week." else "month.")), 14)
        if (mine && any) ui.add(page, ui.muted("Only mine: shows you watch and titles on your watchlist."), 10)
        val link = ui.button(if (j.optBoolean("HasFeed")) "Make a new calendar link" else "Get a calendar link for other apps", false) {}
        link.setOnClickListener {
            if (j.optBoolean("HasFeed")) app.confirm("Make a new calendar link?", "The old link stops working, so calendars using it stop updating until you add the new one.", "Make new link") { makeLink(link) }
            else makeLink(link)
        }
        ui.add(page, link, 18)
        if (j.optBoolean("HasFeed")) {
            val off = ui.rowLink("Turn the calendar link off", C.BAD) {}
            off.setOnClickListener {
                app.confirm("Turn the calendar link off?", "Calendars using it stop updating.", "Turn off") {
                    app.press(off, "/calendar/link/off", emptyList(), "The calendar link is off.") { load(true) }
                }
            }
            ui.add(page, off, 8)
        }
        return scroll
    }

    /** A new private calendar link, shown once with Copy. An older server shows it on its web page. */
    private fun makeLink(button: View) {
        app.pressFor(button, "/calendar/link", emptyList(), "Made a new calendar link") { r ->
            val url = r.optString("url")
            if (url.isEmpty()) {
                app.push(WebScreen(app, "/calendar"))
                return@pressFor
            }
            load(true)
            AlertDialog.Builder(app).setTitle("Your calendar link")
                .setMessage("$url\n\nAdd it to your phone or computer calendar as a subscription. It's shown only now: keep it private, anyone with it can see your calendar.")
                .setPositiveButton("Copy link") { _, _ ->
                    val cm = app.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as android.content.ClipboardManager
                    cm.setPrimaryClip(android.content.ClipData.newPlainText("Calendar link", url))
                    app.toast("Copied. Paste it into your calendar app as a subscription.")
                }
                .setNegativeButton("Close", null).show()
        }
    }

    private fun calRow(it: JSONObject): View {
        val kind = it.optString("kind")
        val t = it.optString("title")
        val time = if (it.optBoolean("date_only") || it.optLong("at") <= 0) "" else Fmt.time(it.optLong("at"))
        val what = it.optString("what")
        val sub = listOf(it.optString("detail"), listOf(what.replaceFirstChar { c -> c.uppercase() }, time).filter { s -> s.isNotEmpty() }.joinToString(" · "))
            .filter { s -> s.isNotEmpty() }.joinToString("\n")
        val note = when {
            it.optBoolean("here") -> "✓ Here"
            it.optBoolean("Mine") -> "★ Yours"
            else -> null
        }
        return ui.row(t, sub, note, if (it.optBoolean("here")) C.OK else C.ACCENT, ui.thumb(t, if (kind == "episode") "show" else kind)) {
            if (kind == "episode") app.push(ShowScreen(app, t)) else app.openLink(it.optString("URL").ifEmpty { "/search?q=" + Uri.encode(t) })
        }
    }
}

// ---------- Search: every result, grouped ----------

class SearchResultsScreen(app: MainActivity, private val q: String) : PageScreen(app) {
    override val title get() = "Search"
    override fun path(): String = "/search" + Api.query("q" to q)

    override fun draw(j: JSONObject): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title("“$q”"))
        page.addView(ui.muted(Fmt.plural(j.optInt("Count"), "result")))
        for (g in j.list("Groups")) {
            val items = g.list("Items")
            if (items.isEmpty()) continue
            ui.add(page, ui.heading(g.optString("Name")), 14)
            ui.add(page, ui.list(items.map { app.searchHit(it) }), 4)
        }
        if (j.optInt("Count") == 0) ui.add(page, ui.empty("Nothing matches “$q”", "Check the spelling, or try part of the title."), 12)
        return scroll
    }
}

// ---------- Year in review ----------

class YearScreen(app: MainActivity, private var year: Int = Calendar.getInstance().get(Calendar.YEAR)) : PageScreen(app) {
    override val title get() = "$year in review"
    override fun path(): String = "/year/$year" + Api.query("user" to app.userAll())

    override fun draw(j: JSONObject): View {
        val (scroll, page) = ui.page()
        val y = j.optJSONObject("Y") ?: JSONObject()
        page.addView(ui.title("$year in review"))
        page.addView(ui.muted(if (app.userAll() == null) "Everyone" else app.display(app.userAll()!!)))
        val years = y.optJSONArray("Years")
        if (years != null && years.length() > 1) {
            page.addView(ui.chips((0 until years.length()).map { years.optInt(it).toString() to years.optInt(it).toString() }, year.toString()) {
                year = it.toInt()
                app.updateBars()
                load(false)
            })
        }
        if (y.optInt("Plays") == 0) {
            ui.add(page, ui.empty("Nothing watched in $year", "Pick another year."), 12)
            return scroll
        }
        val untimed = y.optInt("Untimed")
        ui.tiles(page, listOf(Fmt.num(y.optLong("Plays")) to "Plays", Fmt.hours(y.optLong("Seconds")) to "Watching time",
            Fmt.num(y.optLong("Movies")) to "Movies", Fmt.num(y.optLong("Episodes")) to "Episodes",
            Fmt.num(y.optLong("Shows")) to "Shows", Fmt.num(y.optLong("Days")) to "Days with a play"))
        if (untimed > 0) page.addView(ui.muted("${Fmt.plural(untimed, "play")} had no running time, so the time is a little low.", 6))

        // Highlights, in words.
        val notes = ArrayList<CharSequence>()
        y.optString("BingeShow").takeIf { it.isNotEmpty() }?.let { show ->
            notes.add(TextUtils.concat("Biggest binge: ${Fmt.plural(y.optInt("BingeN"), "episode")} of ", link(show) { app.openShow(show) }, " on ${y.optString("BingeDay")}"))
        }
        y.optString("BusyDay").takeIf { it.isNotEmpty() }?.let { notes.add("Busiest day: $it (${Fmt.plural(y.optInt("BusyN"), "play")})") }
        y.optString("Weekday").takeIf { it.isNotEmpty() }?.let { notes.add("Favourite day: $it") }
        if (y.optInt("Streak") > 1) notes.add("Longest streak: ${y.optInt("Streak")} days in a row")
        fun firstLast(label: String, p: JSONObject?) {
            if (p == null || p.optLong("At") <= 0) return
            val show = p.optString("Show")
            val id = p.optLong("MediaID")
            val name: CharSequence = if (id > 0) link(p.optString("Title")) { app.push(TitleScreen(app, id)) } else p.optString("Title")
            val what = if (show.isNotEmpty()) TextUtils.concat(link(show) { app.openShow(show) }, " · ", name) else name
            notes.add(TextUtils.concat("$label: ", what, " (${Fmt.day(p.optLong("At"))})"))
        }
        firstLast("First play", y.optJSONObject("First"))
        firstLast("Last play", y.optJSONObject("Last"))
        if (notes.isNotEmpty()) {
            ui.add(page, ui.heading("Highlights"), 18)
            ui.add(page, ui.card().apply { notes.forEach { n -> addView(ui.text(TextUtils.concat("• ", n), 15f).apply { setPadding(0, ui.dp(3), 0, ui.dp(3)); tapLinks(this) }) } }, 6)
        }

        // Plays per month, as bars.
        val months = y.list("Months")
        val max = maxOf(1, y.optInt("MaxMonth"), months.maxOfOrNull { it.optInt("Plays") } ?: 1)
        if (months.isNotEmpty()) {
            ui.add(page, ui.heading("By month"), 18)
            val card = ui.card()
            for (m in months) {
                val row = ui.hbox().apply { gravity = Gravity.CENTER_VERTICAL; setPadding(0, ui.dp(3), 0, ui.dp(3)) }
                row.addView(ui.text(m.optString("Name").take(3), 13f, C.MUTED), LinearLayout.LayoutParams(ui.dp(40), WRAP))
                val n = m.optInt("Plays")
                val bar = ui.hbox()
                if (n > 0) bar.addView(View(app).apply { background = ui.rounded(C.ACCENT, 4) }, LinearLayout.LayoutParams(0, ui.dp(12), n.toFloat()))
                if (max - n > 0) bar.addView(View(app), LinearLayout.LayoutParams(0, ui.dp(12), (max - n).toFloat()))
                row.addView(bar, LinearLayout.LayoutParams(0, WRAP, 1f))
                row.addView(ui.text(n.toString(), 13f, C.INK, true).apply { gravity = Gravity.END }, LinearLayout.LayoutParams(ui.dp(44), WRAP))
                card.addView(row)
            }
            ui.add(page, card, 6)
        }
        fun tops(label: String, key: String, show: Boolean) {
            val list = y.list(key)
            if (list.isEmpty()) return
            ui.add(page, ui.heading(label), 18)
            ui.add(page, ui.list(list.map { t ->
                val n = t.optString("Title")
                val yr = t.optInt("Year")
                ui.row(n + if (yr > 0) " ($yr)" else "", null, Fmt.plural(t.optInt("Count"), if (show) "episode" else "play"), C.ACCENT,
                    ui.thumb(n, if (show) "show" else "movie")) {
                    if (show) app.push(ShowScreen(app, n)) else app.openTitle("movie", n, t.optLong("MediaID"), yr)
                }
            }), 6)
        }
        tops("Top movies", "TopMovies", false)
        tops("Top shows", "TopShows", true)
        val decades = y.list("Decades")
        if (decades.isNotEmpty()) {
            ui.add(page, ui.heading("Release decades"), 18)
            ui.add(page, ui.list(decades.map { d -> ui.row(d.optString("name"), null, Fmt.plural(d.optInt("count"), "play")) }), 6)
        }
        return scroll
    }
}

// ---------- Streaming ----------

class StreamingScreen(app: MainActivity) : PageScreen(app) {
    override val title get() = "Streaming"
    override fun path(): String = "/streaming"

    override fun draw(j: JSONObject): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title("Streaming"))
        page.addView(ui.muted("Plays from Netflix, Disney+ and other services, brought in from Trakt, Simkl, browser add-ons and history files."))
        val sources = j.list("Sources")
        ui.add(page, ui.heading("Plays by where they came from"), 16)
        if (sources.isEmpty()) ui.add(page, ui.empty("No streaming plays yet", "Set up a browser add-on, Trakt or Simkl, or import a history file."), 6)
        else ui.add(page, ui.list(sources.map { s -> ui.row(s.optString("name").ifEmpty { "Unknown" }.replaceFirstChar { it.uppercase() }, null, Fmt.num(s.optLong("count")) + " plays") }), 6)

        ui.add(page, ui.heading("Trakt and Simkl"), 18)
        fun last(k: String, label: String) {
            val v = j.opt(k)?.toString()?.toLongOrNull() ?: 0L
            page.addView(ui.muted("$label: " + if (v > 0) "last pulled " + Fmt.whenText(v) else "not pulled yet", 4))
        }
        last("TraktPull", "Trakt")
        last("SimklPull", "Simkl")
        val pull = ui.button("Pull new plays now", true) {}
        pull.setOnClickListener { pressAndReload(pull, "/streaming/pull", emptyList(), "Pulling new plays. They appear in a minute or two.") }
        ui.add(page, pull, 10)
        page.addView(ui.muted("Connect Trakt and Simkl on the Sync page first.", 4))
        ui.add(page, ui.button("Import a history file and set up add-ons", false) { app.push(WebScreen(app, "/streaming")) }, 18)
        page.addView(ui.muted("Uploads and add-on setup open the website's page.", 4))
        return scroll
    }
}

// ---------- Library (the Plex archive) ----------

class LibraryScreen(app: MainActivity) : PageScreen(app) {
    override val title get() = "Library"
    private var q = ""
    private var offset = 0

    override fun path(): String = "/library" + Api.query("q" to q, "offset" to offset.takeIf { it > 0 }?.toString())

    override fun draw(j: JSONObject): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title("Library"))
        page.addView(ui.muted("A record of everything in Plex, kept even after files are deleted."))
        ui.add(page, ui.searchBox("Search the library", q) { q = it; offset = 0; load(false) }, 10)

        val items = j.list("Items")
        if (q.isNotEmpty()) {
            if (items.isEmpty()) ui.add(page, ui.empty("Nothing matches “$q”"), 10)
            else ui.add(page, ui.list(items.map { it ->
                val t = it.optString("title")
                val parent = listOf(it.optString("grandparent_title"), it.optString("parent_title")).filter { s -> s.isNotEmpty() }.joinToString(" · ")
                val y = it.optInt("year")
                val sub = listOf(it.optString("type").replaceFirstChar { c -> c.uppercase() }, parent, if (y > 0) "$y" else "", it.optString("section_title"))
                    .filter { s -> s.isNotEmpty() }.joinToString(" · ")
                val type = it.optString("type")
                val mediaId = it.optLong("media_id")
                val show = it.optString("grandparent_title").ifEmpty { if (type == "season" || type == "episode") it.optString("parent_title") else "" }
                val season = if (type == "episode" && it.has("parent_index")) it.optInt("parent_index", -1) else if (type == "season" && it.has("index")) it.optInt("index", -1) else -1
                // Each name opens its page, like the site: the show (or its season) for an episode, the title when known.
                val rest = listOf(type.replaceFirstChar { c -> c.uppercase() }, if (it.optString("grandparent_title").isNotEmpty()) it.optString("parent_title") else "",
                    if (y > 0) "$y" else "", it.optString("section_title")).filter { s -> s.isNotEmpty() }.joinToString(" · ")
                val sub2: CharSequence = if (show.isEmpty()) sub else TextUtils.concat(link(show) { app.openShow(show) }, " · ", rest)
                ui.row(t, sub2, null, C.ACCENT, ui.thumb(t, type)) {
                    when {
                        mediaId > 0 -> app.push(TitleScreen(app, mediaId))
                        show.isNotEmpty() -> app.openShow(show, season)
                        else -> app.openFind(type.ifEmpty { "movie" }, t, y)
                    }
                }
            }), 10)
            val more = j.optBoolean("HasMore")
            if (offset > 0 || more) {
                val row = ui.hbox()
                if (offset > 0) row.addView(ui.button("← Previous", false) { offset = maxOf(0, offset - 50); load(false) })
                row.addView(View(app), LinearLayout.LayoutParams(0, 1, 1f))
                if (more) row.addView(ui.button("More →", false) { offset = j.optInt("Next", offset + 50); load(false) })
                ui.add(page, row, 10)
            }
            return scroll
        }

        val sum = j.optJSONObject("Sum")
        val sections = sum?.list("Sections") ?: emptyList()
        if (sections.isNotEmpty()) {
            ui.add(page, ui.heading("Libraries"), 16)
            ui.add(page, ui.list(sections.map { s ->
                val counts = s.optJSONObject("Counts")
                val parts = ArrayList<String>()
                counts?.keys()?.forEach { k -> parts.add(Fmt.num(counts.optLong(k)) + " " + k + if (counts.optLong(k) == 1L) "" else "s") }
                if (s.optLong("Deleted") > 0) parts.add(Fmt.num(s.optLong("Deleted")) + " deleted")
                ui.row(s.optString("Title"), parts.joinToString(" · "), null)
            }), 6)
        }
        if (sum != null) ui.tiles(page, listOf(Fmt.num(sum.optLong("Playlists")) to "Playlists", Fmt.num(sum.optLong("Collections")) to "Collections"))
        val lists = j.list("Lists")
        if (lists.isNotEmpty()) {
            ui.add(page, ui.heading("Playlists and collections"), 18)
            ui.add(page, ui.list(lists.take(60).map { l ->
                val listId = l.optLong("id")
                ui.row(l.optString("title"), listOf(l.optString("kind").replaceFirstChar { it.uppercase() }, Fmt.plural(l.optInt("item_count"), "item"),
                    if (l.optBoolean("smart")) "smart" else "", l.optString("owner")).filter { it.isNotEmpty() }.joinToString(" · "), null,
                    C.ACCENT, null, if (listId > 0) ({ app.push(WebScreen(app, "/library/lists/$listId")) }) else null)
            }), 6)
            if (lists.size > 60) page.addView(ui.muted("And ${lists.size - 60} more on the website.", 4))
        }

        ui.add(page, ui.heading("Archive"), 18)
        val last = j.optLong("LastRun")
        val full = j.optLong("LastFull")
        page.addView(ui.muted((if (last > 0) "Last archived " + Fmt.whenText(last) else "Not archived yet") +
            if (full > 0) " · last full sweep " + Fmt.whenText(full) else ""))
        if (j.optBoolean("HasPlex")) {
            val row = ui.flow().apply { setPadding(0, ui.dp(10), 0, 0) }
            val now = ui.button("Archive changes now", true) {}
            now.setOnClickListener { pressAndReload(now, "/library/archive", emptyList(), "Archiving changes in the background.") }
            row.addView(now)
            val sweep = ui.button("Full sweep", false) {}
            sweep.setOnClickListener {
                app.confirm("Run a full sweep?", "It reads every item in Plex again. On a big library this takes a while.", "Full sweep") {
                    pressAndReload(sweep, "/library/archive", listOf("full" to "1"), "Full sweep started in the background.")
                }
            }
            row.addView(sweep)
            page.addView(row)
        } else page.addView(ui.muted("Connect Plex in Setup to archive it.", 6))
        ui.add(page, ui.button("Exports, Sonarr/Radarr archive and restore", false) { app.push(WebScreen(app, "/library")) }, 18)
        return scroll
    }
}

// ---------- Books and Games ----------

class ShelfScreen(app: MainActivity, private val games: Boolean) : PageScreen(app) {
    override val title get() = if (games) "Games" else "Books"
    private var q = ""
    private var status = ""
    private var type = ""
    private var offset = 0
    private val base get() = if (games) "/games" else "/books"

    override fun path(): String = base + Api.query("q" to q, "status" to status, "type" to type, "offset" to offset.takeIf { it > 0 }?.toString())

    private fun go() { load(false) }

    override fun draw(j: JSONObject): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title(title))
        val st = j.optJSONObject("Stats") ?: JSONObject()
        if (q.isEmpty() && status.isEmpty() && offset == 0) {
            val tiles = arrayListOf(Fmt.num(st.optLong("titles")) to (if (games) "Games" else "Titles"),
                Fmt.num(st.optLong("finished")) to (if (games) "Finished" else "Read"),
                Fmt.num(st.optLong("this_year")) to "This year")
            if (st.optLong("seconds") > 0) tiles.add(Fmt.hours(st.optLong("seconds")) to (if (games) "Played" else "Listened"))
            ui.tiles(page, tiles)
        }
        if (!games) page.addView(ui.chips(listOf("" to "Books & audiobooks", "book" to "Books", "audiobook" to "Audiobooks"), type) { type = it; offset = 0; go() })
        ui.add(page, ui.searchBox(if (games) "Search games" else "Search titles and authors", q) { q = it; offset = 0; go() }, 8)
        val statuses = j.strings("Statuses")
        if (statuses.isNotEmpty()) page.addView(ui.chips(listOf("" to "Any status") + statuses.map { it to it.replaceFirstChar { c -> c.uppercase() } }, status) {
            status = it; offset = 0; go()
        })

        val items = j.list("Items")
        if (items.isEmpty()) ui.add(page, ui.empty(if (q.isNotEmpty() || status.isNotEmpty()) "Nothing matches" else "Nothing here yet",
            if (q.isNotEmpty() || status.isNotEmpty()) "Try another search or status." else "Add sources on the website, then Read sources now."), 10)
        else ui.add(page, ui.list(items.map { it ->
            val t = it.optString("title")
            val y = it.optLong("year")
            val who = if (games) it.optString("platform") else it.optString("creator")
            val prog = it.optDouble("progress", 0.0)
            val sub = listOf(who, if (y > 0) "$y" else "", it.optString("status").replaceFirstChar { c -> c.uppercase() },
                if (prog > 0 && prog < 1) "${(prog * 100).toInt()}%" else "",
                if (games && it.optLong("playtime_s") > 0) Fmt.hours(it.optLong("playtime_s")) else "").filter { s -> s.isNotEmpty() }.joinToString(" · ")
            val done = it.optLong("finishes") > 0
            ui.row(t, sub, if (done) (if (games) "✓ Finished" else "✓ Read") else null, C.OK, ui.thumb(t, it.optString("media_type"))) {
                app.push(WebScreen(app, "/item/" + it.optLong("id")))
            }
        }), 10)
        val more = j.optBoolean("HasMore")
        if (offset > 0 || more) {
            val row = ui.hbox()
            if (offset > 0) row.addView(ui.button("← Previous", false) { offset = maxOf(0, offset - 100); go() })
            row.addView(View(app), LinearLayout.LayoutParams(0, 1, 1f))
            if (more) row.addView(ui.button("More →", false) { offset += 100; go() })
            ui.add(page, row, 10)
        }

        val recent = j.list("Recent")
        if (recent.isNotEmpty() && q.isEmpty() && offset == 0) {
            ui.add(page, ui.heading("Recently"), 18)
            ui.add(page, ui.list(recent.map { e ->
                val t = e.optString("Title")
                val itemId = e.optLong("item_id")
                ui.row(t, listOf(e.optString("kind").replaceFirstChar { it.uppercase() }, Fmt.whenText(e.optLong("at"))).filter { it.isNotEmpty() }.joinToString(" · "), null,
                    C.ACCENT, null, if (itemId > 0) ({ app.push(WebScreen(app, "/item/$itemId")) }) else null)
            }), 6)
        }
        val sync = ui.button("Read sources now", false) {}
        sync.setOnClickListener { pressAndReload(sync, "$base/sync", emptyList(), "Reading sources in the background.") }
        ui.add(page, sync, 18)
        ui.add(page, ui.button("Sources and file imports", false) { app.push(WebScreen(app, base)) }, 8)
        return scroll
    }
}

// ---------- Comics ----------

class ComicsScreen(app: MainActivity) : PageScreen(app) {
    override val title get() = "Comics"
    private var q = ""
    private var readOnly = false
    private var offset = 0

    override fun path(): String = "/comics" + Api.query("q" to q, "read" to if (readOnly) "1" else null, "offset" to offset.takeIf { it > 0 }?.toString())

    override fun draw(j: JSONObject): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title("Comics"))
        val st = j.optJSONObject("Stats") ?: JSONObject()
        if (q.isEmpty() && offset == 0) ui.tiles(page, listOf(Fmt.num(st.optLong("comics")) to "Comics", Fmt.num(st.optLong("series")) to "Series",
            Fmt.num(st.optLong("read")) to "Read", Fmt.num(st.optLong("rereads")) to "Re-reads"))
        ui.add(page, ui.searchBox("Search series, titles and publishers", q) { q = it; offset = 0; load(false) }, 10)
        page.addView(ui.chips(listOf("all" to "All", "read" to "Only ones I've read"), if (readOnly) "read" else "all") { readOnly = it == "read"; offset = 0; load(false) })
        val comics = j.list("Comics")
        if (comics.isEmpty()) ui.add(page, ui.empty(if (q.isNotEmpty()) "Nothing matches “$q”" else "No comics yet", if (q.isEmpty()) "Import your CLZ Comics file on the website." else null), 10)
        else ui.add(page, ui.list(comics.map { c ->
            val name = listOf(c.optString("series"), c.optString("issue").let { if (it.isNotEmpty()) "#$it" else "" }).filter { it.isNotEmpty() }.joinToString(" ")
                .ifEmpty { c.optString("title") }
            val sub = listOf(c.optString("title").takeIf { it != name } ?: "", c.optString("publisher"), c.optString("release_date").ifEmpty { c.optString("cover_date") })
                .filter { it.isNotEmpty() }.joinToString(" · ")
            val comicId = c.optLong("id")
            ui.row(name, sub, if (c.optBoolean("read") || c.optLong("reads") > 0) "✓ Read" else null, C.OK, ui.thumb(name, "comic"),
                if (comicId > 0) ({ app.push(WebScreen(app, "/comics/$comicId")) }) else null)
        }), 10)
        val more = j.optBoolean("HasMore")
        if (offset > 0 || more) {
            val row = ui.hbox()
            if (offset > 0) row.addView(ui.button("← Previous", false) { offset = maxOf(0, offset - 100); load(false) })
            row.addView(View(app), LinearLayout.LayoutParams(0, 1, 1f))
            if (more) row.addView(ui.button("More →", false) { offset += 100; load(false) })
            ui.add(page, row, 10)
        }
        val pubs = st.list("publishers")
        if (pubs.isNotEmpty() && q.isEmpty() && offset == 0) {
            ui.add(page, ui.heading("Publishers"), 18)
            ui.add(page, ui.list(pubs.take(10).map { p -> ui.row(p.optString("name"), null, Fmt.num(p.optLong("count"))) }), 6)
        }
        ui.add(page, ui.button("Import a CLZ file", false) { app.push(WebScreen(app, "/comics")) }, 18)
        return scroll
    }
}

// ---------- which site paths open natively ----------

/** The native page for a site path, or null when only the website has it. */
fun MainActivity.nativeFor(raw: String): Screen? {
    val u = Uri.parse(raw)
    val path = (u.path ?: return null).trimEnd('/').ifEmpty { "/" }
    val q = { k: String -> u.getQueryParameter(k) ?: "" }
    Regex("^/title/(\\d+)$").find(path)?.let { return TitleScreen(this, it.groupValues[1].toLong()) }
    Regex("^/lists/(\\d+)$").find(path)?.let { return WatchlistScreen(this, it.groupValues[1].toLong()) }
    Regex("^/year/(\\d{4})$").find(path)?.let { return YearScreen(this, it.groupValues[1].toInt()) }
    return when (path) {
        "/watchlist" -> WatchlistScreen(this)
        "/calendar" -> CalendarScreen(this)
        "/year" -> YearScreen(this)
        "/search" -> if (q("q").isNotBlank()) SearchResultsScreen(this, q("q")) else SearchScreen(this)
        "/show" -> if (q("t").isNotBlank()) (q("s").toIntOrNull()?.takeIf { it >= 0 }?.let { SeasonScreen(this, q("t"), it) } ?: ShowScreen(this, q("t"))) else null
        "/streaming" -> StreamingScreen(this)
        "/library" -> if (u.query.isNullOrEmpty()) LibraryScreen(this) else null
        "/books" -> if (u.query.isNullOrEmpty()) ShelfScreen(this, false) else null
        "/games" -> if (u.query.isNullOrEmpty()) ShelfScreen(this, true) else null
        "/comics" -> if (u.query.isNullOrEmpty()) ComicsScreen(this) else null
        else -> null
    }
}
