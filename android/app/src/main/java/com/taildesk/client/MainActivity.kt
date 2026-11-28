package com.taildesk.client

import android.annotation.SuppressLint
import android.content.pm.ActivityInfo
import android.graphics.Color
import android.os.Build
import android.os.Bundle
import android.view.InputDevice
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.View
import android.view.WindowManager
import android.webkit.ConsoleMessage
import android.webkit.JavascriptInterface
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.widget.FrameLayout
import androidx.activity.ComponentActivity
import androidx.activity.OnBackPressedCallback
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.webkit.WebViewAssetLoader
import androidx.webkit.WebViewClientCompat

/**
 * TailDesk cho Android / ChromeOS.
 * Giao diện dùng chung với bản web (nằm trong assets/web), phần native bổ sung:
 *  - toàn màn hình, giữ màn hình sáng, khoá hướng xoay theo màn hình máy tính
 *  - bắt chuột thật (pointer capture) cho game: chuột không bị thoát khỏi app
 *  - nút Back: đóng hộp thoại / bàn phím / mở thanh công cụ thay vì thoát
 *  - đẩy giao diện lên trên bàn phím ảo
 */
class MainActivity : ComponentActivity() {
    private lateinit var web: WebView
    private lateinit var root: FrameLayout
    private var streaming = false
    private var captured = false

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        WindowCompat.setDecorFitsSystemWindows(window, false)
        window.statusBarColor = Color.TRANSPARENT
        window.navigationBarColor = Color.TRANSPARENT
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
            window.attributes.layoutInDisplayCutoutMode = WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
        }

        root = FrameLayout(this)
        root.setBackgroundColor(Color.parseColor("#0B0F17"))
        web = WebView(this)
        web.setBackgroundColor(Color.parseColor("#0B0F17"))
        root.addView(web, FrameLayout.LayoutParams(FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT))
        setContentView(root)

        // Đẩy nội dung lên khi bàn phím ảo hiện (giữ thanh phím đặc biệt ngay trên bàn phím).
        ViewCompat.setOnApplyWindowInsetsListener(root) { v, insets ->
            val ime = insets.getInsets(WindowInsetsCompat.Type.ime())
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars())
            val bottom = if (ime.bottom > 0) ime.bottom else if (streaming) 0 else bars.bottom
            v.setPadding(0, if (streaming) 0 else bars.top, 0, bottom)
            insets
        }

        val loader = WebViewAssetLoader.Builder()
            .addPathHandler("/", WebViewAssetLoader.AssetsPathHandler(this))
            .build()

        with(web.settings) {
            javaScriptEnabled = true
            domStorageEnabled = true
            mediaPlaybackRequiresUserGesture = false
            // Trang chạy ở https://appassets…, cần gọi tới máy host qua http trong LAN/Tailscale.
            mixedContentMode = WebSettings.MIXED_CONTENT_ALWAYS_ALLOW
            allowFileAccess = false
            allowContentAccess = false
            setSupportZoom(false)
            builtInZoomControls = false
            displayZoomControls = false
            useWideViewPort = true
            loadWithOverviewMode = true
            userAgentString = "$userAgentString TailDeskAndroid/${BuildConfigCompat.versionName(this@MainActivity)}"
        }
        web.isFocusable = true
        web.isFocusableInTouchMode = true
        web.overScrollMode = View.OVER_SCROLL_NEVER
        web.addJavascriptInterface(Bridge(), "TailDeskNative")
        web.webViewClient = object : WebViewClientCompat() {
            override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? =
                loader.shouldInterceptRequest(request.url)
        }
        web.webChromeClient = object : WebChromeClient() {
            override fun onConsoleMessage(m: ConsoleMessage): Boolean {
                android.util.Log.d("TailDesk", "${m.message()} (${m.sourceId()}:${m.lineNumber()})")
                return true
            }
        }

        // Chuột thật khi đang "khoá chuột" (chế độ game): nhận chuyển động tương đối.
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            web.setOnCapturedPointerListener { _, ev -> handleCaptured(ev) }
        }

        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                web.evaluateJavascript("window.tdBack ? window.tdBack() : false") { r ->
                    if (r != "true") { isEnabled = false; onBackPressedDispatcher.onBackPressed(); isEnabled = true }
                }
            }
        })

        if (savedInstanceState != null) web.restoreState(savedInstanceState)
        else web.loadUrl("https://appassets.androidplatform.net/web/index.html")
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        web.saveState(outState)
    }

    private fun js(code: String) = runOnUiThread { web.evaluateJavascript(code, null) }

    private var lastButtons = 0
    private fun handleCaptured(ev: MotionEvent): Boolean {
        when (ev.actionMasked) {
            MotionEvent.ACTION_MOVE, MotionEvent.ACTION_HOVER_MOVE -> {
                var dx = 0f; var dy = 0f
                for (i in 0 until ev.historySize) { dx += ev.getHistoricalX(i); dy += ev.getHistoricalY(i) }
                dx += ev.x; dy += ev.y
                if (dx != 0f || dy != 0f) js("tdNativeRel($dx,$dy)")
            }
            MotionEvent.ACTION_SCROLL -> {
                val v = ev.getAxisValue(MotionEvent.AXIS_VSCROLL)
                val h = ev.getAxisValue(MotionEvent.AXIS_HSCROLL)
                js("tdNativeWheel(${(h * 120).toInt()},${(-v * 120).toInt()})")
            }
        }
        // Nút chuột: so sánh trạng thái nút để gửi nhấn/nhả.
        val b = ev.buttonState
        val changed = b xor lastButtons
        if (changed != 0) {
            val map = listOf(MotionEvent.BUTTON_PRIMARY to 0, MotionEvent.BUTTON_TERTIARY to 1, MotionEvent.BUTTON_SECONDARY to 2,
                MotionEvent.BUTTON_BACK to 3, MotionEvent.BUTTON_FORWARD to 4)
            for ((mask, idx) in map) if ((changed and mask) != 0) js("tdNativeButton($idx,${(b and mask) != 0})")
            lastButtons = b
        }
        return true
    }

    override fun onPointerCaptureChanged(hasCapture: Boolean) {
        super.onPointerCaptureChanged(hasCapture)
        captured = hasCapture
        if (!hasCapture) js("window.tdNativeCaptureLost && tdNativeCaptureLost()")
    }

    // Khi đang khoá chuột, phím Esc giữ lâu để thả chuột (giống trình duyệt).
    private var escDownAt = 0L
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (captured && event.keyCode == KeyEvent.KEYCODE_ESCAPE) {
            if (event.action == KeyEvent.ACTION_DOWN && event.repeatCount == 0) escDownAt = System.currentTimeMillis()
            if (event.action == KeyEvent.ACTION_UP && System.currentTimeMillis() - escDownAt > 800) { releaseCapture(); return true }
        }
        return super.dispatchKeyEvent(event)
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus && streaming) applyImmersive(true)
    }

    private fun applyImmersive(on: Boolean) {
        val c = WindowInsetsControllerCompat(window, root)
        if (on) {
            c.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            c.hide(WindowInsetsCompat.Type.systemBars())
            window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        } else {
            c.show(WindowInsetsCompat.Type.systemBars())
            window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        }
        ViewCompat.requestApplyInsets(root)
    }

    private fun releaseCapture() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) web.releasePointerCapture()
    }

    private fun hasMouse(): Boolean = InputDevice.getDeviceIds().any {
        InputDevice.getDevice(it)?.supportsSource(InputDevice.SOURCE_MOUSE) == true
    }

    inner class Bridge {
        @JavascriptInterface fun setStreaming(on: Boolean) = runOnUiThread {
            streaming = on
            applyImmersive(on)
            if (!on) { requestedOrientation = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED; if (captured) releaseCapture() }
        }
        /** "true" = ngang, "false" = dọc, null = tự do */
        @JavascriptInterface fun setLandscape(v: String?) = runOnUiThread {
            requestedOrientation = when (v) {
                "true" -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
                "false" -> ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
                else -> ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
            }
        }
        @JavascriptInterface fun requestPointerCapture() = runOnUiThread {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) { web.requestFocus(); web.requestPointerCapture() }
        }
        @JavascriptInterface fun releasePointerCapture() = runOnUiThread { releaseCapture() }
        @JavascriptInterface fun hasMouse(): Boolean = this@MainActivity.hasMouse()
        @JavascriptInterface fun platform(): String =
            if (packageManager.hasSystemFeature("org.chromium.arc") || packageManager.hasSystemFeature("org.chromium.arc.device_management")) "chromeos" else "android"
    }
}

object BuildConfigCompat {
    fun versionName(a: ComponentActivity): String = try {
        a.packageManager.getPackageInfo(a.packageName, 0).versionName ?: "1.0"
    } catch (_: Exception) { "1.0" }
}
