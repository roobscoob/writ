package ly.hall.writ.ui

import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

private val dayTime = DateTimeFormatter.ofPattern("MMM d, HH:mm")
private val fullTime = DateTimeFormatter.ofPattern("MMM d, HH:mm:ss")
private val hourMinute = DateTimeFormatter.ofPattern("HH:mm")

private fun Instant.local(format: DateTimeFormatter): String =
    format.withLocale(Locale.getDefault()).format(atZone(ZoneId.systemDefault()))

fun Instant.short(): String = local(dayTime)
fun Instant.timeOnly(): String = local(hourMinute)

/** "03:10" today, "Dec 21, 03:10" otherwise. */
fun Instant.clock(): String {
    val zone = ZoneId.systemDefault()
    return if (atZone(zone).toLocalDate() == Instant.now().atZone(zone).toLocalDate()) timeOnly() else short()
}
fun Instant.full(): String = local(fullTime)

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

/** Round up partial minutes so 29:59 remaining reads as 30 min, not 29. */
fun humanSpan(d: Duration): String {
    if (d.isNegative || d.isZero) return "0 min"
    val minutes = d.toMinutes() + if (d.seconds % 60 > 0 || d.nano > 0) 1 else 0
    val days = minutes / 1440
    val hours = minutes / 60 % 24
    val remainder = minutes % 60
    return buildList {
        if (days > 0) add(if (days == 1L) "1 day" else "$days days")
        if (hours > 0) add("$hours h")
        if (remainder > 0 || isEmpty()) add("$remainder min")
    }.joinToString(" ")
}

fun machinesLabel(machines: List<String>): String =
    if (machines == listOf("*")) "all machines" else machines.joinToString(", ")
