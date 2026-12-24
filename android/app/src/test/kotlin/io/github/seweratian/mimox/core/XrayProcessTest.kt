package io.github.seweratian.mimox.core

import java.io.File
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class XrayProcessTest {
    private val xray = XrayProcess()

    @Test
    fun missingBinaryIsReported() {
        assertNotNull(xray.validate("no-such-xray", "xray.json"))
        assertNotNull(xray.start("no-such-xray", "xray.json"))
        assertFalse(xray.alive)
        xray.stop()
    }

    /** `java run -test …` refuses to start, as Xray does with a bad config. */
    @Test
    fun refusalCarriesTheOutput() {
        val java = File(System.getProperty("java.home"), "bin/java").path
        val error = xray.validate(java, "xray.json")
        assertTrue(error, error!!.isNotEmpty() && !error.startsWith("xray"))
    }
}
