package vwv

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.Context
import android.content.pm.PackageManager
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.ImageFormat
import android.graphics.Matrix
import android.graphics.Outline
import android.graphics.Paint
import android.graphics.Path
import android.graphics.Rect
import android.graphics.RectF
import android.graphics.SurfaceTexture
import android.hardware.camera2.CameraCaptureSession
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraDevice
import android.hardware.camera2.CameraManager
import android.hardware.camera2.CaptureRequest
import android.media.ImageReader
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.util.Size
import android.util.TypedValue
import android.view.Gravity
import android.view.HapticFeedbackConstants
import android.view.Surface
import android.view.TextureView
import android.view.View
import android.view.ViewOutlineProvider
import android.widget.FrameLayout
import android.widget.TextView
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.ReaderException
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import org.json.JSONObject
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min

/**
 * Сканер QR, как у системной камеры: Camera2 напрямую (поток кадров, непрерывный автофокус)
 * и ZXing по яркости кадра. Ни ресурсов, ни записей в манифесте — только код, поэтому годится
 * прокладке.
 *
 * Два вида:
 *  - embed == null — на весь экран со своей рамкой, ✕, подписью и фонариком (top и bottom —
 *    отступы системных полос, px);
 *  - embed — WebView: только картинка камеры в прямоугольнике страницы (place). Рамку,
 *    подпись, фонарик рисует страница; фонарик включает torch().
 *
 * Код ищется только внутри рамки (в своём виде — нарисованной, во встроенном — frame из
 * place): QR, попавший в камеру мимо рамки, не считается.
 *
 * Ответ в done — JSON {text} или {error}, где error — canceled | denied | unavailable;
 * done зовётся один раз, в главном потоке.
 */
