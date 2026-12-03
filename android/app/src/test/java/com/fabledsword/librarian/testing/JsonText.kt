package com.fabledsword.librarian.testing

import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive

/**
 * The text at [keys] in a JSON answer, one object deeper per key:
 * `answer.textAt("body", "error", "code")`. Null when a step is missing or is
 * not an object, so an assertion on it fails with what was there instead.
 */
fun JsonElement?.textAt(vararg keys: String): String? =
    keys.fold(this) { at, key -> (at as? JsonObject)?.get(key) }?.jsonPrimitive?.content
