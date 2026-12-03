package com.fabledsword.librarian.speaker

import org.w3c.dom.Document
import org.w3c.dom.Element
import org.w3c.dom.Node
import org.xml.sax.InputSource
import java.io.StringReader
import javax.xml.parsers.DocumentBuilderFactory

/**
 * What a speaker says, read as a tree. DOM rather than Android's pull parser:
 * the JVM's own javax.xml is on the phone and in the unit tests alike, so
 * parsing is tested with no Android stub and no added dependency.
 *
 * Every lookup is by LOCAL name. Renderers disagree about prefixes, and a
 * Sonos and a television can name the same element three ways.
 */
internal fun parseXml(xml: String): Document? =
    runCatching {
        val factory = DocumentBuilderFactory.newInstance()
        factory.isNamespaceAware = true
        // A speaker's document has no business declaring entities. Refused
        // where the platform's parser lets that be said; Android's ignores
        // external entities regardless.
        runCatching { factory.setFeature("http://apache.org/xml/features/disallow-doctype-decl", true) }
        factory.newDocumentBuilder().parse(InputSource(StringReader(xml)))
    }.getOrNull()

/** Every element under this one named [name], however deep. */
internal fun Node.descendants(name: String): List<Element> {
    val out = mutableListOf<Element>()
    val children = childNodes
    for (i in 0 until children.length) {
        val child = children.item(i)
        if (child is Element) {
            if (child.localNameOrTag() == name) out += child
            out += child.descendants(name)
        }
    }
    return out
}

/** The first element directly under this one named [name]. */
internal fun Element.child(name: String): Element? {
    val children = childNodes
    for (i in 0 until children.length) {
        val child = children.item(i)
        if (child is Element && child.localNameOrTag() == name) return child
    }
    return null
}

/** The trimmed text of the first [name] directly under this one, or "". */
internal fun Element.childText(name: String): String = child(name)?.textContent?.trim().orEmpty()

private fun Element.localNameOrTag(): String = localName ?: tagName.substringAfter(':')

/** Escapes a value for an XML text node or attribute. */
internal fun xmlEscape(value: String): String =
    value
        .replace("&", "&amp;")
        .replace("<", "&lt;")
        .replace(">", "&gt;")
        .replace("\"", "&quot;")
        .replace("'", "&apos;")
