package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.text.InputType
import android.view.View
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.RadioButton
import android.widget.RadioGroup
import org.json.JSONObject

/**
 * Requests: ask for a movie or show, a download, more access or something
 * else, and see the answers. Those who answer requests also get an
 * Everyone's tab with Approve and Turn down. It all goes through
 * BackTrackarr's /api/requests, so its permissions decide: someone who may
 * not ask never sees the tab (the server hides the section) or an Ask button.
 */

/** May this person ask for things? The server hides the Requests section from those who may not. */
fun MainActivity.canAsk(): Boolean = !isHidden("requests")

/** Does the server let this person use [perm]? An older server that doesn't say allows it. */
fun MainActivity.allowed(perm: String): Boolean {
    val m = me ?: return true
    val can = m.optJSONArray("can") ?: return !m.has("can") // null: allowed nothing
    return (0 until can.length()).any { can.optString(it) == perm }
}

/** The kinds of request, as the server words them; used until /api/requests answers. */
private val defaultKinds = listOf(
    Triple("title", "A movie or show to add", "Its name and year, or a link from IMDb, TMDB or TVDB."),
    Triple("download", "A download", "What, and anything about the version you want."),
    Triple("access", "More access", "Pick what you'd like to be able to do."),
    Triple("other", "Something else", "Tell the admin what you need."))

class RequestsScreen(app: MainActivity) : DataScreen<JSONObject>(app) {
    override val title get() = "Requests"
    private var everyone = false

    override fun fetch(): JSONObject = Api.json(app, "/api/requests" + if (everyone) "?all=1" else "")

    override fun render(d: JSONObject): View {
        val (scroll, page) = ui.page()
        page.addView(ui.title("Requests"))
        val manage = d.optBoolean("manage")
        if (!manage) everyone = false
        page.addView(ui.text(if (everyone) "What everyone has asked for. Approve or turn down what's waiting."
            else "Ask for a movie or show, a download, or more access. The answer shows up here.", 14f, C.MUTED)
            .apply { setPadding(ui.dp(2), 0, ui.dp(2), 0) })
        ui.add(page, ui.button("＋ Ask for something", true) { app.askFor(onSent = { load(true) }) }, 12)
        if (manage) {
            page.addView(ui.chips(listOf("mine" to "Mine", "all" to "Everyone's"), if (everyone) "all" else "mine") { k ->
                val want = k == "all"
                if (want != everyone) {
                    everyone = want
                    load(false)
                }
            }.apply { setPadding(0, ui.dp(10), 0, 0) })
        }
        val items = d.list("items")
        if (items.isEmpty()) {
            ui.add(page, if (everyone) ui.empty("No requests yet", "When someone asks for something, it shows up here.")
                else ui.empty("You haven't asked for anything yet", "Tap ＋ Ask for something, or Ask for this on any movie or show."), 12)
            return scroll
        }
        val waiting = items.filter { it.optString("status") == "waiting" }
        val answered = items.filter { it.optString("status") != "waiting" }
        if (waiting.isNotEmpty()) {
            ui.add(page, ui.heading("Waiting for an answer"), 14)
            page.addView(ui.list(waiting.map { card(it) }))
        }
        if (answered.isNotEmpty()) {
            ui.add(page, ui.heading("Answered"), 14)
            page.addView(ui.list(answered.map { card(it) }))
        }
        return scroll
    }

    /** "today", "yesterday" or the date, to sit inside a sentence. */
    private fun day(unix: Long): String = Fmt.day(unix).let { if (it == "Today" || it == "Yesterday") it.lowercase() else it }

