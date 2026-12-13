package com.xiaoxi.mycode.data

import android.os.Build
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import java.lang.ref.WeakReference
import kotlin.coroutines.resume

interface MyCodeBiometricAuthenticator {
    suspend fun authenticate(title: String, subtitle: String): Boolean
}

class AndroidBiometricAuthenticator : MyCodeBiometricAuthenticator {
    private var activityRef: WeakReference<FragmentActivity>? = null

    fun attach(activity: FragmentActivity) {
        activityRef = WeakReference(activity)
    }

    override suspend fun authenticate(title: String, subtitle: String): Boolean = withContext(Dispatchers.Main) {
        val activity = activityRef?.get() ?: return@withContext false
        val authenticators = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            BiometricManager.Authenticators.BIOMETRIC_STRONG or BiometricManager.Authenticators.DEVICE_CREDENTIAL
        } else {
            BiometricManager.Authenticators.BIOMETRIC_WEAK or BiometricManager.Authenticators.DEVICE_CREDENTIAL
        }

        val canAuth = BiometricManager.from(activity).canAuthenticate(authenticators)
        if (canAuth != BiometricManager.BIOMETRIC_SUCCESS) {
            // Device has no screen lock or biometrics configured; don't deadlock on emulators.
            return@withContext canAuth == BiometricManager.BIOMETRIC_ERROR_NONE_ENROLLED ||
                canAuth == BiometricManager.BIOMETRIC_ERROR_NO_HARDWARE
        }

        suspendCancellableCoroutine { cont ->
            val executor = ContextCompat.getMainExecutor(activity)
            val prompt = BiometricPrompt(
                activity,
                executor,
                object : BiometricPrompt.AuthenticationCallback() {
                    override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                        if (cont.isActive) cont.resume(true)
                    }

                    override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                        if (cont.isActive) cont.resume(false)
                    }

                    override fun onAuthenticationFailed() {
                        // System prompt remains visible for retry.
                    }
                }
            )
            val promptInfo = BiometricPrompt.PromptInfo.Builder()
                .setTitle(title)
                .setSubtitle(subtitle)
                .setAllowedAuthenticators(authenticators)
                .build()
            prompt.authenticate(promptInfo)
        }
    }
}
