package io.github.bclml.ownbook;

import android.Manifest;
import android.app.Activity;
import android.content.pm.PackageManager;
import android.webkit.GeolocationPermissions;

/** Lets the page's map ask where the phone is. Android asks the person first. */
final class Place {
    static final int ASKED = 4;
    private static final String[] WANTED = {Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION};

    private String origin;
    private GeolocationPermissions.Callback waiting;

    private static boolean may(Activity a) { // someone may allow only a rough place
        return a.checkSelfPermission(WANTED[0]) == PackageManager.PERMISSION_GRANTED || a.checkSelfPermission(WANTED[1]) == PackageManager.PERMISSION_GRANTED;
    }

    void ask(Activity a, String from, GeolocationPermissions.Callback callback) {
        if (may(a)) {
            callback.invoke(from, true, false);
            return;
        }
        if (waiting != null) {
            waiting.invoke(origin, false, false);
        }
        origin = from;
        waiting = callback;
        a.requestPermissions(WANTED, ASKED);
    }

    void answered(Activity a) {
        if (waiting != null) {
            waiting.invoke(origin, may(a), false);
            waiting = null;
        }
    }
}