    /** One request: what, who (on Everyone's), when, its status and answer, and the buttons that fit. */
    private fun card(r: JSONObject): View {
        val box = ui.vbox().apply { setPadding(ui.dp(4), ui.dp(12), ui.dp(4), ui.dp(12)) }
        val status = r.optString("status")
        val top = ui.hbox()
        // A hidden library's name never comes back: say what kind it is instead.
        val what = r.optString("title").ifEmpty { "Something you can't see" }
        top.addView(ui.text(what, 16f, C.INK, true), LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
        top.addView(when (status) {
            "approved" -> ui.tag("Approved", C.OK)
            "denied" -> ui.tag("Turned down", C.BAD)
            else -> ui.tag("Waiting", C.WARN)
        }, LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT).apply { marginStart = ui.dp(10) })
        box.addView(top)
        val kind = r.optString("kind_label").ifEmpty { r.optString("kind") }
        val sub = listOf(
            kind,
            if (everyone && !r.optBoolean("mine")) "from " + r.optString("who") else if (everyone) "from you" else "",
            "asked " + day(r.optLong("created_at"))).filter { it.isNotEmpty() }.joinToString(" · ")
        box.addView(ui.text(sub, 13f, C.MUTED).apply { setPadding(0, ui.dp(2), 0, 0) })
        r.optString("perm_label").takeIf { it.isNotEmpty() && it != what }?.let {
            box.addView(ui.text("Access to: $it", 14f, C.INK).apply { setPadding(0, ui.dp(6), 0, 0) })
        }
        r.optString("detail").takeIf { it.isNotEmpty() }?.let {
            box.addView(ui.text("“$it”", 14f, C.INK).apply { setPadding(0, ui.dp(6), 0, 0) })
        }
        if (status != "waiting") {
            val by = r.optString("decided_by")
            val whenText = r.optLong("decided_at").let { if (it > 0) day(it) else "" }
            val line = listOf(if (status == "approved") "Approved" else "Turned down",
                when (by) { "" -> ""; "automatically" -> "automatically"; else -> "by " + Names.shown(app, by) }, whenText).filter { it.isNotEmpty() }.joinToString(" ")
            box.addView(ui.text(line, 13f, if (status == "approved") C.OK else C.BAD, true).apply { setPadding(0, ui.dp(6), 0, 0) })
            r.optString("answer").takeIf { it.isNotEmpty() }?.let {
                box.addView(ui.text("Answer: $it", 14f, C.INK).apply { setPadding(0, ui.dp(2), 0, 0) })
            }
            return box
        }
        val id = r.optLong("id")
        val buttons = ui.flow().apply { setPadding(0, ui.dp(10), 0, 0) }
        if (everyone) {
            buttons.addView(ui.button("✓ Approve", true) { decide(id, what, true) })
            buttons.addView(ui.button("✕ Turn down", false) { decide(id, what, false) })
        }
        if (r.optBoolean("mine")) {
            val take = ui.button("Take back", false) {}
            take.setOnClickListener {
                app.confirm("Take back “$what”?", "Your request is removed. You can always ask again.", "Take back") {
                    send(take, id, "cancel", "", "Request taken back.")
                }
            }
            buttons.addView(take)
        }
        if (buttons.childCount > 0) box.addView(buttons)
        return box
    }

    /** Approve or turn down, with an optional note the person sees. */
    private fun decide(id: Long, what: String, yes: Boolean) {
        val note = EditText(app).apply {
            hint = if (yes) "A note for them (optional)" else "Why not? (optional)"
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_CAP_SENTENCES or InputType.TYPE_TEXT_FLAG_MULTI_LINE
            maxLines = 4
        }
        val box = LinearLayout(app).apply { setPadding(ui.dp(20), ui.dp(8), ui.dp(20), 0); addView(note, LinearLayout.LayoutParams(-1, -2)) }
        AlertDialog.Builder(app)
            .setTitle(if (yes) "Approve “$what”?" else "Turn down “$what”?")
            .setMessage("They'll see your answer on their Requests page.")
            .setView(box)
            .setPositiveButton(if (yes) "Approve" else "Turn down") { _, _ ->
                send(null, id, if (yes) "approve" else "deny", note.text.toString().trim(), if (yes) "Approved." else "Turned down.")
            }
            .setNegativeButton("Cancel", null)
            .show()
    }

