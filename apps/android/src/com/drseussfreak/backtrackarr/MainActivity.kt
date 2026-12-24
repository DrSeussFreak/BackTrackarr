package com.drseussfreak.backtrackarr

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.text.InputType
import android.text.TextUtils
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.WindowInsets
import android.view.WindowInsetsController
import android.webkit.CookieManager
import android.webkit.ValueCallback
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.HorizontalScrollView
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
    private var pullDone: (() -> Unit)? = null

    override fun build(): View {
        load(false)
        // Pull down from the top to load the page again.
        return PullRefresh(app, ui) { done ->
            pullDone = done
            load(true)
        }.apply { setContent(box) }
    }

    private fun pulled() {
        pullDone?.invoke()
        pullDone = null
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
                pulled()
            }
        }, { e ->
            if (my == gen) {
                pulled()
                app.showProblem(box, e) { load(false) }
            }
        })
    }
}

data class Person(val name: String, val display: String, val plays: Long)

/**
 * The app: every page native; only sign-in uses the website's own login page.
 * Sign-in happens on the site's own login page in a WebView, so the app never
 * handles a password; the API calls then carry that session's cookie.
 */
/** One of the site's main tabs: its label and the page it starts on. */
class Tab(val label: String, val path: String, val key: String? = null, val make: (MainActivity) -> Screen)

class MainActivity : Activity() {
    lateinit var ui: Ui
    private lateinit var content: FrameLayout
    private lateinit var backButton: ImageView
    private lateinit var brand: ImageView
    private lateinit var titleView: TextView
    private lateinit var searchButton: ImageView
    private lateinit var personButton: TextView
    private lateinit var adminButton: ImageView
    private lateinit var strip: HorizontalScrollView
    private lateinit var stripLine: View
    private val tabViews = ArrayList<TextView>()

    /** The site's nav, in its order (internal/web/templates/layout.html). */
    val tabs = listOf(
        Tab("Home", "/") { DashboardScreen(it) },
        Tab("History", "/history") { HistoryScreen(it) },
        Tab("Watchlist", "/watchlist", "watchlist") { WatchlistScreen(it) },
        Tab("Calendar", "/calendar", "calendar") { CalendarScreen(it) },
        Tab("For you", "/recs", "recs") { RecsScreen(it) },
        Tab("Streaming", "/streaming", "streaming") { StreamingScreen(it) },
        Tab("Library", "/library", "library") { LibraryScreen(it) },
        Tab("Books", "/books", "books") { ShelfScreen(it, false) },
        Tab("Games", "/games", "games") { ShelfScreen(it, true) },
        Tab("Comics", "/comics", "comics") { ComicsScreen(it) },
        Tab("Requests", "/requests", "requests") { RequestsScreen(it) })

    /** Sections hidden on the website's Appearance page (or by long-pressing a tab). */
    var hidden: Set<String> = emptySet()
        private set

    fun isHidden(key: String) = key in hidden

    /** Takes in the server's hidden list: the strip, links and widgets follow it. */
    fun applyHidden(arr: org.json.JSONArray?) {
        if (arr == null) return
        val next = HashSet<String>()
        for (i in 0 until arr.length()) next.add(arr.optString(i))
        val changed = next != hidden
        hidden = next
        Api.prefs(this).edit().putStringSet("hidden_sections", next).apply()
        tabViews.forEachIndexed { i, v -> v.visibility = if (tabs[i].key in next) View.GONE else View.VISIBLE }
        if (!changed) return
        stacks.forEach { st -> st.firstOrNull()?.takeIf { it.built }?.refresh() } // Home's cards and links change too
        if (tabs[tab].key in next && modal == null) {
            tab = 0
            render()
        }
        BaseWidget.refreshAll(this)
    }

    /** Reads the hidden list again: when the app comes back, and after a drawn page such as Appearance was open. */
    fun refreshHidden() {
        if (me == null) return
        Api.async({ Api.json(this, "/api/sections") }, { applyHidden(it.optJSONArray("hidden")) }, { })
    }

    /** Long-press a tab: hide it, as the website's Hide this section does. */
    private fun askHide(i: Int) {
        val t = tabs[i]
        val key = t.key ?: return
        confirm("Hide ${t.label}?", "It leaves the tabs, Home and search, here and on the website. Nothing is deleted. " +
            "Show it again on the Appearance page.", "Hide") {
            Api.async({ Api.post(this, "/sections", mapOf("key" to key, "hide" to "1")) }, { r ->
                applyHidden(r.optJSONArray("hidden"))
                toast("${t.label} is hidden. Show it again from Admin → Appearance.")
            }, { e -> toast("Couldn't hide ${t.label}: ${e.message ?: "try again"}") })
        }
    }

