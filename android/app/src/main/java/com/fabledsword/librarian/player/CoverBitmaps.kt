package com.fabledsword.librarian.player

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import androidx.annotation.OptIn
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.media3.common.util.BitmapLoader
import androidx.media3.common.util.UnstableApi
import com.fabledsword.librarian.ui.Covers
import com.google.common.util.concurrent.ListenableFuture
import com.google.common.util.concurrent.SettableFuture
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import java.io.IOException

/**
 * The notification's and lock screen's cover, fetched as every other cover
 * is: through [Covers], so it carries the reader's token. A track's artwork
 * URI is the server's own path, such as `/api/assets/…`.
 */
@OptIn(UnstableApi::class)
class CoverBitmaps(
    private val covers: Covers,
    private val scope: CoroutineScope,
) : BitmapLoader {
    override fun supportsMimeType(mimeType: String): Boolean = mimeType.startsWith("image/")

    override fun decodeBitmap(data: ByteArray): ListenableFuture<Bitmap> =
        settle { BitmapFactory.decodeByteArray(data, 0, data.size) }

    override fun loadBitmap(uri: Uri): ListenableFuture<Bitmap> =
        settle { covers.load(uri.toString(), ART_PX)?.asAndroidBitmap() }

    private fun settle(block: suspend () -> Bitmap?): ListenableFuture<Bitmap> {
        val future = SettableFuture.create<Bitmap>()
        scope.launch {
            val bitmap = block()
            if (bitmap != null) future.set(bitmap) else future.setException(IOException("No cover to show."))
        }
        return future
    }

    private companion object {
        // The lock screen's largest draw of it.
        const val ART_PX = 512
    }
}
