package com.drseussfreak.backtrackarr

import android.app.DownloadManager
import android.content.Context
import android.graphics.Bitmap
import android.net.Uri
import android.os.Environment
import android.view.Gravity
import android.view.View
import android.webkit.CookieManager
import android.webkit.URLUtil
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast

/**
 * A page of the website inside the app: everything without a native screen,
 * and the sign-in page. It keeps what the old wrapper did: file uploads,
 * downloads with the session, off-site links in the browser, and a plain
 * error page with Try again and Change server.
 */
class WebScreen(app: MainActivity, private val start: String, private val login: Boolean = false) : Screen(app) {
    private var web: WebView? = null
    private lateinit var errorView: LinearLayout
    private lateinit var errorText: TextView
    private var mainFrameFailed = false
    private var pageTitle = if (login) "Sign in" else "BackTrackarr"
    private var done = false

    override val title get() = pageTitle

    private fun url(): String = if (start.startsWith("http")) start else app.server() + start

    override fun build(): View {
        val root = FrameLayout(app)
        val w = WebView(app)
        web = w
        w.setBackgroundColor(C.BG)
        root.addView(w, FrameLayout.LayoutParams(MATCH, MATCH))
        errorView = buildErrorView()
        errorView.visibility = View.GONE
        root.addView(errorView, FrameLayout.LayoutParams(MATCH, MATCH))
        configure(w)
        w.loadUrl(url())
        return root
    }

    private fun configure(w: WebView) {
        val s = w.settings
        @Suppress("SetJavaScriptEnabled")
        s.javaScriptEnabled = true
        s.domStorageEnabled = true
        s.allowFileAccess = false
        s.mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
        s.setSupportMultipleWindows(false)
        s.userAgentString = s.userAgentString + " " + Api.AGENT

        val cookies = CookieManager.getInstance()
        cookies.setAcceptCookie(true)
        cookies.setAcceptThirdPartyCookies(w, false)

        w.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                val target = request.url
                if (!app.sameServer(target)) {
                    app.openOutside(target)
                    return true
                }
                return !login && request.isForMainFrame && !request.isRedirect && request.method == "GET" && openNative(target)
            }

            override fun onPageStarted(view: WebView, url: String?, icon: Bitmap?) {
                mainFrameFailed = false
            }

            override fun onPageCommitVisible(view: WebView, url: String?) {
                fitPage(view)
            }

            override fun onPageFinished(view: WebView, url: String?) {
                if (mainFrameFailed) return
                errorView.visibility = View.GONE
                fitPage(view)
                CookieManager.getInstance().flush()
                val t = view.title
                if (!login && !t.isNullOrEmpty() && !t.startsWith("http")) {
                    pageTitle = t.removeSuffix(" · BackTrackarr").removeSuffix(" - BackTrackarr")
                    app.updateBars()
                }
                if (login && !done && url != null) {
                    val u = Uri.parse(url)
                    if (app.sameServer(u) && !(u.path ?: "/").startsWith("/login")) {
                        done = true
                        app.signedIn()
                    }
                }
            }

