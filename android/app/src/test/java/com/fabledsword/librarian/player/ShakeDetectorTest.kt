package com.fabledsword.librarian.player

import org.junit.jupiter.api.Test
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class ShakeDetectorTest {
    private val still = floatArrayOf(0f, 0f, 9.81f)
    private val jolt = floatArrayOf(20f, 15f, 9.81f) // about 2.7 g

    private fun ShakeDetector.read(
        v: FloatArray,
        at: Long,
    ) = sample(v[0], v[1], v[2], at)

    @Test
    fun `two jolts close together are a shake, and it counts once`() {
        val shake = ShakeDetector()
        assertFalse(shake.read(jolt, 0))
        assertTrue(shake.read(jolt, 300))
        // The hand goes on shaking: one shake, not three.
        assertFalse(shake.read(jolt, 600))
        assertFalse(shake.read(jolt, 900))
        // Once it has rested, another shake is another.
        assertFalse(shake.read(jolt, 3_000))
        assertTrue(shake.read(jolt, 3_300))
    }

    @Test
    fun `a phone at rest, a single knock, or one jolt read twice is no shake`() {
        val shake = ShakeDetector()
        for (at in 0L..2_000L step 50) assertFalse(shake.read(still, at))
        assertFalse(shake.read(jolt, 5_000))
        assertFalse(shake.read(still, 5_300))
        // The second jolt long after the first: a knock, then another knock.
        assertFalse(shake.read(jolt, 7_000))
        // The same jolt in two readings a few milliseconds apart.
        val twice = ShakeDetector()
        assertFalse(twice.read(jolt, 0))
        assertFalse(twice.read(jolt, 20))
    }
}
