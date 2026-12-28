package com.drseussfreak.backtrackarr

import android.app.AlertDialog
import android.graphics.Typeface
import android.net.Uri
import android.text.InputType
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.style.ForegroundColorSpan
import android.text.style.StyleSpan
import android.text.style.TypefaceSpan
import android.view.Gravity
import android.view.View
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.webkit.ValueCallback
import android.widget.CheckBox
import android.widget.EditText
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.RadioButton
import android.widget.TextView
import org.json.JSONArray
import org.json.JSONObject
import java.net.URLEncoder

// Every website page without a native screen of its own (Settings, Setup,
// Health and the other Admin pages, shelf items, comics, library lists…) is
// drawn here with the app's own views. The server sends the page as blocks
// (internal/web/blocks.go): headings, text, tables, forms, fields, buttons.
// Forms post to the same routes as the website and answer with a message.

class BlocksScreen(app: MainActivity, start: String) : DataScreen<Api.Answer>(app) {
    private var address = start
    private var pageTitle = "BackTrackarr"
    override val title: String get() = pageTitle

    /** One form on the page: its own fields, and how to send it. */
    private class FormState(val spec: JSONObject) {
        val values = ArrayList<() -> Pair<String, String?>?>()
        val files = ArrayList<() -> List<Pair<String, Uri>>>()
        val required = ArrayList<() -> String?>() // the label of a required field left empty, or null
    }

    private val forms = HashMap<String, FormState>()        // by the form's id
    private val outside = ArrayList<Pair<String, FormState.() -> Unit>>() // fields with form="id", added once all are drawn
    private val radios = HashMap<String, ArrayList<RadioButton>>()
    /** Folds the person opened or closed, by name, so saving something doesn't close them again. */
    private val folds = HashMap<String, Boolean>()

    /** Set after a form is sent: some saves restart the server, so the page waits for it to come back. */
    @Volatile private var afterSend = false

    override fun fetch(): Api.Answer {
        val waiting = afterSend
        afterSend = false
        var tries = if (waiting) 40 else 1
        while (true) {
            try {
                return Api.blocks(app, address)
            } catch (e: ApiError) {
                val down = e.code == Api.NETWORK || e.code in 502..504
                if (!down || --tries <= 0) throw e
                Thread.sleep(1500)
            }
        }
    }

    private fun reloadAfterSend() {
        afterSend = true
        load(true)
    }

    override fun render(d: Api.Answer): View {
        forms.clear()
        outside.clear()
        radios.clear()
        d.outside?.let { to ->
            return ui.message("Opens in your browser", "This page is on another site.", "Open" to { app.openOutside(Uri.parse(to)) })
        }
        d.file?.let { data ->
            val where = try { Api.saveDownload(app, d.fileName, d.mime, data) } catch (e: Exception) { e.message ?: "" }
            return ui.message("Downloaded", "${d.fileName} is saved in $where.", "Back" to { app.pop() })
        }
        val j = d.json ?: return ui.message("Update your server", "This page needs a newer BackTrackarr server to show in the app.", "Try again" to { load(false) })
        if (!j.has("page")) {
            // A page that is really a button: it answers with a message.
            return ui.message(j.optString("message").ifEmpty { "Done" }, null, "Back" to { app.pop() })
        }
        pageTitle = j.optString("Title").ifEmpty { "BackTrackarr" }
        app.updateBars()
        val (scroll, page) = ui.page()
        val blocks = j.optJSONArray("Blocks") ?: JSONArray()
        drawAll(page, blocks, null)
        for ((id, add) in outside) forms[id]?.add()
        return scroll
    }

