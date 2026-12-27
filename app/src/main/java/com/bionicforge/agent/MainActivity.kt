package com.bionicforge.agent

import android.Manifest
import android.annotation.SuppressLint
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.Bitmap
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Environment
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.view.Gravity
import android.view.PixelCopy
import android.view.View
import android.webkit.ConsoleMessage
import android.webkit.JavascriptInterface
import android.webkit.ValueCallback
import android.webkit.WebChromeClient
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.FrameLayout
import android.widget.ProgressBar
import androidx.activity.OnBackPressedCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import androidx.core.content.ContextCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import org.json.JSONObject
import rikka.shizuku.Shizuku
import java.io.ByteArrayOutputStream
import java.net.HttpURLConnection
import java.net.InetAddress
import java.net.ServerSocket
import java.net.URL
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean

class MainActivity : AppCompatActivity() {

    private lateinit var rootView: FrameLayout
    private lateinit var webView: WebView
    private lateinit var spinner: ProgressBar
    private var fileUploadCallback: ValueCallback<Array<Uri>>? = null

    private var uiBridgeServer: ServerSocket? = null
    private var uiBridgePort: Int = 0
    private val isActivityResumed = AtomicBoolean(false)
    private val shuttingDown = AtomicBoolean(false)

    private val fileChooserLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { result ->
        val cb = fileUploadCallback
        fileUploadCallback = null
        if (cb == null) return@registerForActivityResult
        val data = result.data
        var uris = WebChromeClient.FileChooserParams.parseResult(result.resultCode, data)
        if ((uris == null || uris.isEmpty()) && result.resultCode == RESULT_OK && data != null) {
            val clip = data.clipData
            if (clip != null && clip.itemCount > 0) {
                uris = Array(clip.itemCount) { idx -> clip.getItemAt(idx).uri }
            } else if (data.data != null) {
                uris = arrayOf(data.data!!)
            }
        }
        postDiagLog("info", "fileChooser resultCode=${result.resultCode} count=${uris?.size ?: 0}")
        cb.onReceiveValue(uris)
    }

    private val notifPermLauncher = registerForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { _ -> }

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        WindowCompat.setDecorFitsSystemWindows(window, false)
        val isNight = (resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES
        val bgColor = if (isNight) 0xFF0F1116.toInt() else 0xFFF6F7FB.toInt()

        rootView = FrameLayout(this).apply {
            setBackgroundColor(bgColor)
        }
        webView = WebView(this).apply {
            setBackgroundColor(bgColor)
        }
        spinner = ProgressBar(this).apply {
            isIndeterminate = true
        }
        val lp = FrameLayout.LayoutParams(
            FrameLayout.LayoutParams.WRAP_CONTENT,
            FrameLayout.LayoutParams.WRAP_CONTENT,
            Gravity.CENTER
        )
        rootView.addView(
            webView,
            FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT,
                FrameLayout.LayoutParams.MATCH_PARENT
            )
        )
        rootView.addView(spinner, lp)
        setContentView(rootView)

