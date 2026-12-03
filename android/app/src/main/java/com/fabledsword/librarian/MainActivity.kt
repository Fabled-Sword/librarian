package com.fabledsword.librarian

import android.content.pm.ActivityInfo
import android.os.Bundle
import android.view.KeyEvent
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.fabledsword.librarian.home.HomeScreen
import com.fabledsword.librarian.session.Session
import com.fabledsword.librarian.session.SessionState
import com.fabledsword.librarian.signin.SignInScreen
import com.fabledsword.librarian.speaker.SpeakerPlayback
import com.fabledsword.librarian.ui.Covers
import com.fabledsword.librarian.ui.LocalCovers
import com.fabledsword.librarian.ui.theme.LibrarianTheme
import dagger.hilt.android.AndroidEntryPoint
import javax.inject.Inject

@AndroidEntryPoint
class MainActivity : ComponentActivity() {
    @Inject
    lateinit var session: Session

    @Inject
    lateinit var covers: Covers

    @Inject
    lateinit var speakers: SpeakerPlayback

    /**
     * With the book on a speaker, the volume keys move the speaker on every
     * screen of the app, paused or playing. Outside the app the session has
     * them (OnSpeakerPlayer), though Android sends them there only during play.
     */
    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        val up = event.keyCode == KeyEvent.KEYCODE_VOLUME_UP
        val down = event.keyCode == KeyEvent.KEYCODE_VOLUME_DOWN
        if ((!up && !down) || !speakers.hasVolume) return super.dispatchKeyEvent(event)
        if (event.action == KeyEvent.ACTION_DOWN) {
            if (up) speakers.louder() else speakers.quieter()
        }
        return true
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // A PHONE STAYS UPRIGHT, a tablet turns. Asked at every create, so a
        // foldable opened out to a tablet's width is let go, and folded shut
        // is held again.
        requestedOrientation =
            if (resources.configuration.smallestScreenWidthDp < TABLET_DP) {
                ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
            } else {
                ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
            }
        enableEdgeToEdge()
        setContent {
            LibrarianTheme {
                CompositionLocalProvider(LocalCovers provides covers) {
                    LibrarianApp(session)
                }
            }
        }
    }
}

/** The narrower side of a tablet, in dp: Android's own line between a phone and a tablet. */
private const val TABLET_DP = 600

/** The session decides the screen: signed out is sign-in, whatever else was showing. */
@Composable
private fun LibrarianApp(session: Session) {
    val state by session.state.collectAsStateWithLifecycle()
    when (val now = state) {
        is SessionState.SignedOut -> SignInScreen(notice = now.notice)
        is SessionState.SignedIn -> HomeScreen(session = "${now.server}:${now.username}:${now.token.hashCode()}")
    }
}
