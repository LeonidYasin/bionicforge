package com.bionicforge.agent

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.PackageManager
import android.os.Build
import android.os.IBinder
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.content.FileProvider
import org.json.JSONObject
import rikka.shizuku.Shizuku
import java.io.BufferedReader
import java.io.File
import java.io.InputStreamReader
import java.net.InetAddress
import java.net.ServerSocket
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

class ShizukuBridge(private val ctx: Context) {
    companion object {
        private const val TAG = "ShizukuBridge"
        private const val REQ_CODE_SHIZUKU = 4201
        private const val ALERTS_CHANNEL_ID = "bionicforge_alerts"
    }

    val token: String = UUID.randomUUID().toString().replace("-", "")
    var port: Int = 0
        private set

    private var serverSocket: ServerSocket? = null
    @Volatile
    private var userService: IShizukuShellService? = null
    @Volatile
    private var bindingInFlight = false
    private val notifSeq = AtomicInteger(2000)

    private val userServiceArgs = Shizuku.UserServiceArgs(
        ComponentName(ctx.packageName, ShizukuShellService::class.java.name)
    )
        .daemon(false)
        .processNameSuffix("shizuku_shell")
        .debuggable(BuildConfig.DEBUG)
        .version(BuildConfig.VERSION_CODE)

    private val serviceConn = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName?, service: IBinder?) {
            bindingInFlight = false
            userService = IShizukuShellService.Stub.asInterface(service)
            Log.i(TAG, "Shizuku UserService connected")
        }

        override fun onServiceDisconnected(name: ComponentName?) {
            bindingInFlight = false
            userService = null
            Log.w(TAG, "Shizuku UserService disconnected")
        }
    }

    private val binderListener = Shizuku.OnBinderReceivedListener {
        Log.i(TAG, "Shizuku binder received")
        ensureBound()
    }

    private val deadListener = Shizuku.OnBinderDeadListener {
        Log.w(TAG, "Shizuku binder dead")
        userService = null
        bindingInFlight = false
    }

    private val permListener = Shizuku.OnRequestPermissionResultListener { requestCode, grantResult ->
        if (requestCode == REQ_CODE_SHIZUKU && grantResult == PackageManager.PERMISSION_GRANTED) {
            Log.i(TAG, "Shizuku permission granted")
            ensureBound()
        }
    }

    fun start() {
        createAlertChannel()
        try {
            Shizuku.addBinderReceivedListenerSticky(binderListener)
            Shizuku.addBinderDeadListener(deadListener)
            Shizuku.addRequestPermissionResultListener(permListener)
        } catch (t: Throwable) {
            Log.w(TAG, "Shizuku listener init warning: ${t.message}")
        }
        startHttpServer()
        ensureBound()
    }

    fun stop() {
        try {
            Shizuku.removeBinderReceivedListener(binderListener)
            Shizuku.removeBinderDeadListener(deadListener)
            Shizuku.removeRequestPermissionResultListener(permListener)
            if (userService != null) {
                Shizuku.unbindUserService(userServiceArgs, serviceConn, true)
            }
        } catch (_: Throwable) {}
        try {
            serverSocket?.close()
        } catch (_: Throwable) {}
    }

    fun status(): JSONObject {
        val available = try {
            Shizuku.pingBinder()
        } catch (_: Throwable) {
            false
        }
        val granted = if (available) {
            try {
                Shizuku.checkSelfPermission() == PackageManager.PERMISSION_GRANTED
            } catch (_: Throwable) {
                false
            }
        } else {
            false
        }
        val uid = if (available) {
            try {
                Shizuku.getUid()
            } catch (_: Throwable) {
                -1
            }
        } else {
            -1
        }
        if (available && granted && userService == null) {
            ensureBound()
        }
        val bound = userService != null
        val detail = when {
            !available -> "Shizuku не запущен (откройте приложение Shizuku)"
            !granted -> "Требуется разрешение Shizuku"
            !bound -> "Подключение службы Shizuku…"
            else -> "Shizuku активен (uid=$uid)"
        }
        return JSONObject().apply {
            put("available", available)
            put("granted", granted)
            put("bound", bound)
            put("uid", uid)
            put("detail", detail)
        }
    }

    fun requestPermission(): JSONObject {
        val st = status()
        if (!st.optBoolean("available")) {
            return st
        }
        if (!st.optBoolean("granted")) {
            try {
                Shizuku.requestPermission(REQ_CODE_SHIZUKU)
            } catch (t: Throwable) {
                st.put("error", t.message ?: "requestPermission failed")
            }
        } else {
            ensureBound()
        }
        return status()
    }

    @Synchronized
    private fun ensureBound() {
        try {
            if (!Shizuku.pingBinder()) return
            if (Shizuku.checkSelfPermission() != PackageManager.PERMISSION_GRANTED) return
            if (userService != null || bindingInFlight) return
            bindingInFlight = true
            Shizuku.bindUserService(userServiceArgs, serviceConn)
        } catch (t: Throwable) {
            bindingInFlight = false
            Log.w(TAG, "bindUserService warning: ${t.message}")
        }
    }

    private fun awaitService(waitMs: Long = 2500): IShizukuShellService? {
        userService?.let { return it }
        ensureBound()
        val deadline = System.currentTimeMillis() + waitMs
        while (System.currentTimeMillis() < deadline) {
            userService?.let { return it }
            Thread.sleep(50)
        }
        return userService
    }

    fun exec(cmd: String, timeoutSec: Int): String {
        val st = status()
        if (!st.optBoolean("available")) {
            return JSONObject().apply {
                put("ok", false)
                put("output", "Shizuku service is not running. Start Shizuku app on the phone first.")
            }.toString()
        }
        if (!st.optBoolean("granted")) {
            return JSONObject().apply {
                put("ok", false)
                put("output", "Shizuku permission not granted. Open BionicForge Nodes -> Shizuku Allow.")
            }.toString()
        }
        val svc = awaitService() ?: return JSONObject().apply {
            put("ok", false)
            put("output", "Failed to bind Shizuku UserService.")
        }.toString()
        return try {
            svc.runCommand(cmd, timeoutSec)
        } catch (t: Throwable) {
            userService = null
            JSONObject().apply {
                put("ok", false)
                put("output", "Shizuku call failed: ${t.message}")
            }.toString()
        }
    }

    fun installApk(apkPath: String): String {
        val st = status()
        if (!st.optBoolean("available") || !st.optBoolean("granted")) {
            return installApkIntent(apkPath)
        }
        val svc = awaitService() ?: return installApkIntent(apkPath)
        return try {
            svc.installApk(apkPath)
        } catch (t: Throwable) {
            userService = null
            JSONObject().apply {
                put("ok", false)
                put("output", "Shizuku install failed: ${t.message}")
            }.toString()
        }
    }

    fun installApkIntent(apkPath: String): String {
        val clean = apkPath.trim()
        val f = File(clean)
        if (clean.isEmpty() || !f.exists() || !f.isFile) {
            return JSONObject().apply {
                put("ok", false)
                put("exit_code", 1)
                put("output", "APK file not found: $clean")
            }.toString()
        }
        return try {
            val uri = FileProvider.getUriForFile(ctx, "${ctx.packageName}.fileprovider", f)
            val intent = Intent(Intent.ACTION_VIEW).apply {
                setDataAndType(uri, "application/vnd.android.package-archive")
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_GRANT_READ_URI_PERMISSION)
            }
            ctx.startActivity(intent)
            JSONObject().apply {
                put("ok", true)
                put("exit_code", 0)
                put("intent_launched", true)
                put("output", "Opened Android system APK installer for $clean")
            }.toString()
        } catch (t: Throwable) {
            JSONObject().apply {
                put("ok", false)
                put("exit_code", 1)
                put("output", "APK installer Intent failed: ${t.message}")
            }.toString()
        }
    }

    private fun postNotification(title: String, message: String) {
        try {
            val nm = ctx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            val pi = PendingIntent.getActivity(
                ctx,
                0,
                Intent(ctx, MainActivity::class.java),
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )
            val n = NotificationCompat.Builder(ctx, ALERTS_CHANNEL_ID)
                .setSmallIcon(android.R.drawable.stat_sys_download_done)
                .setContentTitle(title.ifBlank { "BionicForge" })
                .setContentText(message)
                .setStyle(NotificationCompat.BigTextStyle().bigText(message))
                .setContentIntent(pi)
                .setAutoCancel(true)
                .build()
            nm.notify(notifSeq.incrementAndGet(), n)
        } catch (t: Throwable) {
            Log.w(TAG, "postNotification failed: ${t.message}")
        }
    }

    private fun createAlertChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val nm = ctx.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            val ch = NotificationChannel(
                ALERTS_CHANNEL_ID,
                "BionicForge Tasks & Alerts",
                NotificationManager.IMPORTANCE_DEFAULT
            )
            nm.createNotificationChannel(ch)
        }
    }

    private fun startHttpServer() {
        try {
            val ss = ServerSocket(0, 16, InetAddress.getByName("127.0.0.1"))
            serverSocket = ss
            port = ss.localPort
        } catch (t: Throwable) {
            Log.e(TAG, "Failed to start ShizukuBridge HTTP", t)
            return
        }
        Thread {
            val ss = serverSocket ?: return@Thread
            while (!ss.isClosed) {
                val sock = try {
                    ss.accept()
                } catch (_: Throwable) {
                    break
                }
                Thread {
                    handleClient(sock)
                }.start()
            }
        }.apply {
            name = "BionicShizukuHTTP"
            isDaemon = true
            start()
        }
    }

    private fun handleClient(sock: java.net.Socket) {
        sock.use { s ->
            s.soTimeout = 130_000
            val inp = s.getInputStream()
            val out = s.getOutputStream()
            val br = BufferedReader(InputStreamReader(inp, Charsets.UTF_8))
            val reqLine = br.readLine() ?: return
            val parts = reqLine.split(" ")
            val method = parts.getOrNull(0) ?: ""
            val path = parts.getOrNull(1) ?: ""

            var contentLength = 0
            var auth = ""
            while (true) {
                val line = br.readLine() ?: break
                if (line.isEmpty()) break
                val idx = line.indexOf(':')
                if (idx > 0) {
                    val k = line.substring(0, idx).trim().lowercase()
                    val v = line.substring(idx + 1).trim()
                    if (k == "content-length") contentLength = v.toIntOrNull() ?: 0
                    if (k == "x-bridge-token") auth = v
                }
            }

            if (auth != token) {
                val err = """{"ok":false,"error":"unauthorized"}""".toByteArray()
                out.write("HTTP/1.1 401 Unauthorized\r\nContent-Type: application/json\r\nContent-Length: ${err.size}\r\nConnection: close\r\n\r\n".toByteArray())
                out.write(err)
                out.flush()
                return
            }

            val bodyChars = if (contentLength > 0 && contentLength < 1_048_576) {
                val buf = CharArray(contentLength)
                var read = 0
                while (read < contentLength) {
                    val n = br.read(buf, read, contentLength - read)
                    if (n <= 0) break
                    read += n
                }
                String(buf, 0, read)
            } else ""

            val respJson: String = when {
                method == "GET" && path == "/shizuku/status" -> status().toString()
                method == "POST" && path == "/shizuku/permission" -> requestPermission().toString()
                method == "POST" && path == "/shizuku/exec" -> {
                    val j = JSONObject(bodyChars.ifBlank { "{}" })
                    exec(j.optString("command"), j.optInt("timeout_sec", 60))
                }
                method == "POST" && path == "/shizuku/install" -> {
                    val j = JSONObject(bodyChars.ifBlank { "{}" })
                    installApk(j.optString("apk_path"))
                }
                method == "POST" && path == "/apk/install-intent" -> {
                    val j = JSONObject(bodyChars.ifBlank { "{}" })
                    installApkIntent(j.optString("apk_path"))
                }
                method == "POST" && path == "/notify" -> {
                    val j = JSONObject(bodyChars.ifBlank { "{}" })
                    postNotification(j.optString("title", "BionicForge"), j.optString("message", ""))
                    """{"ok":true}"""
                }
                else -> """{"ok":false,"error":"not found"}"""
            }

            val bytes = respJson.toByteArray(Charsets.UTF_8)
            out.write("HTTP/1.1 200 OK\r\nContent-Type: application/json; charset=utf-8\r\nContent-Length: ${bytes.size}\r\nConnection: close\r\n\r\n".toByteArray())
            out.write(bytes)
            out.flush()
        }
    }
}
