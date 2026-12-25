package io.github.seweratian.mimox.v3

/**
 * A strict RFC 8259 JSON object. Unlike Android's `org.json` it refuses
 * trailing content, unquoted strings and deep nesting, keeps a number's
 * literal text, and runs in plain JVM tests.
 */
internal class V3JsonObject private constructor(private val fields: Map<String, Any?>) {
    /** A string, or a number's literal text. */
    fun string(key: String): String? = fields[key] as? String

    fun bool(key: String): Boolean? = fields[key] as? Boolean

    @Suppress("UNCHECKED_CAST")
    fun obj(key: String): V3JsonObject? = (fields[key] as? Map<String, Any?>)?.let(::V3JsonObject)

    /** Array elements: strings, booleans, objects as [V3JsonObject], or null. */
    @Suppress("UNCHECKED_CAST")
    fun list(key: String): List<Any?>? = (fields[key] as? List<Any?>)?.map { v ->
        if (v is Map<*, *>) V3JsonObject(v as Map<String, Any?>) else v
    }

    companion object {
        const val MAX_DEPTH = 32

        fun parse(input: String): V3JsonObject {
            val parser = Parser(input)
            val value = parser.parseObject()
            parser.skipWhitespace()
            if (!parser.eof()) {
                throw V3HostException("InvalidRequest", "unexpected trailing JSON content")
            }
            return V3JsonObject(value)
        }
    }

    private class Parser(private val s: String) {
        private var pos = 0
        private var depth = 0

        /** Objects and arrays nest at most [MAX_DEPTH] deep: a refusal, not a StackOverflowError. */
        private inline fun <T> nested(block: () -> T): T {
            if (++depth > MAX_DEPTH) fail("JSON nests deeper than $MAX_DEPTH")
            try {
                return block()
            } finally {
                depth--
            }
        }

        fun eof(): Boolean = pos >= s.length

        fun skipWhitespace() {
            while (pos < s.length && s[pos] in charArrayOf(' ', '\t', '\r', '\n')) {
                pos++
            }
        }

        fun parseObject(): Map<String, Any?> = nested { parseObjectBody() }

        private fun parseObjectBody(): Map<String, Any?> {
            skipWhitespace()
            expect('{')
            val out = LinkedHashMap<String, Any?>()
            skipWhitespace()
            if (peek() == '}') {
                pos++
                return out
            }
            while (true) {
                skipWhitespace()
                val key = parseString()
                skipWhitespace()
                expect(':')
                val value = parseValue()
                out[key] = value
                skipWhitespace()
                when (peek()) {
                    ',' -> pos++
                    '}' -> {
                        pos++
                        return out
                    }
                    else -> fail("expected ',' or '}' in JSON object")
                }
            }
        }

        private fun parseValue(): Any? {
            skipWhitespace()
            return when (val c = peek()) {
                '"' -> parseString()
                '{' -> parseObject()
                '[' -> parseArray()
                't' -> parseLiteral("true", true)
                'f' -> parseLiteral("false", false)
                'n' -> parseLiteral("null", null)
                '-', in '0'..'9' -> parseNumber()
                else -> fail("unexpected token '${c ?: "EOF"}'")
            }
        }

        private fun parseArray(): List<Any?> = nested { parseArrayBody() }

        private fun parseArrayBody(): List<Any?> {
            expect('[')
            val out = mutableListOf<Any?>()
            skipWhitespace()
            if (peek() == ']') {
                pos++
                return out
            }
            while (true) {
                out += parseValue()
                skipWhitespace()
                when (peek()) {
                    ',' -> pos++
                    ']' -> {
                        pos++
                        return out
                    }
                    else -> fail("expected ',' or ']' in JSON array")
                }
            }
        }

        private fun parseString(): String {
            expect('"')
            val sb = StringBuilder()
            while (pos < s.length) {
                val c = s[pos++]
                when {
                    c == '"' -> return sb.toString()
                    c == '\\' -> {
                        if (pos >= s.length) fail("unterminated escape sequence")
                        when (val esc = s[pos++]) {
                            '"' -> sb.append('"')
                            '\\' -> sb.append('\\')
                            '/' -> sb.append('/')
                            'b' -> sb.append('\b')
                            'f' -> sb.append('\u000C')
                            'n' -> sb.append('\n')
                            'r' -> sb.append('\r')
                            't' -> sb.append('\t')
                            'u' -> {
                                if (pos + 4 > s.length) fail("incomplete unicode escape")
                                val hex = s.substring(pos, pos + 4)
                                pos += 4
                                val code = hex.toIntOrNull(16)
                                    ?: fail("invalid unicode escape \\u$hex")
                                sb.append(code.toChar())
                            }
                            else -> fail("invalid escape sequence \\$esc")
                        }
                    }
                    c < ' ' -> fail("unescaped control character in JSON string")
                    else -> sb.append(c)
                }
            }
            fail("unterminated JSON string")
        }

        private fun parseLiteral(literal: String, value: Any?): Any? {
            if (!s.startsWith(literal, pos)) fail("invalid literal")
            pos += literal.length
            return value
        }

        private fun parseNumber(): String {
            val start = pos
            if (peek() == '-') pos++
            if (peek() == '0') {
                pos++
            } else if (peek() in '1'..'9') {
                while (peek() in '0'..'9') pos++
            } else {
                fail("invalid JSON number")
            }
            if (peek() == '.') {
                pos++
                if (peek() !in '0'..'9') fail("invalid JSON number fraction")
                while (peek() in '0'..'9') pos++
            }
            if (peek() == 'e' || peek() == 'E') {
                pos++
                if (peek() == '+' || peek() == '-') pos++
                if (peek() !in '0'..'9') fail("invalid JSON number exponent")
                while (peek() in '0'..'9') pos++
            }
            return s.substring(start, pos)
        }

        private fun peek(): Char? = if (pos < s.length) s[pos] else null

        private fun expect(ch: Char) {
            if (peek() != ch) fail("expected '$ch'")
            pos++
        }

        private fun fail(msg: String): Nothing = throw V3HostException("InvalidRequest", msg)
    }
}
