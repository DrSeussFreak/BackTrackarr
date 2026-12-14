package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.text.InputType
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.Switch
import org.json.JSONObject

/**
 * A show's or movie's own auto-delete choice, on its page: the same choice
 * as on the Auto-delete page, saved the moment a switch is flipped. It is
 * there when Sonarr or Radarr has the title (info.autodelete).
 */
fun autoDeleteBlock(app: MainActivity, page: LinearLayout, info: JSONObject?) {
    val ad = info?.optJSONObject("autodelete") ?: return
    val rules = ad.list("rules")
    if (rules.isEmpty()) return
    val ui = app.ui
    val people = ad.strings("people")
    page.addView(ui.heading("Auto-delete"))
    val card = ui.card().apply { setPadding(ui.dp(16), ui.dp(8), ui.dp(16), ui.dp(10)) }
    if (!ad.optBoolean("on")) {
        card.addView(ui.text("Auto-delete is switched off, so nothing is deleted yet. Your choice here is saved for when it's on.", 13f, C.WARN)
            .apply { setPadding(0, ui.dp(4), 0, ui.dp(6)) })
    }
    rules.forEach { r -> card.addView(AutoDeleteRule(app, r, people, rules.size > 1).view) }
    page.addView(card)
}

/** One Sonarr or Radarr copy's switches, people and wait. */
private class AutoDeleteRule(val app: MainActivity, rule: JSONObject, val people: List<String>, val named: Boolean) {
    private data class Choice(val enabled: Boolean, val whole: Boolean, val users: Set<String>, val wait: String)

    private val ui = app.ui
    private val instance = rule.optString("instance")
    private val arrId = rule.optLong("arr_id")
    private val isShow = rule.optString("kind") == "series"
    // Names are matched to the list without regard to case.
    private var saved = Choice(rule.optBoolean("enabled"), rule.optBoolean("whole_series"),
        rule.strings("users").let { chosen -> people.filter { p -> chosen.any { it.equals(p, true) } }.toSet() },
        rule.optInt("wait_minutes").toString())
    private var now = saved
    private var busy = false
    val view: LinearLayout = ui.vbox()

    init { draw() }

    private fun draw() {
        view.removeAllViews()
        if (named) view.addView(ui.text(instance, 15f, C.INK, true).apply { setPadding(0, ui.dp(8), 0, 0) })
        view.addView(switchRow(if (isShow) "Delete each episode after it's watched" else "Delete after it's watched", null, now.enabled) { on ->
            change(now.copy(enabled = on))
        })
        if (isShow) {
            view.addView(switchRow("Delete the whole show when finished",
                "Once every episode is watched and the show has ended, it's removed from Sonarr with all its files.", now.whole) { on ->
                if (!on) change(now.copy(whole = false)) else AlertDialog.Builder(app)
                    .setTitle("Delete the whole show when finished?")
                    .setMessage("Once every episode has been watched and the show has ended, the show is removed from Sonarr with all of its files. It waits first, and you can keep it on the Auto-delete page.")
                    .setPositiveButton("Turn on") { _, _ -> change(now.copy(whole = true)) }
                    .setNegativeButton("Cancel") { _, _ -> draw() }
                    .setOnCancelListener { draw() }
                    .show()
            })
        }
        view.addView(ui.text("Watched by", 13f, C.MUTED).apply { setPadding(0, ui.dp(6), 0, 0) })
        if (people.isEmpty()) view.addView(ui.text("Nobody to choose yet.", 13f, C.WARN))
        val who = ui.flow()
        people.forEach { p ->
            who.addView(ui.check(app.display(p), p in now.users) { on ->
                change(now.copy(users = if (on) now.users + p else now.users - p))
            }.apply { isEnabled = !busy })
        }
        view.addView(who)
        val waitRow = ui.hbox()
        waitRow.addView(ui.text("Then wait", 13f, C.MUTED))
        val input = EditText(app).apply {
            inputType = InputType.TYPE_CLASS_NUMBER
            setText(now.wait)
            setTextColor(C.INK)
            textSize = 15f
            minEms = 3
            contentDescription = "Minutes to wait"
            isEnabled = !busy
        }
        waitRow.addView(input, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(8); marginEnd = ui.dp(8) })
        waitRow.addView(ui.text("minutes", 13f, C.MUTED), LinearLayout.LayoutParams(0, WRAP, 1f))
        waitRow.addView(ui.button("Save wait", false) { change(now.copy(wait = input.text.toString().trim())) })
        view.addView(waitRow)
    }

    private fun switchRow(title: String, sub: String?, on: Boolean, changed: (Boolean) -> Unit): LinearLayout {
        val row = ui.hbox().apply { minimumHeight = ui.dp(52) }
        val texts = ui.vbox()
        texts.addView(ui.text(title, 15f, C.INK))
        if (sub != null) texts.addView(ui.text(sub, 12f, C.MUTED))
        row.addView(texts, LinearLayout.LayoutParams(0, WRAP, 1f))
        val sw = Switch(app).apply {
            isChecked = on
            isEnabled = !busy
            contentDescription = title
            setOnCheckedChangeListener { _, checked -> changed(checked) }
        }
        row.addView(sw, LinearLayout.LayoutParams(WRAP, WRAP).apply { marginStart = ui.dp(12) })
        row.setOnClickListener { if (!busy) sw.toggle() }
        return row
    }

    /**
     * Saves what the switches now say. A switch turned on with nobody chosen
     * starts with the main person, like the Auto-delete page does.
     */
    private fun change(next: Choice) {
        var want = next
        if ((want.enabled || want.whole) && want.users.isEmpty()) {
            (people.firstOrNull { it == app.defaultPerson } ?: people.firstOrNull())?.let { want = want.copy(users = setOf(it)) }
        }
        now = want
        if (want == saved) { draw(); return }
        busy = true
        draw()
        val form = mutableListOf<Pair<String, String?>>("instance" to instance, "arr_id" to arrId.toString(), "grace" to want.wait)
        if (want.enabled) form.add("enabled" to "1")
        if (want.whole) form.add("whole" to "1")
        people.filter { it in want.users }.forEach { form.add("users" to it) }
        Api.async({ Api.action(app, "/api/autodelete", form) }, { msg ->
            busy = false
            saved = want
            app.toast(msg.ifEmpty { "Saved." })
            draw()
        }, { e ->
            busy = false
            now = saved
            draw()
            if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "Couldn't save. Try again.")
        })
    }
}
