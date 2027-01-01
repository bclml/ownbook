package io.github.bclml.ownbook;

import android.app.Application;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.Context;
import android.media.AudioAttributes;
import android.media.RingtoneManager;
import android.webkit.WebView;
import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;

/**
 * The Android app is a thin shell. All of YourBook is the same Go program as on
 * a computer; BoxService runs it, and MainActivity shows its page.
 */
public class App extends Application {
    static final String WEB = "127.0.0.1:4750";
    static final String ORIGIN = "http://" + WEB;
    static final String RUNNING = "running", MESSAGES = "messages", CALLS = "calls";

    @Override
    public void onCreate() {
        super.onCreate();
        if (getProcessName().endsWith(":browser")) {
            // Websites get cookies and storage of their own, away from YourBook's page.
            WebView.setDataDirectorySuffix("browser");
            return;
        }
        NotificationManager notes = getSystemService(NotificationManager.class);
        notes.createNotificationChannel(new NotificationChannel(RUNNING, "YourBook is running", NotificationManager.IMPORTANCE_MIN));
        notes.createNotificationChannel(new NotificationChannel(MESSAGES, "Messages and mail", NotificationManager.IMPORTANCE_DEFAULT));
        NotificationChannel calls = new NotificationChannel(CALLS, "Calls", NotificationManager.IMPORTANCE_HIGH);
        calls.setSound(RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE),
                new AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_NOTIFICATION_RINGTONE).build());
        calls.enableVibration(true);
        notes.createNotificationChannel(calls);
    }

    /** Where the program keeps everything. Other apps can't read this. */
    static File home(Context c) {
        return new File(c.getFilesDir(), "ownbook");
    }

    /** The page's address with its key, or null while the program starts. */
    static String pageAddress(Context c) {
        try {
            String s = new String(Files.readAllBytes(new File(home(c), "page-address").toPath()), StandardCharsets.UTF_8).trim();
            return s.startsWith(ORIGIN + "/") ? s : null;
        } catch (IOException e) {
            return null;
        }
    }
}
