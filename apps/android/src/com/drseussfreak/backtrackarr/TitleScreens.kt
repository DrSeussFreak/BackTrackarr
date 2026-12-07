package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.app.DatePickerDialog
import android.app.TimePickerDialog
import android.content.res.ColorStateList
import android.graphics.Outline
import android.text.TextUtils
import android.text.format.DateFormat
import android.view.View
import android.view.ViewOutlineProvider
import android.widget.CheckBox
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ProgressBar
import org.json.JSONObject
import java.text.SimpleDateFormat
import java.util.Calendar
import java.util.Locale

/** The top of a title or show page: poster, name, and what the server knows about it. */
private fun infoBlock(app: MainActivity, page: LinearLayout, info: JSONObject?, name: String, sub: String) {
    val ui = app.ui
    val top = ui.hbox().apply { gravity = android.view.Gravity.TOP }
    val poster = info?.optString("poster") ?: ""
    if (poster.isNotEmpty()) {
        val image = ImageView(app).apply {
            scaleType = ImageView.ScaleType.CENTER_CROP
            background = ui.rounded(C.PANEL2, 12)
            clipToOutline = true
            outlineProvider = object : ViewOutlineProvider() {
                override fun getOutline(view: View, outline: Outline) {
                    outline.setRoundRect(0, 0, view.width, view.height, ui.dp(12).toFloat())
                }
            }
            contentDescription = "Poster"
        }
        top.addView(image, LinearLayout.LayoutParams(ui.dp(116), ui.dp(174)).apply { marginEnd = ui.dp(16) })
        Images.load(app, poster, image, ui.dp(232))
    }
    val texts = ui.vbox()
    texts.addView(ui.text(name, 22f, C.INK, true))
    if (sub.isNotEmpty()) texts.addView(ui.text(sub, 15f, C.ACCENT, true).apply { setPadding(0, ui.dp(4), 0, 0) })
    if (info != null) {
        val meta = ArrayList<String>()
        info.optString("released").let { if (it.isNotEmpty()) meta.add(it) }
        info.optInt("minutes").let { if (it > 0) meta.add("$it min") }
        listOf("rated", "network", "studio", "status").forEach { k -> info.optString(k).let { if (it.isNotEmpty()) meta.add(it) } }
        info.optInt("seasons").let { if (it > 0) meta.add(Fmt.plural(it, "season")) }
        if (meta.isNotEmpty()) texts.addView(ui.text(meta.joinToString(" · "), 14f, C.MUTED).apply { setPadding(0, ui.dp(6), 0, 0) })
        val score = info.optDouble("score", 0.0)
        if (score > 0) texts.addView(ui.text(String.format(Locale.US, "%.1f of 10 · TMDB", score), 14f, C.INK, true).apply { setPadding(0, ui.dp(6), 0, 0) })
        val genres = info.strings("genres")
        if (genres.isNotEmpty()) texts.addView(ui.text(genres.joinToString(" · "), 14f, C.MUTED).apply { setPadding(0, ui.dp(6), 0, 0) })
    }
    top.addView(texts, LinearLayout.LayoutParams(0, WRAP, 1f))
    ui.add(page, top, 12)
    if (info == null) return

    info.optString("tagline").let { if (it.isNotEmpty()) ui.add(page, ui.text(it, 15f, C.MUTED).apply { setTypeface(typeface, android.graphics.Typeface.ITALIC) }, 14) }
    val summary = info.optString("summary")
    if (summary.isNotEmpty()) {
        val t = ui.text(summary, 16f, C.INK).apply {
            maxLines = 6
            ellipsize = TextUtils.TruncateAt.END
        }
        t.setOnClickListener { t.maxLines = if (t.maxLines == 6) 200 else 6 }
        ui.add(page, t, 12)
    }
    val next = info.optString("next_air")
    if (next.isNotEmpty()) ui.add(page, ui.text("Next episode: $next" + info.optString("next_name").let { if (it.isEmpty()) "" else ", “$it”" }, 15f, C.INK, true), 10)
    info.strings("crew").forEach { ui.add(page, ui.text(it, 14f, C.MUTED), 4) }
    val people = info.list("people")
    val cast = if (people.isNotEmpty()) people.take(12).map { p ->
        p.optString("name") + p.optString("role").let { if (it.isEmpty()) "" else " as $it" }
    } else info.strings("cast").take(12)
    if (cast.isNotEmpty()) ui.add(page, ui.text("Cast: " + cast.joinToString(", "), 14f, C.MUTED), 8)
}

