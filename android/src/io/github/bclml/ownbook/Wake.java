package io.github.bclml.ownbook;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Starts YourBook with the phone and after an update, and wakes it at times. */
public class Wake extends BroadcastReceiver {
    static final String LOOK = "io.github.bclml.ownbook.LOOK";

    @Override
    public void onReceive(Context context, Intent intent) {
        String what = intent.getAction();
        if (Intent.ACTION_BOOT_COMPLETED.equals(what) || Intent.ACTION_MY_PACKAGE_REPLACED.equals(what)) {
            // Only for people who opened YourBook before.
            if (App.home(context).isDirectory()) {
                context.startForegroundService(new Intent(context, BoxService.class));
            }
        }
    }
}
