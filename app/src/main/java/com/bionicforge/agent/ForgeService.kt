package com.bionicforge.agent

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.util.Log
import androidx.core.app.NotificationCompat
import java.io.File
import java.util.concurrent.atomic.AtomicBoolean

class ForgeService : Service() {
    companion object {
        private const val TAG = "ForgeService"
        private const val CHANNEL_ID = "bionicforge_engine"
        private const val NOTIF_ID = 1001
        const val BIND_ADDR = "127.0.0.1:8790"
        const val HEALTH_URL = "http://127.0.0.1:8790/health"
        const val UI_URL = "http://127.0.0.1:8790/"
    }

    private var process: Process? = null
    private var wakeLock: PowerManager.WakeLock? = null
    private var shizukuBridge: ShizukuBridge? = null
    private val stopping = AtomicBoolean(false)

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        createChannel()
        val notif = buildNotification()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIF_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else {
            startForeground(NOTIF_ID, notif)
        }
        acquireWakeLock()
        shizukuBridge = ShizukuBridge(this).apply { start() }
        startEngineLoop()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        return START_STICKY
    }

    private fun acquireWakeLock() {
        try {
            val pm = getSystemService(POWER_SERVICE) as PowerManager
            wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "BionicForge::EngineWake").apply {
                setReferenceCounted(false)
                acquire(60 * 60 * 1000L)
            }
        } catch (t: Throwable) {
            Log.w(TAG, "WakeLock skipped: ${t.message}")
        }
    }

    private fun ensureEmbeddedSDK(dataDir: File): File {
        val sdkDir = File(dataDir, "sdk").apply { mkdirs() }
        val verFile = File(sdkDir, "sdk_version.txt")
        val targetVer = try {
            assets.open("sdk/sdk_version.txt").bufferedReader().use { it.readText().trim() }
        } catch (_: Throwable) {
            ""
        }
        val curVer = if (verFile.exists()) verFile.readText().trim() else ""
        if (targetVer.isNotEmpty() && curVer == targetVer && File(sdkDir, "android.jar").exists()) {
            return sdkDir
        }
        val items = assets.list("sdk") ?: emptyArray()
        for (name in items) {
            if (name == "sdk_version.txt") continue
            val out = File(sdkDir, name)
            if (out.exists() && !out.canWrite()) {
                out.setWritable(true)
            }
            assets.open("sdk/$name").use { inp ->
                out.outputStream().use { fout -> inp.copyTo(fout) }
            }
            if (name.endsWith(".jar") || name.endsWith(".dex")) {
                out.setWritable(false, false)
            }
        }
        if (targetVer.isNotEmpty()) {
            if (verFile.exists() && !verFile.canWrite()) verFile.setWritable(true)
            verFile.writeText(targetVer)
        }
        Log.i(TAG, "Extracted embedded Android SDK v$targetVer to ${sdkDir.absolutePath}")
        return sdkDir
    }

    private fun startEngineLoop() {
        Thread {
            while (!stopping.get()) {
                try {
                    val exe = File(applicationInfo.nativeLibraryDir, "libbionicforge.so")
                    val dataDir = File(filesDir, "bionicforge").apply { mkdirs() }
                    val sdkDir = ensureEmbeddedSDK(dataDir)
                    val defaultWs = "/storage/emulated/0/AntigravityWorkspace"
                    val ws = if (File(defaultWs).exists()) defaultWs else filesDir.absolutePath

                    val pb = ProcessBuilder(
                        exe.absolutePath,
                        "serve",
                        "--data-dir", dataDir.absolutePath,
                        "--bind", BIND_ADDR,
                        "--workspace", ws,
                        "--variant", BuildConfig.BUILD_TYPE
                    )
                    pb.redirectErrorStream(true)
                    val env = pb.environment()
                    env["HOME"] = filesDir.absolutePath
                    env["TMPDIR"] = cacheDir.absolutePath
                    env["BIONICFORGE_NATIVE_DIR"] = applicationInfo.nativeLibraryDir
                    env["BIONICFORGE_SDK_DIR"] = sdkDir.absolutePath
                    try {
                        val pi = packageManager.getPackageInfo(packageName, 0)
                        val code = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) pi.longVersionCode else pi.versionCode.toLong()
                        env["BIONICFORGE_INSTALLED_VERSION"] = "$code:${pi.versionName ?: ""}"
                        val prefs = getSharedPreferences("bionicforge_runtime", MODE_PRIVATE)
                        if (prefs.getLong("apk_update_time", 0L) != pi.lastUpdateTime) {
                            val staleOverride = File(dataDir, "web_override")
                            if (staleOverride.exists()) {
                                staleOverride.deleteRecursively()
                                Log.i(TAG, "Cleared stale web_override after APK update to $code")
                            }
                            prefs.edit().putLong("apk_update_time", pi.lastUpdateTime).apply()
                        }
                    } catch (t: Throwable) {
                        Log.w(TAG, "Could not read installed version: ${t.message}")
                    }
                    shizukuBridge?.let { sb ->
                        if (sb.port > 0) {
                            env["BIONICFORGE_SHIZUKU_URL"] = "http://127.0.0.1:${sb.port}"
                            env["BIONICFORGE_SHIZUKU_TOKEN"] = sb.token
                        }
                    }

                    val p = pb.start()
                    process = p
                    p.inputStream.bufferedReader().useLines { lines ->
                        lines.forEach { Log.i(TAG, it) }
                    }
                    val exit = p.waitFor()
                    Log.w(TAG, "Engine exited with code $exit")
                } catch (t: Throwable) {
                    Log.e(TAG, "Engine error", t)
                }
                if (!stopping.get()) {
                    try {
                        Thread.sleep(1500)
                    } catch (_: InterruptedException) {
                        break
                    }
                }
            }
        }.apply {
            name = "BionicForgeProcessThread"
            isDaemon = true
            start()
        }
    }

    private fun createChannel() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val nm = getSystemService(NotificationManager::class.java)
            val ch = NotificationChannel(
                CHANNEL_ID,
                getString(R.string.notif_channel_name),
                NotificationManager.IMPORTANCE_LOW
            )
            nm.createNotificationChannel(ch)
        }
    }

    private fun buildNotification(): Notification {
        val pi = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.stat_notify_sync_noanim)
            .setContentTitle(getString(R.string.app_name))
            .setContentText(getString(R.string.notif_running))
            .setContentIntent(pi)
            .setOngoing(true)
            .build()
    }

    override fun onDestroy() {
        stopping.set(true)
        try {
            shizukuBridge?.stop()
        } catch (_: Throwable) {}
        try {
            process?.destroy()
        } catch (_: Throwable) {}
        try {
            if (wakeLock?.isHeld == true) wakeLock?.release()
        } catch (_: Throwable) {}
        super.onDestroy()
    }
}
