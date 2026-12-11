package vwv

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.ClipboardManager
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.graphics.Color
import android.net.Uri
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.provider.Settings
import android.view.Gravity
import android.view.View
import android.view.WindowInsets
import android.view.WindowInsetsAnimation
import android.view.WindowInsetsController
import android.view.WindowManager
import android.webkit.CookieManager
import android.webkit.PermissionRequest
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ProgressBar
import androidx.webkit.ScriptHandler
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import org.json.JSONObject
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.util.concurrent.Executors
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import kotlin.math.max

/**
 * Окно приложения: WebView с сайтом, заставка на время подключения и всё, чего
 * у страницы в вебе нет. Своего интерфейса у прокладки нет.
 */
class Main : Activity() {

    private lateinit var web: WebView
    private lateinit var root: FrameLayout
    private lateinit var cover: View
    private var splashWeb: WebView? = null

    private val app: App get() = application as App
    private val conf: Conf get() = app.conf

    private val ui = Handler(Looper.getMainLooper())
    private val watchdog = Handler(Looper.getMainLooper())
    private val net = Executors.newSingleThreadExecutor()

    @Volatile
    private var ready = false
    private var connectGen = 0
    private var historyCleared = false
    private var loadFailed = false
    private var target = ""

    @Volatile
    private var link = ""

    private var startScript = false
    private var scriptHandler: ScriptHandler? = null
    private var scriptOrigins = emptySet<String>()

    // Отступы в независимых пикселях; -1 — система их ещё не присылала.
    @Volatile private var insetTop = -1
    @Volatile private var insetBottom = 0
    @Volatile private var insetButtons = 0
    @Volatile private var insetLeft = 0
    @Volatile private var insetRight = 0
    @Volatile private var keyboardDp = 0
    @Volatile private var keyboardOpen = false
    private var barsBottom = 0
    private var barsButtons = 0
    private var pushed = ""
    private var keyboardPx = 0
    private var keyboardAnimating = false

    internal val files by lazy { Files(applicationContext) }
    private var filePicker: ValueCallback<Array<Uri>>? = null
    private var saving: Pair<Int, String>? = null
    private val waiting = HashMap<Int, MutableList<Int>>()
    private val vpnWaiting = mutableListOf<Int>()
    private var scan: Scan? = null

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        edgeToEdge()
        files.sweep()

        val bg = if (conf.splash && conf.splashColor != 0) conf.splashColor else conf.color
        root = FrameLayout(this).apply { setBackgroundColor(if (conf.splash) bg else conf.color) }
        // Первый кадр до WebView. Иначе Android 12 держит свою заставку
        // (фон и иконка приложения), пока создаётся окно страницы.
        if (conf.splash) {
            window.decorView.setBackgroundColor(bg)
            setContentView(root)
        }

        web = WebView(this).apply {
            setBackgroundColor(conf.color)
            // Долгое нажатие движка отбирает указатель у страницы
            // (pointercancel): «зажать и говорить» и свои меню перестают работать.
            isLongClickable = false
            setOnLongClickListener { true }
            isHapticFeedbackEnabled = false
        }
        root.addView(web, FrameLayout.LayoutParams(FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT))
        if (conf.splash) {
            splashWeb = splashWebView().also { root.addView(it, matchParent()) }
        }
        cover = coverView().also { root.addView(it, matchParent()) }
        // Своя заставка уже в окне: подложка с иконкой её только закрывает,
        // пока WebView читает html. Без заставки подложка остаётся.
        if (conf.splash) cover.visibility = View.GONE
        if (!conf.splash) setContentView(root)

        with(web.settings) {
            javaScriptEnabled = true
            domStorageEnabled = true
            mediaPlaybackRequiresUserGesture = false
            setSupportMultipleWindows(true)
            if (conf.userAgent.isNotBlank()) userAgentString = "$userAgentString ${conf.userAgent}/${conf.versionName}"
        }
        web.addJavascriptInterface(Bridge(this, app), Bridge.NAME)
        nativeCookie()
        injectScript()
        web.webViewClient = client()
        web.webChromeClient = chrome()

        insets()
        keyboardAnimation()

