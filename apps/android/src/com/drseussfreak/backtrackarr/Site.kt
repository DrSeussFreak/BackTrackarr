package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.net.Uri
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.widget.CheckBox
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.TextView
import org.json.JSONObject

// The site's own buttons, pressed from the app, and the few values that only
// its pages carry so far (read from their HTML until a JSON answer has them).

/** Reads bits of the site's pages. Only for values no JSON answer carries yet. */
object Html {
    fun unescape(s: String): String = s.replace("&lt;", "<").replace("&gt;", ">").replace("&quot;", "\"").replace("&nbsp;", " ")
        .replace(Regex("&#([0-9]+);")) { m -> m.groupValues[1].toIntOrNull()?.let { String(Character.toChars(it)) } ?: m.value }
        .replace(Regex("&#[xX]([0-9a-fA-F]+);")) { m -> m.groupValues[1].toIntOrNull(16)?.let { String(Character.toChars(it)) } ?: m.value }
        .replace("&amp;", "&")

    /** Visible text: tags dropped, spaces squeezed. */
    fun text(s: String): String = unescape(s.replace(Regex("(?s)<[^>]*>"), " ")).replace(Regex("\\s+"), " ").trim()

    fun attr(tag: String, name: String): String? =
        Regex("(?s)\\b$name\\s*=\\s*\"([^\"]*)\"").find(tag)?.groupValues?.get(1)?.let { unescape(it) }
            ?: if (Regex("\\b$name(\\s|>|/|$)").containsMatchIn(tag)) "" else null

    /** The first number after [prefix] in a form action, such as /watchlist/42/remove. */
    fun idAfter(page: String, prefix: String, suffix: String): Long =
        Regex(Regex.escape(prefix) + "(\\d+)" + Regex.escape(suffix)).find(page)?.groupValues?.get(1)?.toLongOrNull() ?: 0L

    class Option(val value: String, val label: String)

    /** One control of a site form. kind: select, checkbox, number, text, hidden. */
    class Field(val kind: String, val name: String, var value: String, val label: String, val group: String = "",
                val options: List<Option> = emptyList(), val min: Int = 0, val max: Int = 0, var checked: Boolean = false,
                val placeholder: String = "")

    /** The fields of the form with [id], in page order. Empty when the page has none. */
    fun form(page: String, id: String): List<Field> {
        val start = page.indexOf("id=\"$id\"").takeIf { it >= 0 } ?: return emptyList()
        val end = page.indexOf("</form>", start).takeIf { it > 0 } ?: return emptyList()
        val f = page.substring(start, end)
        val out = ArrayList<Field>()
        // Selects (with the label text just before them, as "Gemini model"), inputs and legends, in order.
        val token = Regex("(?s)<select([^>]*)>(.*?)</select>|<input([^>]*)>|<legend>(.*?)</legend>")
        var legend = ""
        for (m in token.findAll(f)) {
            val g = m.groupValues
            when {
                g[4].isNotEmpty() -> legend = text(g[4])
                g[1].isNotEmpty() || m.value.startsWith("<select") -> {
                    val name = attr(g[1], "name") ?: continue
                    val opts = ArrayList<Option>()
                    var chosen = ""
                    for (o in Regex("(?s)<option([^>]*)>(.*?)</option>").findAll(g[2])) {
                        val label = text(o.groupValues[2])
                        val value = attr(o.groupValues[1], "value") ?: label
                        opts.add(Option(value, label))
                        if (attr(o.groupValues[1], "selected") != null) chosen = value
                    }
                    if (opts.isEmpty()) continue
                    if (chosen.isEmpty() && opts.none { it.value.isEmpty() }) chosen = opts[0].value
                    val before = f.substring(0, m.range.first)
                    val lbl = before.substringAfterLast("<label").substringAfter(">", "")
                    val label = if (before.lastIndexOf("<label") > before.lastIndexOf("</label>")) text(lbl) else ""
                    out.add(Field("select", name, chosen, label.ifEmpty { attr(g[1], "title") ?: "" }, options = opts))
                }
                else -> {
                    val a = g[3]
                    val name = attr(a, "name") ?: continue
                    val type = attr(a, "type") ?: "text"
                    when (type) {
                        "checkbox" -> {
                            val after = f.substring(m.range.last + 1).substringBefore("</label>")
                            val adult = after.contains("tag private")
                            out.add(Field("checkbox", name, attr(a, "value") ?: "on", text(after.replace(Regex("(?s)<span class=\"tag private\">.*?</span>"), "")) + if (adult) " (adult)" else "",
                                group = legend, checked = attr(a, "checked") != null))
                        }
                        "number" -> out.add(Field("number", name, attr(a, "value") ?: "", attr(a, "title") ?: "",
                            min = attr(a, "min")?.toIntOrNull() ?: 0, max = attr(a, "max")?.toIntOrNull() ?: 0))
                        "hidden" -> out.add(Field("hidden", name, attr(a, "value") ?: "", ""))
                        else -> out.add(Field("text", name, attr(a, "value") ?: "", "", placeholder = attr(a, "placeholder") ?: ""))
                    }
                }
            }
        }
        return out
    }

