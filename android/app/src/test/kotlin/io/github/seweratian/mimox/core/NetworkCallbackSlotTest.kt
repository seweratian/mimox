package io.github.seweratian.mimox.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

class NetworkCallbackSlotTest {
    private class System {
        val held = mutableListOf<String>()
        var registerError: RuntimeException? = null
        var unregisterError: RuntimeException? = null
        var unregisterCalls = 0

        val slot = NetworkCallbackSlot<String>(
            systemRegister = { registerError?.let { e -> throw e }; held += it },
            systemUnregister = {
                unregisterCalls++
                unregisterError?.let { e -> throw e }
                held -= it
            },
        )
    }

    private inline fun assertThrows(block: () -> Unit): RuntimeException {
        try {
            block()
        } catch (e: RuntimeException) {
            return e
        }
        fail("expected an exception")
        throw AssertionError()
    }

    @Test
    fun aRefusedRegistrationIsThrownAndLeavesNothingRegistered() {
        val sys = System().apply { registerError = SecurityException("no permission") }
        assertEquals("no permission", assertThrows { sys.slot.register { "cb-1" } }.message)
        assertFalse(sys.slot.registered)
        sys.slot.unregister()
        assertEquals("nothing to unregister", 0, sys.unregisterCalls)

        sys.registerError = null
        sys.slot.register { "cb-2" }
        assertTrue(sys.slot.registered)
        assertEquals(listOf("cb-2"), sys.held)
    }

    @Test
    fun aFailedUnregisterKeepsTheCallbackForTheRetry() {
        val sys = System()
        sys.slot.register { "cb" }
        sys.slot.register { error("a second callback must not be built") }

        sys.unregisterError = RuntimeException("binder died")
        assertEquals("binder died", assertThrows { sys.slot.unregister() }.message)
        assertTrue("the callback was dropped before the system let it go", sys.slot.registered)

        sys.unregisterError = null
        sys.slot.unregister()
        assertFalse(sys.slot.registered)
        assertEquals(emptyList<String>(), sys.held)
        assertEquals(2, sys.unregisterCalls)
    }

    @Test
    fun aCallbackTheSystemNoLongerHoldsCountsAsUnregistered() {
        val sys = System()
        sys.slot.register { "cb" }
        sys.unregisterError = IllegalArgumentException("NetworkCallback was not registered")
        sys.slot.unregister()
        assertFalse(sys.slot.registered)
    }
}
