package io.github.seweratian.mimox.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/** V3-R2 audit: nothing the card makes outlives the service's destroy (P2-05). */
class DestroyFenceTest {

    /** Stands for a MediaSession or the foreground: made, then released. */
    private class Held {
        @Volatile var released = false
    }

    @Test
    fun makingRacingADestroyIsEitherReleasedOrRefused() {
        var made = 0
        var refused = 0
        repeat(2_000) {
            val fence = DestroyFence()
            val live = mutableListOf<Held>()
            val ready = CountDownLatch(2)
            val go = CountDownLatch(1)
            var result: Held? = null
            val maker = Thread {
                ready.countDown()
                go.await()
                // session() / enterV3Foreground()
                result = fence.ifAlive { Held().also { live += it } }
            }
            val destroyer = Thread {
                ready.countDown()
                go.await()
                // onDestroy(): release whatever was made.
                fence.destroy {
                    live.forEach { it.released = true }
                    live.clear()
                }
            }
            maker.start()
            destroyer.start()
            assertTrue(ready.await(5, TimeUnit.SECONDS))
            go.countDown()
            maker.join(5_000)
            destroyer.join(5_000)

            assertTrue(fence.destroyed)
            assertTrue(live.isEmpty())
            val r = result
            if (r == null) refused++ else {
                made++
                assertTrue(r.released)
            }
            // Nothing is made after the destroy.
            assertNull(fence.ifAlive { Held() })
        }
        assertEquals(2_000, made + refused)
    }
}