    /** What the form would send: ticked boxes only, repeated names kept. */
    fun values(fields: List<Field>): List<Pair<String, String?>> = fields.mapNotNull { f ->
        when (f.kind) {
            "checkbox" -> if (f.checked) f.name to f.value else null
            else -> f.name to f.value
        }
    }
}

// ---------- pressing the site's buttons ----------

/** Asks before something that can't be undone with one tap. */
fun MainActivity.confirm(title: String, message: String?, yes: String, go: () -> Unit) {
    AlertDialog.Builder(this).setTitle(title).apply { if (!message.isNullOrEmpty()) setMessage(message) }
        .setPositiveButton(yes) { _, _ -> go() }
        .setNegativeButton("Cancel", null)
        .show()
}

/**
 * Posts one of the site's forms and shows its message. [done] runs only when
 * it worked; a "Couldn't …" answer is shown and the button comes back.
 */
fun MainActivity.press(button: View?, path: String, form: List<Pair<String, String?>>, fallback: String, done: (String) -> Unit) {
    button?.isEnabled = false
    Api.async({ Api.action(this, path, form) }, { msg ->
        button?.isEnabled = true
        if (Api.failed(msg)) {
            toast(msg)
            return@async
        }
        toast(msg.ifEmpty { fallback })
        done(msg)
    }, { e ->
        button?.isEnabled = true
        if (e is ApiError && e.code == Api.AUTH) signIn() else toast(e.message ?: "That didn't work. Try again.")
    })
}

/**
 * As [press], for buttons whose answer says more than a message: a new
 * list's "id", a calendar link's "url". An older server's answer carries
 * only its message.
 */
fun MainActivity.pressFor(button: View?, path: String, form: List<Pair<String, String?>>, fallback: String, done: (JSONObject) -> Unit) {
    button?.isEnabled = false
    Api.async({ Api.reply(this, path, form) }, { r ->
        button?.isEnabled = true
        val msg = r.optString("message")
        if (Api.failed(msg)) {
            toast(msg)
            return@async
        }
        toast(msg.ifEmpty { fallback })
        done(r)
    }, { e ->
        button?.isEnabled = true
        if (e is ApiError && e.code == Api.AUTH) signIn() else toast(e.message ?: "That didn't work. Try again.")
    })
}

/** Removes one play, after asking, with the site's own wording. */
fun MainActivity.removePlay(playId: Long, done: () -> Unit) {
    confirm("Remove this play from history?",
        "It is also removed from connected services that keep watch history, such as Trakt. Imports won't add it back. Plex isn't changed.",
        "Remove") {
        press(null, "/plays/$playId/delete", listOf("back" to "/history"), "Removed from history") { done() }
    }
}

/** Drop or undrop a show for one person (POST /api/show/drop). */
fun MainActivity.dropShow(show: String, user: String, dropped: Boolean, done: (Boolean) -> Unit) {
    val go = {
        val form = listOf("title" to show, "user" to user, "undo" to if (dropped) "1" else null)
        Api.async({ Api.post(this, "/api/show/drop", form.toMap()) }, { d ->
            toast(d.optString("message").ifEmpty { if (dropped) "Undropped $show" else "Dropped $show" })
            done(d.optBoolean("dropped", !dropped))
            refreshTab(0)
        }, { e ->
            when {
                e is ApiError && e.code == Api.AUTH -> signIn()
                e is ApiError && (e.code == 404 || e.code == 405) ->
                    toast("Your BackTrackarr server is too old to drop shows from the app. Update it, or use Drop show on the website's page.")
                else -> toast(e.message ?: "That didn't work. Try again.")
            }
        })
    }
    if (dropped) go() else confirm("Drop $show for ${display(user)}?",
        "It stops showing in Continue watching, coming soon and the calendar, and new episodes aren't announced. Anything watched is still recorded. You can undrop it any time.",
        "Drop show") { go() }
}