        val insetsCtrl = WindowCompat.getInsetsController(window, rootView)
        insetsCtrl.isAppearanceLightStatusBars = !isNight
        insetsCtrl.isAppearanceLightNavigationBars = !isNight
        ViewCompat.setOnApplyWindowInsetsListener(rootView) { v, windowInsets ->
            val insets = windowInsets.getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.ime())
            v.setPadding(insets.left, insets.top, insets.right, insets.bottom)
            windowInsets
        }

        webView.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            cacheMode = WebSettings.LOAD_DEFAULT
            allowFileAccess = true
        }
        webView.addJavascriptInterface(BionicAndroidBridge(), "BionicAndroid")

        webView.webViewClient = object : WebViewClient() {
            override fun onPageFinished(view: WebView?, url: String?) {
                spinner.visibility = View.GONE
                registerUIBridge(true)
                captureAndUploadScreen("page_loaded")
            }

            override fun onReceivedError(
                view: WebView?,
                request: WebResourceRequest?,
                error: WebResourceError?
            ) {
                if (request?.isForMainFrame == true) {
                    postDiagLog("warn", "WebView mainFrame error: ${error?.description}")
                    webView.postDelayed({ waitAndLoadUI() }, 600)
                }
            }
        }

        webView.webChromeClient = object : WebChromeClient() {
            override fun onConsoleMessage(cm: ConsoleMessage?): Boolean {
                if (cm != null && (cm.messageLevel() == ConsoleMessage.MessageLevel.ERROR ||
                            cm.messageLevel() == ConsoleMessage.MessageLevel.WARNING)
                ) {
                    val lvl = if (cm.messageLevel() == ConsoleMessage.MessageLevel.ERROR) "error" else "warn"
                    postDiagLog(lvl, "console: ${cm.message()} (${cm.sourceId()}:${cm.lineNumber()})")
                }
                return super.onConsoleMessage(cm)
            }

            override fun onShowFileChooser(
                webView: WebView?,
                filePathCallback: ValueCallback<Array<Uri>>?,
                fileChooserParams: FileChooserParams?
            ): Boolean {
                fileUploadCallback?.onReceiveValue(null)
                fileUploadCallback = filePathCallback
                val accept = fileChooserParams?.acceptTypes?.joinToString(",") ?: ""
                postDiagLog("info", "onShowFileChooser accept=[$accept] mode=${fileChooserParams?.mode}")
                val intent = fileChooserParams?.createIntent()
                    ?: Intent(Intent.ACTION_GET_CONTENT).apply {
                        addCategory(Intent.CATEGORY_OPENABLE)
                        type = "image/*"
                    }
                return try {
                    fileChooserLauncher.launch(intent)
                    true
                } catch (t: Throwable) {
                    postDiagLog("error", "fileChooser launch failed: ${t.message}")
                    fileUploadCallback = null
                    false
                }
            }
        }

        onBackPressedDispatcher.addCallback(this, object : OnBackPressedCallback(true) {
            override fun handleOnBackPressed() {
                webView.evaluateJavascript(
                    "(function(){ const open=[...document.querySelectorAll('dialog[open]')]; if(open.length){ open[open.length-1].close(); return 'closed'; } return 'none'; })()"
                ) { res ->
                    if (res?.contains("closed") != true) {
                        if (webView.canGoBack()) {
                            webView.goBack()
                        } else {
                            isEnabled = false
                            onBackPressedDispatcher.onBackPressed()
                        }
                    }
                }
            }
        })

        startUIBridgeServer()
        requestRuntimePermissions()
        val svcIntent = Intent(this, ForgeService::class.java)
        ContextCompat.startForegroundService(this, svcIntent)
        waitAndLoadUI()
    }

    override fun onResume() {
        super.onResume()
        isActivityResumed.set(true)
        registerUIBridge(true)
    }

    override fun onPause() {
        captureAndUploadScreen("onPause")
        isActivityResumed.set(false)
        registerUIBridge(false)
        super.onPause()
    }

    override fun onDestroy() {
        shuttingDown.set(true)
        try {
            uiBridgeServer?.close()
        } catch (_: Throwable) {}
        super.onDestroy()
    }

    private fun startUIBridgeServer() {
        Thread {
            try {
                val ss = ServerSocket(0, 4, InetAddress.getByName("127.0.0.1"))
                uiBridgeServer = ss
                uiBridgePort = ss.localPort
                registerUIBridge(isActivityResumed.get())
                while (!shuttingDown.get() && !ss.isClosed) {
                    val sock = try {
                        ss.accept()
                    } catch (_: Throwable) {
                        break
                    }
                    Thread {
                        sock.use { s ->
                            s.soTimeout = 1000
                            val reqLine = s.getInputStream().bufferedReader().readLine() ?: ""
                            val out = s.getOutputStream()
                            if (reqLine.contains("/capture") && isActivityResumed.get()) {
                                val png = capturePngBytesSync()
                                if (png != null && png.isNotEmpty()) {
                                    val hdr = "HTTP/1.1 200 OK\r\nContent-Type: image/png\r\nContent-Length: ${png.size}\r\nConnection: close\r\n\r\n".toByteArray()
                                    out.write(hdr)
                                    out.write(png)
                                    out.flush()
                                    return@use
                                }
                            }
                            val msg = "paused".toByteArray()
                            val hdr = "HTTP/1.1 409 Conflict\r\nContent-Length: ${msg.size}\r\nConnection: close\r\n\r\n".toByteArray()
                            out.write(hdr)
                            out.write(msg)
                            out.flush()
                        }
                    }.start()
                }
            } catch (_: Throwable) {}
        }.apply {
            name = "BionicUIBridge"
            isDaemon = true
            start()
        }
    }

    private fun capturePngBytesSync(): ByteArray? {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return null
        val w = rootView.width
        val h = rootView.height
        if (w <= 0 || h <= 0) return null
        val bmp = Bitmap.createBitmap(w, h, Bitmap.Config.ARGB_8888)
        val latch = CountDownLatch(1)
        var ok = false
        try {
            PixelCopy.request(window, bmp, { result ->
                ok = (result == PixelCopy.SUCCESS)
                latch.countDown()
            }, Handler(Looper.getMainLooper()))
            latch.await(900, TimeUnit.MILLISECONDS)
        } catch (_: Throwable) {
            bmp.recycle()
            return null
        }
        if (!ok) {
            bmp.recycle()
            return null
        }
        val baos = ByteArrayOutputStream()
        bmp.compress(Bitmap.CompressFormat.PNG, 90, baos)
        bmp.recycle()
        return baos.toByteArray()
    }

    private fun captureAndUploadScreen(trigger: String) {
        Thread {
            val png = capturePngBytesSync() ?: return@Thread
            try {
                val conn = URL("http://${ForgeService.BIND_ADDR}/api/diag/screen?trigger=$trigger")
                    .openConnection() as HttpURLConnection
                conn.requestMethod = "POST"
                conn.connectTimeout = 800
                conn.readTimeout = 800
                conn.doOutput = true
                conn.setRequestProperty("Content-Type", "image/png")
                conn.outputStream.use { it.write(png) }
                conn.responseCode
                conn.disconnect()
            } catch (_: Throwable) {}
        }.start()
    }

    private fun registerUIBridge(fg: Boolean) {
        if (uiBridgePort <= 0) return
        Thread {
            try {
                val body = JSONObject().apply {
                    put("ui_bridge_url", "http://127.0.0.1:$uiBridgePort")
                    put("foreground", fg)
                }.toString().toByteArray()
                val conn = URL("http://${ForgeService.BIND_ADDR}/api/diag/ui-state")
                    .openConnection() as HttpURLConnection
                conn.requestMethod = "POST"
                conn.connectTimeout = 600
                conn.readTimeout = 600
                conn.doOutput = true
                conn.setRequestProperty("Content-Type", "application/json")
                conn.outputStream.use { it.write(body) }
                conn.responseCode
                conn.disconnect()
            } catch (_: Throwable) {}
        }.start()
    }

    private fun postDiagLog(level: String, message: String) {
        Thread {
            try {
                val body = JSONObject().apply {
                    put("source", "kotlin")
                    put("level", level)
                    put("message", message)
                }.toString().toByteArray()
                val conn = URL("http://${ForgeService.BIND_ADDR}/api/diag/log")
                    .openConnection() as HttpURLConnection
                conn.requestMethod = "POST"
                conn.connectTimeout = 500
                conn.readTimeout = 500
                conn.doOutput = true
                conn.setRequestProperty("Content-Type", "application/json")
                conn.outputStream.use { it.write(body) }
                conn.responseCode
                conn.disconnect()
            } catch (_: Throwable) {}
        }.start()
    }

    private fun requestRuntimePermissions() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED
            ) {
                notifPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R && !Environment.isExternalStorageManager()) {
            try {
                val i = Intent(
                    Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION,
                    Uri.parse("package:$packageName")
                )
                startActivity(i)
            } catch (_: Throwable) {}
        }
    }

    private fun waitAndLoadUI() {
        Thread {
            for (attempt in 0 until 40) {
                try {
                    val conn = URL(ForgeService.HEALTH_URL).openConnection() as HttpURLConnection
                    conn.connectTimeout = 300
                    conn.readTimeout = 300
                    if (conn.responseCode == 200) {
                        runOnUiThread {
                            webView.loadUrl(ForgeService.UI_URL)
                        }
                        return@Thread
                    }
                } catch (_: Throwable) {}
                try {
                    Thread.sleep(200)
                } catch (_: InterruptedException) {
                    return@Thread
                }
            }
            runOnUiThread {
                webView.loadUrl(ForgeService.UI_URL)
            }
        }.start()
    }

    inner class BionicAndroidBridge {
        @JavascriptInterface
        fun appVersion(): String = BuildConfig.VERSION_NAME

        @JavascriptInterface
        fun hasAllFilesAccess(): Boolean =
            Build.VERSION.SDK_INT < Build.VERSION_CODES.R || Environment.isExternalStorageManager()

        @JavascriptInterface
        fun captureSnapshot(trigger: String) {
            webView.postDelayed({ captureAndUploadScreen(trigger.ifBlank { "js" }) }, 180)
        }

        @JavascriptInterface
        fun requestShizukuPermission(): Boolean {
            return try {
                if (!Shizuku.pingBinder()) return false
                if (Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED) return true
                Shizuku.requestPermission(4201)
                true
            } catch (_: Throwable) {
                false
            }
        }
    }
}
