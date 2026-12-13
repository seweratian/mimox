package io.github.seweratian.mimox.v3

import android.net.LocalSocket
import android.net.LocalSocketAddress
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.IOException
import java.io.InputStream
import java.security.SecureRandom
import java.util.concurrent.atomic.AtomicReference

/** One HTTP exchange with the control plane: the status and the body. */
fun interface V3Transport {
    fun exchange(method: String, path: String, body: String?): Pair<Int, String>
}

/** A refused or failed product API call; [code] is the control plane's. */
class V3ApiException(val code: String, message: String) : Exception(message)

/** A selector policy group: the nodes the tile and the card switch among. */
data class V3NodeGroup(val name: String, val current: String, val options: List<String>) {
    /** The option [delta] steps from the current one, wrapping round. */
    fun step(delta: Int): String? {
        if (options.isEmpty()) return null
        val i = options.indexOf(current)
        return options[((if (i < 0) 0 else i + delta) % options.size + options.size) % options.size]
    }
}

/**
 * The few product API calls `:core` makes for its own entries (tiles, card,
 * boot), through the same `/v1` commands the UI uses. Every call blocks:
 * run it on a worker, never on the main thread or inside a host delegate call.
 */
class V3SessionApi(
    private val transport: V3Transport,
    private val pollMillis: Long = 200,
    private val commandMillis: Long = 90_000,
) {
    data class Snapshot(
        val generation: String,
        val catalogEpoch: String,
        val status: String,
        val activeProfileId: String?,
    )

    fun inspect(): Snapshot {
        val o = call("GET", "/v1/session/inspect", null)
        return Snapshot(
            generation = o.string("generation") ?: throw invalid("generation"),
            catalogEpoch = o.string("catalogEpoch") ?: throw invalid("catalogEpoch"),
            status = o.string("status") ?: "",
            activeProfileId = o.obj("active")?.string("profileId"),
        )
    }

    /** The first selector group with nodes, as the home page shows it; null when there is none. */
    fun primaryGroup(): V3NodeGroup? {
        val groups = call("GET", "/v1/session/proxies", null).list("groups").orEmpty().filterIsInstance<V3JsonObject>()
        return groups.firstNotNullOfOrNull { g ->
            val options = g.list("options").orEmpty().filterIsInstance<String>()
            if (g.string("type")?.equals("selector", ignoreCase = true) != true || options.isEmpty()) {
                null
            } else {
                V3NodeGroup(g.string("name") ?: return@firstNotNullOfOrNull null, g.string("current") ?: "", options)
            }
        }
    }

    /** Bytes per second up and down of the live deployment. */
    fun traffic(): Pair<Long, Long> {
        val o = call("GET", "/v1/session/traffic", null)
        return (o.string("up")?.toLongOrNull() ?: 0L) to (o.string("down")?.toLongOrNull() ?: 0L)
    }

    /** Starts [profileId] with the VPN as its capture, as the Android UI does. */
    fun start(profileId: String, catalogEpoch: String) = submit("start", "{\"profileId\":${jsonString(profileId)},\"systemProxy\":true}", catalogEpoch)

    fun select(group: String, member: String) =
        submit("select", "{\"group\":${jsonString(group)},\"member\":${jsonString(member)}}")

    /**
     * Submits [command] against the session as it is now and waits for its
     * receipt. Throws [V3ApiException] unless it succeeded.
     */
    fun submit(command: String, payload: String, expectedEpoch: String? = null) {
        val snap = inspect()
        if (expectedEpoch != null && expectedEpoch != snap.catalogEpoch) {
            throw V3ApiException("StaleEpoch", "Choose a profile in MimoX after restoring a backup")
        }
        val requestId = randomHex(12)
        val epoch = jsonString(snap.catalogEpoch)
        var receipt = call(
            "POST",
            "/v1/session/submit",
            "{\"clientId\":\"$CLIENT\",\"requestId\":\"$requestId\",\"catalogEpoch\":$epoch," +
                "\"expectedGeneration\":${jsonString(snap.generation)},\"command\":${jsonString(command)}," +
                "\"payload\":$payload}",
        )
        val deadline = System.currentTimeMillis() + commandMillis
        while (receipt.string("status") == "Accepted") {
            if (System.currentTimeMillis() > deadline) throw V3ApiException("RequestTimeout", "$command did not finish")
            Thread.sleep(pollMillis)
            receipt = call(
                "POST",
                "/v1/session/result",
                "{\"clientId\":\"$CLIENT\",\"requestId\":\"$requestId\",\"catalogEpoch\":$epoch}",
            )
        }
        val status = receipt.string("status")
        if (status != "Succeeded") {
            val failure = receipt.obj("failure") ?: receipt.obj("recoveryFailure")
            throw V3ApiException(
                failure?.string("code") ?: (status ?: "InvalidResponse"),
                failure?.string("message") ?: "$command ended $status",
            )
        }
    }

    private fun call(method: String, path: String, body: String?): V3JsonObject {
        val (status, text) = try {
            transport.exchange(method, path, body)
        } catch (e: IOException) {
            throw V3ApiException("Transport", e.message ?: e.toString())
        }
        val o = try {
            V3JsonObject.parse(text)
        } catch (e: V3HostException) {
            throw V3ApiException(if (status in 200..299) "InvalidResponse" else "HTTP$status", "$method $path: $status")
        }
        if (status !in 200..299) {
            throw V3ApiException(o.string("code") ?: "HTTP$status", o.string("message") ?: "$method $path: $status")
        }
        return o
    }

    private fun invalid(field: String) = V3ApiException("InvalidResponse", "snapshot without $field")

    companion object {
        /** Who submitted, in the control plane's receipts. */
        const val CLIENT = "android-host"

        private val random = SecureRandom()

        private fun randomHex(bytes: Int): String {
            val b = ByteArray(bytes)
            random.nextBytes(b)
            return b.joinToString("") { "%02x".format(it) }
        }
    }
}