// ---------- a few small controls ----------

/** A row that opens a list to pick one value, like the site's <select>. */
fun Ui.picker(label: String, field: Html.Field, changed: (String) -> Unit = {}): View {
    val box = vbox().apply { setPadding(0, dp(6), 0, dp(6)) }
    if (label.isNotEmpty()) box.addView(text(label, 13f, C.MUTED, true).apply { setPadding(dp(2), 0, 0, dp(4)) })
    fun shown() = (field.options.firstOrNull { it.value == field.value } ?: field.options.firstOrNull())?.label ?: ""
    val b = text(shown() + "  ▾", 16f, C.INK).apply {
        minHeight = dp(48)
        gravity = Gravity.CENTER_VERTICAL
        setPadding(dp(14), dp(8), dp(14), dp(8))
        background = pressable(rounded(C.PANEL, 8, C.LINE), 8)
        isClickable = true
    }
    b.setOnClickListener {
        val at = field.options.indexOfFirst { it.value == field.value }
        AlertDialog.Builder(c).setTitle(label.ifEmpty { "Choose" })
            .setSingleChoiceItems(field.options.map { it.label }.toTypedArray(), at) { d, i ->
                field.value = field.options[i].value
                b.text = shown() + "  ▾"
                d.dismiss()
                changed(field.value)
            }
            .setNegativeButton("Cancel", null).show()
    }
    box.addView(b, LinearLayout.LayoutParams(MATCH, WRAP))
    return box
}

fun Ui.check(label: String, on: Boolean, changed: (Boolean) -> Unit): CheckBox = CheckBox(c).apply {
    text = label
    textSize = 15f
    setTextColor(C.INK)
    isChecked = on
    minHeight = dp(44)
    buttonTintList = android.content.res.ColorStateList.valueOf(C.ACCENT)
    setOnCheckedChangeListener { _, v -> changed(v) }
}

fun Ui.field(hint: String, value: String, number: Boolean = false, changed: (String) -> Unit): EditText = EditText(c).apply {
    this.hint = hint
    setText(value)
    setHintTextColor(C.MUTED)
    setTextColor(C.INK)
    textSize = 16f
    isSingleLine = true
    if (number) inputType = InputType.TYPE_CLASS_NUMBER
    background = rounded(C.PANEL, 8, C.LINE)
    setPadding(dp(14), 0, dp(14), 0)
    minHeight = dp(48)
    addTextChangedListener(object : android.text.TextWatcher {
        override fun beforeTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
        override fun onTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
        override fun afterTextChanged(s: android.text.Editable?) = changed(s?.toString() ?: "")
    })
}

// ---------- For you: ask for new recommendations ----------

/** The site's "Recommend" form, built from the For you page's own form. */
class RecommendScreen(app: MainActivity, private var user: String, private val done: () -> Unit) : DataScreen<Pair<String, JSONObject?>>(app) {
    override val title get() = "New recommendations"
    override val refreshable get() = false // a pull would wipe what was typed

    /**
     * The website's form (its fields and choices), plus the page's own data
     * where the server has it: the request limit, the last request's size,
     * the adult setting, your streaming services and the next refresh.
     */
    override fun fetch(): Pair<String, JSONObject?> {
        val html = Api.html(app, "/recs" + Api.query("user" to user))
        val j = try { Api.page(app, "/recs" + Api.query("user" to user)).json } catch (e: ApiError) { if (e.code == Api.AUTH) throw e else null }
        return html to j?.takeIf { it.has("RecMax") }
    }

    override fun render(d: Pair<String, JSONObject?>): View = render(d.first, d.second)

