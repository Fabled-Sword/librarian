package com.fabledsword.librarian.nav

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class NavigationTest {
    @Test
    fun `back walks the stack down to the library, and no further`() {
        val navigation = Navigation()
        navigation.go(Route.Book("b1"))
        navigation.go(Route.Book("b1"))
        navigation.go(Route.Author("p1", "Jack London"))
        assertEquals(listOf(Route.Home, Route.Book("b1"), Route.Author("p1", "Jack London")), navigation.stack.value)
        assertTrue(navigation.back())
        assertTrue(navigation.back())
        assertFalse(navigation.back())
        assertEquals(listOf<Route>(Route.Home), navigation.stack.value)
    }
}
