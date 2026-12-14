package io.github.seweratian.mimox.v3

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.ImageFormat
import android.graphics.Matrix
import android.graphics.Paint
import android.graphics.PorterDuff
import android.graphics.PorterDuffXfermode
import android.graphics.RectF
import android.graphics.SurfaceTexture
import android.hardware.camera2.CameraCaptureSession
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraDevice
import android.hardware.camera2.CameraManager
import android.hardware.camera2.CaptureRequest
import android.media.ImageReader
import android.net.Uri
import android.os.Bundle
import android.os.Handler
import android.os.HandlerThread
import android.util.Size
import android.util.TypedValue
import android.view.Gravity
import android.view.Surface
import android.view.TextureView
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast
import java.util.Locale
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.math.abs

/**
 * Self-contained native Android QR scanner using Camera2 + ZXing (offline, no
 * Google Play Services). Supports live camera preview with autofocus, flashlight
 * toggle, and picking a QR screenshot from the gallery.
 */
class QrScanActivity : Activity() {

    private lateinit var textureView: TextureView
    private lateinit var torchButton: TextView
    private lateinit var statusText: TextView

    private var cameraThread: HandlerThread? = null
    private var cameraHandler: Handler? = null
    private var cameraDevice: CameraDevice? = null
    private var captureSession: CameraCaptureSession? = null
    private var imageReader: ImageReader? = null
    private var previewBuilder: CaptureRequest.Builder? = null
    private var previewSize: Size = Size(1280, 720)
    private var sensorOrientation: Int = 90
    private var hasFlash: Boolean = false
    private var torchOn: Boolean = false

    private val decoding = AtomicBoolean(false)
    private val finished = AtomicBoolean(false)
    private var lastDecodeMs = 0L

    private val isZh: Boolean
        get() = Locale.getDefault().language.startsWith("zh")

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(buildContentView())