    private fun render(d: String, info: JSONObject?): View {
        val (scroll, page) = ui.page()
        val fields = Html.form(d, "rec-form")
        page.addView(ui.title("New recommendations"))
        if (fields.isEmpty()) {
            val warn = Regex("(?s)<p class=\"warn\">(.*?)</p>").find(d)?.groupValues?.get(1)?.let { Html.text(it) }
            ui.add(page, ui.empty("Recommendations aren't set up", warn ?: "Your server has no AI service to ask. Add a Gemini or Claude key in Settings."), 12)
            ui.add(page, ui.button("Open For you on the website", false) { app.openLink("/recs" + Api.query("user" to user)) }, 12)
            return scroll
        }
        page.addView(ui.text("New titles are added to your For you list. A long list fills in over a few minutes.", 14f, C.MUTED).apply { setPadding(ui.dp(2), 0, ui.dp(2), ui.dp(4)) })
        Regex("(?s)<p class=\"bad small\"><b>The last request didn't work.</b>(.*?)<span").find(d)?.let {
            ui.add(page, ui.text("The last request didn't work: " + Html.text(it.groupValues[1]), 14f, C.BAD), 6)
        }
        val card = ui.card().apply { setPadding(ui.dp(16), ui.dp(10), ui.dp(16), ui.dp(14)) }
        val labels = mapOf("user" to "Whose taste", "provider" to "Which AI service to ask", "kind" to "What kind")
        var claude: Html.Field? = null
        val sources = fields.filter { it.kind == "checkbox" && it.name == "src" }
        for (f in fields) {
            when {
                f.kind == "select" && f.name == "user" -> card.addView(ui.picker(labels.getValue("user"), f) { u ->
                    user = u
                    load(false) // each person has their own sources
                })
                f.kind == "select" -> card.addView(ui.picker(labels[f.name] ?: f.label, f))
                f.kind == "number" -> {
                    info?.optInt("LastCount")?.takeIf { it > 0 && f.value.isEmpty() }?.let { f.value = it.toString() }
                    val max = info?.optInt("RecMax")?.takeIf { it > 0 } ?: f.max
                    card.addView(ui.text("How many new titles" + if (max > 0) " (up to $max)" else "", 13f, C.MUTED, true).apply { setPadding(ui.dp(2), ui.dp(8), 0, ui.dp(4)) })
                    card.addView(ui.field("20", f.value, number = true) { f.value = it }, LinearLayout.LayoutParams(MATCH, WRAP))
                    info?.optInt("LastCount")?.takeIf { it > 0 }?.let {
                        card.addView(ui.text("Last time you asked for $it.", 13f, C.MUTED).apply { setPadding(ui.dp(2), ui.dp(2), 0, 0) })
                    }
                }
                f.kind == "text" -> {
                    card.addView(ui.text("Anything in particular? (optional)", 13f, C.MUTED, true).apply { setPadding(ui.dp(2), ui.dp(12), 0, ui.dp(4)) })
                    card.addView(ui.field(f.placeholder.removePrefix("Optional: "), f.value) { f.value = it }, LinearLayout.LayoutParams(MATCH, WRAP))
                }
                f.kind == "checkbox" && f.name != "src" -> {
                    if (f.name == "allow_claude") claude = f
                    if (f.name == "adult" && info != null && info.has("AIIncludeAdult")) f.checked = info.optBoolean("AIIncludeAdult")
                    val label = when (f.name) {
                        "allow_claude" -> "Allow Claude for this request"
                        "adult" -> "Include adult titles"
                        "mine" -> "Only what I can watch"
                        else -> f.label.replaceFirstChar { it.uppercase() }
                    }
                    card.addView(ui.check(label, f.checked) { f.checked = it })
                    if (f.name == "mine") {
                        val mine = info?.optJSONArray("MyServices")?.let { a -> (0 until a.length()).map { a.optString(it) }.filter { it.isNotEmpty() } }.orEmpty()
                        if (mine.isNotEmpty()) card.addView(ui.text("In Plex or on " + mine.joinToString(", ") + ".", 13f, C.MUTED).apply { setPadding(ui.dp(2), 0, 0, ui.dp(4)) })
                    }
                    if (f.name == "allow_claude") card.addView(ui.text("Claude is only used when this is ticked. Gemini is asked first.", 13f, C.MUTED).apply { setPadding(ui.dp(2), 0, 0, ui.dp(4)) })
                }
            }
        }
        page.addView(card)

        if (sources.isNotEmpty()) {
            val head = ui.text("", 15f, C.INK, true)
            fun count() { head.text = "Sources used: ${sources.count { it.checked }} of ${sources.size}  ▾" }
            count()
            val list = ui.vbox().apply { visibility = View.GONE }
            var group = ""
            for (s in sources) {
                if (s.group != group) {
                    group = s.group
                    list.addView(ui.text(group, 13f, C.MUTED, true).apply { setPadding(0, ui.dp(10), 0, 0) })
                }
                list.addView(ui.check(s.label, s.checked) { s.checked = it; count() })
            }
            list.addView(ui.text("Your choice is saved when you press Recommend. Adult sources start unticked; nothing adult is recommended unless you tick one or “include adult”.", 13f, C.MUTED).apply { setPadding(0, ui.dp(8), 0, 0) })
            val box = ui.card().apply { setPadding(ui.dp(16), ui.dp(12), ui.dp(16), ui.dp(12)) }
            head.minHeight = ui.dp(36)
            head.gravity = Gravity.CENTER_VERTICAL
            head.setOnClickListener { list.visibility = if (list.visibility == View.GONE) View.VISIBLE else View.GONE }
            box.addView(head)
            box.addView(list)
            ui.add(page, box, 12)
        }

        val go = ui.button("Recommend", true) {}
        go.setOnClickListener {
            val n = fields.firstOrNull { it.kind == "number" }
            val count = n?.value?.trim()?.toIntOrNull()
            if (n != null && (count == null || count < n.min || (n.max > 0 && count > n.max))) {
                app.toast("Pick between ${n.min} and ${n.max} titles.")
                return@setOnClickListener
            }
            if (sources.isNotEmpty() && sources.none { it.checked }) {
                app.toast("Tick at least one source.")
                return@setOnClickListener
            }
            val send = {
                app.press(go, "/recs", Html.values(fields), "Asking for recommendations. New titles appear in For you as they arrive.") {
                    done()
                    app.pop()
                }
            }
            if (claude?.checked == true) app.confirm("Use Claude for this request?",
                "You ticked Allow Claude, so Claude may be asked (after Gemini, or only Claude if you picked that). That uses your Claude plan.",
                "Use Claude") { send() }
            else send()
        }
        ui.add(page, go, 16)
        if (info != null) {
            val last = info.optLong("LastRun")
            val hours = info.optInt("RefreshHours")
            val next = info.optLong("NextRun")
            val line = (if (last > 0) "Last added to ${Fmt.whenText(last)}." else "No recommendations yet.") + " " + when {
                hours <= 0 -> "Automatic refresh is off."
                next > 0 -> "Refreshes on its own every $hours hours, adding up to 25 titles. Next refresh: after ${Fmt.whenText(next)}."
                else -> "After the first set, they refresh on their own every $hours hours."
            }
            ui.add(page, ui.text(line, 13f, C.MUTED), 12)
        } else Regex("(?s)<p class=\"muted small\">\\s*((?:Last added|No recommendations yet).*?)</p>").find(d)?.let {
            ui.add(page, ui.text(Html.text(it.groupValues[1]), 13f, C.MUTED), 12)
        }
        return scroll
    }
}

