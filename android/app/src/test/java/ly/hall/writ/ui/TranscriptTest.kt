package ly.hall.writ.ui

import java.util.Base64
import ly.hall.writ.data.Event
import org.junit.Assert.assertEquals
import org.junit.Test

class TranscriptTest {
    private fun chunk(bytes: ByteArray, kind: String = "stdout") =
        Event(0, "", kind, Base64.getEncoder().encodeToString(bytes))

    @Test fun oneEventCanProduceManyRows() {
        val rows = lines(listOf(chunk("one\ntwo\n\nthree\n".toByteArray())))
        assertEquals(listOf("one", "two", "", "three"), rows.map { row -> row.joinToString("") { it.text } })
    }

    @Test fun splitCharactersAndInterleavedStreamsKeepTheirStyles() {
        val bytes = "✓".toByteArray()
        val rows = lines(listOf(
            chunk(bytes.copyOfRange(0, 1)),
            chunk("warning: ".toByteArray(), "stderr"),
            chunk(bytes.copyOfRange(1, bytes.size)),
            chunk("ended".toByteArray(), "note"),
        ))
        assertEquals(listOf(Span("warning: ", "stderr"), Span("✓", "stdout")), rows.first())
        assertEquals(listOf(Span("ended", "note")), rows.last())
    }
}
