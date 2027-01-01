package io.github.bclml.ownbook;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import java.io.File;
import java.io.FileNotFoundException;

/** Hands the photos someone chose to share to the app they picked. */
public class ShareProvider extends ContentProvider {
    static File folder(Context c) {
        return new File(c.getCacheDir(), "share");
    }

    static Uri address(String name) {
        return new Uri.Builder().scheme("content").authority("io.github.bclml.ownbook.share").appendPath(name).build();
    }

    private File file(Uri uri) throws FileNotFoundException {
        String name = uri.getLastPathSegment();
        if (name == null || !name.matches("yourbook-[0-9]+\\.(jpg|mp4)")) {
            throw new FileNotFoundException();
        }
        return new File(folder(getContext()), name);
    }

    @Override
    public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
        return ParcelFileDescriptor.open(file(uri), ParcelFileDescriptor.MODE_READ_ONLY);
    }

    @Override
    public String getType(Uri uri) {
        return uri.toString().endsWith(".mp4") ? "video/mp4" : "image/jpeg";
    }

    @Override
    public Cursor query(Uri uri, String[] columns, String where, String[] args, String order) {
        MatrixCursor out = new MatrixCursor(new String[] {OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE});
        try {
            File f = file(uri);
            out.addRow(new Object[] {f.getName(), f.length()});
        } catch (FileNotFoundException e) {
            // an empty answer says so
        }
        return out;
    }

    @Override
    public boolean onCreate() {
        return true;
    }

    @Override
    public Uri insert(Uri uri, ContentValues values) {
        return null;
    }

    @Override
    public int update(Uri uri, ContentValues values, String where, String[] args) {
        return 0;
    }

    @Override
    public int delete(Uri uri, String where, String[] args) {
        return 0;
    }
}
