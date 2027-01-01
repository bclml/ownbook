package io.github.bclml.ownbook;

import android.app.Activity;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentSender;
import android.content.pm.PackageInstaller;
import android.net.Uri;
import android.os.Build;
import android.provider.Settings;
import android.util.Log;
import android.widget.Toast;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.file.Files;

/**
 * Puts a new version of this app in place. The program downloaded it and checked
 * that the YourBook project signed it. Android then checks that it has the same
 * maker as the app that is here, and asks the person.
 */
public class Installer extends BroadcastReceiver {
    private static final String TAG = "yourbook";
    static final int ALLOW = 31;

    /** Must be the name in tools() in src/cmd/yourbook/run.go. */
    static File fresh(Context c) {
        return new File(App.home(c), "new-app.apk");
    }

    /** Runs on a thread of its own, as it copies the whole app. False means that the person has to allow it first. */
    static boolean start(Activity a) throws IOException {
        File app = fresh(a);
        if (!app.isFile()) {
            throw new IOException("nothing was downloaded");
        }
        if (!a.getPackageManager().canRequestPackageInstalls()) {
            // MainActivity goes on from here once the person allowed it.
            a.startActivityForResult(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:" + a.getPackageName())), ALLOW);
            return false;
        }
        PackageInstaller installer = a.getPackageManager().getPackageInstaller();
        PackageInstaller.SessionParams how = new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
        how.setAppPackageName(a.getPackageName());
        if (Build.VERSION.SDK_INT >= 31) {
            how.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED); // after the first time
        }
        try (PackageInstaller.Session session = installer.openSession(installer.createSession(how))) {
            try (InputStream in = Files.newInputStream(app.toPath()); OutputStream out = session.openWrite("yourbook", 0, app.length())) {
                in.transferTo(out);
                session.fsync(out);
            }
            // Android fills in what came of it, so this one has to be changeable.
            int flags = PendingIntent.FLAG_UPDATE_CURRENT | (Build.VERSION.SDK_INT >= 31 ? PendingIntent.FLAG_MUTABLE : 0);
            IntentSender tell = PendingIntent.getBroadcast(a, 0, new Intent(a, Installer.class), flags).getIntentSender();
            session.commit(tell);
        }
        return true;
    }

    @Override
    public void onReceive(Context context, Intent intent) {
        int status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE);
        if (status == PackageInstaller.STATUS_PENDING_USER_ACTION) {
            Intent ask = intent.getParcelableExtra(Intent.EXTRA_INTENT);
            if (ask != null) {
                context.startActivity(ask.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
            }
        } else if (status != PackageInstaller.STATUS_SUCCESS && status != PackageInstaller.STATUS_FAILURE_ABORTED) {
            Log.w(TAG, "not installed: " + intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE));
            Toast.makeText(context, "The new version could not be installed.", Toast.LENGTH_LONG).show();
        }
    }
}
