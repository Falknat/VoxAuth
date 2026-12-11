package vwv

import android.net.LocalServerSocket
import android.net.LocalSocket
import android.os.ParcelFileDescriptor
import android.os.Process
import android.system.Os
import org.json.JSONObject
import java.io.FileDescriptor
import java.security.SecureRandom
import java.util.concurrent.CopyOnWriteArraySet
import java.util.concurrent.Executors

/** Отказ на запрос канала: код уходит программе как есть. */
internal class ControlError(val code: String) : Exception(code)

/**
 * Канал между прокладкой и нативной программой (Native): unix-сокет в
 * абстрактном пространстве имён, по строке JSON на сообщение. Имя случайное на
 * каждый запуск, а подключившийся сверяется по uid: абстрактные сокеты видны
 * всем приложениям телефона, а говорить с прокладкой можно только своему.
 *
 * Запрос { id, op, …поля } → ответ { id, ok, error?, …поля }. Дескриптор (TUN
 * у vpn.start, канал звука у mic.start) едет в том же ответе через SCM_RIGHTS,
 * в ответе — "fd": true.
 * События без id: { event, … } — например { event: "vpn.stopped", reason }.
 * Go-сторона — пакет vwebview/native.
 */
internal object Control {

    private val peers = CopyOnWriteArraySet<Peer>()
    // vpn.start ждёт службу секунды — остальные запросы не должны стоять за ним.
    private val work = Executors.newCachedThreadPool()

    /** Поднять канал. Возвращает имя для VWV_CONTROL или null, если не вышло. */
    fun start(app: App): String? {
        val name = "vwv." + app.packageName + "." + random()
        val server = runCatching { LocalServerSocket(name) }.getOrElse {
            Log.error("канал программы не открыт: ${it.message}")
            return null
        }
        Thread({ accept(app, server) }, "vwv-control").apply { isDaemon = true }.start()
        return name
    }

    /** Событие всем подключённым программам. */
    fun emit(event: JSONObject) {
        peers.forEach { it.send(event) }
    }

    private fun accept(app: App, server: LocalServerSocket) {
        while (true) {
            val sock = runCatching { server.accept() }.getOrElse {
                Log.error("канал программы: ${it.message}")
                return
            }
            val uid = runCatching { sock.peerCredentials.uid }.getOrDefault(-1)
            if (uid != Process.myUid()) {
                Log.warn("канал программы: чужой uid $uid — отказ")
                runCatching { sock.close() }
                continue
            }
            val peer = Peer(sock)
            peers.add(peer)
            Thread({ serve(app, peer) }, "vwv-control-peer").apply { isDaemon = true }.start()
        }
    }

    private fun serve(app: App, peer: Peer) {
        try {
            peer.sock.inputStream.bufferedReader().useLines { lines ->
                lines.forEach { line ->
                    val req = runCatching { JSONObject(line) }.getOrNull() ?: return@forEach
                    // дескриптор запроса — здесь же, до следующего чтения: система отдаёт только
                    // последний пришедший набор (программа шлёт protect по одному)
                    val fds = if (req.optString("op") == "protect") peer.sock.ancillaryFileDescriptors else null
                    work.execute { answer(app, peer, req, fds) }
                }
            }
        } catch (e: Exception) {
            Log.warn("канал программы закрыт: ${e.message}")
        } finally {
            peers.remove(peer)
            runCatching { peer.sock.close() }
        }
    }

    private fun answer(app: App, peer: Peer, req: JSONObject, fds: Array<FileDescriptor>? = null) {
        val reply = JSONObject().put("id", req.optLong("id"))
        var fd: FileDescriptor? = null
        // свою копию отданного дескриптора — закрыть после отправки (канал микрофона:
        // иначе служба не узнает, что программа его закрыла)
        var handOff: ParcelFileDescriptor? = null
        try {
            when (val op = req.optString("op")) {
                "protect" -> {
                    val sock = fds?.firstOrNull() ?: throw ControlError("no_fd")
                    fds.drop(1).forEach { runCatching { Os.close(it) } }
                    if (!Vpn.protect(sock)) throw ControlError("protect_failed")
                }
                "vpn.start" -> {
                    fd = Vpn.start(app, req).fileDescriptor
                    reply.put("fd", true)
                }
                "vpn.stop" -> Vpn.stop()
                "mic.start" -> {
                    handOff = Mic.start(app, req)
                    fd = handOff.fileDescriptor
                    reply.put("fd", true)
                }
                "mic.stop" -> Mic.stop()
                "mic.notify" -> Mic.notify(app, req)
                "mic.beep" -> Mic.beep(req.optString("kind"))
                "mic.play" -> Mic.play(req.optString("path"))
                "mic.hush" -> Mic.hush()
                "mic.state" -> reply.put("active", Mic.active())
                "vpn.state" -> reply.put("active", Vpn.active()).put("prepared", Vpn.prepared(app))
                "apps" -> reply.put("apps", Apps.list(app))
                "icon" -> reply.put("png", Apps.icon(app, req.optString("app"), req.optInt("size", Apps.ICON_SIZE)))
                "owner" -> Apps.owner(app, req).let { reply.put("uid", it.first).put("packages", it.second) }
                else -> throw ControlError("unknown_op:$op")
            }
            reply.put("ok", true)
        } catch (e: ControlError) {
            reply.put("ok", false).put("error", e.code)
        } catch (e: Exception) {
            Log.error("канал программы: ${req.optString("op")}: ${e.message}")
            reply.put("ok", false).put("error", "failed")
        }
        peer.send(reply, fd)
        runCatching { handOff?.close() }
    }

    private fun random(): String {
        val bytes = ByteArray(12)
        SecureRandom().nextBytes(bytes)
        return bytes.joinToString("") { "%02x".format(it) }
    }

    private class Peer(val sock: LocalSocket) {
        /** Одна запись на сообщение: дескриптор уходит с первым её байтом. */
        fun send(msg: JSONObject, fd: FileDescriptor? = null) {
            synchronized(this) {
                runCatching {
                    if (fd != null) sock.setFileDescriptorsForSend(arrayOf(fd))
                    sock.outputStream.write((msg.toString() + "\n").toByteArray())
                    sock.outputStream.flush()
                }.onFailure { Log.warn("канал программы: не отправить: ${it.message}") }
                if (fd != null) runCatching { sock.setFileDescriptorsForSend(null) }
            }
        }
    }
}
