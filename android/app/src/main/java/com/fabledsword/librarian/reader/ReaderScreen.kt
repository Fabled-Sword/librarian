package com.fabledsword.librarian.reader

import android.annotation.SuppressLint
import android.content.Context
import android.net.Uri
import android.view.ViewGroup
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.webkit.WebMessage
import android.webkit.WebMessagePort
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.fabledsword.librarian.library.Empty
import com.fabledsword.librarian.library.TopLine
import com.fabledsword.librarian.nav.Route
import com.fabledsword.librarian.offline.PageFile
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.floatOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonPrimitive
import java.io.ByteArrayInputStream
import java.io.FileInputStream

/**
 * The web reader, hosted: the server's own reader page in a WebView, talking
 * to the app over a message port (docs/reader-bridge.md). The page turns its
 * own pages with its slide; with the page curl on, it asks the app to turn
 * instead, and the app draws the curl over it.
 *
 * NO BAR OF THE APP'S OWN above it. The reader's header is the chrome — its
 * back button asks the app to close, and the page curl is chosen in its Look
 * panel with the rest of how the book looks.
 */
@Composable
fun ReaderScreen(
    route: Route.Reader,
    back: () -> Unit,
    model: ReaderViewModel = viewModel(key = "reader:${route.id}"),
) {
    val state by model.state.collectAsStateWithLifecycle()
    val page = model.pageFor(route.id)
    LaunchedEffect(state.closed) { if (state.closed) back() }
    Column {
        if (!state.ready || page == null) TopLine(title = route.title, back = back)
        state.problem?.let { Empty(it) }
        when {
            page == null -> Empty("Sign in to read.")
            state.ready -> Hosted(page, state.curl, model)
            else -> Empty("Opening…")
        }
    }
}

/** The WebView, its port, and the curl drawn over it while a turn runs. */
@Composable
private fun Hosted(
    page: String,
    curl: Boolean,
    model: ReaderViewModel,
) {
    val scope = rememberCoroutineScope()
    val bridge = remember { Bridge() }
    val curling by rememberUpdatedState(curl)
    val turner =
        remember {
            PageTurner(
                scope,
                view = { bridge.view },
                stillTurn = { dir -> bridge.view?.let { bridge.stillTurn(it, dir) } },
                slide = { dir -> bridge.post(turnMessage(dir, animate = true)) },
            )
        }
    DisposableEffect(Unit) { onDispose { bridge.close() } }

    // The reader asks for a turn when the curl is on (a tap at the page's
    // edge, its keys, a swipe it kept): the same curl, played. A drag the
    // app takes itself, while the reader allows it, is the curl following
    // the finger. No tap zones of the app's own over the page: they would
    // sit on the reader's header, its panel and its buttons.
    bridge.asked = { dir -> if (curling) turner.asked(dir) else bridge.post(turnMessage(dir, animate = true)) }
    bridge.drags = turner
    bridge.spine = { turner.spine = it }

    Box(Modifier.fillMaxSize()) {
        AndroidView(
            factory = { bridge.open(it, page, model, curl) },
            modifier = Modifier.fillMaxSize(),
        )
        turner.turn?.let { TurnOverlay(it, Modifier.fillMaxSize()) }
    }
}

/** The host's end of the message channel, and the WebView it talks to. */
private class Bridge {
    var view: QuietWebView? = null

    /** A turn the reader asked the app to draw. */
    var asked: ((Int) -> Unit)? = null

    /** Who takes a drag across the page, handed to the WebView while the reader allows it (`gestures`). */
    var drags: Drags? = null

    /** Where the reader's spine is while it shows two pages, or null for one (`spread`). */
    var spine: ((Float?) -> Unit)? = null
    private val offers = Offers<WebMessagePort>(CONNECT_ATTEMPTS) { it.close() }
    private var drawn: CompletableDeferred<Unit>? = null

    @SuppressLint("SetJavaScriptEnabled")
    fun open(
        context: Context,
        page: String,
        model: ReaderViewModel,
        curl: Boolean,
    ): WebView {
        val web = QuietWebView(context)
        // Told it fills its place. Compose hands a view WRAP_CONTENT, and a
        // WebView whose height wraps its content lays the page out at no
        // height at all, so the reader's 100dvh came to nothing: its header,
        // then a sliver where the book should be.
        web.layoutParams = ViewGroup.LayoutParams(MATCH_PARENT, MATCH_PARENT)
        // The reader is a script, and keeps the reader's look in its storage.
        web.settings.javaScriptEnabled = true
        web.settings.domStorageEnabled = true
        web.webViewClient =
            object : WebViewClient() {
                override fun onPageFinished(
                    view: WebView,
                    url: String?,
                ) {
                    connect(view, curl, model::heard)
                }

                // The page fetches the book's file itself, and a WebView has
                // no token: the API's answers come through the app instead.
                override fun shouldInterceptRequest(
                    view: WebView,
                    request: WebResourceRequest,
                ): WebResourceResponse? = viaApp(model, request)
            }
        web.loadUrl(page)
        view = web
        return web
    }

