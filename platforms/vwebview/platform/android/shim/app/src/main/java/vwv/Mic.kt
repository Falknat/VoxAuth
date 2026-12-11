package vwv

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRecord
import android.media.ToneGenerator
import android.media.MediaRecorder
import android.os.Build
import android.os.IBinder
import android.os.ParcelFileDescriptor
import org.json.JSONObject
import java.io.FileOutputStream
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

/**
 * Служба микрофона (возможность listen в app.json): слушает в фоне и отдаёт звук
 * нативной программе. Программа просит mic.start (Control) и получает дескриптор
 * канала для чтения: PCM 16 бит, моно, little-endian, частота из запроса. Служба —
 * переднего плана с типом microphone и строкой в шторке: иначе Android 11+ не даёт
 * записывать звук в фоне.
 *
 * Поля mic.start:
 *   rate   — частота, по умолчанию 16000;
 *   source — "voice" (VOICE_RECOGNITION, по умолчанию: без шумоподавления звонка,
 *            лучше для распознавания) или "mic";
 *   title, text — строка в шторке.
 * mic.notify { title, text } меняет строку, mic.beep { kind } — короткий сигнал,
 * mic.play { path } — файл в очередь на проигрывание (ответ голосом; после проигрывания
 * удаляется, очередь опустела — событие mic.played), mic.hush — замолчать,
 * mic.stop останавливает. Канал закрылся
 * со стороны программы — служба останавливается сама. Событие { event: "mic.stopped" }.
 *
 * Запустить службу микрофона Android 14+ даёт, только пока приложение на экране
 * (или из уже работающей службы микрофона): из фона ответ "background".
 */
class Mic : Service() {

