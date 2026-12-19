package ly.hall.writ.ui

import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

private val dayTime = DateTimeFormatter.ofPattern("MMM d, HH:mm", Locale.getDefault()).withZone(ZoneId.systemDefault())
private val fullTime = DateTimeFormatter.ofPattern("MMM d, HH:mm:ss", Locale.getDefault()).withZone(ZoneId.systemDefault())

private val hourMinute = DateTimeFormatter.ofPattern("HH:mm", Locale.getDefault()).withZone(ZoneId.systemDefault())

fun Instant.short(): String = dayTime.format(this)

/** "03:10" today, "Dec 21, 03:10" otherwise. */
fun Instant.clock(): String {
    val zone = ZoneId.systemDefault()
    return if (atZone(zone).toLocalDate() == Instant.now().atZone(zone).toLocalDate()) hourMinute.format(this) else short()
}
fun Instant.full(): String = fullTime.format(this)

/** "in 1h 5m", "3m ago". */
fun Instant.relative(now: Instant = Instant.now()): String {
    val d = Duration.between(now, this)
    val text = span(d.abs())
    return if (d.isNegative) "$text ago" else "in $text"
}

fun span(d: Duration): String = when {
    d.toDays() >= 1 -> "${d.toDays()}d ${d.toHoursPart()}h"
    d.toHours() >= 1 -> "${d.toHours()}h ${d.toMinutesPart()}m"
    d.toMinutes() >= 1 -> "${d.toMinutes()}m"
    else -> "${d.seconds}s"
}

fun machinesLabel(machines: List<String>): String =
    if (machines == listOf("*")) "all machines" else machines.joinToString(", ")
