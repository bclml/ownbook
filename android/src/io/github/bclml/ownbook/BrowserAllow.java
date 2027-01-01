package io.github.bclml.ownbook;

import android.Manifest;
import android.app.AlertDialog;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.webkit.GeolocationPermissions;
import android.webkit.PermissionRequest;
import java.util.ArrayList;
import java.util.List;
import java.util.function.Consumer;

/** Asks before a site may use the camera, the microphone or the place of the phone. */
final class BrowserAllow {
    static final int ASKED = 21;
    private final BrowserActivity in;
    private Consumer<Boolean> waiting; // for Android's own question

    BrowserAllow(BrowserActivity in) {
        this.in = in;
    }

    void ask(BrowserTab tab, PermissionRequest request) {
        List<String> needs = new ArrayList<>(), words = new ArrayList<>();
        for (String r : request.getResources()) {
            if (PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(r)) {
                needs.add(Manifest.permission.RECORD_AUDIO);
                words.add("microphone");
            } else if (PermissionRequest.RESOURCE_VIDEO_CAPTURE.equals(r)) {
                needs.add(Manifest.permission.CAMERA);
                words.add("camera");
            } else {
                request.deny();
                return;
            }
        }
        question(tab, request.getOrigin(), String.join(" and ", words), needs, yes -> {
            if (yes) {
                request.grant(request.getResources());
            } else {
                request.deny();
            }
        });
    }

    void place(BrowserTab tab, String origin, GeolocationPermissions.Callback callback) {
        question(tab, Uri.parse(origin), "location", List.of(Manifest.permission.ACCESS_COARSE_LOCATION, Manifest.permission.ACCESS_FINE_LOCATION),
                yes -> callback.invoke(origin, yes, false));
    }

    private void question(BrowserTab tab, Uri site, String what, List<String> needs, Consumer<Boolean> then) {
        if (!in.isShown(tab) || waiting != null) {
            then.accept(false); // only the page that someone looks at may ask
            return;
        }
        boolean[] answered = {false};
        new AlertDialog.Builder(in).setTitle(site.getHost() + " wants to use your " + what)
                .setPositiveButton("Allow", (d, w) -> {
                    answered[0] = true;
                    android(needs, then);
                })
                .setNegativeButton("Don't allow", null)
                .setOnDismissListener(d -> {
                    if (!answered[0]) {
                        then.accept(false);
                    }
                }).show();
    }

    private void android(List<String> needs, Consumer<Boolean> then) {
        if (has(needs)) {
            then.accept(true);
            return;
        }
        waiting = yes -> then.accept(yes || has(needs));
        in.requestPermissions(needs.toArray(new String[0]), ASKED);
    }

    private boolean has(List<String> needs) {
        return needs.stream().allMatch(n -> in.checkSelfPermission(n) == PackageManager.PERMISSION_GRANTED);
    }

    void answered(int[] answers) {
        boolean any = false, all = answers.length > 0;
        for (int a : answers) {
            any |= a == PackageManager.PERMISSION_GRANTED;
            all &= a == PackageManager.PERMISSION_GRANTED;
        }
        Consumer<Boolean> then = waiting;
        waiting = null;
        if (then != null) {
            // For the place, a rough one is enough. That is the only pair where
            // Android lets someone choose one of two.
            then.accept(all || any && answers.length == 2 && in.checkSelfPermission(Manifest.permission.ACCESS_COARSE_LOCATION) == PackageManager.PERMISSION_GRANTED
                    && in.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) != PackageManager.PERMISSION_GRANTED);
        }
    }
}
