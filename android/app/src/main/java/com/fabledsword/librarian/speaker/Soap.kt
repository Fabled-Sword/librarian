package com.fabledsword.librarian.speaker

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.HttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.w3c.dom.Element
import org.w3c.dom.Node
import java.io.IOException
import java.io.StringWriter
import java.util.concurrent.TimeUnit
import javax.xml.transform.OutputKeys
import javax.xml.transform.TransformerFactory
import javax.xml.transform.dom.DOMSource
import javax.xml.transform.stream.StreamResult

/**
 * The client a phone talks to speakers with: not the app's, whose
 * interceptors add the server's address and the reader's token, neither of
 * which a speaker on the LAN should be sent. A speaker that will not take a
 * connection in seconds is not there. Its answer may take longer: a Sonos
 * answers Play or a Seek only once it has opened the file and found the place,
 * and a long part through the server's bandwidth ceiling takes more than ten
 * seconds to open.
 */
fun speakerHttpClient(): OkHttpClient =
    OkHttpClient
        .Builder()
        .connectTimeout(CONNECT_TIMEOUT_SECONDS, TimeUnit.SECONDS)
        .readTimeout(READ_TIMEOUT_SECONDS, TimeUnit.SECONDS)
        .build()

/**
 * A UPnP action, sent as SOAP 1.1 and answered as the flat map of the
 * response's arguments. Hand-rolled: every UPnP response is a list of named
 * strings, and a UPnP library would be most of the app's size for that.
 */
class SoapClient(
    private val http: OkHttpClient,
) {
    /**
     * Sends [action] of [service] to [control], with [args] in the order
     * given; some renderers read them by position.
     *
     * @throws SoapFault when the speaker refuses the action.
     * @throws IOException when it cannot be reached.
     */
    suspend fun call(
        control: HttpUrl,
        service: String,
        action: String,
        args: Map<String, String> = emptyMap(),
    ): Map<String, String> =
        withContext(Dispatchers.IO) {
            val request =
                Request
                    .Builder()
                    .url(control)
                    .post(soapEnvelope(service, action, args).toRequestBody(SOAP_TYPE.toMediaType()))
                    .header("SOAPACTION", "\"$service#$action\"")
                    .build()
            http.newCall(request).execute().use { response ->
                val body = response.body?.string().orEmpty()
                if (!response.isSuccessful) throw faultOf(body, response.code)
                responseArgs(body, action)
            }
        }
}

/**
 * A speaker's refusal. [code] is UPnP's: 701 a transition it cannot make
 * now, 714 a resource it will not play, and on a Sonos 1023 metadata it
 * will not take.
 */
class SoapFault(
    val code: String,
    val description: String,
) : IOException("UPnP error $code${if (description.isBlank()) "" else ": $description"}")

internal fun soapEnvelope(
    service: String,
    action: String,
    args: Map<String, String>,
): String =
    buildString {
        append("<?xml version=\"1.0\" encoding=\"utf-8\"?>")
        append("<s:Envelope xmlns:s=\"http://schemas.xmlsoap.org/soap/envelope/\"")
        append(" s:encodingStyle=\"http://schemas.xmlsoap.org/soap/encoding/\"><s:Body>")
        append("<u:$action xmlns:u=\"").append(xmlEscape(service)).append("\">")
        args.forEach { (name, value) -> append("<$name>").append(xmlEscape(value)).append("</$name>") }
        append("</u:$action></s:Body></s:Envelope>")
    }

/**
 * The arguments of `<actionResponse>`. An argument holding a document is
 * usually escaped text, which DOM hands back as the document; some Sonos
 * firmware sends ZoneGroupState as elements instead, which are written back
 * out as the document they are.
 */
internal fun responseArgs(
    body: String,
    action: String,
): Map<String, String> {
    val response = parseXml(body)?.descendants("${action}Response")?.firstOrNull()
    val out = linkedMapOf<String, String>()
    response?.children()?.forEach { arg ->
        out[arg.localName ?: arg.tagName] = if (arg.children().isEmpty()) arg.textContent.orEmpty() else inner(arg)
    }
    return out
}

internal fun faultOf(
    body: String,
    status: Int,
): SoapFault {
    val doc = parseXml(body)
    val code = doc?.firstText("errorCode")
    val description = doc?.firstText("errorDescription")
    return SoapFault(code ?: "HTTP $status", description.orEmpty())
}

private fun Node.firstText(name: String): String? =
    descendants(name)
        .firstOrNull()
        ?.textContent
        ?.trim()

private fun Element.children(): List<Element> {
    val nodes = childNodes
    return (0 until nodes.length).mapNotNull { nodes.item(it) as? Element }
}

private fun inner(element: Element): String {
    val transformer = TransformerFactory.newInstance().newTransformer()
    transformer.setOutputProperty(OutputKeys.OMIT_XML_DECLARATION, "yes")
    return element.children().joinToString("") { child ->
        StringWriter().also { transformer.transform(DOMSource(child), StreamResult(it)) }.toString()
    }
}

private const val SOAP_TYPE = "text/xml; charset=\"utf-8\""
private const val CONNECT_TIMEOUT_SECONDS = 2L
private const val READ_TIMEOUT_SECONDS = 30L