/** For you's "Set aside": ignored titles, each with Restore. */
class SetAsideScreen(app: MainActivity, private val user: String, private val done: () -> Unit) : DataScreen<Api.Page>(app) {
    override val title get() = "Ignored titles"

    /** One ignored title: kind, name, when, and the keys Restore sends. */
    private class Ignored(val kind: String, val name: String, val at: String, val norm: String)

    override fun fetch(): Api.Page = Api.page(app, "/recs" + Api.query("user" to user))

    private fun items(d: Api.Page): List<Ignored> {
        d.json?.let { j ->
            return j.list("Ignored").map { o ->
                val y = o.optInt("Year")
                Ignored(o.optString("Kind"), o.optString("Title") + if (y > 0) " ($y)" else "",
                    o.optLong("At").let { if (it > 0) Fmt.day(it) else "" }, o.optString("Norm"))
            }
        }
        val section = d.html.substringAfter("id=\"ignored\"", "").substringBefore("</section>")
        val row = Regex("(?s)<tr>\\s*<td><span class=\"tag[^\"]*\">([^<]*)</span>(.*?)<span class=\"muted small\">ignored ([^<]*)</span>.*?name=\"kind\" value=\"([^\"]*)\".*?name=\"norm\" value=\"([^\"]*)\"")
        return row.findAll(section).map { m ->
            val g = m.groupValues
            Ignored(Html.unescape(g[4]), Html.text(g[2]), Html.text(g[3]), Html.unescape(g[5]))
        }.toList()
    }

