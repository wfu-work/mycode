package com.xiaoxi.mycode.data

import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import com.xiaoxi.mycode.MainActivity
import com.xiaoxi.mycode.R

interface MyCodeNotifier {
    fun hasPermission(): Boolean
    fun notify(id: Int, title: String, body: String, threadId: String? = null)
}

class NoOpNotifier : MyCodeNotifier {
    override fun hasPermission(): Boolean = true
    override fun notify(id: Int, title: String, body: String, threadId: String?) {}
}

class AndroidNotificationHelper(private val context: Context) : MyCodeNotifier {
    companion object {
        const val CHANNEL_ID = "mycode_agent_alerts"
    }

    init {
        createChannel()
    }

    private fun createChannel() {
        val manager = context.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return
        val channel = NotificationChannel(
            CHANNEL_ID,
            "MyCode Agent Alerts",
            NotificationManager.IMPORTANCE_HIGH
        ).apply {
            description = "Real-time notifications for Agent approvals and completed turns"
        }
        manager.createNotificationChannel(channel)
    }

    override fun hasPermission(): Boolean {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            return ContextCompat.checkSelfPermission(
                context,
                Manifest.permission.POST_NOTIFICATIONS
            ) == PackageManager.PERMISSION_GRANTED
        }
        return NotificationManagerCompat.from(context).areNotificationsEnabled()
    }

    override fun notify(id: Int, title: String, body: String, threadId: String?) {
        if (!hasPermission()) return
        val intent = Intent(context, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
            if (!threadId.isNullOrBlank()) {
                action = Intent.ACTION_VIEW
                data = Uri.parse("mycode://thread/$threadId")
            }
        }
        val pending = PendingIntent.getActivity(
            context,
            id,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )

        val notif = NotificationCompat.Builder(context, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_launcher_foreground)
            .setContentTitle(title)
            .setContentText(body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(body))
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setAutoCancel(true)
            .setContentIntent(pending)
            .build()

        try {
            NotificationManagerCompat.from(context).notify(id, notif)
        } catch (_: Exception) {
        }
    }
}
