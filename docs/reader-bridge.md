# The reader bridge

The ebook reader (EPUB, MOBI, AZW3 and PDF) is one web page, `/books/{id}/read`.
Another app hosts it rather than drawing books a second way: the Android
client shows it in a WebView. This is the contract between the two, and
the reader's half of it is `web/src/lib/reader/bridge.ts`.

The bridge version is **1**. A message that changes shape bumps it.

## Opening the reader

1. Load `/books/{id}/read?embed` in the WebView.
   - `?embed` makes the page skip the app's sign-in check, navigation and
     player. The host is its session: every API call goes as a `request`,
     with one exception. With no `source`, the page fetches the book's file
     itself, from the `stream_url` the server lists, and reads a PDF in
     ranges. A WebView carries no token, so the host answers those GETs too:
     on Android, `shouldInterceptRequest` sends any GET under the server's
     `/api/` through the app's signed-in client, passing `Range` on and
     `Content-Range` back.
   - The page's own files (scripts, fonts, PDF.js's data under `/pdfjs/`)
     load from wherever the page was loaded from. A host reading offline
     serves those as well, from a copy it keeps. `GET /api/client/web` lists
     the whole build: `{build, files: [{path, size}]}`, paths from the
     server's root. `build` changes whenever the page does. Take the page
     itself from any `/books/{id}/read`, and keep its
     `Content-Security-Policy` header to serve with it.
   - Load it as a fresh document, not a client-side route. The reader's page is
     served under an enforced Content-Security-Policy, and only a fresh load
     gets the header.
2. When the page has loaded, create a message channel and post `connect` to
   the page's window, transferring one port. On Android:
   `WebViewCompat.createWebMessageChannel`, then
   `WebViewCompat.postWebMessage(webView, WebMessageCompat(json, arrayOf(port)), Uri.EMPTY)`.
3. The reader answers `ready` on the port. Every later message goes over the
   port, both ways.
4. **Until `ready` comes, offer again**, each time with a fresh channel. The
   page listens only once its scripts have run. That is after the document's
   load event, so a `connect` posted at "page finished" can arrive before
   anyone hears it, and a message nobody hears is gone. The reader takes the
   first `connect` it hears and ignores the rest. The host keeps the port that
   `ready` came back on and closes the others.

Every message is **JSON text**. Android's `WebMessage` carries only strings,
so the reader sends `JSON.stringify` of each message and parses what it is
sent. It also accepts plain objects, from a host in a browser. A file's bytes
cannot travel as JSON, so an Android host hands over a `source.url`.

If no `connect` arrives within 10 seconds, the page says it is opened by the
app and stops.

## Host → reader

| `type` | Fields | Meaning |
| --- | --- | --- |
| `fl-reader:connect` | `version`, `source?`, `curl?` | Sent on the **window**, with the port. `source` is the book's file when the host has it: `{ url, format }` (an offline copy the host serves, such as through `WebViewAssetLoader`) or `{ bytes: ArrayBuffer, format }`. Leave it out to stream the file the server lists. `format` is `epub`, `azw3`, `mobi` or `pdf`. `curl` is whether the host curls the page as it turns. A host that draws no curl leaves it out, and then the reader offers no such choice. |
| `response` | `id`, `status`, `body?` | The answer to a reader's `request` with the same `id`. `status` is the HTTP status. `body` is the JSON the server answered, including its error envelope on a failure. Status `0` means there is no answer: offline with nothing to stand in. |
| `turn` | `dir` (`1` or `-1`), `animate?` | A page on or back. `animate: false` turns without the slide, for a page curl the host draws itself. |
| `goTo` | `target` | A place: a CFI, a PDF page (`"12.35"`), a contents href. |

## Reader → host