/**
 * HTTP/1.1 over the control plane's private Unix socket
 * (`<filesDir>/v3/mimoxd.sock`); one connection per exchange.
 */
class V3LocalSocketTransport(
    private val socketPath: String,
    private val timeoutMillis: Int = 15_000,
) : V3Transport, Closeable {
    private val calls = CancellableCalls<LocalSocket> { s ->
        // Shutting down wakes a thread blocked in connect or read at once.
        runCatching { s.shutdownInput() }
        runCatching { s.shutdownOutput() }
        s.close()
    }

    override fun exchange(method: String, path: String, body: String?): Pair<Int, String> =
        calls.call(::LocalSocket) { s ->
            s.connect(LocalSocketAddress(socketPath, LocalSocketAddress.Namespace.FILESYSTEM))
            s.soTimeout = timeoutMillis
            val bytes = body?.toByteArray(Charsets.UTF_8)
            val head = buildString {
                append("$method $path HTTP/1.1\r\nHost: mimox.local\r\nConnection: close\r\n")
                if (bytes != null) append("Content-Type: application/json\r\nContent-Length: ${bytes.size}\r\n")
                append("\r\n")
            }
            val out = s.outputStream
            out.write(head.toByteArray(Charsets.US_ASCII))
            if (bytes != null) out.write(bytes)
            out.flush()
            readHttpResponse(s.inputStream)
        }

    /** Ends the exchange in flight now and refuses every later one. */
    override fun close() = calls.cancel()
}

/**
 * Remembers the connection of the call in flight so [cancel] can end it at
 * once, instead of a read waiting out its timeout; after [cancel] every call
 * fails. Plain JVM, so it is tested with real sockets.
 */
internal class CancellableCalls<S : Closeable>(private val abort: (S) -> Unit = { it.close() }) {
    private val current = AtomicReference<S?>()

    @Volatile
    var cancelled = false
        private set

    fun <T> call(open: () -> S, block: (S) -> T): T {
        if (cancelled) throw IOException("cancelled")
        return open().use { s ->
            current.set(s)
            try {
                // cancel() may have run between the check above and set().
                if (cancelled) throw IOException("cancelled")
                block(s)
            } finally {
                current.compareAndSet(s, null)
            }
        }
    }

    fun cancel() {
        cancelled = true
        current.getAndSet(null)?.let { runCatching { abort(it) } }
    }
}

/**
 * Reads one HTTP/1.1 response to the end of its body: a Content-Length, a
 * chunked body, or everything until the server closes. Bounded by [limit].
 */
internal fun readHttpResponse(input: InputStream, limit: Int = 4 shl 20): Pair<Int, String> {
    val headerBytes = ByteArrayOutputStream()
    var tail = 0
    while (tail != 0x0d0a0d0a) {
        val b = input.read()
        if (b < 0) throw IOException("connection closed in the response head")
        headerBytes.write(b)
        tail = (tail shl 8) or b
        if (headerBytes.size() > 16 shl 10) throw IOException("response head too large")
    }
    val lines = headerBytes.toString(Charsets.US_ASCII.name()).split("\r\n")
    val status = lines.first().split(' ').getOrNull(1)?.toIntOrNull()
        ?: throw IOException("invalid status line")
    val headers = lines.drop(1).mapNotNull { l ->
        val i = l.indexOf(':')
        if (i <= 0) null else l.substring(0, i).trim().lowercase() to l.substring(i + 1).trim()
    }.toMap()
    val body = ByteArrayOutputStream()
    fun copy(n: Int) {
        if (body.size() + n > limit) throw IOException("response too large")
        val buf = ByteArray(minOf(n, 8192))
        var left = n
        while (left > 0) {
            val r = input.read(buf, 0, minOf(left, buf.size))
            if (r < 0) throw IOException("connection closed in the body")
            body.write(buf, 0, r)
            left -= r
        }
    }
    val length = headers["content-length"]?.toIntOrNull()
    when {
        headers["transfer-encoding"]?.lowercase() == "chunked" -> while (true) {
            val size = readLine(input).substringBefore(';').trim().toIntOrNull(16)
                ?: throw IOException("invalid chunk size")
            if (size == 0) break
            copy(size)
            readLine(input)
        }
        length != null -> copy(length)
        else -> {
            val buf = ByteArray(8192)
            while (true) {
                val r = input.read(buf)
                if (r < 0) break
                if (body.size() + r > limit) throw IOException("response too large")
                body.write(buf, 0, r)
            }
        }
    }
    return status to body.toString(Charsets.UTF_8.name())
}

private fun readLine(input: InputStream): String {
    val sb = StringBuilder()
    while (true) {
        val b = input.read()
        if (b < 0) throw IOException("connection closed in a chunk")
        if (b == '\n'.code) return sb.toString().trimEnd('\r')
        if (sb.length > 1024) throw IOException("chunk line too long")
        sb.append(b.toChar())
    }
}