    @Volatile
    private var running = false
    private var worker: Thread? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        instance = this
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val notification = notification(this, title, text)
        val ok = runCatching {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                startForeground(ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE)
            } else {
                startForeground(ID, notification)
            }
        }.onFailure { Log.error("микрофон: не перейти на передний план: ${it.message}") }.isSuccess
        if (!ok) {
            started.complete(false)
            stopSelf()
            return START_NOT_STICKY
        }
        val out = pending ?: run {
            started.complete(false)
            stopSelf()
            return START_NOT_STICKY
        }
        pending = null
        record(out)
        started.complete(true)
        return START_NOT_STICKY
    }

    private fun record(out: ParcelFileDescriptor) {
        stopRecording()
        running = true
        worker = Thread({
            val rate = sampleRate
            val chunk = rate / 10
            val min = AudioRecord.getMinBufferSize(rate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT)
            val rec = runCatching {
                AudioRecord(audioSource, rate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT, maxOf(min, chunk * 2 * 4))
            }.getOrNull()
            if (rec == null || rec.state != AudioRecord.STATE_INITIALIZED) {
                Log.error("микрофон: AudioRecord не открылся")
                runCatching { rec?.release() }
                runCatching { out.close() }
                finish("failed")
                return@Thread
            }
            Log.info("микрофон: запись $rate Гц")
            val samples = ShortArray(chunk)
            val bytes = ByteArray(chunk * 2)
            var reason = "stopped"
            FileOutputStream(out.fileDescriptor).use { stream ->
                try {
                    rec.startRecording()
                    while (running) {
                        val n = rec.read(samples, 0, chunk)
                        if (n <= 0) continue
                        for (i in 0 until n) {
                            val v = samples[i].toInt()
                            bytes[2 * i] = v.toByte()
                            bytes[2 * i + 1] = (v shr 8).toByte()
                        }
                        stream.write(bytes, 0, n * 2)
                    }
                } catch (e: Exception) {
                    // программа закрыла канал или вышла
                    reason = "closed"
                } finally {
                    runCatching { rec.stop() }
                    rec.release()
                    runCatching { out.close() }
                }
            }
            if (running) finish(reason)
        }, "vwv-mic").apply { isDaemon = true }.also { it.start() }
    }

    private fun stopRecording() {
        running = false
        worker?.join(1000)
        worker = null
    }

    private fun finish(reason: String) {
        running = false
        Log.info("микрофон: остановлен ($reason)")
        Control.emit(JSONObject().put("event", "mic.stopped").put("reason", reason))
        runCatching { stopForeground(STOP_FOREGROUND_REMOVE) }
        stopSelf()
    }

    override fun onDestroy() {
        stopRecording()
        if (instance === this) {
            instance = null
            started = CompletableFuture()
        }
        super.onDestroy()
    }

    companion object {
        private const val ID = 3
        private const val CHANNEL = "vwv.mic"
        private const val START_TIMEOUT_S = 10L

        @Volatile
        private var instance: Mic? = null

        @Volatile
        private var started = CompletableFuture<Boolean>()

        @Volatile
        private var pending: ParcelFileDescriptor? = null

        @Volatile
        private var sampleRate = 16000

        @Volatile
        private var audioSource = MediaRecorder.AudioSource.VOICE_RECOGNITION

        @Volatile
        private var title = ""

        @Volatile
        private var text = ""

        fun active(): Boolean = instance?.running ?: false

        /** Поднять запись; вернуть конец канала для чтения. Зовётся не из главного потока. */
        internal fun start(app: App, spec: JSONObject): ParcelFileDescriptor {
            if (app.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                throw ControlError("denied")
            }
            sampleRate = spec.optInt("rate", 16000).coerceIn(8000, 48000)
            audioSource = if (spec.optString("source") == "mic") MediaRecorder.AudioSource.MIC else MediaRecorder.AudioSource.VOICE_RECOGNITION
            title = spec.optString("title")
            text = spec.optString("text")
            val (read, write) = ParcelFileDescriptor.createPipe().let { it[0] to it[1] }
            pending = write
            started = CompletableFuture()
            val ok = runCatching {
                val intent = Intent(app, Mic::class.java)
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) app.startForegroundService(intent) else app.startService(intent)
            }.isSuccess && runCatching { started.get(START_TIMEOUT_S, TimeUnit.SECONDS) }.getOrDefault(false)
            if (!ok) {
                pending = null
                runCatching { read.close() }
                runCatching { write.close() }
                throw ControlError("background")
            }
            return read
        }

        fun stop() {
            val svc = instance ?: return
            svc.finish("stopped")
        }

        private val beeper by lazy {
            runCatching { ToneGenerator(AudioManager.STREAM_NOTIFICATION, 80) }.getOrNull()
        }

        /**
         * Короткий сигнал: wake — услышано имя, send — команда отправлена, cancel — отменено,
         * error — ошибка. Громкость и беззвучный режим — как у уведомлений.
         */
        fun beep(kind: String) {
            val (tone, ms) = when (kind) {
                "send" -> ToneGenerator.TONE_PROP_ACK to 200
                "cancel" -> ToneGenerator.TONE_PROP_NACK to 200
                "error" -> ToneGenerator.TONE_SUP_ERROR to 400
                else -> ToneGenerator.TONE_PROP_BEEP to 120
            }
            runCatching { beeper?.startTone(tone, ms) }
        }

        // Очередь ответов голосом: файлы по одному, после проигрывания удаляются.
        private val queue = java.util.concurrent.LinkedBlockingQueue<String>()
        private val playLock = Object()

        @Volatile
        private var player: android.media.MediaPlayer? = null

        // ожидание конца текущего файла: hush отпускает его сразу (stop() не зовёт onCompletion)
        @Volatile
        private var playing: java.util.concurrent.CountDownLatch? = null

        @Volatile
        private var generation = 0

        private val playerThread by lazy {
            Thread({
                while (true) {
                    val path = queue.take()
                    val gen = generation
                    val done = java.util.concurrent.CountDownLatch(1)
                    val mp = runCatching {
                        android.media.MediaPlayer().apply {
                            setAudioAttributes(
                                android.media.AudioAttributes.Builder()
                                    // громкость медиа: у USAGE_ASSISTANT на многих телефонах своя, часто на нуле
                                    .setUsage(android.media.AudioAttributes.USAGE_MEDIA)
                                    .setContentType(android.media.AudioAttributes.CONTENT_TYPE_SPEECH)
                                    .build(),
                            )
                            setDataSource(path)
                            setOnCompletionListener { done.countDown() }
                            setOnErrorListener { _, _, _ -> done.countDown(); true }
                            prepare()
                        }
                    }.getOrNull()
                    if (mp == null) Log.error("ответ голосом: не открыть $path")
                    if (mp != null && gen == generation) {
                        Log.info("ответ голосом: играю ${java.io.File(path).name}")
                        synchronized(playLock) { player = mp; playing = done }
                        runCatching { mp.start() }.onFailure { done.countDown() }
                        done.await(10, TimeUnit.MINUTES)
                        synchronized(playLock) { player = null; playing = null }
                    }
                    runCatching { mp?.release() }
                    runCatching { java.io.File(path).delete() }
                    if (queue.isEmpty()) Control.emit(JSONObject().put("event", "mic.played"))
                }
            }, "vwv-player").apply { isDaemon = true; start() }
        }

        /** Поставить файл (wav, mp3, ogg) в очередь на проигрывание. */
        fun play(path: String) {
            if (path.isBlank()) throw ControlError("no_path")
            playerThread
            queue.put(path)
        }

        /** Замолчать: оборвать текущий файл и очистить очередь. */
        fun hush() {
            generation++
            val dropped = ArrayList<String>()
            queue.drainTo(dropped)
            dropped.forEach { runCatching { java.io.File(it).delete() } }
            synchronized(playLock) {
                runCatching { player?.stop() }
                playing?.countDown()
            }
        }

        /** Новая строка в шторке. */
        fun notify(app: App, spec: JSONObject) {
            if (spec.has("title")) title = spec.optString("title")
            if (spec.has("text")) text = spec.optString("text")
            val svc = instance ?: return
            svc.getSystemService(NotificationManager::class.java)?.notify(ID, notification(svc, title, text))
        }

        private fun notification(ctx: Context, title: String, text: String): Notification {
            val manager = ctx.getSystemService(NotificationManager::class.java)
            val label = ctx.packageManager.getApplicationLabel(ctx.applicationInfo).toString()
            if (manager?.getNotificationChannel(CHANNEL) == null) {
                runCatching {
                    manager?.createNotificationChannel(
                        NotificationChannel(CHANNEL, "$label: микрофон", NotificationManager.IMPORTANCE_LOW),
                    )
                }
            }
            val icon = ctx.resources.getIdentifier("ic_notification", "drawable", ctx.packageName)
                .takeIf { it != 0 } ?: ctx.applicationInfo.icon
            val open = PendingIntent.getActivity(
                ctx, ID, Intent(ctx, Main::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
            return Notification.Builder(ctx, CHANNEL)
                .setContentTitle(title.ifBlank { label })
                .setContentText(text.ifBlank { "Слушаю" })
                .setStyle(Notification.BigTextStyle().bigText(text.ifBlank { "Слушаю" }))
                .setSmallIcon(icon)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setContentIntent(open)
                .build()
        }
    }
}