    private fun send(button: View?, id: Long, what: String, answer: String, fallback: String) {
        button?.isEnabled = false
        Api.async({ Api.postJson(app, "/api/requests/$id/$what", JSONObject().put("answer", answer)) }, { r ->
            app.toast(r.optString("message").ifEmpty { fallback })
            load(true)
        }, { e ->
            button?.isEnabled = true
            app.toast(e.message ?: "That didn't work. Try again.")
            load(true) // someone else may have answered it first
        })
    }
}

/**
 * The "Ask for something" form. [kind] and [title] fill it in from a title
 * page; [section] tells the server where it belongs ("library" for movies
 * and shows), which only matters for approving automatically.
 */
fun MainActivity.askFor(kind: String = "title", title: String = "", section: String = "", onSent: () -> Unit = {}) {
    if (!canAsk()) return
    Api.async({ Api.json(this, "/api/requests") }, { d -> showAsk(d, kind, title, section, onSent) },
        { e -> toast(e.message ?: "Couldn't open requests. Try again.") })
}

private fun MainActivity.showAsk(d: JSONObject, startKind: String, startTitle: String, section: String, onSent: () -> Unit) {
    val kinds = d.list("kinds").map { Triple(it.optString("key"), it.optString("label"), it.optString("hint")) }.ifEmpty { defaultKinds }
    val askable = d.list("askable").map { it.optString("key") to it.optString("label") }
    var kind = kinds.firstOrNull { it.first == startKind }?.first ?: kinds.first().first
    var perm = ""

    val box = ui.vbox().apply { setPadding(ui.dp(20), ui.dp(4), ui.dp(20), 0) }
    box.addView(ui.text("What would you like?", 14f, C.MUTED, true))
    val group = RadioGroup(this)
    val ids = HashMap<Int, String>()
    for ((key, label, _) in kinds) {
        // More access only when there is something left to ask for.
        if (key == "access" && askable.isEmpty()) continue
        val rb = RadioButton(this).apply {
            id = View.generateViewId()
            text = label
            textSize = 16f
            setTextColor(C.INK)
            buttonTintList = android.content.res.ColorStateList.valueOf(C.ACCENT)
            minHeight = ui.dp(44)
        }
        ids[rb.id] = key
        group.addView(rb)
        if (key == kind) rb.isChecked = true
    }
    box.addView(group)
    val kindHint = ui.text("", 13f, C.MUTED).apply { setPadding(ui.dp(2), ui.dp(6), ui.dp(2), ui.dp(4)) }
    box.addView(kindHint)
    val accessPick = ui.button("Choose what…  ▾", false) {}
    box.addView(accessPick, LinearLayout.LayoutParams(-1, -2).apply { bottomMargin = ui.dp(6) })
    val name = EditText(this).apply {
        isSingleLine = true
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_CAP_SENTENCES
        setText(startTitle)
    }
    box.addView(name)
    val detail = EditText(this).apply {
        hint = "Anything else? (optional)"
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_CAP_SENTENCES or InputType.TYPE_TEXT_FLAG_MULTI_LINE
        maxLines = 4
    }
    box.addView(detail)

    fun drawKind() {
        kindHint.text = kinds.firstOrNull { it.first == kind }?.third ?: ""
        val access = kind == "access"
        accessPick.visibility = if (access) View.VISIBLE else View.GONE
        name.visibility = if (access) View.GONE else View.VISIBLE
        name.hint = when (kind) {
            "title" -> "Name, or an IMDb, TMDB or TVDB link"
            "download" -> "What to download"
            else -> "What do you need?"
        }
        accessPick.text = (askable.firstOrNull { it.first == perm }?.second ?: "Choose what…") + "  ▾"
    }
    group.setOnCheckedChangeListener { _, id -> ids[id]?.let { kind = it; drawKind() } }
    accessPick.setOnClickListener {
        AlertDialog.Builder(this).setTitle("What would you like to be able to do?")
            .setItems(askable.map { it.second }.toTypedArray()) { _, i -> perm = askable[i].first; drawKind() }
            .show()
    }
    drawKind()

    val dialog = AlertDialog.Builder(this).setTitle("Ask for something")
        .setView(android.widget.ScrollView(this).apply { addView(box) })
        .setPositiveButton("Send", null)
        .setNegativeButton("Cancel", null)
        .show()
    // Send checks first, so a missing name keeps the form open.
    dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener { b ->
        val t = name.text.toString().trim()
        if (kind == "access" && perm.isEmpty()) {
            toast("Choose what you'd like to be able to do.")
            return@setOnClickListener
        }
        if (kind != "access" && t.isEmpty()) {
            name.error = "Say what you'd like"
            return@setOnClickListener
        }
        b.isEnabled = false
        val body = JSONObject().put("kind", kind).put("title", if (kind == "access") "" else t)
            .put("detail", detail.text.toString().trim()).put("perm", if (kind == "access") perm else "").put("section", section)
        Api.async({ Api.postJson(this, "/api/requests", body) }, { r ->
            dialog.dismiss()
            toast(if (r.optBoolean("approved")) "Sent, and approved automatically." else "Sent. You'll see the answer on Requests.")
            Requests.watch(this, r.optLong("id"))
            onSent()
        }, { e ->
            b.isEnabled = true
            toast(e.message ?: "Couldn't send. Try again.")
        })
    }
}

