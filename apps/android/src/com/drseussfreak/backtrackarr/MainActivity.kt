package com.drseussfreak.backtrackarr

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.text.InputType
import android.text.TextUtils
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.WindowInsets
import android.webkit.CookieManager
import android.webkit.ValueCallback
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import org.json.JSONObject

/** One page of the app. Its view is built once and kept while it is on a stack. */
abstract class Screen(val app: MainActivity) {
    open val title: String get() = "BackTrackarr"
    open val refreshable: Boolean get() = true
    private var root: View? = null
    val built: Boolean get() = root != null
    val ui: Ui get() = app.ui

    fun view(): View = root ?: build().also { root = it }
    protected abstract fun build(): View
    open fun shown() {}
    open fun hidden() {}
    open fun refresh() {}
    /** Handles Back inside the page; false lets the app go back a page. */
    open fun back(): Boolean = false
    open fun destroy() {}
}

/** A page filled from the server: a spinner, then the page, or a plain reason why not. */
abstract class DataScreen<T>(app: MainActivity) : Screen(app) {
    protected val box = FrameLayout(app)
    private var gen = 0

    override fun build(): View {
        load(false)
        return box
    }

    protected abstract fun fetch(): T
    protected abstract fun render(d: T): View

    override fun refresh() {
        if (built) load(true)
    }

    fun load(keep: Boolean) {
        val my = ++gen
        if (!keep || box.childCount == 0) {
            box.removeAllViews()
            box.addView(ui.spinner())
        }
        Api.async({ fetch() }, { d ->
            if (my == gen) {
                val y = (box.getChildAt(0) as? ScrollView)?.scrollY ?: 0
                box.removeAllViews()
                val v = render(d)
                box.addView(v)
                if (keep && v is ScrollView) v.post { v.scrollTo(0, y) }
            }
        }, { e -> if (my == gen) app.showProblem(box, e) { load(false) } })
    }
}

data class Person(val name: String, val display: String, val plays: Long)

/**
 * The app: native pages for what people use most, the website for the rest.
 * Sign-in happens on the site's own login page in a WebView, so the app never
 * handles a password; the API calls then carry that session's cookie.
 */
class MainActivity : Activity() {
    lateinit var ui: Ui
    private lateinit var content: FrameLayout
    private lateinit var backButton: ImageView
    private lateinit var titleView: TextView
    private lateinit var refreshButton: ImageView
    private lateinit var personButton: TextView
    private lateinit var nav: LinearLayout
    private val navItems = ArrayList<Pair<ImageView, TextView>>()

    private val stacks = Array(5) { ArrayList<Screen>() }
    private var tab = 0
    private var modal: Screen? = null
    private var current: Screen? = null

    var me: JSONObject? = null
    var people: List<Person> = emptyList()
    var filePicked: ValueCallback<Array<Uri>>? = null
    private var openShow: String? = null
    private var signIns = 0 // sign-ins in a row that the API still refused

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        ui = Ui(this)

        val root = FrameLayout(this)
        root.setBackgroundColor(C.BAR)
        if (Build.VERSION.SDK_INT >= 30) {
            root.setOnApplyWindowInsetsListener { v, insets ->
                val i = insets.getInsets(WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout() or WindowInsets.Type.ime())
                v.setPadding(i.left, i.top, i.right, i.bottom)
                WindowInsets.CONSUMED
            }
        } else {
            root.fitsSystemWindows = true
        }
        val column = ui.vbox()
        column.addView(buildTopBar(), LinearLayout.LayoutParams(MATCH, ui.dp(60)))
        content = FrameLayout(this).apply { setBackgroundColor(C.BG) }
        column.addView(content, LinearLayout.LayoutParams(MATCH, 0, 1f))
        nav = buildNav()
        column.addView(nav, LinearLayout.LayoutParams(MATCH, ui.dp(68)))
        root.addView(column, FrameLayout.LayoutParams(MATCH, MATCH))
        setContentView(root)