    private fun drawAll(parent: LinearLayout, blocks: JSONArray, form: FormState?) {
        var row: Flow? = null // buttons and button-links sit side by side, wrapping, as on the site
        for (i in 0 until blocks.length()) {
            val b = blocks.optJSONObject(i) ?: continue
            val t = b.optString("t")
            val v = draw(b, form) ?: continue
            if (t == "button" || t == "link") {
                val f = row ?: ui.flow(8).also { ui.add(parent, it, 8); row = it }
                f.addView(v)
                continue
            }
            row = null
            ui.add(parent, v, gapFor(b))
        }
    }

    private fun gapFor(b: JSONObject): Int = when (b.optString("t")) {
        "h" -> 0
        "panel", "details", "table", "form" -> 10
        "field" -> if (b.optString("type") == "hidden") 0 else 8
        else -> 6
    }

    private fun draw(b: JSONObject, form: FormState?): View? = when (b.optString("t")) {
        "h" -> if (b.optInt("level") <= 1) ui.title(b.optString("text")) else ui.heading(b.optString("text")).apply {
            if (b.optInt("level") >= 3) { textSize = 15f; setPadding(ui.dp(2), ui.dp(12), ui.dp(2), ui.dp(4)) }
        }
        "p" -> para(b)
        "panel" -> ui.card().apply {
            if (b.optString("cls").contains("flash")) background = ui.rounded(C.PANEL2, 14, C.ACCENT)
            drawAll(this, b.optJSONArray("children") ?: JSONArray(), form)
        }
        "details" -> details(b, form)
        "table" -> table(b, form)
        "list" -> list(b, form)
        "form" -> formView(b)
        "field" -> field(b, form)
        "button" -> button(b, form)
        "link" -> {
            val href = b.optString("href")
            ui.button(b.optString("text"), primary = b.optString("style").isEmpty()) { open(href) }
        }
        "img" -> image(b)
        "pre" -> ui.text(b.optString("text"), 13f, C.INK).apply {
            typeface = Typeface.MONOSPACE
            background = ui.rounded(C.PANEL2, 8, C.LINE)
            setPadding(ui.dp(10), ui.dp(8), ui.dp(10), ui.dp(8))
            setTextIsSelectable(true)
        }
        "hr" -> View(app).apply {
            setBackgroundColor(C.LINE)
            layoutParams = LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, ui.dp(1))
        }
        "cell" -> ui.vbox().apply { drawAll(this, b.optJSONArray("children") ?: JSONArray(), form) }
        else -> null
    }

    // ---------- text ----------

    private fun colorFor(cls: String): Int = when {
        cls.contains("bad") || cls.contains("error") -> C.BAD
        cls.contains("warn") -> C.WARN
        cls.split(' ').any { it == "ok" || it == "good" } -> C.OK
        cls.contains("muted") -> C.MUTED
        else -> C.INK
    }

    private fun para(b: JSONObject): View {
        val cls = b.optString("cls")
        val sb = SpannableStringBuilder()
        val runs = b.optJSONArray("runs") ?: JSONArray()
        for (i in 0 until runs.length()) {
            val r = runs.optJSONObject(i) ?: continue
            val start = sb.length
            sb.append(r.optString("text"))
            val end = sb.length
            if (end == start) continue
            val rc = r.optString("cls")
            if (rc != cls && rc.isNotEmpty()) sb.setSpan(ForegroundColorSpan(colorFor(rc)), start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            if (r.optBoolean("b")) sb.setSpan(StyleSpan(Typeface.BOLD), start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            if (r.optBoolean("i")) sb.setSpan(StyleSpan(Typeface.ITALIC), start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            if (r.optBoolean("code")) sb.setSpan(TypefaceSpan("monospace"), start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            val href = r.optString("href")
            if (href.isNotEmpty()) sb.setSpan(TapSpan { open(href) }, start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
        }
        val small = cls.contains("small") || cls.contains("muted")
        val tv = ui.text(sb, if (small) 14f else 15f, colorFor(cls)).apply { setPadding(ui.dp(2), 0, ui.dp(2), 0) }
        if (cls.contains("flash") || cls.contains("alert")) {
            tv.background = ui.rounded(C.PANEL2, 10, if (cls.contains("alert")) C.BAD else C.ACCENT)
            tv.setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10))
        }
        tapLinks(tv)
        return tv
    }

    private fun details(b: JSONObject, form: FormState?): View {
        val box = ui.vbox()
        val name = b.optString("id") + "|" + b.optString("text").substringBefore(" · ") // what follows is what it is set to, which saving changes
        val open = folds[name] ?: b.optBoolean("open")
        val body = ui.vbox().apply { visibility = if (open) View.VISIBLE else View.GONE }
        val head = ui.text((if (open) "▾ " else "▸ ") + b.optString("text").ifEmpty { "More" }, 16f, C.INK, true).apply {
            minHeight = ui.dp(44)
            gravity = Gravity.CENTER_VERTICAL
            isClickable = true
        }
        head.setOnClickListener {
            val show = body.visibility != View.VISIBLE
            folds[name] = show
            body.visibility = if (show) View.VISIBLE else View.GONE
            head.text = (if (show) "▾ " else "▸ ") + b.optString("text").ifEmpty { "More" }
        }
        box.addView(head)
        drawAll(body, b.optJSONArray("children") ?: JSONArray(), form)
        box.addView(body)
        return box
    }

    /** A table as a column of cards: each row's cells, each under its column's name. */
    private fun table(b: JSONObject, form: FormState?): View {
        val head = b.optJSONArray("head")
        val rows = b.optJSONArray("rows") ?: JSONArray()
        val box = ui.vbox()
        if (rows.length() == 0) return box
        for (i in 0 until rows.length()) {
            val row = rows.optJSONArray(i) ?: continue
            val card = ui.card().apply { setPadding(ui.dp(14), ui.dp(10), ui.dp(14), ui.dp(10)) }
            for (k in 0 until row.length()) {
                val cell = row.optJSONObject(k) ?: continue
                val kids = cell.optJSONArray("children") ?: JSONArray()
                if (kids.length() == 0) continue
                val name = head?.optString(k).orEmpty()
                val onlyText = (0 until kids.length()).all { kids.optJSONObject(it)?.optString("t") == "p" }
                if (name.isNotEmpty() && onlyText && k > 0) {
                    val line = ui.hbox().apply { gravity = Gravity.TOP }
                    line.addView(ui.text(name, 13f, C.MUTED), LinearLayout.LayoutParams(ui.dp(110), LinearLayout.LayoutParams.WRAP_CONTENT))
                    val v = ui.vbox()
                    drawAll(v, kids, form)
                    line.addView(v, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
                    ui.add(card, line, 4)
                } else {
                    if (name.isNotEmpty() && k > 0) ui.add(card, ui.text(name, 13f, C.MUTED), 6)
                    val v = ui.vbox()
                    drawAll(v, kids, form)
                    ui.add(card, v, if (k == 0) 0 else 2)
                }
            }
            ui.add(box, card, if (i == 0) 0 else 8)
        }
        return box
    }

    private fun list(b: JSONObject, form: FormState?): View {
        val box = ui.vbox()
        val items = b.optJSONArray("items") ?: return box
        val numbered = b.optString("style") == "ol"
        for (i in 0 until items.length()) {
            val item = items.optJSONArray(i) ?: continue
            val line = ui.hbox().apply { gravity = Gravity.TOP }
            line.addView(ui.text(if (numbered) "${i + 1}." else "•", 15f, C.MUTED).apply { setPadding(ui.dp(2), 0, ui.dp(8), 0) })
            val v = ui.vbox()
            drawAll(v, item, form)
            line.addView(v, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
            ui.add(box, line, if (i == 0) 0 else 6)
        }
        return box
    }

    private fun image(b: JSONObject): View? {
        val src = b.optString("src")
        if (src.isEmpty()) return null
        val img = ImageView(app).apply {
            scaleType = ImageView.ScaleType.FIT_START
            adjustViewBounds = true
            maxHeight = ui.dp(220)
            contentDescription = b.optString("text")
        }
        if (src.startsWith("/") || app.sameServer(Uri.parse(src))) Images.load(app, src, img, ui.dp(240)) else return null
        return img
    }

    // ---------- forms ----------

    private fun formView(b: JSONObject): View {
        val st = FormState(b)
        b.optString("id").takeIf { it.isNotEmpty() }?.let { forms[it] = st }
        val box = ui.vbox()
        val kids = b.optJSONArray("children") ?: JSONArray()
        drawAll(box, kids, st)
        // A form whose only buttons live elsewhere (form="id") still sends with them.
        return box
    }

    private fun label(text: String): TextView = ui.text(text, 14f, C.MUTED).apply { setPadding(ui.dp(2), 0, ui.dp(2), ui.dp(2)) }

    private fun field(b: JSONObject, form: FormState?): View? {
        val owner = b.optString("form")
        val name = b.optString("name")
        val type = b.optString("type")
        val lbl = b.optString("label")
        // Adds this field's value to its form (now, or once that form is drawn).
        fun belong(add: FormState.() -> Unit) {
            if (owner.isNotEmpty()) outside.add(owner to add) else form?.add()
        }
        when (type) {
            "hidden" -> {
                val v = b.optString("value")
                belong { values.add { name to v } }
                return null
            }
            "progress" -> return ProgressBar(app, null, android.R.attr.progressBarStyleHorizontal).apply {
                max = b.optString("max").toIntOrNull() ?: 100
                progress = b.optString("value").toDoubleOrNull()?.toInt() ?: 0
            }
            "checkbox" -> {
                val cb = CheckBox(app).apply {
                    text = lbl.ifEmpty { b.optString("value") }
                    setTextColor(C.INK)
                    textSize = 15f
                    isChecked = b.optBoolean("checked")
                    isEnabled = !b.optBoolean("disabled")
                    minHeight = ui.dp(44)
                }
                val v = b.optString("value")
                belong { values.add { if (cb.isChecked) name to v else null } }
                return cb
            }
            "radio" -> {
                val rb = RadioButton(app).apply {
                    text = lbl.ifEmpty { b.optString("value").ifEmpty { "Default" } }
                    setTextColor(C.INK)
                    textSize = 15f
                    isChecked = b.optBoolean("checked")
                    minHeight = ui.dp(44)
                }
                val group = radios.getOrPut((owner.ifEmpty { form?.spec?.optString("action") ?: "" }) + "|" + name) { ArrayList() }
                group.add(rb)
                rb.setOnCheckedChangeListener { _, on -> if (on) group.filter { it !== rb }.forEach { it.isChecked = false } }
                val v = b.optString("value")
                belong { values.add { if (rb.isChecked) name to v else null } }
                return rb
            }
            "select" -> return select(b, ::belong)
            "file" -> {
                val picked = ArrayList<Uri>()
                val box = ui.vbox()
                if (lbl.isNotEmpty()) box.addView(label(lbl))
                val chosen = ui.text("No file chosen", 14f, C.MUTED)
                val pick = ui.button(if (b.optBoolean("multiple")) "Choose files…" else "Choose a file…", false) {
                    app.pickFiles(ValueCallback { uris ->
                        picked.clear()
                        uris?.let { picked.addAll(it) }
                        chosen.text = if (picked.isEmpty()) "No file chosen" else picked.joinToString(", ") { Api.fileName(app, it) }
                    }, b.optBoolean("multiple"))
                }
                box.addView(pick, LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT))
                ui.add(box, chosen, 4)
                belong {
                    files.add { picked.map { name to it } }
                    if (b.optBoolean("required")) required.add { if (picked.isEmpty()) lbl.ifEmpty { "a file" } else null }
                }
                return box
            }
        }
        // Text of every kind.
        val box = ui.vbox()
        if (lbl.isNotEmpty()) box.addView(label(lbl))
        val input = EditText(app).apply {
            setText(b.optString("value"))
            hint = b.optString("placeholder")
            setHintTextColor(C.MUTED)
            setTextColor(C.INK)
            textSize = 16f
            background = ui.rounded(C.PANEL, 8, C.LINE)
            setPadding(ui.dp(12), ui.dp(10), ui.dp(12), ui.dp(10))
            isEnabled = !b.optBoolean("disabled")
            inputType = when (type) {
                "password" -> InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
                "number", "range" -> InputType.TYPE_CLASS_NUMBER or InputType.TYPE_NUMBER_FLAG_SIGNED or
                    (if (b.optString("step").contains('.') || b.optString("step") == "any") InputType.TYPE_NUMBER_FLAG_DECIMAL else 0)
                "email" -> InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_EMAIL_ADDRESS
                "url" -> InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
                "tel" -> InputType.TYPE_CLASS_PHONE
                "textarea" -> InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE
                else -> InputType.TYPE_CLASS_TEXT
            }
            if (type == "textarea") {
                minLines = 3
                gravity = Gravity.TOP or Gravity.START
                isSingleLine = false
            } else isSingleLine = true
            if (type == "search") {
                // The keyboard's Search key does what the form's button does.
                imeOptions = EditorInfo.IME_ACTION_SEARCH
                setOnEditorActionListener { v, _, _ ->
                    (app.getSystemService(android.content.Context.INPUT_METHOD_SERVICE) as InputMethodManager).hideSoftInputFromWindow(v.windowToken, 0)
                    (forms[owner] ?: form)?.let { send(it, JSONObject(), v) }
                    true
                }
            }
            if (type == "date" && hint.isNullOrEmpty()) hint = "YYYY-MM-DD"
            if (type == "time" && hint.isNullOrEmpty()) hint = "HH:MM"
            if (type == "color" && hint.isNullOrEmpty()) hint = "#RRGGBB"
        }
        box.addView(input, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT))
        belong {
            values.add { name to input.text.toString() }
            if (b.optBoolean("required")) required.add { if (input.text.isBlank()) lbl.ifEmpty { b.optString("placeholder").ifEmpty { name } } else null }
        }
        return box
    }

    private fun select(b: JSONObject, belong: (FormState.() -> Unit) -> Unit): View {
        val name = b.optString("name")
        val lbl = b.optString("label")
        val opts = b.optJSONArray("options") ?: JSONArray()
        val values = (0 until opts.length()).map { opts.optJSONObject(it).optString("value") }
        val labels = (0 until opts.length()).map {
            val o = opts.optJSONObject(it)
            (o.optString("group").takeIf { g -> g.isNotEmpty() }?.let { g -> "$g · " } ?: "") + o.optString("label")
        }
        val multiple = b.optBoolean("multiple")
        val chosen = BooleanArray(values.size) { opts.optJSONObject(it).optBoolean("selected") }
        var one = values.indexOf(b.optString("value")).coerceAtLeast(0)
        val box = ui.vbox()
        if (lbl.isNotEmpty()) box.addView(label(lbl))
        lateinit var btn: TextView
        fun shown(): String = if (multiple) labels.filterIndexed { i, _ -> chosen[i] }.joinToString(", ").ifEmpty { "None" } else labels.getOrElse(one) { "" }
        btn = ui.button(shown() + "  ▾", false) {
            val dlg = AlertDialog.Builder(app).setTitle(lbl.ifEmpty { "Choose" })
            if (multiple) {
                dlg.setMultiChoiceItems(labels.toTypedArray(), chosen) { _, i, on -> chosen[i] = on }
                    .setPositiveButton("Done") { _, _ -> btn.text = shown() + "  ▾" }
            } else {
                dlg.setSingleChoiceItems(labels.toTypedArray(), one) { d, i ->
                    one = i
                    btn.text = shown() + "  ▾"
                    d.dismiss()
                }.setNegativeButton("Cancel", null)
            }
            dlg.show()
        }.apply { gravity = Gravity.CENTER_VERTICAL or Gravity.START }
        box.addView(btn, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, LinearLayout.LayoutParams.WRAP_CONTENT))
        belong {
            if (multiple) for (i in values.indices) this.values.add { if (chosen[i]) name to values[i] else null }
            else this.values.add { if (values.isEmpty()) null else name to values[one] }
        }
        return box
    }

    private fun button(b: JSONObject, form: FormState?): View {
        val style = b.optString("style")
        val v = ui.button(b.optString("text"), primary = !style.contains("ghost") && !style.contains("link")) {}
        if (style.contains("bad")) v.setTextColor(C.BAD)
        v.isEnabled = !b.optBoolean("disabled")
        v.setOnClickListener {
            if (b.optString("act") == "plex") {
                plexSignIn(v)
                return@setOnClickListener
            }
            if (b.optString("act") == "copy") {
                val cm = app.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as android.content.ClipboardManager
                cm.setPrimaryClip(android.content.ClipData.newPlainText("BackTrackarr", b.optString("value")))
                app.toast("Copied.")
                return@setOnClickListener
            }
            val owner = b.optString("form")
            val st = if (owner.isNotEmpty()) forms[owner] else form
            if (st == null) {
                app.toast("This button only works on the website.")
                return@setOnClickListener
            }
            send(st, b, v)
        }
        return v
    }

    private fun send(st: FormState, button: JSONObject, view: View) {
        st.required.firstNotNullOfOrNull { it() }?.let {
            app.toast("Fill in $it first.")
            return
        }
        val fields = ArrayList<Pair<String, String?>>()
        st.values.forEach { get -> get()?.let { fields.add(it) } }
        button.optString("name").takeIf { it.isNotEmpty() }?.let { fields.add(it to button.optString("value")) }
        val files = st.files.flatMap { it() }
        val action = button.optString("action").ifEmpty { st.spec.optString("action") }.ifEmpty { address }
        val question = button.optString("confirm").ifEmpty { st.spec.optString("confirm") }
        val go = {
            if (st.spec.optString("method") != "post") {
                // A filter or search form: open its page with the choices.
                val q = fields.filter { !it.second.isNullOrEmpty() }.joinToString("&") { it.first + "=" + URLEncoder.encode(it.second, "UTF-8") }
                val target = resolve(action).substringBefore('#').substringBefore('?') + if (q.isEmpty()) "" else "?$q"
                if (Uri.parse(target).path == Uri.parse(address).path) {
                    address = target
                    load(true)
                } else open(target)
            } else post(resolve(action), fields, files, st.spec.optBoolean("multipart"), view)
        }
        if (question.isNotEmpty()) app.confirm(question, null, button.optString("text").ifEmpty { "OK" }) { go() } else go()
    }

    private fun post(path: String, fields: List<Pair<String, String?>>, files: List<Pair<String, Uri>>, multipart: Boolean, view: View) {
        view.isEnabled = false
        if (files.isNotEmpty()) app.toast("Sending…")
        Api.async({ Api.submit(app, path, fields, files, multipart || files.isNotEmpty()) }, { a ->
            view.isEnabled = true
            a.outside?.let {
                app.openOutside(Uri.parse(it))
                return@async
            }
            a.file?.let { data ->
                val where = try { Api.saveDownload(app, a.fileName, a.mime, data) } catch (e: Exception) { e.message ?: "" }
                app.toast("${a.fileName} is saved in $where.")
                return@async
            }
            val msg = a.json?.optString("message").orEmpty()
            if (msg.isNotEmpty()) app.toast(msg) else app.toast("Saved")
            // A page that answers with its own page (a preview) shows it; otherwise this page reloads.
            if (a.json?.has("page") == true) {
                render(a).let { v ->
                    box.removeAllViews()
                    box.addView(v)
                }
            } else {
                val to = a.json?.optString("to").orEmpty()
                val toPath = Uri.parse(to).path
                if (to.isNotEmpty() && toPath != null && toPath != Uri.parse(address).path && !toPath.startsWith("/login")) open(to) else reloadAfterSend()
            }
        }, { e ->
            view.isEnabled = true
            if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "That didn't work. Try again.")
        })
    }

    // ---------- Sign in with Plex ----------

    /** Plex's own sign-in page opens in the browser; this page waits for the approval. */
    private fun plexSignIn(view: View) {
        view.isEnabled = false
        Api.async({ Api.reply(app, "/setup/plex/start", emptyList()) }, { s ->
            val url = s.optString("auth_url")
            if (url.isEmpty()) {
                view.isEnabled = true
                app.toast(s.optString("message").ifEmpty { "Couldn't start the Plex sign-in. Try again." })
                return@async
            }
            app.openOutside(Uri.parse(url))
            app.toast("Approve BackTrackarr on Plex's page, then come back here.")
            watchPlex(s.optString("id"), view, 0)
        }, { e -> plexFailed(view, e) })
    }

    private fun watchPlex(id: String, view: View, n: Int) {
        if (n >= 300) {
            plexFailed(view, ApiError(400, "Sign-in timed out. Try again."))
            return
        }
        Api.main.postDelayed({
            Api.async({ Api.reply(app, "/setup/plex/status", listOf("id" to id)) }, { st ->
                when (st.optString("state")) {
                    "done" -> {
                        app.toast("Connected to ${st.optString("server")}. Loading your users and libraries…")
                        reloadAfterSend()
                    }
                    "choose" -> {
                        val list = st.optJSONArray("servers") ?: JSONArray()
                        val names = (0 until list.length()).map { list.optJSONObject(it).optString("name") }
                        AlertDialog.Builder(app).setTitle("Which server should BackTrackarr use?")
                            .setItems(names.toTypedArray()) { _, i ->
                                val index = list.optJSONObject(i).opt("index")?.toString() ?: i.toString()
                                Api.async({ Api.reply(app, "/setup/plex/choose", listOf("id" to id, "index" to index)) }, { r ->
                                    app.toast("Connected to ${r.optString("server").ifEmpty { names[i] }}. Loading your users and libraries…")
                                    reloadAfterSend()
                                }, { e -> plexFailed(view, e) })
                            }
                            .setNegativeButton("Cancel") { _, _ -> view.isEnabled = true }
                            .setCancelable(false).show()
                    }
                    else -> watchPlex(id, view, n + 1)
                }
            }, { e -> plexFailed(view, e) })
        }, 2000)
    }

    private fun plexFailed(view: View, e: Exception) {
        view.isEnabled = true
        if (e is ApiError && e.code == Api.AUTH) app.signIn() else app.toast(e.message ?: "That didn't work. Try again.")
    }

    /** A link on the page as a site path: "?offset=40" and "#part" stay on this page. */
    private fun resolve(href: String): String = when {
        href.startsWith("?") -> address.substringBefore('?') + href
        href.startsWith("#") || href.isEmpty() -> address
        else -> href
    }

    private fun open(href: String) {
        val to = resolve(href)
        if (to.startsWith("mailto:")) return
        val u = Uri.parse(to)
        if (to.startsWith("/") || app.sameServer(u)) {
            val path = u.path ?: "/"
            val here = Uri.parse(address).path
            if (path == here && !to.substringAfter('?', "").isEmpty() || to == address) {
                address = if (to.startsWith("/")) to else (u.encodedPath ?: "/") + (u.encodedQuery?.let { "?$it" } ?: "")
                load(true)
                return
            }
        }
        app.openLink(to)
    }

    override fun refresh() {
        if (built) load(true)
    }
}