/**
 * The phone notice for answers: when one of your own requests is approved
 * or turned down. Off until switched on in Settings. Runs in the same
 * background check as the other notices (about every 15 minutes).
 */
object Requests {
    private const val CHANNEL = "request_answers"
    private const val WAITING = "requests_waiting"

    fun enabled(c: Context): Boolean = Api.prefs(c).getBoolean("request_notices", false)

    fun setEnabled(c: Context, on: Boolean) {
        Api.prefs(c).edit().putBoolean("request_notices", on).apply()
        Alerts.schedule(c)
        if (on && Api.server(c).isNotEmpty()) Api.pool.execute { runCatching { check(c) } } // note what is waiting now
    }

    /** A request just sent: watch it for an answer from now on. */
    fun watch(c: Context, id: Long) {
        if (id <= 0 || !enabled(c)) return
        val p = Api.prefs(c)
        p.edit().putStringSet(WAITING, HashSet(p.getStringSet(WAITING, emptySet()) ?: emptySet()) + id.toString()).apply()
    }

    /** Tells of requests that were waiting at the last look and have an answer now. */
    fun check(c: Context) {
        val prefs = Api.prefs(c)
        val before = prefs.getStringSet(WAITING, null)
        val mine = Api.json(c, "/api/requests").list("items").filter { it.optBoolean("mine", true) }
        prefs.edit().putStringSet(WAITING, mine.filter { it.optString("status") == "waiting" }.map { it.optLong("id").toString() }.toSet()).apply()
        if (before == null || !Alerts.allowed(c)) return // the first look only notes what is waiting
        val answered = mine.filter { it.optString("status") != "waiting" && it.optLong("id").toString() in before }
        if (answered.isEmpty()) return
        val manager = c.getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel(CHANNEL, "Answers to your requests", NotificationManager.IMPORTANCE_DEFAULT).apply {
            description = "When something you asked for is approved or turned down"
        })
        val open = PendingIntent.getActivity(c, 4301, Intent(c, MainActivity::class.java).setAction(MainActivity.OPEN).putExtra("to", "requests")
            .setFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP), PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)
        for (r in answered.take(8)) {
            val yes = r.optString("status") == "approved"
            val what = r.optString("title").ifEmpty { "your request" }
            val answer = r.optString("answer")
            manager.notify(7000 + (r.optLong("id") % 1000).toInt(), Notification.Builder(c, CHANNEL)
                .setSmallIcon(R.drawable.ic_stat_tv)
                .setColor(C.ACCENT)
                .setContentTitle((if (yes) "Approved: " else "Turned down: ") + what)
                .setContentText(answer.ifEmpty { if (yes) "Your request was approved." else "Your request was turned down." })
                .setStyle(Notification.BigTextStyle().bigText(answer.ifEmpty { if (yes) "Your request was approved." else "Your request was turned down." }))
                .setContentIntent(open)
                .setAutoCancel(true)
                .build())
        }
    }
}
