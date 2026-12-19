package ly.hall.writ.ui

import java.time.Duration
import java.time.Instant
import ly.hall.writ.data.Grant
import org.junit.Assert.assertEquals
import org.junit.Test

class AccessTimeTest {
    private val now = Instant.parse("2026-12-20T00:00:00Z")

    @Test fun remainingTimeRoundsUpOnlyPartialMinutes() {
        assertEquals("30 min", humanSpan(Duration.ofMinutes(30).minusMillis(1)))
        assertEquals("1 h", humanSpan(Duration.ofMinutes(60)))
        assertEquals("1 h 1 min", humanSpan(Duration.ofHours(1).plusSeconds(1)))
        assertEquals("0 min", humanSpan(Duration.ofMillis(-1)))
    }

    @Test fun longerLeasesKeepHoursAndMinutes() {
        assertEquals("1 day 4 h 5 min", humanSpan(Duration.ofDays(1).plusMinutes(245)))
        assertEquals("7 days", humanSpan(Duration.ofDays(7)))
    }

    @Test fun nearExpiryIsMarkedAsANewDuration() {
        val grant = Grant(
            id = "request", serial = 1, agent = "agent", state = "pending", name = "Check logs",
            reason = "", publicKey = "", createdAt = now.toString(), requestedExpiresAt = now.plusSeconds(61).toString(),
        )
        assertEquals(now.plusSeconds(61) to false, requestedLease(grant, now))
        val later = now.plusSeconds(1)
        assertEquals(later.plus(FALLBACK_LEASE) to true, requestedLease(grant, later))
    }
}
