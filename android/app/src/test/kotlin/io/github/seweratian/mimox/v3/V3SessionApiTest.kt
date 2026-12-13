package io.github.seweratian.mimox.v3

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.ByteArrayInputStream

/** V3-R2: the product API calls `:core` makes for the tiles, the card and boot. */
class V3SessionApiTest {
    private class FakeTransport(val answer: (String, String, String?) -> Pair<Int, String>) : V3Transport {
        val calls = mutableListOf<Triple<String, String, String?>>()
        override fun exchange(method: String, path: String, body: String?): Pair<Int, String> {
            calls += Triple(method, path, body)
            return answer(method, path, body)
        }
    }

    private val snapshot = """{"generation":"7","catalogEpoch":"3","status":"Idle"}"""

    @Test
    fun startSubmitsUnderTheCurrentSessionAndWaitsForTheReceipt() {
        var polls = 0
        val t = FakeTransport { _, path, _ ->
            when (path) {
                "/v1/session/inspect" -> 200 to snapshot
                "/v1/session/submit" -> 202 to """{"status":"Accepted"}"""
                "/v1/session/result" -> 200 to (if (++polls < 2) """{"status":"Accepted"}""" else """{"status":"Succeeded"}""")
                else -> 404 to "{}"
            }
        }
        V3SessionApi(t, pollMillis = 1).start("12", "3")
        val submit = t.calls.first { it.second == "/v1/session/submit" }.third!!
        assertTrue(submit, submit.contains("\"catalogEpoch\":\"3\""))
        assertTrue(submit, submit.contains("\"expectedGeneration\":\"7\""))
        assertTrue(submit, submit.contains("\"command\":\"start\""))
        assertTrue(submit, submit.contains("\"payload\":{\"profileId\":\"12\",\"systemProxy\":true}"))
        assertEquals(2, polls)
    }

    @Test
    fun aFailedReceiptOrRefusalThrowsTheControlPlanesCode() {
        val failed = FakeTransport { _, path, _ ->
            if (path == "/v1/session/inspect") {
                200 to snapshot
            } else {
                200 to """{"status":"Failed","failure":{"code":"ProfileNotFound","message":"gone"}}"""
            }
        }
        expectCode("StaleEpoch") { V3SessionApi(failed).start("12", "2") }
        expectCode("ProfileNotFound") { V3SessionApi(failed).start("12", "3") }
        val refused = FakeTransport { _, _, _ -> 409 to """{"code":"StaleGeneration","message":"changed"}""" }
        expectCode("StaleGeneration") { V3SessionApi(refused).inspect() }
        val garbage = FakeTransport { _, _, _ -> 500 to "oops" }
        expectCode("HTTP500") { V3SessionApi(garbage).inspect() }
        val gone = FakeTransport { _, _, _ -> throw java.io.IOException("no socket") }
        expectCode("Transport") { V3SessionApi(gone).inspect() }
    }

    @Test
    fun thePrimaryGroupIsTheFirstSelectorWithNodes() {
        val t = FakeTransport { _, _, _ ->
            200 to """{"groups":[
                {"name":"Auto","type":"URLTest","current":"a","options":["a","b"]},
                {"name":"Empty","type":"Selector","current":"","options":[]},
                {"name":"节点选择","type":"Selector","current":"香港","options":["香港","日本","美国"]}]}"""
        }
        val g = V3SessionApi(t).primaryGroup()!!
        assertEquals("节点选择", g.name)
        assertEquals("日本", g.step(1))
        assertEquals("美国", g.step(-1))
        assertEquals("香港", g.copy(current = "gone").step(1))
        assertNull(V3SessionApi(FakeTransport { _, _, _ -> 200 to """{"groups":[]}""" }).primaryGroup())
    }

    @Test
    fun selectQuotesTheNames() {
        var body: String? = null
        val t = FakeTransport { _, path, b ->
            if (path == "/v1/session/submit") body = b
            if (path == "/v1/session/inspect") 200 to snapshot else 200 to """{"status":"Succeeded"}"""
        }
        V3SessionApi(t).select("G \"1\"", "a\\b")
        assertTrue(body!!, body!!.contains("\"payload\":{\"group\":\"G \\\"1\\\"\",\"member\":\"a\\\\b\"}"))
    }

    @Test
    fun readsContentLengthChunkedAndCloseDelimitedResponses() {
        fun read(raw: String) = readHttpResponse(ByteArrayInputStream(raw.toByteArray()))
        assertEquals(200 to "{}", read("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}extra"))
        assertEquals(
            201 to "{\"a\":1}",
            read("HTTP/1.1 201 Created\r\nTransfer-Encoding: chunked\r\n\r\n3\r\n{\"a\r\n4;x=y\r\n\":1}\r\n0\r\n\r\n"),
        )
        assertEquals(404 to "gone", read("HTTP/1.1 404 Not Found\r\nConnection: close\r\n\r\ngone"))
        try {
            readHttpResponse(ByteArrayInputStream("HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\n0123456789".toByteArray()), limit = 4)
            fail("read past the limit")
        } catch (e: java.io.IOException) {
            // bounded
        }
    }

    private fun expectCode(code: String, block: () -> Unit) {
        try {
            block()
            fail("expected $code")
        } catch (e: V3ApiException) {
            assertEquals(code, e.code)
        }
    }
}