    private var connecting = false

    /** Once the page has loaded: offers of a channel, until the reader answers on one (step 4 of the contract). */
    private fun connect(
        web: WebView,
        curl: Boolean,
        heard: (JsonObject, (String) -> Unit) -> Unit,
    ) {
        if (connecting) return
        connecting = true
        offer(web, curl, heard)
    }

    private fun offer(
        web: WebView,
        curl: Boolean,
        heard: (JsonObject, (String) -> Unit) -> Unit,
    ) {
        if (view == null || !offers.due()) return
        val (ours, theirs) = web.createWebMessageChannel()
        ours.setWebMessageCallback(
            object : WebMessagePort.WebMessageCallback() {
                override fun onMessage(
                    port: WebMessagePort,
                    message: WebMessage,
                ) {
                    val said = message.data?.let(::readerMessage) ?: return
                    if (said.type() == "ready") offers.take(port)
                    if (port !== offers.taken) return
                    when (said.type()) {
                        "drawn" -> drawn?.complete(Unit)
                        "turn" -> said["dir"]?.jsonPrimitive?.intOrNull?.let { asked?.invoke(it) }
                        "copy" -> said["text"]?.jsonPrimitive?.contentOrNull?.let { copyToClipboard(web.context, it) }
                        "gestures" -> view?.drags = drags.takeIf { said["host"]?.jsonPrimitive?.booleanOrNull == true }
                        "spread" -> spine?.invoke(said["spine"]?.jsonPrimitive?.floatOrNull)
                    }
                    heard(said) { reply -> post(reply) }
                }
            },
        )
        offers.offered(ours)
        web.postWebMessage(WebMessage(connectMessage(curl), arrayOf(theirs)), Uri.EMPTY)
        web.postDelayed({ offer(web, curl, heard) }, CONNECT_EVERY_MS)
    }

    fun post(message: String) {
        offers.taken?.postMessage(WebMessage(message))
    }

    /**
     * The reader turned a page without its slide, under a curl: returns once
     * the new page is on the screen — the reader has drawn it, and the
     * WebView a frame of it — or the reader's own bound has passed.
     */
    suspend fun stillTurn(
        web: WebView,
        dir: Int,
    ) {
        val done = CompletableDeferred<Unit>().also { drawn = it }
        post(turnMessage(dir, animate = false))
        withTimeoutOrNull(DRAWN_WITHIN_MS) { done.await() }
        visualState(web)
    }

    fun close() {
        offers.closeAll()
        view?.destroy()
        view = null
    }
}

/** A GET of the server's API, answered through the app; null leaves anything else to the WebView. */
private fun viaApp(
    model: ReaderViewModel,
    request: WebResourceRequest,
): WebResourceResponse? {
    val url = request.url.toString()
    val path = model.apiPath(url)
    return when {
        request.method != "GET" -> null
        path == null -> model.pageFile(url)?.let(::served)
        else -> viaClient(model, path, request)
    }
}

/** A GET of the API, the book's file: from the phone when kept, otherwise with the reader's token. */
private fun viaClient(
    model: ReaderViewModel,
    path: String,
    request: WebResourceRequest,
): WebResourceResponse {
    val range =
        request.requestHeaders.entries
            .firstOrNull { it.key.equals("Range", ignoreCase = true) }
            ?.value
    val got = model.fetch(path, range)
    return if (got == null) {
        unreachable()
    } else {
        WebResourceResponse(got.mime, null, got.status, got.reason, got.headers, got.body)
    }
}

/** One of the page's own files, from the phone's copy. */
private fun served(file: PageFile): WebResourceResponse =
    WebResourceResponse(file.mime, null, OK, "OK", file.headers, FileInputStream(file.file))

/** Nothing answered: a failure the page reports, not a load the WebView tries itself without the token. */
private fun unreachable(): WebResourceResponse =
    WebResourceResponse(
        "text/plain",
        "utf-8",
        BAD_GATEWAY,
        "Bad Gateway",
        emptyMap(),
        ByteArrayInputStream(ByteArray(0)),
    )

private const val BAD_GATEWAY = 502
private const val OK = 200

// A fresh offer of the channel every quarter second, for as long as the
// reader itself waits for one (CONNECT_WITHIN_MS in bridge.ts, ten seconds).
private const val CONNECT_EVERY_MS = 250L
private const val CONNECT_ATTEMPTS = 40

// The reader's own bound on a PDF page's paint, as the contract says.
private const val DRAWN_WITHIN_MS = 5_000L