internal class Scan(
    private val activity: Activity,
    private val root: FrameLayout,
    private val accent: Int,
    private val top: Int,
    private val bottom: Int,
    private val hint: String,
    private val torchLabel: String,
    private val embed: View?,
    private val done: (String) -> Unit,
) {
    private val density = activity.resources.displayMetrics.density
    private val layer = FrameLayout(activity)
    private val holder = FrameLayout(activity)
    private val texture = TextureView(activity)
    private var torchButton: TextView? = null

    val embedded get() = embed != null

    private var cameraThread: HandlerThread? = null
    private var decodeThread: HandlerThread? = null
    private var camera: CameraDevice? = null
    private var session: CameraCaptureSession? = null
    private var reader: ImageReader? = null
    private var preview = Size(1920, 1080)
    private var analysis = Size(1920, 1080)
    private var sensor = 90
    private var flash = false
    private var afMode = CaptureRequest.CONTROL_AF_MODE_OFF

    // Рамка — доля видимой картинки (0..1); crop — она же в пикселях кадра распознавания
    private var area = RectF(0f, 0f, 1f, 1f)
    private var radius = 0f

    @Volatile
    private var crop: Rect? = null

    @Volatile
    private var torch = false

    @Volatile
    private var finished = false

    private val qr = QRCodeReader()
    private val hints = mapOf(
        DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE),
        DecodeHintType.TRY_HARDER to true,
        DecodeHintType.CHARACTER_SET to "UTF-8",
    )
    private var luma = ByteArray(0)
    private var frames = 0

    fun start() {
        if (activity.checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) {
            return finish(err("denied"))
        }
        val manager = activity.getSystemService(CameraManager::class.java) ?: return finish(err("unavailable"))
        val id = backCamera(manager) ?: return finish(err("unavailable"))
        val chars = runCatching { manager.getCameraCharacteristics(id) }.getOrNull() ?: return finish(err("unavailable"))
        val map = chars.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP) ?: return finish(err("unavailable"))
        analysis = pick(map.getOutputSizes(ImageFormat.YUV_420_888)) ?: return finish(err("unavailable"))
        preview = pick(map.getOutputSizes(SurfaceTexture::class.java)) ?: analysis
        sensor = chars.get(CameraCharacteristics.SENSOR_ORIENTATION) ?: 90
        val modes = chars.get(CameraCharacteristics.CONTROL_AF_AVAILABLE_MODES)?.toList().orEmpty()
        afMode = listOf(
            CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE,
            CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_VIDEO,
            CaptureRequest.CONTROL_AF_MODE_AUTO,
        ).firstOrNull { it in modes } ?: CaptureRequest.CONTROL_AF_MODE_OFF
        flash = chars.get(CameraCharacteristics.FLASH_INFO_AVAILABLE) == true

        cameraThread = HandlerThread("vwv-scan").apply { start() }
        decodeThread = HandlerThread("vwv-scan-decode").apply { start() }
        reader = ImageReader.newInstance(analysis.width, analysis.height, ImageFormat.YUV_420_888, 2).apply {
            setOnImageAvailableListener({ decode(it) }, Handler(decodeThread!!.looper))
        }

        if (embed != null) buildEmbedded() else buildLayer(flash && torchLabel.isNotEmpty())
        texture.surfaceTextureListener = object : TextureView.SurfaceTextureListener {
            override fun onSurfaceTextureAvailable(st: SurfaceTexture, w: Int, h: Int) {
                transform(w, h)
                open(manager, id, st)
            }

            override fun onSurfaceTextureSizeChanged(st: SurfaceTexture, w: Int, h: Int) = transform(w, h)
            override fun onSurfaceTextureDestroyed(st: SurfaceTexture) = true
            override fun onSurfaceTextureUpdated(st: SurfaceTexture) {}
        }
    }

    fun cancel() = finish(err("canceled"))

    /**
     * Встроенный вид. view — прямоугольник картинки, frame — рамка, где искать код (нет —
     * весь view): CSS-пиксели от угла области WebView. scale — devicePixelRatio, radius —
     * скругление углов view, CSS-пиксели. Сдвиг — переносом слоя, без перекладки: зовётся на
     * каждую прокрутку. Нулевой размер — скрыть.
     */
    fun place(r: JSONObject) {
        val web = embed ?: return
        if (finished) return
        val s = r.optDouble("scale", density.toDouble()).toFloat().takeIf { it > 0f } ?: density
        val v = r.optJSONObject("view") ?: JSONObject()
        val vx = v.optDouble("x", 0.0).toFloat()
        val vy = v.optDouble("y", 0.0).toFloat()
        val vw = v.optDouble("w", 0.0).toFloat()
        val vh = v.optDouble("h", 0.0).toFloat()
        val w = (vw * s).toInt()
        val h = (vh * s).toInt()

        (web.layoutParams as? FrameLayout.LayoutParams)?.let { wp ->
            val hp = holder.layoutParams as? FrameLayout.LayoutParams
            if (hp != null && (hp.leftMargin != wp.leftMargin || hp.topMargin != wp.topMargin ||
                    hp.rightMargin != wp.rightMargin || hp.bottomMargin != wp.bottomMargin)) {
                hp.setMargins(wp.leftMargin, wp.topMargin, wp.rightMargin, wp.bottomMargin)
                holder.layoutParams = hp
            }
        }
        if (w <= 0 || h <= 0) {
            layer.visibility = View.INVISIBLE
            return
        }

        val f = r.optJSONObject("frame")
        area = if (f == null) RectF(0f, 0f, 1f, 1f) else RectF(
            ((f.optDouble("x", 0.0).toFloat() - vx) / vw).coerceIn(0f, 1f),
            ((f.optDouble("y", 0.0).toFloat() - vy) / vh).coerceIn(0f, 1f),
            ((f.optDouble("x", 0.0).toFloat() + f.optDouble("w", 0.0).toFloat() - vx) / vw).coerceIn(0f, 1f),
            ((f.optDouble("y", 0.0).toFloat() + f.optDouble("h", 0.0).toFloat() - vy) / vh).coerceIn(0f, 1f),
        ).takeIf { it.width() > 0f && it.height() > 0f } ?: RectF(0f, 0f, 1f, 1f)

        val rad = r.optDouble("radius", 0.0).toFloat().coerceAtLeast(0f) * s
        if (rad != radius) {
            radius = rad
            layer.invalidateOutline()
        }

        val lp = layer.layoutParams
        if (lp != null && (lp.width != w || lp.height != h)) {
            lp.width = w
            lp.height = h
            layer.layoutParams = lp
        } else {
            updateCrop(w, h)
        }
        layer.translationX = vx * s
        layer.translationY = vy * s
        layer.visibility = View.VISIBLE
    }

    /** Фонарик; false — у камеры его нет или сканер уже закрыт. */
    fun torch(on: Boolean): Boolean {
        if (!flash || finished) return false
        setTorch(on)
        return true
    }

    /** Самый крупный кадр не больше 1920×1080 и ближе всего к 16:9: плотному QR нужны пиксели. */
    private fun pick(sizes: Array<Size>?): Size? {
        val fit = sizes.orEmpty().filter { it.width * it.height <= 1920 * 1080 && it.width >= 640 }
        val wide = fit.filter { abs(it.width.toFloat() / it.height - 16f / 9f) < 0.05f }
        return wide.ifEmpty { fit }.maxByOrNull { it.width * it.height } ?: sizes?.minByOrNull { it.width * it.height }
    }

    @SuppressLint("MissingPermission")
    private fun open(manager: CameraManager, id: String, st: SurfaceTexture) {
        val handler = Handler(cameraThread?.looper ?: return)
        runCatching {
            manager.openCamera(id, object : CameraDevice.StateCallback() {
                override fun onOpened(device: CameraDevice) {
                    if (finished) return device.close()
                    camera = device
                    startSession(device, st, handler)
                }

                override fun onDisconnected(device: CameraDevice) {
                    device.close()
                    finish(err("unavailable"))
                }

                override fun onError(device: CameraDevice, error: Int) {
                    Log.warn("камера сканера: ошибка $error")
                    device.close()
                    finish(err("unavailable"))
                }
            }, handler)
        }.onFailure {
            Log.warn("камера сканера не открылась: ${it.message}")
            finish(err("unavailable"))
        }
    }

    private fun startSession(device: CameraDevice, st: SurfaceTexture, handler: Handler) {
        st.setDefaultBufferSize(preview.width, preview.height)
        val view = Surface(st)
        val analysis = reader?.surface ?: return
        runCatching {
            @Suppress("DEPRECATION")
            device.createCaptureSession(listOf(view, analysis), object : CameraCaptureSession.StateCallback() {
                override fun onConfigured(s: CameraCaptureSession) {
                    if (finished) return s.close()
                    session = s
                    stream(device, s, view, analysis, handler)
                }

                override fun onConfigureFailed(s: CameraCaptureSession) {
                    Log.warn("камера сканера: поток не настроился")
                    finish(err("unavailable"))
                }
            }, handler)
        }.onFailure {
            Log.warn("камера сканера: ${it.message}")
            finish(err("unavailable"))
        }
    }

    @Volatile
    private var request: (() -> Unit)? = null

    /** Повторяющийся запрос кадров; переставляется заново при включении фонарика. */
    private fun stream(device: CameraDevice, s: CameraCaptureSession, view: Surface, analysis: Surface, handler: Handler) {
        request = {
            runCatching {
                val b = device.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW).apply {
                    addTarget(view)
                    addTarget(analysis)
                    set(CaptureRequest.CONTROL_MODE, CaptureRequest.CONTROL_MODE_AUTO)
                    set(CaptureRequest.CONTROL_AF_MODE, afMode)
                    set(CaptureRequest.CONTROL_AE_MODE, CaptureRequest.CONTROL_AE_MODE_ON)
                    set(CaptureRequest.FLASH_MODE, if (torch) CaptureRequest.FLASH_MODE_TORCH else CaptureRequest.FLASH_MODE_OFF)
                }
                s.setRepeatingRequest(b.build(), null, handler)
            }.onFailure { if (!finished) Log.warn("камера сканера: запрос кадров не принят: ${it.message}") }
        }
        request?.invoke()
    }

    private fun setTorch(on: Boolean) {
        torch = on
        torchButton?.alpha = if (on) 1f else 0.7f
        cameraThread?.looper?.let { Handler(it).post { request?.invoke() } }
    }

    // --- Распознавание (поток decodeThread) ---

    private fun decode(r: ImageReader) {
        val img = runCatching { r.acquireLatestImage() }.getOrNull() ?: return
        if (finished) return img.close()
        val w = img.width
        val h = img.height
        val plane = img.planes[0]
        val stride = plane.rowStride
        try {
            val size = stride * h
            if (luma.size != size) luma = ByteArray(size)
            val buf = plane.buffer
            buf.get(luma, 0, min(buf.remaining(), size))
        } finally {
            img.close()
        }
        // только рамка: код мимо неё не считается
        val c = crop?.let { Rect(it).apply { if (!intersect(0, 0, w, h)) setEmpty() } }
            ?.takeIf { it.width() > 0 && it.height() > 0 } ?: Rect(0, 0, w, h)
        // каждый третий кадр — инверсией: светлый код на тёмном экране
        val source = PlanarYUVLuminanceSource(luma, stride, h, c.left, c.top, c.width(), c.height(), false)
        val text = try {
            qr.decode(BinaryBitmap(HybridBinarizer(if (++frames % 3 == 0) source.invert() else source)), hints).text
        } catch (e: ReaderException) {
            null
        } finally {
            qr.reset()
        }
        if (text.isNullOrEmpty() || finished) return
        activity.runOnUiThread {
            layer.performHapticFeedback(
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) HapticFeedbackConstants.CONFIRM else HapticFeedbackConstants.VIRTUAL_KEY,
            )
            finish(JSONObject().put("text", text).toString())
        }
    }

    /**
     * Рамка в пикселях кадра распознавания. Картинка на экране — кадр, повёрнутый под экран
     * и обрезанный по центру (transform); рамка — доля видимой части. Обратно: доля →
     * повёрнутый кадр → кадр сенсора. Запас 5% по краям — код, задевший рамку, читается.
     */
    private fun updateCrop(vw: Int, vh: Int) {
        if (vw <= 0 || vh <= 0) return
        @Suppress("DEPRECATION")
        val deg = activity.windowManager.defaultDisplay.rotation * 90
        val rot = (sensor - deg + 360) % 360
        val turned = rot == 90 || rot == 270
        val dw = if (turned) preview.height.toFloat() else preview.width.toFloat()
        val dh = if (turned) preview.width.toFloat() else preview.height.toFloat()
        val s = max(vw / dw, vh / dh)
        val fw = vw / s / dw
        val fh = vh / s / dh
        val pad = 0.05f
        val u0 = ((1 - fw) / 2 + (area.left - pad).coerceAtLeast(0f) * fw)
        val u1 = ((1 - fw) / 2 + (area.right + pad).coerceAtMost(1f) * fw)
        val v0 = ((1 - fh) / 2 + (area.top - pad).coerceAtLeast(0f) * fh)
        val v1 = ((1 - fh) / 2 + (area.bottom + pad).coerceAtMost(1f) * fh)
        val (ax, ay) = sensorPoint(rot, u0, v0)
        val (bx, by) = sensorPoint(rot, u1, v1)
        val aw = analysis.width
        val ah = analysis.height
        crop = Rect(
            (min(ax, bx) * aw).toInt().coerceIn(0, aw),
            (min(ay, by) * ah).toInt().coerceIn(0, ah),
            (max(ax, bx) * aw).toInt().coerceIn(0, aw),
            (max(ay, by) * ah).toInt().coerceIn(0, ah),
        )
    }

    /** Точка повёрнутого под экран кадра (доли) → точка кадра сенсора (доли). */
    private fun sensorPoint(rot: Int, u: Float, v: Float): Pair<Float, Float> = when (rot) {
        90 -> v to 1 - u
        180 -> 1 - u to 1 - v
        270 -> 1 - v to u
        else -> u to v
    }

    // --- Окно ---

    private fun dp(v: Int) = (v * density).toInt()

    private fun full() = FrameLayout.LayoutParams(FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.MATCH_PARENT)

    private fun buildLayer(withTorch: Boolean) {
        layer.setBackgroundColor(Color.BLACK)
        layer.isClickable = true
        layer.addView(texture, full())
        layer.addView(Finder(activity, accent, density), full())

        layer.addView(TextView(activity).apply {
            text = "✕"
            setTextColor(Color.WHITE)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 22f)
            gravity = Gravity.CENTER
            setOnClickListener { cancel() }
        }, FrameLayout.LayoutParams(dp(52), dp(52), Gravity.TOP or Gravity.START).apply {
            topMargin = top + dp(8)
            leftMargin = dp(8)
        })

        if (withTorch) {
            torchButton = TextView(activity).apply {
                text = torchLabel
                setTextColor(Color.WHITE)
                setTextSize(TypedValue.COMPLEX_UNIT_SP, 15f)
                gravity = Gravity.CENTER
                setPadding(dp(20), dp(10), dp(20), dp(10))
                background = android.graphics.drawable.GradientDrawable().apply {
                    cornerRadius = dp(22).toFloat()
                    setColor(0x66000000)
                    setStroke(dp(1), 0x88ffffff.toInt())
                }
                alpha = 0.7f
                setOnClickListener { setTorch(!torch) }
            }
            layer.addView(torchButton, FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.WRAP_CONTENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.BOTTOM or Gravity.CENTER_HORIZONTAL,
            ).apply { bottomMargin = bottom + dp(36) })
        }

        if (hint.isNotEmpty()) {
            layer.addView(TextView(activity).apply {
                text = hint
                setTextColor(Color.WHITE)
                setTextSize(TypedValue.COMPLEX_UNIT_SP, 15f)
                gravity = Gravity.CENTER
                setPadding(dp(32), 0, dp(32), 0)
            }, FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.WRAP_CONTENT,
                Gravity.BOTTOM or Gravity.CENTER_HORIZONTAL,
            ).apply { bottomMargin = bottom + dp(if (withTorch) 100 else 48) })
        }

        root.addView(layer, full())
    }

    /**
     * Только картинка камеры, без своих рамок и кнопок. holder повторяет область WebView и
     * обрезает слой, когда прямоугольник уезжает под край при прокрутке; касания мимо слоя
     * holder не берёт — они уходят странице. Касания по картинке тоже уходят странице, но то,
     * что она нарисует под картинкой, не видно: слой выше WebView, поэтому свои кнопки
     * страница ставит рядом с картинкой, а не на ней.
     */
    private fun buildEmbedded() {
        layer.setBackgroundColor(Color.BLACK)
        layer.outlineProvider = object : ViewOutlineProvider() {
            override fun getOutline(v: View, o: Outline) = o.setRoundRect(0, 0, v.width, v.height, radius)
        }
        layer.clipToOutline = true
        layer.visibility = View.INVISIBLE
        layer.addView(texture, full())
        holder.clipChildren = true
        holder.addView(layer, FrameLayout.LayoutParams(0, 0))
        root.addView(holder, full())
    }

    /**
     * Картинка камеры на всю область без искажений, лишнее обрезается. В портрете кадр
     * уже повёрнут под экран, но растянут на всё окно; в ландшафте — ещё и не повёрнут.
     */
    private fun transform(vw: Int, vh: Int) {
        if (vw == 0 || vh == 0) return
        if (embed == null) {
            // своя рамка — квадрат 72% меньшей стороны по центру (Finder)
            val side = min(vw, vh) * 0.72f
            area = RectF((vw - side) / 2 / vw, (vh - side) / 2 / vh, (vw + side) / 2 / vw, (vh + side) / 2 / vh)
        }
        updateCrop(vw, vh)
        @Suppress("DEPRECATION")
        val rotation = activity.windowManager.defaultDisplay.rotation
        val w = vw.toFloat()
        val h = vh.toFloat()
        val pw = preview.width.toFloat()
        val ph = preview.height.toFloat()
        val cx = w / 2
        val cy = h / 2
        val m = Matrix()
        if (rotation == Surface.ROTATION_90 || rotation == Surface.ROTATION_270) {
            val buf = RectF(0f, 0f, ph, pw)
            buf.offset(cx - buf.centerX(), cy - buf.centerY())
            m.setRectToRect(RectF(0f, 0f, w, h), buf, Matrix.ScaleToFit.FILL)
            val s = max(h / ph, w / pw)
            m.postScale(s, s, cx, cy)
            m.postRotate(90f * (rotation - 2), cx, cy)
        } else {
            val s = max(w / ph, h / pw)
            m.setScale(ph * s / w, pw * s / h, cx, cy)
            if (rotation == Surface.ROTATION_180) m.postRotate(180f, cx, cy)
        }
        texture.setTransform(m)
    }

    private fun finish(json: String) {
        if (!activity.mainLooper.isCurrentThread) return activity.runOnUiThread { finish(json) }
        if (finished) return
        finished = true
        request = null
        val cam = cameraThread
        if (cam != null) {
            Handler(cam.looper).post {
                runCatching { session?.close() }
                runCatching { camera?.close() }
                session = null
                camera = null
                cam.quitSafely()
            }
        }
        val dec = decodeThread
        if (dec != null) {
            Handler(dec.looper).post {
                runCatching { reader?.close() }
                reader = null
                dec.quitSafely()
            }
        } else {
            runCatching { reader?.close() }
        }
        root.removeView(if (embed != null) holder else layer)
        done(json)
    }

    private fun err(code: String) = JSONObject().put("error", code).toString()

    companion object {
        private fun backCamera(manager: CameraManager): String? = runCatching {
            manager.cameraIdList.firstOrNull {
                manager.getCameraCharacteristics(it).get(CameraCharacteristics.LENS_FACING) == CameraCharacteristics.LENS_FACING_BACK
            } ?: manager.cameraIdList.firstOrNull()
        }.getOrNull()

        /** Есть ли фонарик у камеры сканера — чтобы страница знала, рисовать ли кнопку. */
        fun hasTorch(ctx: Context): Boolean {
            val manager = ctx.getSystemService(CameraManager::class.java) ?: return false
            val id = backCamera(manager) ?: return false
            return runCatching {
                manager.getCameraCharacteristics(id).get(CameraCharacteristics.FLASH_INFO_AVAILABLE) == true
            }.getOrDefault(false)
        }
    }

    /** Затемнение вокруг квадрата видоискателя и его уголки. */
    private class Finder(ctx: Context, accent: Int, private val d: Float) : View(ctx) {
        private val dim = Paint(Paint.ANTI_ALIAS_FLAG).apply { color = 0x88000000.toInt() }
        private val corner = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = accent
            style = Paint.Style.STROKE
            strokeWidth = 4 * d
            strokeCap = Paint.Cap.ROUND
            strokeJoin = Paint.Join.ROUND
        }
        private val path = Path()
        private val box = RectF()

        override fun onDraw(canvas: Canvas) {
            val side = min(width, height) * 0.72f
            val left = (width - side) / 2
            val top = (height - side) / 2
            box.set(left, top, left + side, top + side)
            val r = 20 * d
            path.reset()
            path.fillType = Path.FillType.EVEN_ODD
            path.addRect(0f, 0f, width.toFloat(), height.toFloat(), Path.Direction.CW)
            path.addRoundRect(box, r, r, Path.Direction.CW)
            canvas.drawPath(path, dim)

            val len = 34 * d
            path.reset()
            path.fillType = Path.FillType.WINDING
            path.moveTo(box.left, box.top + len); path.lineTo(box.left, box.top + r)
            path.quadTo(box.left, box.top, box.left + r, box.top); path.lineTo(box.left + len, box.top)
            path.moveTo(box.right - len, box.top); path.lineTo(box.right - r, box.top)
            path.quadTo(box.right, box.top, box.right, box.top + r); path.lineTo(box.right, box.top + len)
            path.moveTo(box.right, box.bottom - len); path.lineTo(box.right, box.bottom - r)
            path.quadTo(box.right, box.bottom, box.right - r, box.bottom); path.lineTo(box.right - len, box.bottom)
            path.moveTo(box.left + len, box.bottom); path.lineTo(box.left + r, box.bottom)
            path.quadTo(box.left, box.bottom, box.left, box.bottom - r); path.lineTo(box.left, box.bottom - len)
            canvas.drawPath(path, corner)
        }
    }
}