        if (checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(arrayOf(Manifest.permission.CAMERA), REQ_CAMERA)
        }
    }

    override fun onResume() {
        super.onResume()
        startCameraThread()
        if (checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
            if (textureView.isAvailable) {
                openCamera(textureView.width, textureView.height)
            } else {
                textureView.surfaceTextureListener = surfaceListener
            }
        }
    }

    override fun onPause() {
        closeCamera()
        stopCameraThread()
        super.onPause()
    }

    override fun onRequestPermissionsResult(
        requestCode: Int,
        permissions: Array<out String>,
        grantResults: IntArray,
    ) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode != REQ_CAMERA) return
        if (grantResults.firstOrNull() == PackageManager.PERMISSION_GRANTED) {
            statusText.text = if (isZh) "将节点分享或订阅二维码放入框内" else "Place a node or subscription QR code in the frame"
            if (textureView.isAvailable) {
                openCamera(textureView.width, textureView.height)
            } else {
                textureView.surfaceTextureListener = surfaceListener
            }
        } else {
            statusText.text = if (isZh) "未授予相机权限，可使用右上角「相册」识别二维码" else "Camera permission denied. Use Gallery to scan an image."
        }
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        @Suppress("DEPRECATION")
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != REQ_GALLERY || resultCode != RESULT_OK) return
        val uri = data?.data ?: return
        decodeGalleryUri(uri)
    }

    private fun dp(v: Int): Int = TypedValue.applyDimension(
        TypedValue.COMPLEX_UNIT_DIP,
        v.toFloat(),
        resources.displayMetrics,
    ).toInt()

    private fun buildContentView(): View {
        val root = FrameLayout(this).apply {
            setBackgroundColor(Color.BLACK)
        }

        textureView = TextureView(this)
        root.addView(
            textureView,
            FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
            ),
        )

        root.addView(
            ScanOverlayView(this),
            FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.MATCH_PARENT,
            ),
        )

        // Top action bar: Back | Title | Torch | Gallery
        val topBar = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setBackgroundColor(Color.argb(160, 0, 0, 0))
            setPadding(dp(12), dp(36), dp(12), dp(12))
        }

        val backBtn = makeActionChip(if (isZh) "返回" else "Back") {
            setResult(RESULT_CANCELED)
            finish()
        }
        val title = TextView(this).apply {
            text = if (isZh) "扫码导入" else "Scan QR"
            setTextColor(Color.WHITE)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 17f)
            gravity = Gravity.CENTER
            layoutParams = LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f)
        }
        torchButton = makeActionChip(if (isZh) "手电筒" else "Torch") { toggleTorch() }
        val galleryBtn = makeActionChip(if (isZh) "相册" else "Gallery") { openGallery() }

        topBar.addView(backBtn)
        topBar.addView(title)
        topBar.addView(torchButton)
        topBar.addView(galleryBtn)

        root.addView(
            topBar,
            FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT,
                ViewGroup.LayoutParams.WRAP_CONTENT,
                Gravity.TOP,
            ),
        )

        statusText = TextView(this).apply {
            text = if (isZh) "将节点分享或订阅二维码放入框内" else "Place a node or subscription QR code in the frame"
            setTextColor(Color.WHITE)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 13.5f)
            gravity = Gravity.CENTER
            setBackgroundColor(Color.argb(150, 0, 0, 0))
            setPadding(dp(16), dp(10), dp(16), dp(10))
        }
        root.addView(
            statusText,
            FrameLayout.LayoutParams(
                ViewGroup.LayoutParams.WRAP_CONTENT,
                ViewGroup.LayoutParams.WRAP_CONTENT,
                Gravity.BOTTOM or Gravity.CENTER_HORIZONTAL,
            ).apply {
                bottomMargin = dp(56)
            },
        )
        return root
    }

    private fun makeActionChip(label: String, onClick: () -> Unit): TextView = TextView(this).apply {
        text = label
        setTextColor(Color.WHITE)
        setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
        setPadding(dp(12), dp(8), dp(12), dp(8))
        setOnClickListener { onClick() }
    }

    private val surfaceListener = object : TextureView.SurfaceTextureListener {
        override fun onSurfaceTextureAvailable(surface: SurfaceTexture, width: Int, height: Int) {
            if (checkSelfPermission(Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
                openCamera(width, height)
            }
        }

        override fun onSurfaceTextureSizeChanged(surface: SurfaceTexture, width: Int, height: Int) {
            configureTransform(width, height)
        }

        override fun onSurfaceTextureDestroyed(surface: SurfaceTexture): Boolean = true

        override fun onSurfaceTextureUpdated(surface: SurfaceTexture) {}
    }

    private fun startCameraThread() {
        if (cameraThread != null) return
        val thread = HandlerThread("MimoXQrCamera").apply { start() }
        cameraThread = thread
        cameraHandler = Handler(thread.looper)
    }

    private fun stopCameraThread() {
        cameraThread?.quitSafely()
        runCatching { cameraThread?.join(500) }
        cameraThread = null
        cameraHandler = null
    }

    @SuppressLint("MissingPermission")
    private fun openCamera(viewWidth: Int, viewHeight: Int) {
        if (cameraDevice != null) return
        val manager = getSystemService(Context.CAMERA_SERVICE) as? CameraManager ?: return
        val cameraId = selectBackCamera(manager) ?: run {
            statusText.text = if (isZh) "未检测到可用后置相机，请使用相册识别" else "No camera found. Use Gallery to scan."
            return
        }
        val chars = manager.getCameraCharacteristics(cameraId)
        sensorOrientation = chars.get(CameraCharacteristics.SENSOR_ORIENTATION) ?: 90
        hasFlash = chars.get(CameraCharacteristics.FLASH_INFO_AVAILABLE) == true
        torchButton.visibility = if (hasFlash) View.VISIBLE else View.GONE

        val map = chars.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP) ?: return
        previewSize = chooseOptimalSize(
            map.getOutputSizes(SurfaceTexture::class.java) ?: arrayOf(Size(1280, 720)),
            1280,
            720,
        )
        val analyzeSize = chooseOptimalSize(
            map.getOutputSizes(ImageFormat.YUV_420_888) ?: arrayOf(Size(960, 540)),
            960,
            720,
        )

        configureTransform(viewWidth, viewHeight)

        imageReader = ImageReader.newInstance(
            analyzeSize.width,
            analyzeSize.height,
            ImageFormat.YUV_420_888,
            2,
        ).apply {
            setOnImageAvailableListener({ reader ->
                val image = reader.acquireLatestImage() ?: return@setOnImageAvailableListener
                try {
                    val now = System.currentTimeMillis()
                    if (finished.get() || now - lastDecodeMs < 150L || !decoding.compareAndSet(false, true)) {
                        return@setOnImageAvailableListener
                    }
                    lastDecodeMs = now
                    val luma = extractCompactLuma(image)
                    val w = image.width
                    val h = image.height
                    try {
                        val decoded = QrDecoder.decodeLuma(luma, w, h)
                        if (decoded != null) {
                            deliverResult(decoded)
                        }
                    } finally {
                        decoding.set(false)
                    }
                } finally {
                    image.close()
                }
            }, cameraHandler)
        }

        runCatching {
            manager.openCamera(
                cameraId,
                object : CameraDevice.StateCallback() {
                    override fun onOpened(camera: CameraDevice) {
                        cameraDevice = camera
                        createPreviewSession(camera)
                    }

                    override fun onDisconnected(camera: CameraDevice) {
                        camera.close()
                        cameraDevice = null
                    }

                    override fun onError(camera: CameraDevice, error: Int) {
                        camera.close()
                        cameraDevice = null
                    }
                },
                cameraHandler,
            )
        }.onFailure {
            statusText.text = if (isZh) "无法打开相机，可使用相册识别二维码" else "Cannot open camera. Use Gallery."
        }
    }

    private fun createPreviewSession(camera: CameraDevice) {
        val st = textureView.surfaceTexture ?: return
        st.setDefaultBufferSize(previewSize.width, previewSize.height)
        val previewSurface = Surface(st)
        val analyzeSurface = imageReader?.surface ?: return

        val builder = camera.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW).apply {
            addTarget(previewSurface)
            addTarget(analyzeSurface)
            set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE)
            set(CaptureRequest.CONTROL_AE_MODE, CaptureRequest.CONTROL_AE_MODE_ON)
            if (torchOn && hasFlash) {
                set(CaptureRequest.FLASH_MODE, CaptureRequest.FLASH_MODE_TORCH)
            }
        }
        previewBuilder = builder

        @Suppress("DEPRECATION")
        camera.createCaptureSession(
            listOf(previewSurface, analyzeSurface),
            object : CameraCaptureSession.StateCallback() {
                override fun onConfigured(session: CameraCaptureSession) {
                    if (cameraDevice == null) return
                    captureSession = session
                    runCatching {
                        session.setRepeatingRequest(builder.build(), null, cameraHandler)
                    }
                }

                override fun onConfigureFailed(session: CameraCaptureSession) {}
            },
            cameraHandler,
        )
    }

    private fun toggleTorch() {
        if (!hasFlash) return
        val session = captureSession ?: return
        val builder = previewBuilder ?: return
        torchOn = !torchOn
        builder.set(
            CaptureRequest.FLASH_MODE,
            if (torchOn) CaptureRequest.FLASH_MODE_TORCH else CaptureRequest.FLASH_MODE_OFF,
        )
        runCatching { session.setRepeatingRequest(builder.build(), null, cameraHandler) }
        torchButton.text = if (isZh) {
            if (torchOn) "关灯" else "手电筒"
        } else {
            if (torchOn) "Torch On" else "Torch"
        }
    }

    private fun openGallery() {
        val intent = Intent(Intent.ACTION_GET_CONTENT).apply {
            type = "image/*"
            addCategory(Intent.CATEGORY_OPENABLE)
        }
        runCatching {
            @Suppress("DEPRECATION")
            startActivityForResult(intent, REQ_GALLERY)
        }.onFailure {
            Toast.makeText(
                this,
                if (isZh) "无法打开相册" else "Cannot open gallery",
                Toast.LENGTH_SHORT,
            ).show()
        }
    }

    private fun decodeGalleryUri(uri: Uri) {
        val handler = cameraHandler ?: return
        handler.post {
            val decoded = runCatching {
                val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                contentResolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, bounds) }
                if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return@runCatching null
                var sample = 1
                val maxDim = maxOf(bounds.outWidth, bounds.outHeight)
                while (maxDim / sample > 1600) sample *= 2
                val opts = BitmapFactory.Options().apply { inSampleSize = sample }
                val bmp = contentResolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, opts) }
                    ?: return@runCatching null
                try {
                    val pixels = IntArray(bmp.width * bmp.height)
                    bmp.getPixels(pixels, 0, bmp.width, 0, 0, bmp.width, bmp.height)
                    QrDecoder.decodeRgb(pixels, bmp.width, bmp.height)
                } finally {
                    bmp.recycle()
                }
            }.getOrNull()

            runOnUiThread {
                if (decoded != null) {
                    deliverResult(decoded)
                } else {
                    Toast.makeText(
                        this,
                        if (isZh) "图片里没有找到二维码" else "No QR code found in the image",
                        Toast.LENGTH_SHORT,
                    ).show()
                }
            }
        }
    }

    private fun deliverResult(text: String) {
        if (!finished.compareAndSet(false, true)) return
        runOnUiThread {
            setResult(RESULT_OK, Intent().putExtra(EXTRA_QR_RESULT, text))
            finish()
        }
    }

    private fun closeCamera() {
        runCatching { captureSession?.close() }
        captureSession = null
        runCatching { cameraDevice?.close() }
        cameraDevice = null
        runCatching { imageReader?.close() }
        imageReader = null
        previewBuilder = null
    }

    private fun selectBackCamera(manager: CameraManager): String? {
        for (id in manager.cameraIdList) {
            val facing = manager.getCameraCharacteristics(id).get(CameraCharacteristics.LENS_FACING)
            if (facing == CameraCharacteristics.LENS_FACING_BACK) return id
        }
        return manager.cameraIdList.firstOrNull()
    }

    private fun chooseOptimalSize(choices: Array<Size>, targetW: Int, targetH: Int): Size {
        val targetArea = targetW * targetH
        return choices.minByOrNull { size ->
            val areaDiff = abs(size.width * size.height - targetArea)
            val ratioPenalty = if (size.width >= size.height) 0 else 1_000_000
            areaDiff + ratioPenalty
        } ?: Size(targetW, targetH)
    }

    private fun configureTransform(viewWidth: Int, viewHeight: Int) {
        if (viewWidth <= 0 || viewHeight <= 0) return
        val matrix = Matrix()
        val viewRect = RectF(0f, 0f, viewWidth.toFloat(), viewHeight.toFloat())
        val bufferW = if (sensorOrientation == 90 || sensorOrientation == 270) previewSize.height else previewSize.width
        val bufferH = if (sensorOrientation == 90 || sensorOrientation == 270) previewSize.width else previewSize.height
        val scaleX = viewWidth.toFloat() / bufferW.toFloat()
        val scaleY = viewHeight.toFloat() / bufferH.toFloat()
        val scale = maxOf(scaleX, scaleY)
        matrix.setScale(
            scale * bufferW / viewWidth.toFloat(),
            scale * bufferH / viewHeight.toFloat(),
            viewRect.centerX(),
            viewRect.centerY(),
        )
        runOnUiThread { textureView.setTransform(matrix) }
    }

    private fun extractCompactLuma(image: android.media.Image): ByteArray {
        val plane = image.planes[0]
        val buf = plane.buffer
        val width = image.width
        val height = image.height
        val rowStride = plane.rowStride
        val pixelStride = plane.pixelStride
        val out = ByteArray(width * height)
        if (pixelStride == 1 && rowStride == width) {
            buf.get(out, 0, out.size)
            return out
        }
        val row = ByteArray(rowStride)
        for (y in 0 until height) {
            val remaining = buf.remaining()
            val toRead = minOf(rowStride, remaining)
            if (toRead <= 0) break
            buf.get(row, 0, toRead)
            val dstOffset = y * width
            if (pixelStride == 1) {
                System.arraycopy(row, 0, out, dstOffset, minOf(width, toRead))
            } else {
                for (x in 0 until width) {
                    val idx = x * pixelStride
                    if (idx < toRead) out[dstOffset + x] = row[idx]
                }
            }
        }
        return out
    }

    private class ScanOverlayView(context: Context) : View(context) {
        private val scrimPaint = Paint().apply {
            color = Color.argb(128, 0, 0, 0)
        }
        private val clearPaint = Paint().apply {
            xfermode = PorterDuffXfermode(PorterDuff.Mode.CLEAR)
        }
        private val framePaint = Paint(Paint.ANTI_ALIAS_FLAG).apply {
            color = Color.rgb(34, 211, 238)
            style = Paint.Style.STROKE
            strokeWidth = TypedValue.applyDimension(
                TypedValue.COMPLEX_UNIT_DIP,
                2.5f,
                context.resources.displayMetrics,
            )
        }

        init {
            setLayerType(LAYER_TYPE_SOFTWARE, null)
        }

        override fun onDraw(canvas: Canvas) {
            super.onDraw(canvas)
            canvas.drawRect(0f, 0f, width.toFloat(), height.toFloat(), scrimPaint)
            val boxSize = minOf(width, height) * 0.64f
            val left = (width - boxSize) / 2f
            val top = (height - boxSize) / 2f
            val rect = RectF(left, top, left + boxSize, top + boxSize)
            val radius = TypedValue.applyDimension(
                TypedValue.COMPLEX_UNIT_DIP,
                18f,
                resources.displayMetrics,
            )
            canvas.drawRoundRect(rect, radius, radius, clearPaint)
            canvas.drawRoundRect(rect, radius, radius, framePaint)
        }
    }

    companion object {
        const val EXTRA_QR_RESULT = "qr_result"
        private const val REQ_CAMERA = 2001
        private const val REQ_GALLERY = 2002
    }
}