/** Where it is (Plex, Sonarr, Radarr) and links elsewhere (IMDb, TMDB...). */
private fun linksBlock(app: MainActivity, page: LinearLayout, info: JSONObject?) {
    val ui = app.ui
    val library = info?.list("library") ?: emptyList()
    if (library.isNotEmpty()) {
        page.addView(ui.heading("In your library"))
        page.addView(ui.list(library.map { l ->
            val url = l.optString("url")
            ui.row(l.optString("where"), l.optString("note"), null, C.ACCENT, if (url.isEmpty()) null else ({ app.openLink(url) }))
        }))
    }
    val links = info?.list("links") ?: emptyList()
    if (links.isNotEmpty()) {
        page.addView(ui.heading("Links"))
        page.addView(ui.list(links.map { l -> ui.row(l.optString("name"), null, null) { app.openLink(l.optString("url")) } }))
    }
}

private fun ratingsBlock(app: MainActivity, page: LinearLayout, ratings: List<JSONObject>) {
    if (ratings.isEmpty()) return
    val ui = app.ui
    page.addView(ui.heading("Ratings"))
    page.addView(ui.list(ratings.map { r ->
        ui.row(app.display(r.optString("User")), Fmt.day(r.optLong("At")),
            String.format(Locale.US, "%.1f / 10", r.optDouble("Rating", 0.0)).replace(".0 ", " "))
    }))
}

// ---------- a movie or an episode ----------

class TitleScreen(app: MainActivity, private val id: Long) : DataScreen<JSONObject>(app) {
    private var name = "Title"
    override val title get() = name

    override fun fetch(): JSONObject = Api.json(app, "/api/title/$id" + Api.query("user" to app.userTitle()))

    override fun render(d: JSONObject): View {
        val m = d.optJSONObject("media") ?: JSONObject()
        val info = d.optJSONObject("info")
        val episode = m.optString("kind") == "episode"
        val show = m.optString("show_title")
        val code = Fmt.ep(m.optInt("season"), m.optInt("episode"))
        name = if (episode) "$show · $code" else Fmt.mediaMain(m)
        app.updateBars()

        val (scroll, page) = ui.page()
        val heading = if (episode) m.optString("title").ifEmpty { code } else Fmt.mediaMain(m)
        val sub = if (episode) "$show · $code" else Fmt.mediaSub(m)
        infoBlock(app, page, info, heading, sub)

        val plays = d.list("plays")
        if (d.optBoolean("can_mark")) {
            ui.add(page, ui.button(if (plays.isEmpty()) "Mark as watched" else "Mark as watched again") {
                app.push(MarkScreen(app, MarkTarget(m.optString("kind"), id = id, label = if (episode) "$show · $code" else heading)))
            }, 18)
        }
        if (episode && show.isNotEmpty()) {
            val line = ui.hbox()
            line.addView(ui.button("All seasons", false) { app.push(ShowScreen(app, show)) }, LinearLayout.LayoutParams(0, WRAP, 1f).apply { marginEnd = ui.dp(5) })
            line.addView(ui.button(Fmt.season(m.optInt("season")), false) { app.push(SeasonScreen(app, show, m.optInt("season"))) },
                LinearLayout.LayoutParams(0, WRAP, 1f).apply { marginStart = ui.dp(5) })
            ui.add(page, line, 10)
        }

        val user = d.optString("user")
        page.addView(ui.heading((if (plays.isEmpty()) "Not watched yet" else "Watched " + Fmt.plural(plays.size, "time")) +
            " · " + app.display(user)))
        if (plays.isNotEmpty()) {
            page.addView(ui.list(plays.map { p ->
                val via = p.optString("player").ifEmpty { p.optString("source") }
                ui.row(Fmt.whenText(p.optLong("watched_at")), listOf(p.optString("user"), via).filter { it.isNotEmpty() }.joinToString(" · "))
            }))
        }
        ratingsBlock(app, page, d.list("ratings"))
        linksBlock(app, page, info)
        ui.add(page, ui.button("Open on the website", false) { app.openLink("/title/$id") }, 22)
        return scroll
    }
}

// ---------- a show: its seasons ----------

class ShowScreen(app: MainActivity, private val show: String) : DataScreen<JSONObject>(app) {
    override val title get() = show

    override fun fetch(): JSONObject = Api.json(app, "/api/show" + Api.query("t" to show, "user" to app.userTitle()))

