package com.xiaoxi.mycode

import android.app.Application
import com.xiaoxi.mycode.data.AndroidBiometricAuthenticator
import com.xiaoxi.mycode.data.AndroidMyCodePrefsStore
import com.xiaoxi.mycode.data.AndroidNotificationHelper
import com.xiaoxi.mycode.data.MyCodeAppUpdater
import com.xiaoxi.mycode.i18n.MyCodeL10n
import com.xiaoxi.mycode.store.MyCodeStore
import java.io.File

class MyCodeApp : Application() {
    lateinit var biometricAuth: AndroidBiometricAuthenticator
        private set
    lateinit var store: MyCodeStore
        private set

    override fun onCreate() {
        super.onCreate()
        biometricAuth = AndroidBiometricAuthenticator()
        val prefs = AndroidMyCodePrefsStore(this)
        val notifier = AndroidNotificationHelper(this)
        val updater = MyCodeAppUpdater(repoSlug = BuildConfig.GITHUB_REPO)
        store = MyCodeStore(
            client = null,
            prefs = prefs,
            authenticator = biometricAuth,
            notifier = notifier,
            updater = updater,
            appVersion = BuildConfig.VERSION_NAME,
            updatesDirProvider = { File(cacheDir, "updates") },
            l10nFactory = { lang -> MyCodeL10n.fromContext(this, lang) }
        )
    }
}
