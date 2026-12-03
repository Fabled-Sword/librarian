package com.fabledsword.librarian.offline

import com.fabledsword.librarian.offline.OfflineAnswers.Companion.CREATED
import com.fabledsword.librarian.offline.OfflineAnswers.Companion.NO_CONTENT
import com.fabledsword.librarian.offline.OfflineAnswers.Companion.OK
import com.fabledsword.librarian.offline.OfflineStore.Companion.editionOf
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive
import java.time.Instant

/**
 * A kept book's bookmarks and highlights, as lists the server answered
 * (`{"bookmarks":[…]}`, `{"highlights":[…]}`), kept in step with each write:
 * one the server took, or one made offline under an id of the phone's own.
 */
class KeptMarks(
    private val store: OfflineStore,
    private val now: () -> Instant,
    private val newId: () -> String,
) {
    /** `/api/books/{id}/bookmarks` and the like. */
    fun isList(path: String): Boolean = collectionOf(path) != null

    /** A bookmark or a highlight: added, changed or taken away in its kept list. */
    fun apply(
        method: String,
        path: String,
        sent: JsonObject?,
        served: JsonObject?,
        made: String?,
    ): Answer? {
        val collection = collectionOf(path)
        val item = itemOf(path)
        return when {
            collection != null && method == "POST" -> added(collection, served ?: madeOffline(sent, made))
            item != null && method == "PUT" -> changed(item, served ?: sent.orEmpty())
            item != null && method == "DELETE" -> removed(item)
            else -> null
        }
    }

    private fun madeOffline(
        sent: JsonObject?,
        made: String?,
    ): JsonObject {
        val stamp = JsonPrimitive(now().toString())
        val fields = mapOf("id" to JsonPrimitive(made ?: newId()), "created_at" to stamp, "updated_at" to stamp)
        return JsonObject(sent.orEmpty() + fields + ("mine" to JsonPrimitive(true)))
    }

    private fun added(
        collection: Collection,
        item: JsonObject,
    ): Answer {
        edit(collection) { it + item }
        return Answer(CREATED, item)
    }

    private fun changed(
        item: Item,
        update: JsonObject,
    ): Answer {
        var result: JsonObject = update
        edit(item.collection) { list ->
            list.map { old ->
                if (old.id() == item.id) JsonObject(old + update).also { result = it } else old
            }
        }
        return Answer(OK, result)
    }

    private fun removed(item: Item): Answer {
        edit(item.collection) { list -> list.filter { it.id() != item.id } }
        return Answer(NO_CONTENT)
    }

    private fun edit(
        collection: Collection,
        change: (List<JsonObject>) -> List<JsonObject>,
    ) {
        val kept = store.answer(collection.path)?.let(::parsed) as? JsonObject
        val list = (kept?.get(collection.key) as? JsonArray)?.filterIsInstance<JsonObject>().orEmpty()
        val next = JsonObject(kept.orEmpty() + (collection.key to JsonArray(change(list))))
        store.remember(collection.path, next.toString())
    }

    /** `/api/books/{id}/bookmarks` and the like: where the list is kept, and under which key. */
    private data class Collection(
        val path: String,
        val key: String,
    )

    private data class Item(
        val collection: Collection,
        val id: String,
    )

    private fun collectionOf(path: String): Collection? {
        val key = path.substringAfterLast('/')
        return Collection(path, key).takeIf { key in MARKS && editionOf(path) != null }
    }

    private fun itemOf(path: String): Item? {
        val parent = path.substringBeforeLast('/')
        val collection = collectionOf(parent) ?: return null
        return Item(collection, path.substringAfterLast('/'))
    }

    private fun JsonObject.id(): String? = this["id"]?.jsonPrimitive?.contentOrNull

    private companion object {
        val MARKS = setOf("bookmarks", "highlights")
    }
}
