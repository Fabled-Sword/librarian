package com.fabledsword.librarian.update

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals

// The trip to "install unknown apps" must not lose the update. Coming back
// carries on, or says it could not.
class AfterAskingTest {
    @Test
    fun `back from allowing installs, the update the reader asked for carries on`() {
        assertEquals(AfterAsking.Fetch, afterAsking(asked = true, mayInstall = true, offered = true, busy = false))
    }

    @Test
    fun `back without allowing them, the offer stays and the reader is told`() {
        assertEquals(AfterAsking.Refused, afterAsking(asked = true, mayInstall = false, offered = true, busy = false))
    }

    @Test
    fun `restarted on that page, it waits for the offer to be known again`() {
        assertEquals(AfterAsking.Wait, afterAsking(asked = true, mayInstall = true, offered = false, busy = false))
    }

    @Test
    fun `nothing happens on a return nobody asked for, or during an install`() {
        assertEquals(AfterAsking.Wait, afterAsking(asked = false, mayInstall = true, offered = true, busy = false))
        assertEquals(AfterAsking.Wait, afterAsking(asked = true, mayInstall = true, offered = true, busy = true))
    }
}