    private val stacks = Array(tabs.size) { ArrayList<Screen>() }
    private var tab = 0
    private var modal: Screen? = null
    private var current: Screen? = null

    var me: JSONObject? = null
    var people: List<Person> = emptyList()
    var filePicked: ValueCallback<Array<Uri>>? = null
    private var openShow: String? = null
    private var openTo: String? = null // a screen a widget asked for
    private var signIns = 0 // sign-ins in a row that the API still refused

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        C.use(this)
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
            @Suppress("DEPRECATION")
            root.fitsSystemWindows = true
        }
        val column = ui.vbox()
        column.addView(buildTopBar(), LinearLayout.LayoutParams(MATCH, ui.dp(56)))
        strip = buildStrip()
        column.addView(strip, LinearLayout.LayoutParams(MATCH, ui.dp(46)))
        stripLine = View(this).apply { setBackgroundColor(C.LINE) }
        column.addView(stripLine, LinearLayout.LayoutParams(MATCH, 1))
        content = FrameLayout(this).apply { setBackgroundColor(C.BG) }
        column.addView(content, LinearLayout.LayoutParams(MATCH, 0, 1f))
        root.addView(column, FrameLayout.LayoutParams(MATCH, MATCH))
        setContentView(root)
        styleSystemBars() // needs the window's views, so after setContentView

        CookieManager.getInstance().setAcceptCookie(true)
        takeIntent(intent)
        if (intent.action == CHANGE_SERVER || server().isEmpty()) {
            showStatus(View(this))
            askForServer()
        } else {
            boot()
        }
    }

    /** Light or dark status and navigation bar icons, to match the page. */
    @Suppress("DEPRECATION")
    private fun styleSystemBars() {
        if (Build.VERSION.SDK_INT < 35) {
            window.statusBarColor = C.BAR
            window.navigationBarColor = C.BAR
        }
        if (Build.VERSION.SDK_INT >= 30) {
            val light = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS or WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS
            window.insetsController?.setSystemBarsAppearance(if (C.dark) 0 else light, light)
        } else if (!C.dark) {
            window.decorView.systemUiVisibility = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR or View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR
        }
    }

    /** The phone switched between light and dark: start again in the new colours. */
    override fun onConfigurationChanged(config: Configuration) {
        super.onConfigurationChanged(config)
        val was = C.dark
        C.use(this)
        if (was != C.dark) recreate()
    }

    // ---------- the frame: the site's header and its tabs ----------

    private fun roundIcon(res: Int, label: String, go: () -> Unit): ImageView = ui.icon(res, C.MUTED).apply {
        setPadding(ui.dp(10), ui.dp(10), ui.dp(10), ui.dp(10))
        background = ui.pressable(null, 22)
        contentDescription = label
        setOnClickListener { go() }
    }

    private fun buildTopBar(): View {
        val bar = ui.hbox().apply {
            setBackgroundColor(C.BAR)
            setPadding(ui.dp(4), 0, ui.dp(6), 0)
        }
        backButton = roundIcon(R.drawable.ic_back, "Back") { goBack() }.apply { setColorFilter(C.INK) }
        bar.addView(backButton, LinearLayout.LayoutParams(ui.dp(44), ui.dp(44)))
        brand = ImageView(this).apply {
            setImageResource(R.drawable.ic_launcher_logo)
            contentDescription = null
            setOnClickListener { selectTab(0) }
        }
        bar.addView(brand, LinearLayout.LayoutParams(ui.dp(28), ui.dp(28)).apply { marginStart = ui.dp(10) })
        titleView = ui.text("BackTrackarr", 18f, C.INK, true).apply {
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
            letterSpacing = -0.01f
            setPadding(ui.dp(8), 0, ui.dp(4), 0)
        }
        bar.addView(titleView, LinearLayout.LayoutParams(0, WRAP, 1f))
        searchButton = roundIcon(R.drawable.ic_search, "Search titles") { openSearch() }
        bar.addView(searchButton, LinearLayout.LayoutParams(ui.dp(44), ui.dp(44)))
        personButton = ui.text("", 14f, C.INK, true).apply {
            gravity = Gravity.CENTER
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
            maxWidth = ui.dp(120)
            setPadding(ui.dp(12), 0, ui.dp(12), 0)
            background = ui.pressable(ui.rounded(C.BG, 99, C.LINE), 99)
            contentDescription = "Choose whose plays to show"
            setOnClickListener { pickPerson() }
        }
        bar.addView(personButton, LinearLayout.LayoutParams(WRAP, ui.dp(36)).apply { marginStart = ui.dp(2) })
        adminButton = roundIcon(R.drawable.ic_settings, "Admin: settings, imports and upkeep") { openAdmin() }
        bar.addView(adminButton, LinearLayout.LayoutParams(ui.dp(44), ui.dp(44)).apply { marginStart = ui.dp(2) })
        return bar
    }

    /** The site's tab row, scrolling sideways as it does on a phone. */
    private fun buildStrip(): HorizontalScrollView {
        val row = ui.hbox().apply {
            setBackgroundColor(C.BAR)
            setPadding(ui.dp(10), 0, ui.dp(10), ui.dp(6))
        }
        tabs.forEachIndexed { i, t ->
            val v = ui.text(t.label, 14f, C.MUTED, true).apply {
                gravity = Gravity.CENTER
                setPadding(ui.dp(13), 0, ui.dp(13), 0)
                isClickable = true
                contentDescription = t.label
                setOnClickListener { selectTab(i) }
                if (t.key != null) setOnLongClickListener { askHide(i); true }
            }
            tabViews.add(v)
            row.addView(v, LinearLayout.LayoutParams(WRAP, ui.dp(36)).apply { marginEnd = ui.dp(2) })
        }
        return HorizontalScrollView(this).apply {
            isHorizontalScrollBarEnabled = false
            setBackgroundColor(C.BAR)
            addView(row, FrameLayout.LayoutParams(WRAP, MATCH))
        }
    }

    private fun stack(): ArrayList<Screen> {
        val s = stacks[tab]
        if (s.isEmpty()) s.add(tabs[tab].make(this))
        return s
    }

    /** Puts the right page on screen and sets up the bars for it. */
    private fun render() {
        val next = modal ?: stack().last()
        if (next !== current) {
            if (current is BlocksScreen) refreshHidden() // the Appearance page may have changed sections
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
        val inStack = modal == null && stacks[tab].size > 1
        titleView.text = if (inStack || modal != null) s.title else "BackTrackarr"
        backButton.visibility = if (inStack) View.VISIBLE else View.GONE
        brand.visibility = if (inStack) View.GONE else View.VISIBLE
        val ready = modal == null && me != null
        searchButton.visibility = if (ready) View.VISIBLE else View.GONE
        adminButton.visibility = if (ready) View.VISIBLE else View.GONE
        adminButton.setColorFilter(if (current is AdminScreen) C.INK else C.MUTED)
        personButton.visibility = if (ready && people.size > 1) View.VISIBLE else View.GONE
        personButton.text = if (person == "all") "Everyone ▾" else display(person) + " ▾"
        strip.visibility = if (modal == null) View.VISIBLE else View.GONE
        stripLine.visibility = strip.visibility
        tabViews.forEachIndexed { i, v ->
            val on = i == tab
            v.setTextColor(if (on) C.INK else C.MUTED)
            v.background = if (on) ui.rounded(C.BG, 99, C.LINE) else ui.pressable(null, 99)
        }
        tabViews.getOrNull(tab)?.let { v -> strip.post { strip.smoothScrollTo(maxOf(0, v.left - ui.dp(40)), 0) } }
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

    /** Opens a tab. Tapping the open tab goes back to its start and reloads it. */
    fun selectTab(i: Int) {
        if (modal != null || me == null) return
        if (i == tab) {
            val s = stack()
            while (s.size > 1) s.removeAt(s.size - 1).destroy()
            render()
            s[0].refresh()
            return
        }
        tab = i
        render()
    }

    /** Follows a link to another main tab; false when it is this tab, so the page loads in place. */
    fun selectTabIfOther(i: Int): Boolean {
        if (i == tab || modal != null) return false
        selectTab(i)
        return true
    }

    private fun openSearch() {
        if (current is SearchScreen) return
        push(SearchScreen(this))
    }

    private fun openAdmin() {
        if (current is AdminScreen) return
        push(AdminScreen(this))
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

    /** Re-reads the pages already opened in one tab (the watchlist after adding to it, say). */
    fun refreshTab(i: Int) {
        stacks.getOrNull(i)?.forEach { it.refresh() }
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
        backButton.visibility = View.GONE
        brand.visibility = View.VISIBLE
        searchButton.visibility = View.GONE
        adminButton.visibility = View.GONE
        personButton.visibility = View.GONE
        strip.visibility = View.GONE
        stripLine.visibility = View.GONE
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
            Names.save(this, data.optJSONArray("names"))
            applyHidden(data.optJSONArray("hidden"))
            content.removeAllViews()
            render()
            Alerts.schedule(this)
            // Opened from a notice or a widget: what they tapped comes first, the card next time.
            if (openShow != null || openTo != null) askForNotifications()
            else WhatsNew.afterUpdate(this) { askForNotifications() }
            openShow?.let {
                openShow = null
                tab = 0
                push(ShowScreen(this, it))
            }
            openTo?.let {
                openTo = null
                goTo(it)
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
        else -> people.firstOrNull { it.name == name && it.display != it.name }?.display ?: Names.shown(this, name)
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
        val uri = Uri.parse(raw)
        if (!raw.startsWith("/") && !sameServer(uri)) {
            openOutside(uri)
            return
        }
        // A main tab's own page opens that tab; other pages with an app view open it.
        val path = uri.path?.trimEnd('/')?.ifEmpty { "/" } ?: "/"
        if (uri.query.isNullOrEmpty()) {
            val t = tabs.indexOfFirst { it.path == path }
            // A hidden section still opens from a link, as a page rather than a tab.
            if (t >= 0 && tabs[t].key !in hidden && selectTabIfOther(t)) return
        }
        push(nativeFor(raw) ?: BlocksScreen(this, raw))
    }

    fun openOutside(target: Uri) {
        val scheme = target.scheme
        if (isPlezyLink(target)) {
            // The one custom link allowed: Play in Plezy.
            try {
                startActivity(Intent(Intent.ACTION_VIEW, target).addCategory(Intent.CATEGORY_BROWSABLE))
            } catch (e: ActivityNotFoundException) {
                toast("Plezy isn't installed. You can turn off Play in Plezy buttons in Settings.")
            }
            return
        }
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
        if (Build.VERSION.SDK_INT < 33 || (!Alerts.enabled(this) && !Notices.enabled(this) && !Requests.enabled(this))) return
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
        if (request == ASK_NOTIFY) stacks.forEach { st -> st.filterIsInstance<AdminScreen>().forEach { it.refresh() } }
    }

    override fun onResume() {
        super.onResume()
        if (current is AdminScreen) current?.refresh() // the notification setting may have changed
        refreshHidden() // sections may have been hidden on another device
        if (Notices.enabled(this) && Api.server(this).isNotEmpty()) {
            val c = applicationContext
            Api.pool.execute { runCatching { Notices.check(c) } } // no waiting for the next background check
        }
        if (Requests.enabled(this) && Api.server(this).isNotEmpty()) {
            val c = applicationContext
            Api.pool.execute { runCatching { Requests.check(c) } }
        }
    }

    // ---------- intents, files, lifecycle ----------

    private fun takeIntent(i: Intent?) {
        if (i?.action == OPEN_SHOW) openShow = i.getStringExtra("show")
        if (i?.action == OPEN) openTo = i.getStringExtra("to")
    }

    /** Opens the screen a widget was tapped for, at the start of its tab. */
    private fun goTo(to: String) {
        if (modal != null) return
        if (to.startsWith("/")) { // a page of the website: a notice's page in the notification center
            tab = 0
            val s = stack()
            while (s.size > 1) s.removeAt(s.size - 1).destroy()
            render()
            push(WebScreen(this, to))
            return
        }
        val i = when (to) {
            "history" -> 1
            "watchlist" -> 2
            "calendar" -> 3
            "recs" -> 4
            "requests" -> tabs.indexOfFirst { it.key == "requests" }
            else -> 0
        }.let { if (tabs[it].key in hidden) 0 else it } // a widget for a hidden section opens Home
        tab = i
        val s = stack()
        while (s.size > 1) s.removeAt(s.size - 1).destroy()
        render()
        when (to) {
            "nowplaying" -> push(NowPlayingScreen(this))
            "search" -> push(SearchScreen(this))
            "checkin" -> push(SearchScreen(this, checkIn = true))
            "watchlist", "calendar", "requests" -> s[0].refresh()
        }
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
        val to = openTo
        if (to != null && me != null && modal == null) {
            openTo = null
            goTo(to)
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
        BaseWidget.refreshAll(this) // widgets show what the app just saw (fresh answers are reused)
        super.onPause()
    }

    override fun onDestroy() {
        WhatsNew.drop()
        clearAll()
        modal?.destroy()
        modal = null
        super.onDestroy()
    }

    companion object {
        const val CHANGE_SERVER = "com.drseussfreak.backtrackarr.CHANGE_SERVER"
        const val OPEN_SHOW = "com.drseussfreak.backtrackarr.OPEN_SHOW"
        const val OPEN = "com.drseussfreak.backtrackarr.OPEN"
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
