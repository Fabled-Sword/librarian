package com.fabledsword.librarian.ui

import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.DateTimeParseException
import java.time.format.FormatStyle
import java.util.Locale

private const val KIB = 1024L
private const val MIB = KIB * 1024
private const val GIB = MIB * 1024

/**
 * A byte count in the largest unit that keeps it a small number: the web's
 * fileSize (web/src/lib/format.ts), so the app and the web say one size in one
 * way. One decimal at GB and none below it.
 */
fun fileSize(bytes: Long): String =
    when {
        bytes >= GIB -> String.format(Locale.ROOT, "%.1f GB", bytes.toDouble() / GIB)
        bytes >= MIB -> "${Math.round(bytes.toDouble() / MIB)} MB"
        else -> "${Math.round(bytes.toDouble() / KIB)} kB"
    }

private const val SECONDS_PER_HOUR = 3600L
private const val SECONDS_PER_MINUTE = 60.0
private const val MINUTES_PER_HOUR = 60L

/** "12h 04m", the web's runtime: hours and minutes, never seconds. Empty for none. */
fun runtime(seconds: Long?): String {
    val total = seconds ?: 0L
    val hours = total / SECONDS_PER_HOUR
    val minutes = Math.round((total % SECONDS_PER_HOUR) / SECONDS_PER_MINUTE)
    return when {
        total <= 0 -> ""
        // 59m30s would otherwise read "0h 60m".
        minutes == MINUTES_PER_HOUR -> "${hours + 1}h 00m"
        hours == 0L -> "${minutes}m"
        else -> "${hours}h ${minutes.toString().padStart(2, '0')}m"
    }
}

/** How a medium reads: "Audiobook", or with [many] "Audiobooks". */
fun mediumLabel(
    medium: String,
    many: Boolean = false,
): String {
    val s = if (many) "s" else ""
    return when (medium) {
        "audiobook" -> "Audiobook$s"
        "ebook" -> "Ebook$s"
        else -> medium
    }
}

/** "1 book", "3 books". */
fun count(
    n: Int,
    one: String,
    many: String = "${one}s",
): String = "$n ${if (n == 1) one else many}"

/** "a, b and c": names as a sentence says them. */
fun joinNames(names: List<String>): String =
    if (names.size <= 1) names.joinToString("") else names.dropLast(1).joinToString(", ") + " and " + names.last()

/** The server's progress_pct, a percentage, as the 0-to-1 a progress bar draws. */
fun throughFraction(percent: Double): Float = (percent / PERCENT).toFloat().coerceIn(0f, 1f)

private const val PERCENT = 100.0

/** "1:02:03", or "2:03" under an hour: a place in a book, as a player shows it. */
fun clock(seconds: Double): String {
    val whole = seconds.coerceAtLeast(0.0).toLong()
    val h = whole / CLOCK_HOUR
    val m = whole % CLOCK_HOUR / CLOCK_MINUTE
    val s = (whole % CLOCK_MINUTE).toString().padStart(2, '0')
    return if (h > 0) "$h:${m.toString().padStart(2, '0')}:$s" else "$m:$s"
}

private const val CLOCK_HOUR = 3600L
private const val CLOCK_MINUTE = 60L

/** "1×", "1.5×", "1.75×". */
fun speedLabel(speed: Float): String = speed.toBigDecimal().stripTrailingZeros().toPlainString() + "×"

/**
 * A moment as the reader's own clock and language say it, the web's `when`:
 * empty for nothing, or for a time that will not parse, rather than a wrong one.
 */
fun moment(
    stamp: String?,
    zone: ZoneId = ZoneId.systemDefault(),
    locale: Locale = Locale.getDefault(),
): String =
    try {
        if (stamp.isNullOrEmpty()) {
            ""
        } else {
            Instant
                .parse(stamp)
                .atZone(zone)
                .format(DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.SHORT).withLocale(locale))
        }
    } catch (ignored: DateTimeParseException) {
        ""
    }