    override fun render(d: JSONObject): View {
        val (scroll, page) = ui.page()
        val info = d.optJSONObject("info")
        infoBlock(app, page, info, show, "")
        progress(app, page, d)
        ui.add(page, ui.button("Mark the whole show as watched") {
            app.push(MarkScreen(app, MarkTarget("show", show = show, label = show)))
        }, 16)

        page.addView(ui.heading("Seasons"))
        page.addView(ui.list(d.list("seasons").map { s ->
            val n = s.optInt("number")
            val watched = s.optInt("watched")
            val total = s.optInt("total")
            val done = total > 0 && watched >= total
            ui.row(Fmt.season(n), "$watched of $total watched" + s.optLong("last").let { if (it > 0) " · last " + Fmt.day(it) else "" },
                if (done) "Done" else null, C.OK) { app.push(SeasonScreen(app, show, n)) }
        }))
        ratingsBlock(app, page, d.list("ratings"))
        linksBlock(app, page, info)
        ui.add(page, ui.button("Open on the website", false) { app.openLink("/show" + Api.query("t" to show)) }, 22)
        return scroll
    }
}

/** "Watched 12 of 40 episodes" with a bar, for whose plays are shown. */
private fun progress(app: MainActivity, page: LinearLayout, d: JSONObject) {
    val ui = app.ui
    val watched = d.optInt("watched")
    val total = d.optInt("total")
    val card = ui.card().apply { setPadding(ui.dp(16), ui.dp(14), ui.dp(16), ui.dp(14)) }
    card.addView(ui.text("$watched of ${Fmt.plural(total, "episode")} watched · " + app.display(d.optString("user")), 15f, C.INK, true))
    card.addView(ProgressBar(app, null, android.R.attr.progressBarStyleHorizontal).apply {
        max = maxOf(total, 1)
        this.progress = watched
        progressTintList = ColorStateList.valueOf(C.ACCENT)
        progressBackgroundTintList = ColorStateList.valueOf(C.LINE)
    }, LinearLayout.LayoutParams(MATCH, ui.dp(14)).apply { topMargin = ui.dp(8) })
    ui.add(page, card, 16)
}

// ---------- one season's episodes ----------

class SeasonScreen(app: MainActivity, private val show: String, private val season: Int) : DataScreen<JSONObject>(app) {
    override val title get() = Fmt.season(season)

    override fun fetch(): JSONObject =
        Api.json(app, "/api/show" + Api.query("t" to show, "s" to season.toString(), "user" to app.userTitle()))

    override fun render(d: JSONObject): View {
        val (scroll, page) = ui.page()
        ui.add(page, ui.text(show, 22f, C.INK, true), 8)
        page.addView(ui.text(Fmt.season(season), 15f, C.ACCENT, true))
        progress(app, page, d)
        ui.add(page, ui.button("Mark ${Fmt.season(season).lowercase(Locale.getDefault())} as watched") {
            app.push(MarkScreen(app, MarkTarget("season", show = show, season = season, label = "$show · " + Fmt.season(season))))
        }, 16)
        page.addView(ui.heading("Episodes"))
        page.addView(ui.list(d.list("episodes").map { e ->
            val n = e.optInt("number")
            val plays = e.optInt("plays")
            val aired = e.optBoolean("aired")
            val mediaId = e.optLong("media_id")
            val sub = listOf(e.optString("released"), e.optLong("last").let { if (it > 0) "watched " + Fmt.day(it) else "" })
                .filter { it.isNotEmpty() }.joinToString(" · ")
            val (note, color) = when {
                plays > 0 -> (if (plays > 1) "Watched ×$plays" else "Watched") to C.OK
                !aired -> "Not out yet" to C.MUTED
                else -> "Mark" to C.ACCENT
            }
            val open: (() -> Unit)? = when {
                mediaId > 0 -> ({ app.push(TitleScreen(app, mediaId)) })
                aired -> ({ app.push(MarkScreen(app, MarkTarget("season", show = show, season = season, episode = n, label = "$show · " + Fmt.ep(season, n)))) })
                else -> null
            }
            ui.row("$n. " + e.optString("title").ifEmpty { "Episode $n" }, sub, note, color, open)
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
        ui.add(page, ui.text(t.label, 22f, C.INK, true), 10)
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
        box.addView(ui.list(listOf(ui.row(app.display(who), null, if (choosePerson != null) "Change" else null, C.ACCENT, choosePerson))))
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
            "at" -> at?.let { Fmt.whenText(it.timeInMillis / 1000) } ?: "now"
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
        ui.add(box, ui.text("Nothing is ever un-watched. To undo a play, delete it from the title's page on the website.", 13f, C.MUTED), 14)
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
