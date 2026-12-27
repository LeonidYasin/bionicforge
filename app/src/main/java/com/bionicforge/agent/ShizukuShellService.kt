package com.bionicforge.agent

import org.json.JSONObject
import java.io.File
import java.util.concurrent.TimeUnit
import kotlin.system.exitProcess

class ShizukuShellService : IShizukuShellService.Stub() {

    override fun runCommand(cmd: String, timeoutSec: Int): String {
        val sec = timeoutSec.coerceIn(5, 300)
        return try {
            val pb = ProcessBuilder("/system/bin/sh", "-c", cmd)
            pb.redirectErrorStream(true)
            val p = pb.start()
            p.outputStream.close()

            val sb = StringBuilder()
            val readerThread = Thread {
                p.inputStream.bufferedReader().use { br ->
                    val buf = CharArray(4096)
                    var n: Int
                    while (br.read(buf).also { n = it } != -1) {
                        if (sb.length < 32768) {
                            val remain = 32768 - sb.length
                            sb.append(buf, 0, minOf(n, remain))
                        }
                    }
                }
            }
            readerThread.start()
            val finished = p.waitFor(sec.toLong(), TimeUnit.SECONDS)
            if (!finished) {
                p.destroyForcibly()
            }
            readerThread.join(1000)
            val code = if (finished) p.exitValue() else -1
            JSONObject().apply {
                put("ok", finished && code == 0)
                put("exit_code", code)
                put("timed_out", !finished)
                put("output", sb.toString())
            }.toString()
        } catch (t: Throwable) {
            JSONObject().apply {
                put("ok", false)
                put("exit_code", -1)
                put("output", "Shizuku exec error: ${t.message}")
            }.toString()
        }
    }

    override fun installApk(apkPath: String): String {
        val f = File(apkPath)
        if (!f.exists() || !f.isFile) {
            return JSONObject().apply {
                put("ok", false)
                put("exit_code", -1)
                put("output", "APK not found: $apkPath")
            }.toString()
        }
        val quoted = "'" + apkPath.replace("'", "'\\''") + "'"
        return runCommand("pm install -r -t $quoted", 120)
    }

    override fun destroy() {
        exitProcess(0)
    }
}