        intent?.let { takeIntentLink(it) }
        loadApp(intent?.getStringExtra(EXTRA_TARGET).orEmpty().ifBlank { target })
    }

    override fun onStart() {
        super.onStart()
        App.foreground = true
        App.sink = { name, json -> emit(name, json) }
        Notify.clearHistory()
        Socket.apply(app)
    }

    override fun onStop() {
        // камера в фоне не отдаётся другим приложениям, пока её держат
        scan?.cancel()
        App.foreground = false
        Socket.apply(app)
        super.onStop()
    }

    override fun onDestroy() {
        App.sink = null
        watchdog.removeCallbacksAndMessages(null)
        ui.removeCallbacksAndMessages(null)
        net.shutdown()
        super.onDestroy()
    }

    private fun matchParent() = FrameLayout.LayoutParams(FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT)

    /** Рисуем под системными полосами: отступы странице отдаются значениями. */
    private fun edgeToEdge() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            window.setDecorFitsSystemWindows(false)
        } else {
            @Suppress("DEPRECATION")
            window.decorView.systemUiVisibility = View.SYSTEM_UI_FLAG_LAYOUT_STABLE or
                View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN or View.SYSTEM_UI_FLAG_LAYOUT_HIDE_NAVIGATION
        }
        @Suppress("DEPRECATION")
        window.statusBarColor = Color.TRANSPARENT
        @Suppress("DEPRECATION")
        window.navigationBarColor = Color.TRANSPARENT
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) window.isNavigationBarContrastEnforced = false
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            window.attributes = window.attributes.apply {
                layoutInDisplayCutoutMode = WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
            }
        }
    }

    // --- Скрипт моста ---

    /** Мост и скрипт приложения — до разбора страницы, только на своих адресах. */
    private fun injectScript() {
        val origins = setOf(App.origin(conf.site), App.origin(app.home())).filter { it.isNotEmpty() }.toSet()
        if (origins == scriptOrigins && scriptHandler != null) return
        if (!WebViewFeature.isFeatureSupported(WebViewFeature.DOCUMENT_START_SCRIPT)) {
            Log.warn("движок не умеет вкладывать скрипт до разбора страницы — ставлю при начале загрузки")
            startScript = true
            return
        }
        scriptHandler?.remove()
        scriptHandler = runCatching { WebViewCompat.addDocumentStartJavaScript(web, Bridge.script(conf.script), origins) }
            .onFailure { Log.error("мост не вложен: ${it.message}") }
            .getOrNull()
        scriptOrigins = origins
    }

    /** Токен своей программы — cookie на её адресе (vwv.site), до первой загрузки. */
    private fun nativeCookie() {
        if (conf.native.isEmpty() || conf.site.isEmpty()) return
        val cookies = CookieManager.getInstance()
        cookies.setCookie(conf.site, "${Native.COOKIE}=${Native.token}; Path=/; HttpOnly; SameSite=Strict")
        cookies.flush()
    }

    internal fun setHome(url: String) = runOnUiThread {
        app.setHome(url)
        injectScript()
    }

    // --- Клиенты WebView ---

    private fun client() = object : WebViewClient() {
        override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
            val url = request.url.toString()
            if (internal(url)) return false
            openExternal(url)
            return true
        }

        override fun onPageStarted(view: WebView, url: String, favicon: android.graphics.Bitmap?) {
            if (startScript && internal(url)) view.evaluateJavascript(Bridge.script(conf.script), null)
        }

        override fun onPageFinished(view: WebView, url: String) {
            pushInsets(force = true)
            if (!historyCleared) {
                historyCleared = true
                view.clearHistory()
            }
            if (!conf.waitReady && !loadFailed && url.startsWith(app.home())) markReady()
        }

        override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
            if (!request.isForMainFrame || ready) return
            loadFailed = true
            retry("страница не загрузилась: ${error.description}")
        }

        override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, response: WebResourceResponse) {
            if (!request.isForMainFrame || ready) return
            loadFailed = true
            retry("сервер ответил ошибкой ${response.statusCode}")
        }
    }

    private fun chrome() = object : WebChromeClient() {
        // Ссылка «в новой вкладке» — наружу. Адрес движок отдаёт только первым
        // переходом в предложенном окне: заводим пустое, ловим и выбрасываем.
        override fun onCreateWindow(view: WebView, isDialog: Boolean, isUserGesture: Boolean, resultMsg: android.os.Message): Boolean {
            val catcher = WebView(view.context)
            catcher.webViewClient = object : WebViewClient() {
                override fun shouldOverrideUrlLoading(v: WebView, request: WebResourceRequest): Boolean {
                    openExternal(request.url.toString())
                    v.destroy()
                    return true
                }
            }
            (resultMsg.obj as? WebView.WebViewTransport)?.webView = catcher
            resultMsg.sendToTarget()
            return true
        }

        override fun onShowFileChooser(view: WebView, callback: ValueCallback<Array<Uri>>, params: FileChooserParams): Boolean {
            filePicker?.onReceiveValue(null)
            filePicker = callback
            return runCatching {
                @Suppress("DEPRECATION")
                startActivityForResult(params.createIntent(), REQ_FILE)
                true
            }.getOrElse {
                filePicker = null
                false
            }
        }

        // Отвечаем сразу: системный диалог отсюда открывать нельзя — движок
        // сочтёт запрос брошенным. Разрешение страница спрашивает заранее
        // (vwebview.permissions.request).
        override fun onPermissionRequest(request: PermissionRequest) {
            val needed = request.resources.mapNotNull {
                when (it) {
                    PermissionRequest.RESOURCE_AUDIO_CAPTURE -> Manifest.permission.RECORD_AUDIO
                    PermissionRequest.RESOURCE_VIDEO_CAPTURE -> Manifest.permission.CAMERA
                    else -> null
                }
            }
            if (needed.isNotEmpty() && needed.all { checkSelfPermission(it) == PackageManager.PERMISSION_GRANTED }) {
                request.grant(request.resources)
            } else {
                Log.warn("страница просит ${request.resources.joinToString()}, а системного разрешения нет")
                request.deny()
            }
        }

        override fun onGeolocationPermissionsShowPrompt(origin: String, callback: android.webkit.GeolocationPermissions.Callback) {
            val granted = checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED ||
                checkSelfPermission(Manifest.permission.ACCESS_COARSE_LOCATION) == PackageManager.PERMISSION_GRANTED
            callback.invoke(origin, granted, false)
        }
    }

    // --- Отступы и клавиатура ---

    private fun insets() {
        root.setOnApplyWindowInsetsListener { _, insets ->
            val d = resources.displayMetrics.density
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val bars = insets.getInsets(WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout())
                insetTop = (bars.top / d).toInt()
                insetLeft = (bars.left / d).toInt()
                insetRight = (bars.right / d).toInt()
                barsBottom = (bars.bottom / d).toInt()
                barsButtons = (insets.getInsets(WindowInsets.Type.tappableElement()).bottom / d).toInt()
                if (keyboardAnimating) pushInsets() else applyKeyboard(insets.getInsets(WindowInsets.Type.ime()).bottom)
            } else {
                @Suppress("DEPRECATION")
                val stable = insets.stableInsetBottom
                @Suppress("DEPRECATION")
                insetTop = (insets.systemWindowInsetTop / d).toInt()
                @Suppress("DEPRECATION")
                insetLeft = (insets.systemWindowInsetLeft / d).toInt()
                @Suppress("DEPRECATION")
                insetRight = (insets.systemWindowInsetRight / d).toInt()
                barsBottom = (stable / d).toInt()
                barsButtons = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    @Suppress("DEPRECATION")
                    (insets.tappableElementInsets.bottom / d).toInt()
                } else {
                    barsBottom
                }
                @Suppress("DEPRECATION")
                applyKeyboard(max(0, insets.systemWindowInsetBottom - stable))
            }
            insets
        }
    }

    /**
     * Высота клавиатуры — из её анимации, один раз в начале движения: страница
     * переверстается однажды, а не на каждом кадре.
     */
    private fun keyboardAnimation() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return
        root.setWindowInsetsAnimationCallback(object : WindowInsetsAnimation.Callback(DISPATCH_MODE_STOP) {
            override fun onPrepare(animation: WindowInsetsAnimation) {
                if (animation.typeMask and WindowInsets.Type.ime() != 0) keyboardAnimating = true
            }

            override fun onStart(animation: WindowInsetsAnimation, bounds: WindowInsetsAnimation.Bounds): WindowInsetsAnimation.Bounds {
                if (keyboardAnimating) {
                    val shown = root.rootWindowInsets?.isVisible(WindowInsets.Type.ime()) ?: false
                    applyKeyboard(if (shown) bounds.upperBound.bottom else 0)
                }
                return bounds
            }

            override fun onProgress(insets: WindowInsets, running: MutableList<WindowInsetsAnimation>): WindowInsets = insets

            override fun onEnd(animation: WindowInsetsAnimation) {
                if (animation.typeMask and WindowInsets.Type.ime() == 0) return
                keyboardAnimating = false
                root.requestApplyInsets()
            }
        })
    }

    // Высота клавиатуры на устройстве постоянна: со второго раза берём известную
    // и пропускаем промежуточные значения системы; сверка — на смену клавиатуры.
    private fun applyKeyboard(keyboard: Int, settled: Boolean = false) {
        val height = if (keyboard > 0 && !settled) max(keyboard, keyboardPx) else keyboard
        if (height > 0) keyboardPx = height
        ui.removeCallbacks(settleKeyboard)
        if (keyboard > 0 && !settled) ui.postDelayed(settleKeyboard, KEYBOARD_SETTLE)
        applyKeyboardHeight(height)
    }

    private val settleKeyboard = Runnable {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return@Runnable
        val actual = root.rootWindowInsets?.getInsets(WindowInsets.Type.ime())?.bottom ?: return@Runnable
        if (actual <= 0 || actual == keyboardPx) return@Runnable
        keyboardPx = actual
        applyKeyboardHeight(actual)
    }

    private fun applyKeyboardHeight(keyboard: Int) {
        // Окно сжимается отступом снаружи WebView: так меняется visualViewport.
        val params = web.layoutParams as FrameLayout.LayoutParams
        if (params.bottomMargin != keyboard) {
            params.bottomMargin = keyboard
            web.requestLayout()
        }
        if (keyboard > 0) keyboardDp = (keyboard / resources.displayMetrics.density).toInt()
        keyboardOpen = keyboard > 0
        // Под открытой клавиатурой полоса жестов и кнопки уже учтены её высотой.
        insetBottom = if (keyboard > 0) 0 else barsBottom
        insetButtons = if (keyboard > 0) 0 else barsButtons
        pushInsets()
    }

    internal fun insetsJson(): String = JSONObject()
        .put("top", max(insetTop, 0))
        .put("bottom", insetBottom)
        .put("buttons", insetButtons)
        .put("left", insetLeft)
        .put("right", insetRight)
        .put("keyboard", keyboardDp)
        .put("keyboardOpen", keyboardOpen)
        .toString()

    /**
     * Отступы — переменными --vwv-* на корне документа и событием insets.
     * После каждой загрузки заново: новый документ начинается без них.
     */
    private fun pushInsets(force: Boolean = false) {
        if (insetTop < 0) return
        val json = insetsJson()
        if (!force && json == pushed) return
        pushed = json
        eval(
            "(function(){var s=document.documentElement&&document.documentElement.style;if(s){" +
                "s.setProperty('--vwv-top','${insetTop}px');s.setProperty('--vwv-bottom','${insetBottom}px');" +
                "s.setProperty('--vwv-buttons','${insetButtons}px');s.setProperty('--vwv-left','${insetLeft}px');" +
                "s.setProperty('--vwv-right','${insetRight}px');s.setProperty('--vwv-keyboard','${keyboardDp}px')}" +
                "window.vwebview&&window.vwebview.__emit('insets',$json)})()",
        )
    }

    // --- Системные полосы ---

    internal fun applySystemBars(dark: Boolean, color: String) = runOnUiThread {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            val mask = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS or WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS
            window.insetsController?.setSystemBarsAppearance(if (dark) 0 else mask, mask)
        } else {
            @Suppress("DEPRECATION")
            val light = View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR or View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR
            @Suppress("DEPRECATION")
            window.decorView.systemUiVisibility = if (dark) {
                window.decorView.systemUiVisibility and light.inv()
            } else {
                window.decorView.systemUiVisibility or light
            }
        }
        if (color.isEmpty()) return@runOnUiThread
        runCatching { Color.parseColor(color) }
            .onSuccess {
                @Suppress("DEPRECATION")
                window.navigationBarColor = it
            }
            .onFailure { Log.warn("непонятный цвет полосы: $color") }
    }

    // --- «Назад» ---

    // Шаг по истории страницы; истории нет — прячем, а не закрываем: фоновое
    // соединение и состояние страницы остаются жить.
    @Deprecated("Deprecated in Java")
    override fun onBackPressed() {
        val s = scan
        when {
            // квадрат в странице закрывает сама страница, «Назад» — ей
            s != null && !s.embedded -> s.cancel()
            web.canGoBack() -> web.goBack()
            else -> moveTaskToBack(true)
        }
    }

    internal fun toBack() = runOnUiThread { moveTaskToBack(true) }

    // --- Заставка и подключение ---

    private fun splashWebView() = WebView(this).apply {
        setBackgroundColor(if (conf.splashColor != 0) conf.splashColor else conf.color)
        isLongClickable = false
        setOnLongClickListener { true }
        isHapticFeedbackEnabled = false
        webViewClient = object : WebViewClient() {
            override fun onPageFinished(view: WebView, url: String) = runOnUiThread { cover.visibility = View.GONE }
        }
        loadUrl(ASSETS + Conf.SPLASH)
    }

    /** Родная подложка: иконка и индикатор — до первого кадра заставки. */
    private fun coverView(): View {
        val d = resources.displayMetrics.density
        val box = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER
            setBackgroundColor(conf.color)
            isClickable = true
        }
        box.addView(ImageView(this).apply {
            setImageResource(applicationInfo.icon)
            val size = (96 * d).toInt()
            layoutParams = LinearLayout.LayoutParams(size, size)
        })
        box.addView(ProgressBar(this).apply {
            isIndeterminate = true
            indeterminateTintList = ColorStateList.valueOf(conf.accent)
            layoutParams = LinearLayout.LayoutParams(LinearLayout.LayoutParams.WRAP_CONTENT, LinearLayout.LayoutParams.WRAP_CONTENT)
                .apply { topMargin = (28 * d).toInt() }
        })
        return box
    }

    private fun showConnecting() = runOnUiThread {
        val splash = splashWeb
        if (splash == null) {
            cover.animate().cancel()
            cover.alpha = 1f
            cover.visibility = View.VISIBLE
            return@runOnUiThread
        }
        splash.animate().cancel()
        splash.alpha = 1f
        if (splash.visibility == View.VISIBLE) return@runOnUiThread
        splash.visibility = View.VISIBLE
        splash.onResume()
    }

    private fun hideConnecting() = runOnUiThread {
        val layer = splashWeb ?: cover
        if (splashWeb != null) cover.visibility = View.GONE
        if (layer.visibility != View.VISIBLE) return@runOnUiThread
        layer.animate().cancel()
        layer.animate().alpha(0f).setDuration(SPLASH_FADE).withEndAction {
            layer.visibility = View.GONE
            layer.alpha = 1f
            (layer as? WebView)?.onPause()
        }.start()
    }

    /** Загрузка: проверить сервер, открыть страницу, ждать готовности. */
    internal fun loadApp(path: String = "") = runOnUiThread {
        ready = false
        connectGen++
        historyCleared = false
        target = path
        showConnecting()
        connect()
    }

    /** Перечитать, сохраняя текущее место — как F5. */
    internal fun reloadApp() = runOnUiThread {
        val current = web.url.orEmpty()
        val home = app.home()
        loadApp(if (current.startsWith(home)) current.removePrefix(home) else "")
    }

    private fun connect(): Unit = runOnUiThread {
        val gen = connectGen
        val home = app.home()
        probe(home) { alive ->
            if (gen != connectGen || ready) return@probe
            if (alive) open(resolve(target)) else retry("сервер не ответил")
        }
    }

    private fun resolve(path: String): String = when {
        path.startsWith("http://") || path.startsWith("https://") -> path
        path.isEmpty() -> app.home() + "/"
        path.startsWith("/") -> app.home() + path
        else -> app.home() + "/" + path
    }

    // Экрана с извинениями нет: повторяем сами, пока человек видит заставку.
    private fun retry(reason: String): Unit = runOnUiThread {
        if (ready) return@runOnUiThread
        Log.warn("$reason — повторю через ${RETRY_DELAY / 1000} с")
        val gen = ++connectGen
        watchdog.removeCallbacksAndMessages(null)
        showConnecting()
        watchdog.postDelayed({ if (gen == connectGen && !ready) connect() }, RETRY_DELAY)
    }

    // Ответ прокси перед упавшим сервером движок считает удачной загрузкой,
    // поэтому, если задан путь проверки, сначала спрашиваем сам сервер.
    private fun probe(home: String, done: (Boolean) -> Unit) {
        if (conf.health.isBlank()) {
            done(true)
            return
        }
        net.execute {
            val alive = runCatching {
                val conn = URL(home + conf.health).openConnection() as HttpURLConnection
                conn.connectTimeout = 5000
                conn.readTimeout = 5000
                try {
                    conn.responseCode in 200..299
                } finally {
                    conn.disconnect()
                }
            }.getOrElse {
                Log.warn("сервер не ответил: ${it.message}")
                false
            }
            runOnUiThread { done(alive) }
        }
    }

    private fun open(url: String) = runOnUiThread {
        Log.info("загружаю $url")
        loadFailed = false
        web.loadUrl(url)
        watchdog.removeCallbacksAndMessages(null)
        watchdog.postDelayed({ if (!ready) retry("страница не отметилась за отведённое время") }, READY_TIMEOUT)
    }

    internal fun markReady() = runOnUiThread {
        if (ready) return@runOnUiThread
        ready = true
        connectGen++
        watchdog.removeCallbacksAndMessages(null)
        hideConnecting()
        pushInsets(force = true)
        if (link.isNotEmpty()) emit("link", JSONObject.quote(link))
        Log.info("страница готова")
    }

    private fun internal(url: String): Boolean =
        url.startsWith(app.home()) || (conf.site.isNotEmpty() && url.startsWith(conf.site)) ||
            url.startsWith(ASSETS) || url.startsWith("about:")

    internal fun openExternal(url: String) = runOnUiThread {
        runCatching { startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }
            .onFailure { Log.warn("ссылку не открыть: $url") }
    }

    // --- Ссылки и уведомления ---

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        val tgt = intent.getStringExtra(EXTRA_TARGET)
        if (tgt != null) {
            if (!ready) {
                loadApp(tgt)
            } else {
                emit("notify:click", JSONObject().put("target", tgt).put("tag", intent.getStringExtra(EXTRA_TAG).orEmpty()).toString())
            }
        }
        takeIntentLink(intent)
        if (ready && link.isNotEmpty()) emit("link", JSONObject.quote(link))
    }

    /**
     * Ссылка в приложение. Адрес самого сайта открывается на месте; ссылку
     * своей схемы разбирает страница (событие link или vwebview.app.link()).
     */
    private fun takeIntentLink(intent: Intent) {
        if (intent.action != Intent.ACTION_VIEW) return
        val data = intent.data?.toString() ?: return
        if ((data.startsWith("http://") || data.startsWith("https://")) && internal(data)) {
            if (ready) loadApp(data) else target = data
            return
        }
        link = data
    }

    internal fun takeLink(): String {
        val out = link
        link = ""
        return out
    }

    internal fun showNotification(json: String): Boolean {
        val spec = runCatching { JSONObject(json) }.getOrNull() ?: return false
        val home = app.home()
        net.execute { Notify.show(applicationContext, spec, home) }
        return true
    }

    // --- Разрешения ---

    /** Имя возможности или системного разрешения → системные разрешения. */
    private fun permissions(name: String): List<String> = when (name) {
        "microphone" -> listOf(Manifest.permission.RECORD_AUDIO)
        "camera" -> listOf(Manifest.permission.CAMERA)
        "location" -> listOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION)
        "contacts" -> listOf(Manifest.permission.READ_CONTACTS)
        "notifications" -> if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) listOf(Manifest.permission.POST_NOTIFICATIONS) else emptyList()
        "bluetooth" -> if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            listOf(Manifest.permission.BLUETOOTH_CONNECT, Manifest.permission.BLUETOOTH_SCAN)
        } else {
            emptyList()
        }
        "nearby" -> if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) listOf(Manifest.permission.NEARBY_WIFI_DEVICES) else emptyList()
        else -> if (name.contains('.')) listOf(name) else emptyList()
    }

    internal fun permissionGranted(name: String): Boolean {
        if (name == "notifications") return Notify.allowed(this)
        return permissions(name).all { checkSelfPermission(it) == PackageManager.PERMISSION_GRANTED }
    }

    /** Окно отпечатка и подпись ключом входа (см. Bio). */
    internal fun bioSign(id: Int, alias: String, message: String, title: String, cancel: String) = runOnUiThread {
        Bio.sign(this, alias, message, title, cancel) { json -> ret(id, json) }
    }

    /**
     * Сканер QR (см. Scan). Один за раз. С view — только картинка камеры в прямоугольнике
     * страницы, остальное рисует страница; без — на весь экран со своей рамкой.
     */
    internal fun qrScan(id: Int, json: String) = runOnUiThread {
        if (scan != null) {
            ret(id, JSONObject().put("error", "busy").toString())
            return@runOnUiThread
        }
        val opts = runCatching { JSONObject(json) }.getOrDefault(JSONObject())
        val inPage = opts.has("view")
        val d = resources.displayMetrics.density
        val s = Scan(
            this, root, conf.accent,
            (max(insetTop, 0) * d).toInt(), (barsBottom * d).toInt(),
            opts.optString("hint"), opts.optString("torch"),
            if (inPage) web else null,
        ) { result ->
            scan = null
            ret(id, result)
        }
        scan = s
        s.start()
        if (inPage) s.place(opts)
    }

    internal fun qrTorch(on: Boolean) = runOnUiThread { scan?.torch(on) }

    internal fun qrMove(json: String) = runOnUiThread {
        val r = runCatching { JSONObject(json) }.getOrNull() ?: return@runOnUiThread
        scan?.place(r)
    }

    internal fun qrStop() = runOnUiThread { scan?.cancel() }

    internal fun permissionRequest(id: Int, name: String) = runOnUiThread {
        val list = permissions(name)
        if (permissionGranted(name) || list.isEmpty()) {
            ret(id, permissionGranted(name).toString())
            return@runOnUiThread
        }
        val code = REQ_PERM + (name.hashCode() and 0xfff)
        val ids = waiting.getOrPut(code) { mutableListOf() }
        ids.add(id)
        if (ids.size == 1) requestPermissions(list.toTypedArray(), code)
    }

    @Deprecated("Deprecated in Java")
    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<out String>, grantResults: IntArray) {
        @Suppress("DEPRECATION")
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        val ids = waiting.remove(requestCode) ?: return
        val granted = grantResults.isNotEmpty() && grantResults.any { it == PackageManager.PERMISSION_GRANTED }
        ids.forEach { ret(it, granted.toString()) }
    }

    // --- Буфер обмена ---

    /**
     * Текст из буфера обмена. navigator.clipboard.readText() системный WebView странице не даёт
     * (разрешения спросить негде), а приложению на экране Android читать буфер разрешает. Читаем
     * в главном потоке: из потока моста система может отказать.
     */
    internal fun clipboardText(): String {
        val task = FutureTask {
            val clip = getSystemService(ClipboardManager::class.java)?.primaryClip
            if (clip == null || clip.itemCount == 0) "" else clip.getItemAt(0).coerceToText(this)?.toString().orEmpty()
        }
        runOnUiThread(task)
        return runCatching { task.get(2, TimeUnit.SECONDS) }.getOrDefault("")
    }

    // --- VPN ---

    /** Системный диалог «разрешить VPN». Уже разрешено — сразу true. */
    internal fun vpnPrepare(id: Int) = runOnUiThread {
        val intent = runCatching { VpnService.prepare(this) }.getOrNull()
        if (intent == null) {
            ret(id, Vpn.prepared(this).toString())
            return@runOnUiThread
        }
        vpnWaiting.add(id)
        if (vpnWaiting.size > 1) return@runOnUiThread
        runCatching {
            @Suppress("DEPRECATION")
            startActivityForResult(intent, REQ_VPN)
        }.onFailure {
            Log.error("диалог VPN не открылся: ${it.message}")
            vpnWaiting.forEach { w -> ret(w, "false") }
            vpnWaiting.clear()
        }
    }

    internal fun askIgnoreBatteryOptimizations() = runOnUiThread {
        val power = getSystemService(PowerManager::class.java) ?: return@runOnUiThread
        if (power.isIgnoringBatteryOptimizations(packageName)) return@runOnUiThread
        runCatching {
            @SuppressLint("BatteryLife")
            val intent = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:$packageName"))
            startActivity(intent)
        }.onFailure { Log.warn("диалог экономии батареи не открылся: ${it.message}") }
    }

    // --- Файлы ---

    /** «Сохранить как» — системным «создать документ». Один диалог за раз. */
    internal fun saveFile(id: Int, token: String, name: String, mime: String) = runOnUiThread {
        if (saving != null) {
            files.drop(token)
            ret(id, "false")
            return@runOnUiThread
        }
        saving = id to token
        val intent = Intent(Intent.ACTION_CREATE_DOCUMENT).apply {
            addCategory(Intent.CATEGORY_OPENABLE)
            type = mime.ifBlank { "application/octet-stream" }
            putExtra(Intent.EXTRA_TITLE, name)
        }
        runCatching {
            @Suppress("DEPRECATION")
            startActivityForResult(intent, REQ_SAVE)
        }.onFailure {
            Log.error("выбор места не открылся: ${it.message}")
            saving = null
            files.drop(token)
            ret(id, "false")
        }
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        @Suppress("DEPRECATION")
        super.onActivityResult(requestCode, resultCode, data)
        when (requestCode) {
            REQ_FILE -> {
                filePicker?.onReceiveValue(WebChromeClient.FileChooserParams.parseResult(resultCode, data))
                filePicker = null
            }
            REQ_VPN -> {
                val ok = (resultCode == RESULT_OK).toString()
                vpnWaiting.forEach { ret(it, ok) }
                vpnWaiting.clear()
            }
            REQ_SAVE -> {
                val (id, token) = saving ?: return
                saving = null
                val dest = if (resultCode == RESULT_OK) data?.data else null
                if (dest == null) {
                    files.drop(token)
                    ret(id, "false")
                    return
                }
                net.execute {
                    val ok = files.finish(token, dest)
                    ret(id, ok.toString())
                }
            }
        }
    }

    /**
     * Поставить принятую сборку: сверить SHA-256 и открыть системный
     * установщик. Пустая строка — установщик открыт, иначе код ошибки.
     */
    internal fun installUpdate(token: String, expected: String): String {
        val file = files.take(token) ?: return "no_file"
        val hash = expected.trim().lowercase()
        if (hash.length != 64) {
            file.delete()
            return "no_hash"
        }
        val got = sha256(file)
        if (got != hash) {
            file.delete()
            Log.error("сборка не сошлась по хэшу: ждали $hash, получили $got")
            return "hash_mismatch"
        }
        val dir = File(cacheDir, Files.UPDATE).apply { mkdirs() }
        val apk = File(dir, Files.APK)
        apk.delete()
        if (!file.renameTo(apk)) {
            val copied = runCatching { file.copyTo(apk, overwrite = true) }.isSuccess
            file.delete()
            if (!copied) return "install_failed"
        }
        val intent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(Provider.uri(this@Main), Provider.MIME_APK)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        }
        return runCatching {
            startActivity(intent)
            ""
        }.getOrElse {
            Log.error("установщик не открылся: ${it.message}")
            "install_failed"
        }
    }

    private fun sha256(file: File): String {
        val digest = MessageDigest.getInstance("SHA-256")
        file.inputStream().use { input ->
            val buf = ByteArray(64 * 1024)
            while (true) {
                val read = input.read(buf)
                if (read < 0) break
                digest.update(buf, 0, read)
            }
        }
        return digest.digest().joinToString("") { "%02x".format(it) }
    }

    // --- Странице ---

    private fun ret(id: Int, json: String) = eval("window.vwebview&&window.vwebview.__ret($id,$json)")

    private fun emit(name: String, json: String) =
        eval("window.vwebview&&window.vwebview.__emit(${JSONObject.quote(name)},$json)")

    private fun eval(script: String) = runOnUiThread {
        if (::web.isInitialized) web.evaluateJavascript(script, null)
    }

    companion object {
        const val EXTRA_TARGET = "vwv.target"
        const val EXTRA_TAG = "vwv.tag"

        private const val REQ_FILE = 1
        private const val REQ_SAVE = 2
        private const val REQ_VPN = 3
        private const val REQ_PERM = 0x1000

        private const val READY_TIMEOUT = 30_000L
        private const val RETRY_DELAY = 5_000L
        private const val SPLASH_FADE = 420L
        private const val KEYBOARD_SETTLE = 400L

        private const val ASSETS = "file:///android_asset/"
    }
}