    override fun render(d: Api.Page): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title("Ignored titles"))
        page.addView(ui.text("These won't be recommended" + (if (user.isNotEmpty()) " to " + app.display(user) else "") + ". Restore one to let it come back.", 14f, C.MUTED).apply { setPadding(ui.dp(2), 0, ui.dp(2), ui.dp(8)) })
        val items = items(d)
        if (items.isEmpty()) {
            page.addView(ui.empty("Nothing ignored", "Titles you ignore in For you show up here."))
            return scroll
        }
        val list = ui.list(emptyList())
        for (it in items) {
            val r = ui.row(it.name, it.kind.replaceFirstChar { c -> c.uppercase() } + if (it.at.isNotEmpty()) " · ignored " + it.at else "", null) { app.openFind(it.kind, it.name) }
            val restore = ui.button("Restore", false) {}
            restore.setOnClickListener { _ ->
                app.press(restore, "/recs/unignore", listOf("user" to user, "kind" to it.kind, "norm" to it.norm), "Restored ${it.name}") {
                    r.visibility = View.GONE
                    done()
                }
            }
            r.addView(restore, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(8) })
            list.addView(r)
        }
        page.addView(list)
        return scroll
    }
}

/** A title's state that only its web page shows yet: watchlist item, open
 *  check-in, and the Play in Plezy link (only when the site shows that button). */
class PageState(val watchId: Long, val checkinId: Long, val plezy: String = "")

fun MainActivity.titleState(path: String): PageState {
    val p = Api.page(this, path)
    p.json?.let { j -> return PageState(j.optLong("WatchID"), j.optJSONObject("Checkin")?.optLong("id") ?: 0L, j.optString("Plezy")) }
    val page = p.html.ifEmpty { Api.html(this, path) }
    return PageState(Html.idAfter(page, "/watchlist/", "/remove"), Html.idAfter(page, "/checkin/", "/finish"))
}

/** plezy://play?…, the only link to another app the site makes (Play in Plezy). */
fun isPlezyLink(u: Uri): Boolean = "plezy".equals(u.scheme, ignoreCase = true) && "play".equals(u.host, ignoreCase = true)

/** ▶ Play in Plezy, hidden until [showPlezy] gives it a link. */
fun MainActivity.plezyButton(hero: Boolean = true): TextView {
    val b = if (hero) ui.heroButton("▶ Play in Plezy") {} else ui.button("▶ Play in Plezy", false) {}
    b.visibility = View.GONE
    return b
}

/** Shows [b] when the page has a Plezy link; it opens Plezy, which starts playing. */
fun MainActivity.showPlezy(b: TextView, link: String) {
    val u = Uri.parse(link)
    if (link.isEmpty() || !isPlezyLink(u)) {
        b.visibility = View.GONE
        return
    }
    b.setOnClickListener { openOutside(u) }
    b.visibility = View.VISIBLE
}

/** The Play in Plezy button for a page with no other page state to read (a season). */
fun MainActivity.plezyFor(b: TextView, path: String) {
    Api.async({ Api.page(this, path).json?.optString("Plezy") ?: "" }, { showPlezy(b, it) }, {})
}

/** Asks which choice; used where the site has two buttons side by side. */
fun MainActivity.choose(title: String, options: List<Pair<String, () -> Unit>>) {
    AlertDialog.Builder(this).setTitle(title)
        .setItems(options.map { it.first }.toTypedArray()) { _, i -> options[i].second() }
        .setNegativeButton("Close", null).show()
}

/** A small "Remove" text link for a row, as the site's table has. */
fun Ui.rowLink(label: String, color: Int = C.MUTED, go: () -> Unit): TextView = text(label, 13f, color, true).apply {
    setPadding(dp(10), dp(8), dp(4), dp(8))
    isClickable = true
    setOnClickListener { go() }
}

/** "Office TV · Plezy": the device, and the player app when Plex named one
 *  that isn't the device's own name. */
fun playerLabel(p: JSONObject): String {
    val player = p.optString("player")
    val app = p.optString("product")
    if (app.isEmpty() || app.equals(player, ignoreCase = true)) return player
    return if (player.isEmpty()) app else "$player · $app"
}
