package io.github.bclml.ownbook;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;

/**
 * What the app's icon opens: the browser, which is ready at once and has YourBook
 * one tap away. Everything else, such as a notification, goes to YourBook itself.
 */
final class Opening {
    private Opening() {}

    static boolean fromIcon(Intent i) {
        return Intent.ACTION_MAIN.equals(i.getAction()) && i.hasCategory(Intent.CATEGORY_LAUNCHER)
                && (i.getFlags() & Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) == 0;
    }

    /** Explains once, then lets Android ask. */
    static void welcome(Activity in, Runnable ask) {
        SharedPreferences seen = in.getSharedPreferences("app", Context.MODE_PRIVATE);
        if (seen.getBoolean("asked", false)) {
            return;
        }
        new AlertDialog.Builder(in).setTitle("Welcome to YourBook")
                .setMessage("YourBook can back up this phone's photos and videos, and tell you about messages. Android now asks you to allow that. For photos, choose \"Allow all\", or the rest won't be backed up.\n\nNothing is sent to any company.")
                .setPositiveButton("Next", (d, w) -> ask.run()).setOnDismissListener(d -> seen.edit().putBoolean("asked", true).apply()).show();
    }
}
