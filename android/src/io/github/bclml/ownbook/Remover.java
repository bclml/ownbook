package io.github.bclml.ownbook;

import android.app.Activity;
import android.app.PendingIntent;
import android.content.ContentUris;
import android.content.Intent;
import android.database.Cursor;
import android.net.Uri;
import android.os.Environment;
import android.provider.MediaStore;
import android.util.Log;
import java.io.File;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;

/**
 * Removes files from the phone after the box confirmed that it has them (see
 * src/linked/free.go). Android itself asks the person before photos and videos
 * go to the trash. Anything that changed in the meantime stays.
 */
class Remover {
    static final int ASK = 41;
    private static final int AT_A_TIME = 1000; // more than that is too much for one question

    interface Done {
        void removed(int files, boolean trashed);
    }

    private final Activity activity;
    private final Done done;
    private final List<List<Uri>> questions = new ArrayList<>();
    private int removed, asked;
    private boolean trashed;

    Remover(Activity activity, Done done) {
        this.activity = activity;
        this.done = done;
    }

    /** Call this away from the main thread. */
    void start(String list) throws Exception {
        JSONArray files = new JSONArray(list);
        List<Uri> media = new ArrayList<>();
        for (int i = 0; i < files.length(); i++) {
            JSONObject f = files.getJSONObject(i);
            File file = new File(f.getString("path"));
            String shared = Environment.getExternalStorageDirectory().getCanonicalPath() + "/";
            if (!file.getCanonicalPath().startsWith(shared) || file.length() != f.getLong("size")
                    || file.lastModified() / 1000 != f.getLong("modified") / 1000) {
                continue;
            }
            Uri uri = find(file);
            if (uri != null) {
                media.add(uri);
            } else if (Environment.isExternalStorageManager() && file.delete()) {
                removed++;
            }
        }
        for (int i = 0; i < media.size(); i += AT_A_TIME) {
            questions.add(media.subList(i, Math.min(media.size(), i + AT_A_TIME)));
        }
        activity.runOnUiThread(this::next);
    }

    private Uri find(File file) {
        Uri all = MediaStore.Files.getContentUri(MediaStore.VOLUME_EXTERNAL);
        String[] columns = {MediaStore.Files.FileColumns._ID, MediaStore.Files.FileColumns.MEDIA_TYPE};
        try (Cursor c = activity.getContentResolver().query(all, columns, MediaStore.Files.FileColumns.DATA + "=?", new String[] {file.getPath()}, null)) {
            if (c == null || !c.moveToFirst()) {
                return null;
            }
            long id = c.getLong(0);
            switch (c.getInt(1)) {
                case MediaStore.Files.FileColumns.MEDIA_TYPE_IMAGE:
                    return ContentUris.withAppendedId(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, id);
                case MediaStore.Files.FileColumns.MEDIA_TYPE_VIDEO:
                    return ContentUris.withAppendedId(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, id);
                case MediaStore.Files.FileColumns.MEDIA_TYPE_AUDIO:
                    return ContentUris.withAppendedId(MediaStore.Audio.Media.EXTERNAL_CONTENT_URI, id);
                default:
                    return null;
            }
        }
    }

    private void next() {
        if (questions.isEmpty()) {
            done.removed(removed, trashed);
            return;
        }
        List<Uri> uris = questions.remove(0);
        asked = uris.size();
        PendingIntent question = MediaStore.createTrashRequest(activity.getContentResolver(), uris, true);
        try {
            activity.startIntentSenderForResult(question.getIntentSender(), ASK, (Intent) null, 0, 0, 0);
        } catch (Exception e) {
            Log.w("YourBook", "could not ask to remove files", e);
            done.removed(removed, trashed);
        }
    }

    void answered(boolean yes) {
        if (!yes) { // don't ask the same again for the rest
            done.removed(removed, trashed);
            return;
        }
        removed += asked;
        trashed = true;
        next();
    }
}