        CookieManager.getInstance().setAcceptCookie(true)
        takeIntent(intent)
        if (intent.action == CHANGE_SERVER || server().isEmpty()) {
            showStatus(View(this))
            askForServer()
        } else {
            boot()
        }
    }

    // ---------- the frame: top bar and bottom navigation ----------

    private fun buildTopBar(): View {
        val bar = ui.hbox().apply {
            setBackgroundColor(C.BAR)
            setPadding(ui.dp(4), 0, ui.dp(8), 0)
        }
        backButton = ui.icon(R.drawable.ic_back, C.INK).apply {
            setPadding(ui.dp(12), ui.dp(12), ui.dp(12), ui.dp(12))
            background = ui.pressable(null, 24)
            contentDescription = "Back"
            setOnClickListener { goBack() }
        }
        bar.addView(backButton, LinearLayout.LayoutParams(ui.dp(52), ui.dp(52)))
        titleView = ui.text("BackTrackarr", 20f, C.INK, true).apply {
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
            setPadding(ui.dp(10), 0, ui.dp(6), 0)
        }
        bar.addView(titleView, LinearLayout.LayoutParams(0, WRAP, 1f))
        refreshButton = ui.icon(R.drawable.ic_refresh, C.MUTED).apply {
            setPadding(ui.dp(12), ui.dp(12), ui.dp(12), ui.dp(12))
            background = ui.pressable(null, 24)
            contentDescription = "Refresh"
            setOnClickListener { current?.refresh() }
        }
        bar.addView(refreshButton, LinearLayout.LayoutParams(ui.dp(52), ui.dp(52)))
        personButton = ui.text("", 15f, C.INK, true).apply {
            gravity = Gravity.CENTER
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
            maxWidth = ui.dp(150)
            minHeight = ui.dp(44)
            setPadding(ui.dp(14), 0, ui.dp(14), 0)
            background = ui.pressable(ui.rounded(C.PANEL2, 22), 22)
            contentDescription = "Choose whose plays to show"
            setOnClickListener { pickPerson() }
        }
        bar.addView(personButton, LinearLayout.LayoutParams(WRAP, ui.dp(44)).apply { marginStart = ui.dp(4) })
        return bar
    }

    private fun buildNav(): LinearLayout {
        val bar = ui.hbox().apply { setBackgroundColor(C.BAR) }
        val items = listOf(
            R.drawable.ic_home to "Home", R.drawable.ic_history to "History", R.drawable.ic_play to "Playing",
            R.drawable.ic_star to "For you", R.drawable.ic_menu to "More")
        items.forEachIndexed { i, (icon, label) ->
            val item = ui.vbox().apply {
                gravity = Gravity.CENTER
                background = ui.pressable(null, 20)
                isClickable = true
                contentDescription = label
                setOnClickListener { selectTab(i) }
            }
            val image = ui.icon(icon, C.MUTED, 26)
            val text = ui.text(label, 12f, C.MUTED, true).apply { gravity = Gravity.CENTER }
            item.addView(image)
            item.addView(text)
            navItems.add(image to text)
            bar.addView(item, LinearLayout.LayoutParams(0, MATCH, 1f))
        }
        return bar
    }

    private fun rootScreen(i: Int): Screen = when (i) {
        0 -> DashboardScreen(this)
        1 -> HistoryScreen(this)
        2 -> NowPlayingScreen(this)
        3 -> RecsScreen(this)
        else -> MoreScreen(this)
    }

    private fun stack(): ArrayList<Screen> {
        val s = stacks[tab]
        if (s.isEmpty()) s.add(rootScreen(tab))
        return s
    }

    /** Puts the right page on screen and sets up the bars for it. */
    private fun render() {
        val next = modal ?: stack().last()
        if (next !== current) {
            current?.hidden()
            content.removeAllViews()
            val v = next.view()
            (v.parent as? ViewGroup)?.removeView(v)
            content.addView(v, FrameLayout.LayoutParams(MATCH, MATCH))
            current = next
            next.shown()
        }
        updateBars()
    }

    fun updateBars() {
        val s = current ?: return
        titleView.text = s.title
        backButton.visibility = if (modal == null && (stacks[tab].size > 1 || tab != 0)) View.VISIBLE else View.GONE
        titleView.setPadding(ui.dp(if (backButton.visibility == View.VISIBLE) 2 else 12), 0, ui.dp(6), 0)
        refreshButton.visibility = if (s.refreshable) View.VISIBLE else View.GONE
        personButton.visibility = if (modal == null && me != null && people.isNotEmpty()) View.VISIBLE else View.GONE
        personButton.text = if (person == "all") "Everyone ▾" else display(person) + " ▾"
        nav.visibility = if (modal == null) View.VISIBLE else View.GONE
        navItems.forEachIndexed { i, (image, label) ->
            val color = if (i == tab) C.ACCENT else C.MUTED
            image.drawable.setTint(color)
            label.setTextColor(color)
        }
    }

    fun push(s: Screen) {
        if (modal != null) return
        stack().add(s)
        render()
    }

    fun pop() {
        val s = stack()
        if (s.size > 1) {
            s.removeAt(s.size - 1).destroy()
            render()
        }
    }

    private fun selectTab(i: Int) {
        if (modal != null) return
        if (i == tab) { // tapping the open tab goes back to its start
            val s = stack()
            while (s.size > 1) s.removeAt(s.size - 1).destroy()
            render()
            ((s[0].view() as? ViewGroup)?.getChildAt(0) as? ScrollView)?.smoothScrollTo(0, 0)
            return
        }
        tab = i
        render()
    }

    private fun goBack(): Boolean {
        val s = current ?: return false
        if (s.back()) return true
        if (modal != null) return false
        if (stack().size > 1) {
            pop()
            return true
        }
        if (tab != 0) {
            selectTab(0)
            return true
        }
        return false
    }

    @Deprecated("Back is handled here for every Android version the app supports")
    override fun onBackPressed() {
        if (!goBack()) {
            @Suppress("DEPRECATION")
            super.onBackPressed()
        }
    }

    /** Re-reads every page that has been opened (after Mark as watched, say). */
    fun refreshAll() {
        stacks.forEach { s -> s.forEach { it.refresh() } }
    }

    private fun clearAll() {
        stacks.forEach { s ->
            s.forEach { it.destroy() }
            s.clear()
        }
        current = null
    }

    // ---------- starting up and signing in ----------

    fun server(): String = Api.server(this)

    /** A plain page outside the stacks: starting up, or why the app can't. */
    private fun showStatus(v: View) {
        current?.hidden()
        current = null
        modal?.destroy()
        modal = null
        content.removeAllViews()
        content.addView(v, FrameLayout.LayoutParams(MATCH, MATCH))
        titleView.text = "BackTrackarr"
        titleView.setPadding(ui.dp(12), 0, ui.dp(6), 0)
        backButton.visibility = View.GONE
        refreshButton.visibility = View.GONE
        personButton.visibility = View.GONE
        nav.visibility = View.GONE
    }

    /** Asks the server who can be shown, then opens the app (or the sign-in page). */
    private fun boot() {
        clearAll()
        me = null
        showStatus(ui.spinner())
        Api.async({ Api.json(this, "/api/me") }, { data ->
            signIns = 0
            me = data
            val list = ArrayList<Person>()
            val arr = data.optJSONArray("people")
            if (arr != null) for (i in 0 until arr.length()) {
                val p = arr.optJSONObject(i) ?: continue
                list.add(Person(p.optString("name"), p.optString("display").ifEmpty { p.optString("name") }, p.optLong("plays")))
            }
            people = list
            content.removeAllViews()
            render()
            Alerts.schedule(this)
            askForNotifications()
            openShow?.let {
                openShow = null
                tab = 0
                push(ShowScreen(this, it))
            }
        }, { e ->
            if (e is ApiError && e.code == Api.AUTH && signIns >= 2) {
                signIns = 0
                showStatus(ui.message("Still not signed in", "The website signed in, but the server still refuses the app. " +
                    "Check the server address, then try again.", "Try again" to { signIn() }, "Change server" to { askForServer() }))
            } else if (e is ApiError && e.code == Api.AUTH) signIn()
            else if (e is ApiError && e.code == Api.NO_SERVER) askForServer()
            else showStatus(ui.message("Can't open BackTrackarr", e.message ?: "Something went wrong.",
                "Try again" to { boot() }, "Change server" to { askForServer() }))
        })
    }

    /** Shows the site's login page. The app never sees the password. */
    fun signIn() {
        if (modal is WebScreen) return
        current?.hidden()
        current = null
        modal = WebScreen(this, "/login?next=%2F", login = true)
        render()
    }

    /** The login page has moved on, so the session cookie is in place. */
    fun signedIn() {
        signIns++
        CookieManager.getInstance().flush()
        Api.main.post { boot() }
    }

    fun signOut() {
        AlertDialog.Builder(this)
            .setTitle("Sign out?")
            .setMessage("You'll need to sign in again to use the app.")
            .setNegativeButton("Cancel", null)
            .setPositiveButton("Sign out") { _, _ ->
                Api.async({ try { Api.post(this, "/logout", emptyMap()) } catch (e: Exception) { JSONObject() } }, {
                    CookieManager.getInstance().removeAllCookies { boot() }
                }, { boot() })
            }
            .show()
    }

    /** Shows why a page couldn't load, with the way out that fits. */
    fun showProblem(box: FrameLayout, e: Exception, retry: () -> Unit) {
        box.removeAllViews()
        val code = (e as? ApiError)?.code ?: Api.NETWORK
        val v = when (code) {
            Api.AUTH -> {
                Api.main.post { signIn() }
                ui.message("Sign in to continue", null, "Sign in" to { signIn() })
            }
            Api.NO_SERVER -> ui.message("No server yet", "Enter the address you use to open BackTrackarr.", "Enter address" to { askForServer() })
            Api.NETWORK, 502, 503, 504 -> ui.message("Can't reach your server", e.message, "Try again" to retry, "Change server" to { askForServer() })
            else -> ui.message("That didn't work", e.message ?: "Something went wrong.", "Try again" to retry)
        }
        box.addView(v)
    }

    fun askForServer() {
        val input = EditText(this).apply {
            hint = "https://backtrackarr.example.com"
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
            isSingleLine = true
            setText(server())
        }
        val wrap = FrameLayout(this).apply {
            setPadding(ui.dp(20), ui.dp(8), ui.dp(20), 0)
            addView(input)
        }
        val dialog = AlertDialog.Builder(this)
            .setTitle("BackTrackarr server")
            .setMessage("Enter the address you use to open BackTrackarr.")
            .setView(wrap)
            .setCancelable(server().isNotEmpty())
            .setPositiveButton("Connect", null)
            .create()
        dialog.show()
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener {
            val address = normalize(input.text.toString())
            if (address == null) {
                input.error = "Enter a full address, such as https://example.com"
                return@setOnClickListener
            }
            val changed = address != server()
            Api.prefs(this).edit().putString("server", address).apply {
                if (changed) remove("person").remove("alert_state").remove("alert_at")
            }.apply()
            dialog.dismiss()
            boot()
        }
    }

    // ---------- whose plays ----------

    val defaultPerson: String get() = me?.optString("default") ?: ""

    /** The person picked: a name, or "all" for everyone. */
    val person: String
        get() {
            val saved = Api.prefs(this).getString("person", null)
            return if (saved != null && (saved == "all" || people.any { it.name == saved })) saved else defaultPerson
        }

    fun display(name: String): String = when (name) {
        "", "all" -> "Everyone"
        else -> people.firstOrNull { it.name == name }?.display ?: name
    }

    /** For stats and history, where no user means everyone. */
    fun userAll(): String? = if (person == "all") null else person

    /** For title and show pages, where "all" means everyone. */
    fun userTitle(): String = person

    /** For lists that belong to one person: Continue watching, For you, Mark as watched. */
    fun userOne(): String = if (person == "all") defaultPerson else person

    private fun pickPerson() {
        val choices = people.map { it.display } + "Everyone"
        val values = people.map { it.name } + "all"
        val at = values.indexOf(person)
        AlertDialog.Builder(this)
            .setTitle("Whose plays?")
            .setSingleChoiceItems(choices.toTypedArray(), at) { d, which ->
                d.dismiss()
                Api.prefs(this).edit().putString("person", values[which]).apply()
                updateBars()
                refreshAll()
            }
            .setNegativeButton("Cancel", null)
            .show()
    }

    // ---------- links and pages from the site ----------

    fun sameServer(target: Uri): Boolean {
        val home = Uri.parse(server())
        return home.host != null && home.host.equals(target.host, ignoreCase = true) &&
            home.scheme.equals(target.scheme, ignoreCase = true) && home.port == target.port
    }

    /** Opens a site path in the app, and anything else in the browser. */
    fun openLink(raw: String) {
        if (raw.startsWith("/")) {
            push(WebScreen(this, raw))
            return
        }
        val uri = Uri.parse(raw)
        if (sameServer(uri)) push(WebScreen(this, raw)) else openOutside(uri)
    }

    fun openOutside(target: Uri) {
        val scheme = target.scheme
        if (!"http".equals(scheme, ignoreCase = true) && !"https".equals(scheme, ignoreCase = true)) {
            return // pages can't launch other apps through custom links
        }
        try {
            startActivity(Intent(Intent.ACTION_VIEW, target))
        } catch (e: ActivityNotFoundException) {
            toast("No browser is available")
        }
    }

    fun toast(s: String) = Toast.makeText(this, s, Toast.LENGTH_LONG).show()

    // ---------- notifications ----------

    private fun askForNotifications() {
        if (Build.VERSION.SDK_INT < 33 || !Alerts.enabled(this)) return
        val p = Api.prefs(this)
        if (checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED || p.getBoolean("asked_notify", false)) return
        p.edit().putBoolean("asked_notify", true).apply()
        requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), ASK_NOTIFY)
    }

    /** Asks again from the settings switch, or opens Android's settings once asking no longer works. */
    fun requestNotifications() {
        if (Build.VERSION.SDK_INT < 33) {
            openNotificationSettings()
            return
        }
        val asked = Api.prefs(this).getBoolean("asked_notify", false)
        if (!asked || shouldShowRequestPermissionRationale(Manifest.permission.POST_NOTIFICATIONS)) {
            Api.prefs(this).edit().putBoolean("asked_notify", true).apply()
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), ASK_NOTIFY)
        } else {
            openNotificationSettings()
        }
    }

    fun openNotificationSettings() {
        try {
            startActivity(Intent(android.provider.Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                .putExtra(android.provider.Settings.EXTRA_APP_PACKAGE, packageName))
        } catch (e: ActivityNotFoundException) {
            toast("Open Android Settings to allow notifications")
        }
    }

    override fun onRequestPermissionsResult(request: Int, permissions: Array<String>, results: IntArray) {
        super.onRequestPermissionsResult(request, permissions, results)
        if (request == ASK_NOTIFY) stacks[4].firstOrNull()?.refresh()
    }

    override fun onResume() {
        super.onResume()
        if (current is MoreScreen) current?.refresh() // the notification setting may have changed
    }

    // ---------- intents, files, lifecycle ----------

    private fun takeIntent(i: Intent?) {
        if (i?.action == OPEN_SHOW) openShow = i.getStringExtra("show")
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        if (intent.action == CHANGE_SERVER) {
            askForServer()
            return
        }
        takeIntent(intent)
        val show = openShow
        if (show != null && me != null && modal == null) {
            openShow = null
            selectTab(0)
            push(ShowScreen(this, show))
        }
    }

    fun pickFiles(callback: ValueCallback<Array<Uri>>, multiple: Boolean): Boolean {
        filePicked?.onReceiveValue(null)
        filePicked = callback
        val pick = Intent(Intent.ACTION_OPEN_DOCUMENT)
            .addCategory(Intent.CATEGORY_OPENABLE)
            .setType("*/*") // Android has no type for many export formats
            .putExtra(Intent.EXTRA_ALLOW_MULTIPLE, multiple)
        try {
            startActivityForResult(pick, PICK_FILES)
        } catch (e: ActivityNotFoundException) {
            filePicked = null
            callback.onReceiveValue(null)
            toast("No file picker is available")
        }
        return true
    }

    override fun onActivityResult(request: Int, result: Int, data: Intent?) {
        val callback = filePicked
        if (request != PICK_FILES || callback == null) {
            super.onActivityResult(request, result, data)
            return
        }
        var picked: Array<Uri>? = null
        if (result == RESULT_OK && data != null) {
            val many = data.clipData
            if (many != null) {
                picked = Array(many.itemCount) { many.getItemAt(it).uri }
            } else {
                data.data?.let { picked = arrayOf(it) }
            }
        }
        callback.onReceiveValue(picked)
        filePicked = null
    }

    override fun onPause() {
        CookieManager.getInstance().flush()
        UpNextWidget.refreshAll(this) // the widget shows what the app just saw
        super.onPause()
    }

    override fun onDestroy() {
        clearAll()
        modal?.destroy()
        modal = null
        super.onDestroy()
    }

    companion object {
        const val CHANGE_SERVER = "com.drseussfreak.backtrackarr.CHANGE_SERVER"
        const val OPEN_SHOW = "com.drseussfreak.backtrackarr.OPEN_SHOW"
        private const val PICK_FILES = 1
        private const val ASK_NOTIFY = 2

        fun normalize(raw: String): String? {
            var v = raw.trim().trimEnd('/')
            if (v.isEmpty()) return null
            if (!v.contains("://")) v = "https://$v"
            val u = Uri.parse(v)
            val scheme = u.scheme
            if (u.host == null || !("http".equals(scheme, ignoreCase = true) || "https".equals(scheme, ignoreCase = true))) return null
            return v
        }
    }
}
