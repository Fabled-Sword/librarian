package com.fabledsword.librarian.api

import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import com.jakewharton.retrofit2.converter.kotlinx.serialization.asConverterFactory
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.Interceptor
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Response
import retrofit2.Retrofit
import java.io.IOException
import java.net.HttpURLConnection.HTTP_UNAUTHORIZED
import java.util.concurrent.TimeUnit

/**
 * Every relative call is written against this host, and [BaseUrlInterceptor]
 * puts the signed-in server in its place. So the client is built once, and a
 * reader who changes server does not need a new one.
 */
const val PLACEHOLDER_BASE = "http://placeholder.invalid/"
private const val PLACEHOLDER_HOST = "placeholder.invalid"
private const val CONNECT_SECONDS = 10L
private const val READ_SECONDS = 30L

/**
 * The one HTTP client. The token goes on before the address is rewritten, since the placeholder is how it knows.
 * [local] refuses a plain-HTTP public server before anything is sent to it.
 */
fun httpClient(
    session: Session,
    local: LocalNetwork = LocalNetwork(),
): OkHttpClient {
    val builder = OkHttpClient.Builder()
    builder.connectTimeout(CONNECT_SECONDS, TimeUnit.SECONDS)
    builder.readTimeout(READ_SECONDS, TimeUnit.SECONDS)
    builder.addInterceptor(AuthInterceptor(session))
    builder.addInterceptor(BaseUrlInterceptor(session, local))
    return builder.build()
}

/** One Retrofit over the one client; each API interface is created from it. */
fun retrofit(client: OkHttpClient): Retrofit {
    val builder = Retrofit.Builder()
    builder.baseUrl(PLACEHOLDER_BASE)
    builder.client(client)
    builder.addConverterFactory(wireJson.asConverterFactory("application/json".toMediaType()))
    return builder.build()
}

fun librarianApi(client: OkHttpClient): LibrarianApi = retrofit(client).create(LibrarianApi::class.java)

/**
 * Puts the signed-in server's token on calls to it, and only those: a probe of
 * an address the reader typed must never carry a credential for another one.
 *
 * A 401 to a call that carried the token means the server has ended the
 * session (it expired, or was ended from elsewhere), and the app goes back to
 * sign-in.
 */
class AuthInterceptor(
    private val session: Session,
) : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val request = chain.request()
        val signedIn = session.state.value as? SessionState.SignedIn
        val token = signedIn?.token?.takeIf { request.url.host == PLACEHOLDER_HOST }
        val sent = if (token == null) request else request.newBuilder().header("Authorization", "Bearer $token").build()
        val response = chain.proceed(sent)
        if (token != null && response.code == HTTP_UNAUTHORIZED) {
            session.ended(token)
        }
        return response
    }
}

/**
 * Sends a relative call to the signed-in server, under its sub-path if it has one.
 *
 * And refuses to, when that server is plain HTTP on the internet: the
 * call carries the token, so it is stopped here, before it is sent, and the
 * session is ended on this phone. This is the re-check of a server saved
 * before the refusal existed — it runs on the first call after launch, before
 * anything else can reach the server, which a check launched beside the first
 * screen could not promise.
 */
class BaseUrlInterceptor(
    private val session: Session,
    private val local: LocalNetwork,
) : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val request = chain.request()
        val sent =
            if (request.url.host == PLACEHOLDER_HOST) {
                val server = server()
                if (!local.mayCarryCredentialsCached(server)) {
                    session.refusedPlainHttp(server, LocalNetwork.REFUSED)
                    throw IOException(LocalNetwork.REFUSED)
                }
                request.newBuilder().url(rebase(request.url, server)).build()
            } else {
                request
            }
        return chain.proceed(sent)
    }

    // An IOException, so it reaches the caller as Unreachable like any other
    // call that could not be sent.
    private fun server(): String =
        (session.state.value as? SessionState.SignedIn)?.server ?: throw IOException("Not signed in to a server.")
}

/** [url]'s path and query, under [server]'s address. */
fun rebase(
    url: HttpUrl,
    server: String,
): HttpUrl {
    val builder = server.toHttpUrl().newBuilder()
    builder.addEncodedPathSegments(url.encodedPath.removePrefix("/"))
    builder.encodedQuery(url.encodedQuery)
    return builder.build()
}
