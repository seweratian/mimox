package io.github.seweratian.mimox.v3

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.IOException
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

/** V3-R2 audit: the card's reads after destroy (P2-03). */
class V3CardPollerTest {

    /** A control plane whose answer waits for [release]. */
    private class BlockingTransport : V3Transport {
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val exchanges = AtomicInteger()

        override fun exchange(method: String, path: String, body: String?): Pair<Int, String> {
            exchanges.incrementAndGet()
            entered.countDown()
            release.await(10, TimeUnit.SECONDS)
            return 200 to """{"up":1,"down":2}"""
        }
    }

    @Test
    fun aReadReleasedAfterCloseDeliversNothing() {
        val transport = BlockingTransport()
        val executor = Executors.newSingleThreadExecutor()
        val posts = AtomicInteger()
        val delivered = AtomicInteger()
        val cancels = AtomicInteger()
        val poller = V3CardPoller(
            executor,
            post = { r -> posts.incrementAndGet(); r.run() },
            transport = transport,
            cancelTransport = { cancels.incrementAndGet() },
        )
        poller.poll(read = { it.traffic() }, deliver = { delivered.incrementAndGet() })
        assertTrue(transport.entered.await(5, TimeUnit.SECONDS))

        // Single flight: a tick while the read is stuck queues nothing.
        poller.poll(read = { it.traffic() }, deliver = { delivered.incrementAndGet() })

        poller.close() // onDestroy
        assertEquals(1, cancels.get())
        transport.release.countDown()
        assertTrue(executor.awaitTermination(5, TimeUnit.SECONDS))
        assertEquals(1, transport.exchanges.get())
        assertEquals(0, posts.get()) // no notification rebuilt, no tile refreshed
        assertEquals(0, delivered.get())

        // Nothing is read once closed.
        poller.poll(read = { it.traffic() }, deliver = { delivered.incrementAndGet() })
        assertEquals(1, transport.exchanges.get())
    }

    @Test
    fun aDeliveryPostedBeforeCloseIsDroppedOnMain() {
        val pending = mutableListOf<Runnable>()
        val executor = Executors.newSingleThreadExecutor()
        val delivered = AtomicInteger()
        val poller = V3CardPoller(
            executor,
            post = { synchronized(pending) { pending += it } },
            transport = { _, _, _ -> 200 to """{"up":1,"down":2}""" },
            cancelTransport = {},
        )
        poller.poll(read = { it.traffic() }, deliver = { delivered.incrementAndGet() })
        executor.shutdown()
        assertTrue(executor.awaitTermination(5, TimeUnit.SECONDS))
        assertEquals(1, pending.size)
        poller.close()
        pending.single().run() // the main thread gets to it after onDestroy
        assertEquals(0, delivered.get())
    }

    @Test
    fun cancelEndsABlockedReadAtOnceAndRefusesLaterCalls() {
        ServerSocket(0, 1, InetAddress.getLoopbackAddress()).use { server ->
            val calls = CancellableCalls<Socket>()
            val reading = CountDownLatch(1)
            val ended = CountDownLatch(1)
            var error: Throwable? = null
            val t = Thread {
                try {
                    calls.call({ Socket(server.inetAddress, server.localPort) }) { s ->
                        reading.countDown()
                        s.getInputStream().read() // the server never answers
                    }
                } catch (e: Throwable) {
                    error = e
                } finally {
                    ended.countDown()
                }
            }
            t.start()
            server.accept().use {
                assertTrue(reading.await(5, TimeUnit.SECONDS))
                Thread.sleep(50) // let it block in read()
                calls.cancel()
                assertTrue("the read did not end", ended.await(2, TimeUnit.SECONDS))
            }
            assertTrue(error is IOException)
            try {
                calls.call({ Socket(server.inetAddress, server.localPort) }) { 1 }
                fail("a call after cancel must fail")
            } catch (_: IOException) {
            }
        }
    }
}
