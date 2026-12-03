package com.fabledsword.librarian.ui

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.LruCache
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import com.fabledsword.librarian.api.Kept
import com.fabledsword.librarian.api.PLACEHOLDER_BASE
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.IOException
import javax.inject.Inject
import javax.inject.Singleton

/**
 * Covers and portraits, fetched through the one HTTP client so they carry the
 * reader's token (the server's assets are behind sign-in), decoded at about
 * the size they are drawn, and kept in memory while the app runs — and on
 * the phone, through the API's kept client, for a library opened offline.
 *
 * Written here rather than taken from an image library: that would be a new
 * dependency, and this is all a shelf of covers needs.
 */
@Singleton
class Covers
    @Inject
    constructor(
        @Kept private val client: OkHttpClient,
    ) {
        private val cache =
            object : LruCache<String, Bitmap>(CACHE_BYTES) {
                override fun sizeOf(
                    key: String,
                    value: Bitmap,
                ): Int = value.byteCount
            }

        /** [path] is the server's own, such as `/api/assets/…`. Null when there is no picture to draw. */
        suspend fun load(
            path: String,
            widthPx: Int,
        ): ImageBitmap? {
            val key = "$path@$widthPx"
            val cached = cache.get(key)
            val bitmap = cached ?: withContext(Dispatchers.IO) { fetch(path, widthPx) }
            if (cached == null && bitmap != null) cache.put(key, bitmap)
            return bitmap?.asImageBitmap()
        }

        private fun fetch(
            path: String,
            widthPx: Int,
        ): Bitmap? {
            val request = Request.Builder().url(PLACEHOLDER_BASE.trimEnd('/') + path).build()
            val bytes =
                try {
                    client.newCall(request).execute().use { if (it.isSuccessful) it.body?.bytes() else null }
                } catch (ignored: IOException) {
                    // A cover that cannot be fetched is drawn as its plain tile.
                    null
                }
            return bytes?.let { decode(it, widthPx) }
        }

        private fun decode(
            bytes: ByteArray,
            widthPx: Int,
        ): Bitmap? {
            val bounds = BitmapFactory.Options()
            bounds.inJustDecodeBounds = true
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
            val options = BitmapFactory.Options()
            options.inSampleSize = sampleSize(bounds.outWidth, widthPx)
            return BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
        }

        private companion object {
            // An eighth of a typical 256 MB heap: a few hundred shelf covers.
            const val CACHE_BYTES = 32 * 1024 * 1024
        }
    }

/**
 * The largest power of two that still leaves the image at least [target]
 * pixels wide: BitmapFactory decodes at 1/n, and only powers of two are exact.
 */
fun sampleSize(
    width: Int,
    target: Int,
): Int {
    var size = 1
    while (target > 0 && width / (size * 2) >= target) {
        size *= 2
    }
    return size
}

val LocalCovers = staticCompositionLocalOf<Covers?> { null }

/** A cover, or its plain tile while it loads or when there is none. */
@Composable
fun Cover(
    path: String?,
    widthPx: Int,
    modifier: Modifier = Modifier,
) {
    val covers = LocalCovers.current
    val image by produceState<ImageBitmap?>(null, path, widthPx) {
        value = if (path != null && covers != null) covers.load(path, widthPx) else null
    }
    Box(modifier.clip(MaterialTheme.shapes.small).background(MaterialTheme.colorScheme.surfaceVariant)) {
        image?.let { Image(it, contentDescription = null, contentScale = ContentScale.Crop, modifier = modifier) }
    }
}