            override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                if (request.isForMainFrame) {
                    showError("Can't reach your BackTrackarr server. Check your connection and the server address.")
                }
            }

            override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, response: WebResourceResponse) {
                if (request.isForMainFrame && response.statusCode in 502..504) {
                    showError("Your BackTrackarr server is restarting or offline. Try again in a moment.")
                }
            }
        }

        w.webChromeClient = object : WebChromeClient() {
            override fun onShowFileChooser(view: WebView, callback: ValueCallback<Array<Uri>>, params: FileChooserParams): Boolean =
                app.pickFiles(callback, params.mode != FileChooserParams.MODE_OPEN)
        }

        w.setDownloadListener { url, agent, disposition, mime, _ ->
            val target = Uri.parse(url)
            if (!app.sameServer(target)) {
                app.openOutside(target)
                return@setDownloadListener
            }
            val name = URLUtil.guessFileName(url, disposition, mime)
            val req = DownloadManager.Request(target)
            CookieManager.getInstance().getCookie(url)?.let { req.addRequestHeader("Cookie", it) }
            req.addRequestHeader("User-Agent", agent)
            req.setTitle(name)
            req.setMimeType(mime)
            req.setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED)
            req.setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, name)
            (app.getSystemService(Context.DOWNLOAD_SERVICE) as DownloadManager).enqueue(req)
            Toast.makeText(app, "Downloading $name", Toast.LENGTH_SHORT).show()
        }
    }

    /**
     * The app shows its own header and tabs, so the site's header is hidden
     * here (not on the sign-in page). The page is otherwise the site's own.
     */
    private fun fitPage(view: WebView) {
        if (login) return
        view.evaluateJavascript("""(function(){if(document.getElementById('bt-app-css'))return;var s=document.createElement('style');s.id='bt-app-css';s.textContent='header.top{display:none!important}main{padding-top:16px}';(document.head||document.documentElement).appendChild(s);})()""", null)
    }

    /**
     * Links to a title or a show open the app's own page for it, a link to
     * one of the main tabs opens that tab, and search opens the app's search.
     */
    private fun openNative(target: Uri): Boolean {
        val path = target.path ?: return false
        if (target.query.isNullOrEmpty()) {
            val t = app.tabs.indexOfFirst { it.path == path || it.path == path.trimEnd('/') && path.length > 1 }
            if (t >= 0 && app.selectTabIfOther(t)) return true
        }
        if (path.trimEnd('/') == url().let { Uri.parse(it).path?.trimEnd('/') }) return false // this page's own filters and paging
        if (path.trimEnd('/') == "/find") {
            // A title linked by name: its page here, found on the server.
            app.openFind(target.getQueryParameter("kind") ?: "movie", target.getQueryParameter("title") ?: "",
                target.getQueryParameter("year")?.toIntOrNull() ?: 0)
            return true
        }
        app.nativeFor(target.toString())?.let {
            app.push(it)
            return true
        }
        val m = Regex("^/title/(\\d+)/?$").find(path)
        if (m != null) {
            app.push(TitleScreen(app, m.groupValues[1].toLong()))
            return true
        }
        if (path == "/show" || path == "/show/") {
            val show = target.getQueryParameter("t")
            if (!show.isNullOrBlank() && target.getQueryParameter("s") == null) {
                app.push(ShowScreen(app, show))
                return true
            }
        }
        return false
    }

    private fun showError(message: String) {
        mainFrameFailed = true
        errorText.text = message
        errorView.visibility = View.VISIBLE
    }

    private fun buildErrorView(): LinearLayout {
        val box = ui.vbox().apply {
            gravity = Gravity.CENTER
            setBackgroundColor(C.BG)
            setPadding(ui.dp(28), ui.dp(28), ui.dp(28), ui.dp(28))
            isClickable = true
        }
        box.addView(ui.text("BackTrackarr", 24f, C.INK, true).apply { gravity = Gravity.CENTER })
        errorText = ui.text("", 16f, C.MUTED).apply {
            gravity = Gravity.CENTER
            setPadding(0, ui.dp(12), 0, ui.dp(20))
        }
        box.addView(errorText)
        box.addView(ui.button("Try again") { refresh() }, LinearLayout.LayoutParams(MATCH, WRAP))
        box.addView(ui.button("Change server", false) { app.askForServer() }, LinearLayout.LayoutParams(MATCH, WRAP).apply { topMargin = ui.dp(12) })
        return box
    }

    override fun refresh() {
        val w = web ?: return
        errorView.visibility = View.GONE
        val current = w.url
        if (current != null && app.sameServer(Uri.parse(current))) w.reload() else w.loadUrl(url())
    }

    override fun back(): Boolean {
        val w = web ?: return false
        if (errorView.visibility == View.VISIBLE) errorView.visibility = View.GONE
        if (w.canGoBack()) {
            w.goBack()
            return true
        }
        return false
    }

    override fun destroy() {
        web?.let {
            (it.parent as? FrameLayout)?.removeView(it)
            it.destroy()
        }
        web = null
    }
}
