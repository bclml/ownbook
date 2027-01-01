package io.github.bclml.ownbook;

import android.Manifest;
import android.app.Activity;
import android.content.Context;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.Environment;
import java.util.ArrayList;
import java.util.List;

/** Which of the phone's photos Android lets YourBook read. */
final class Photos {
    private Photos() {}

    /**
     * Says "all", "some" or "none". Without permission Android gives no error,
     * but a folder that looks empty.
     */
    static String seen(Context c) {
        if (Environment.isExternalStorageManager()) {
            return "all";
        }
        if (Build.VERSION.SDK_INT < 33) {
            return may(c, Manifest.permission.READ_EXTERNAL_STORAGE) ? "all" : "none";
        }
        boolean images = may(c, Manifest.permission.READ_MEDIA_IMAGES), videos = may(c, Manifest.permission.READ_MEDIA_VIDEO);
        if (images && videos) {
            return "all";
        }
        boolean chosen = Build.VERSION.SDK_INT >= 34 && may(c, Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED);
        return images || videos || chosen ? "some" : "none";
    }

    /** What to ask for at the start: notifications and photos. */
    static String[] wanted() {
        List<String> wanted = new ArrayList<>();
        if (Build.VERSION.SDK_INT >= 33) {
            wanted.add(Manifest.permission.POST_NOTIFICATIONS);
            wanted.add(Manifest.permission.READ_MEDIA_IMAGES);
            wanted.add(Manifest.permission.READ_MEDIA_VIDEO);
        } else {
            wanted.add(Manifest.permission.READ_EXTERNAL_STORAGE);
        }
        if (Build.VERSION.SDK_INT >= 34) {
            wanted.add(Manifest.permission.READ_MEDIA_VISUAL_USER_SELECTED);
        }
        wanted.add(Manifest.permission.ACCESS_MEDIA_LOCATION);
        return wanted.toArray(new String[0]);
    }

    /** Whether asking again won't help, so that only Android's settings can. */
    static boolean refused(Activity a) {
        String main = Build.VERSION.SDK_INT >= 33 ? Manifest.permission.READ_MEDIA_IMAGES : Manifest.permission.READ_EXTERNAL_STORAGE;
        String seen = seen(a);
        return "some".equals(seen) || "none".equals(seen) && !a.shouldShowRequestPermissionRationale(main);
    }

    private static boolean may(Context c, String permission) {
        return c.checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED;
    }
}
