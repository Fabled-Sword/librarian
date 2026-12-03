package com.fabledsword.librarian.api

import org.junit.jupiter.api.Test
import kotlin.test.assertEquals

class ApiFailureTest {
    @Test
    fun `the server's envelope becomes a failure in the server's own words`() {
        val body =
            """{"error":{"code":"validation_failed","message":"Check the form.",""" +
                """"fields":{"username":"Too short."}},"request_id":"abc/1"}"""
        val failure = serverFailure(422, body)
        assertEquals(422, failure.status)
        assertEquals("validation_failed", failure.code)
        assertEquals("Check the form.", failure.message)
        assertEquals(mapOf("username" to "Too short."), failure.fields)
        assertEquals("abc/1", failure.requestId)
    }

    @Test
    fun `an answer that is not the envelope still says what happened`() {
        for (body in listOf("<html>Bad Gateway</html>", "", null, """{"error":{}}""")) {
            val failure = serverFailure(502, body)
            assertEquals("http_502", failure.code, "body $body")
            assertEquals("The server answered 502.", failure.message, "body $body")
        }
    }
}
