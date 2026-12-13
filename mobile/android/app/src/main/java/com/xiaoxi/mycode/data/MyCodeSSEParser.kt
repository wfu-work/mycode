package com.xiaoxi.mycode.data

import java.io.ByteArrayOutputStream

data class MyCodeSSEFrame(
    val seq: Long,
    val event: String,
    val data: String
)

/**
 * Incremental byte-level Server-Sent Events parser.
 * Mirrors iOS's MyCodeSSEParser so blank-line (`\n\n`) frame terminators are always
 * honored immediately even across arbitrary chunk boundaries.
 */
class MyCodeSSEParser(initialSeq: Long = 0L) {
    private val lineBuffer = ByteArrayOutputStream(128)
    private var currentId: Long = initialSeq
    private var currentEvent: String = "message"
    private val dataLines = mutableListOf<String>()

    fun feed(byteVal: Int): MyCodeSSEFrame? {
        if (byteVal == '\n'.code) {
            val raw = lineBuffer.toByteArray()
            lineBuffer.reset()
            val len = if (raw.isNotEmpty() && raw.last() == '\r'.code.toByte()) raw.size - 1 else raw.size
            val line = String(raw, 0, len, Charsets.UTF_8)
            return processLine(line)
        }
        lineBuffer.write(byteVal)
        return null
    }

    private fun processLine(line: String): MyCodeSSEFrame? {
        if (line.isEmpty()) {
            if (dataLines.isEmpty()) return null
            val payload = dataLines.joinToString("\n")
            val frame = MyCodeSSEFrame(seq = currentId, event = currentEvent, data = payload)
            currentEvent = "message"
            dataLines.clear()
            return frame
        }
        if (line.startsWith(":")) {
            return null // comment / heartbeat ping
        }
        when {
            line.startsWith("id:") -> {
                line.substring(3).trim().toLongOrNull()?.let { currentId = it }
            }
            line.startsWith("event:") -> {
                currentEvent = line.substring(6).trim().ifEmpty { "message" }
            }
            line.startsWith("data:") -> {
                var payload = line.substring(5)
                if (payload.startsWith(" ")) payload = payload.substring(1)
                dataLines.add(payload)
            }
        }
        return null
    }
}
