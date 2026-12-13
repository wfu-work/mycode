package com.xiaoxi.mycode

import android.content.Intent
import android.os.Bundle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.lifecycleScope
import com.xiaoxi.mycode.i18n.MyCodeL10n
import com.xiaoxi.mycode.ui.screens.RootScreen
import com.xiaoxi.mycode.ui.theme.MyCodeTheme
import kotlinx.coroutines.launch

class MainActivity : FragmentActivity() {
    private val mycodeApp: MyCodeApp get() = application as MyCodeApp

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        mycodeApp.biometricAuth.attach(this)

        setContent {
            val state by mycodeApp.store.state.collectAsState()
            val l10n = MyCodeL10n.fromContext(this@MainActivity, state.language)

            LaunchedEffect(Unit) {
                mycodeApp.store.bootstrap()
                intent?.dataString?.let { mycodeApp.store.handleDeepLink(it) }
            }

            MyCodeTheme(themeMode = state.themeMode, l10n = l10n) {
                RootScreen(store = mycodeApp.store)
            }
        }
    }

    override fun onResume() {
        super.onResume()
        mycodeApp.store.inForeground = true
        mycodeApp.biometricAuth.attach(this)
        lifecycleScope.launch {
            mycodeApp.store.onForegroundResume()
        }
    }

    override fun onPause() {
        mycodeApp.store.inForeground = false
        super.onPause()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        intent.dataString?.let { mycodeApp.store.handleDeepLink(it) }
    }
}