| `type` | Fields | Meaning |
| --- | --- | --- |
| `ready` | `version` | Answers `connect`. |
| `request` | `id`, `method`, `path`, `body?` | A request the reader would have sent the server, such as `GET /api/books/{id}`. The host sends it on with its own credentials and answers with `response`. Offline, it answers from what it keeps, and queues writes to replay. |
| `opened` | `title`, `fixed`, `toc` | The book is open. `fixed` is true for a PDF. |
| `relocate` | `relocation` | Where the reader is after every move: `kind`, `value`, `fraction`, `section`, `page`, `excerpt`, `atEnd`. See `Relocation` in `engine.ts`. |
| `select` | `selected` | The selected text (`kind`, `value`, `text`), or `null` once there is none. |
| `drawn` | | A `turn` has finished and the new page is on the screen. |
| `error` | `message` | The book could not be opened, worded for the reader. |
| `turn` | `dir` (`1` or `-1`) | Sent only when `connect` said `curl: true` and the book is read a page at a time. A turn the reader was asked for (a swipe, a tap at the page's edge, its keys) is the host's: the host draws its curl and sends `turn` with `animate: false` back. With the curl off, the reader turns its own page. |
| `close` | | The reader's own back button was pressed. The host closes the reader. The book's page is the host's, not the WebView's. |
| `curl` | `on` | The reader chose in its Look panel whether the page curls. The host keeps the choice, and sends it in `connect` next time. |
| `gestures` | `host` | Whether the host may take a sideways drag across the page, for a page curl that follows the finger (see [A page curl](#a-page-curl)). Sent again whenever what it depends on changes. |
| `spread` | `spine` | Where the spine is while two pages lie side by side, as a share of the page's width (`0.5` is the middle), or `null` for one page, a book read right to left, or scrolling. Sent once the book is laid out, and again whenever it changes. A host's curl turns one page of the two, hinged at the spine (see [A page curl](#a-page-curl)). |
| `copy` | `text` | Copy these words to the clipboard. The reader's highlight bar offers Copy on a touch screen, where the host's own Copy / Share menu over a selection is switched off; a WebView's own clipboard may be refused, so the host writes it. |

## The requests a host must answer

All are relative to the server's `/api`. The host replays them as they are.

- **Opening:**
  - `GET /books/{id}`
  - `GET /books/{id}/tracks` (the files; not needed when `source` is given)
  - `GET /books/{id}/position`
  - `GET /account/reader` (the reader's look)
- **Place:** `PUT /books/{id}/position`.
  - The body carries `kind`, `value`, `progress_pct`, `label` and `stopped`.
  - It also carries `at`, the time the place was read, not the time it was
    sent.
  - Replay positions with their `at`. The server keeps the newest by `at`, so
    a replay never overwrites a later read.
- **Look:** `PUT /account/reader`
- **Bookmarks:**
  - `GET` and `POST /books/{id}/bookmarks`
  - `DELETE /books/{id}/bookmarks/{bookmarkID}`
- **Highlights:**
  - `GET` and `POST /books/{id}/highlights`
  - `PUT` and `DELETE /books/{id}/highlights/{highlightID}`
- **Finishing:** `POST` and `DELETE /books/{id}/finished`

A write made offline needs an answer the reader can use.
- **A new bookmark or highlight:** answer with the object as the server would
  return it. Give it an id of the host's own, and map that id to the server's
  on replay.
- **A position:** answer `{}`.

The reader waits 30 seconds for a `response`, then treats the request as
failed.

## A page curl

The reader slides between pages. A host that draws its own page curl does
this on each turn:

1. Picture what is on the screen: the page being left. On Android that is a
   `PixelCopy` of the window, since a WebView's own software draw can differ
   from the screen.
2. Cover the WebView with that picture, lying flat.
3. Send `turn` with `animate: false`.
4. Wait for `drawn`, then for the WebView to show a frame of it (Android's
   `postVisualStateCallback`).
5. Curl the picture away. Turning on, the live WebView beneath it is the new
   page. Turning back, the picture is the page beneath, and the page coming
   down over it is the live WebView.
6. A turn that falls back sends `turn` the other way, waits again as in step
   4, and only then uncovers the WebView.

The curl follows the finger when the host takes the drag itself. The reader
sends `gestures` with `host: true` while that is allowed: on a touch screen,
the book read a page at a time, the curl on, left to right, and no
highlighter, panel, selection or open highlight. The host takes a drag only
once it has gone sideways past the touch slop, and tells the page its touch
was cancelled (`touchcancel`). A tap is never taken. Otherwise a swipe is the
reader's, and with the curl on it sends `turn`, which the host plays as the
same curl.

A SPREAD TURNS ONE PAGE AT A TIME, as a book does. While the last `spread`
said where the spine is, the host curls only the page on the side being
turned, hinged at the spine:
- Turning on, the right-hand page lifts and comes over onto the left. Beneath
  it is the next right-hand page, the live WebView. The left-hand page being
  left stays where it was, pictured, until the turning page lands on it.
- The back of the turning page is the next left-hand page. After step 4 the
  host pictures the WebView again for it. On Android that is the WebView's own
  draw, since a `PixelCopy` of the window would picture the cover.
- Turning back is the same, mirrored: the left-hand page lifts and comes over
  onto the right, and its back is the previous right-hand page.

For a PDF, `drawn` waits for the page to be painted, but for no more than five
seconds. Skip the curl, and keep the slide, when the device asks for reduced
motion.
