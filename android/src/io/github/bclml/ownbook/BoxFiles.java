package io.github.bclml.ownbook;

import android.content.res.AssetFileDescriptor;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.graphics.Point;
import android.net.Uri;
import android.os.Bundle;
import android.os.CancellationSignal;
import android.os.ParcelFileDescriptor;
import android.provider.DocumentsContract;
import android.provider.DocumentsContract.Document;
import android.provider.DocumentsContract.Root;
import android.provider.DocumentsProvider;
import android.webkit.MimeTypeMap;
import java.io.File;
import java.io.FileNotFoundException;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.util.Locale;
import org.json.JSONArray;
import org.json.JSONObject;

/**
 * Lets other apps use the library on the box. When an app asks for a picture or
 * a file, Android's own window for choosing one has YourBook at its side, next to
 * the phone's folders. Only Android itself can open this (see the manifest), and
 * an app gets nothing but what the person picks.
 *
 * <p>A folder is called "in:" with the kind, how many newer ones come before it,
 * and a name to look for. Anything else is called "one:" with its kind, its id
 * and its name.
 */
public class BoxFiles extends DocumentsProvider {
    private static final String[] ROOT = {Root.COLUMN_ROOT_ID, Root.COLUMN_DOCUMENT_ID, Root.COLUMN_TITLE, Root.COLUMN_SUMMARY,
        Root.COLUMN_ICON, Root.COLUMN_FLAGS, Root.COLUMN_MIME_TYPES};
    private static final String[] DOCUMENT = {Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE,
        Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED, Document.COLUMN_FLAGS};
    private static final String[][] KINDS = {{"photo", "Photos"}, {"video", "Videos"}, {"document", "Documents"}, {"music", "Music"}};
    private static final String TOP = "top";
    private static final int PAGE = 200;
    private static final int RECENT = 60;
    private static final long KEEP = 24L * 60 * 60 * 1000;

    @Override
    public boolean onCreate() {
        return true;
    }

    @Override
    public Cursor queryRoots(String[] columns) {
        MatrixCursor out = new MatrixCursor(columns == null ? ROOT : columns);
        out.newRow().add(Root.COLUMN_ROOT_ID, "box").add(Root.COLUMN_DOCUMENT_ID, TOP).add(Root.COLUMN_TITLE, "YourBook")
            .add(Root.COLUMN_SUMMARY, "Your library").add(Root.COLUMN_ICON, R.drawable.icon).add(Root.COLUMN_MIME_TYPES, "*/*")
            .add(Root.COLUMN_FLAGS, Root.FLAG_SUPPORTS_SEARCH | Root.FLAG_SUPPORTS_RECENTS);
        return out;
    }

    @Override
    public Cursor queryDocument(String id, String[] columns) throws FileNotFoundException {
        MatrixCursor out = new MatrixCursor(columns == null ? DOCUMENT : columns);
        if (id.equals(TOP)) {
            folder(out, TOP, "YourBook");
        } else if (id.startsWith("in:")) {
            folder(out, id, name(part(id, 1)));
        } else {
            file(out, part(id, 1), part(id, 2), part(id, 3), null, null);
        }
        return out;
    }

    @Override
    public Cursor queryChildDocuments(String parent, String[] columns, String order) throws FileNotFoundException {
        MatrixCursor out = new MatrixCursor(columns == null ? DOCUMENT : columns);
        if (parent.equals(TOP)) {
            for (String[] k : KINDS) {
                folder(out, "in:" + k[0] + ":0:", k[1]);
            }
            return out;
        }
        int skip;
        try {
            skip = Integer.parseInt(part(parent, 2));
        } catch (NumberFormatException e) {
            throw new FileNotFoundException();
        }
        int found = list(out, part(parent, 1), skip, PAGE, part(parent, 3));
        if (found == PAGE) {
            folder(out, "in:" + part(parent, 1) + ":" + (skip + PAGE) + ":" + part(parent, 3), "Older");
        }
        return out;
    }

    @Override
    public Cursor queryRecentDocuments(String root, String[] columns) {
        MatrixCursor out = new MatrixCursor(columns == null ? DOCUMENT : columns);
        list(out, "", 0, RECENT, "");
        return out;
    }

    @Override
    public Cursor querySearchDocuments(String root, String words, String[] columns) {
        MatrixCursor out = new MatrixCursor(columns == null ? DOCUMENT : columns);
        list(out, "", 0, PAGE, words);
        return out;
    }

    /** Android asks this before an app may keep using something that was picked. */
    @Override
    public boolean isChildDocument(String parent, String id) {
        return parent.equals(TOP);
    }

    @Override
    public AssetFileDescriptor openDocumentThumbnail(String id, Point size, CancellationSignal stop) throws FileNotFoundException {
        File f = bring("small-" + plain(part(id, 2)), "/api/library/small?id=", part(id, 2), stop);
        return new AssetFileDescriptor(ParcelFileDescriptor.open(f, ParcelFileDescriptor.MODE_READ_ONLY), 0, f.length());
    }

    /** Photos and videos leave as they do when they are shared: without the place where they were taken. */
    @Override
    public ParcelFileDescriptor openDocument(String id, String mode, CancellationSignal stop) throws FileNotFoundException {
        if (!"r".equals(mode)) {
            throw new FileNotFoundException("this can only be read");
        }
        boolean seen = part(id, 1).equals("photo") || part(id, 1).equals("video");
        File f = bring("whole-" + plain(part(id, 2)), seen ? "/api/library/shared?id=" : "/api/library/file?id=", part(id, 2), stop);
        return ParcelFileDescriptor.open(f, ParcelFileDescriptor.MODE_READ_ONLY);
    }

    // Names can hold anything, so they come last.
    private static String part(String id, int n) throws FileNotFoundException {
        String[] parts = id.split(":", 4);
        if (parts.length != 4) {
            throw new FileNotFoundException();
        }
        return parts[n];
    }

    private static String name(String kind) {
        for (String[] k : KINDS) {
            if (k[0].equals(kind)) {
                return k[1];
            }
        }
        return "YourBook";
    }

    private static void folder(MatrixCursor out, String id, String name) {
        out.newRow().add(Document.COLUMN_DOCUMENT_ID, id).add(Document.COLUMN_DISPLAY_NAME, name).add(Document.COLUMN_MIME_TYPE, Document.MIME_TYPE_DIR)
            .add(Document.COLUMN_FLAGS, Document.FLAG_DIR_PREFERS_GRID);
    }

    private static void file(MatrixCursor out, String kind, String id, String name, Long size, Long when) {
        boolean seen = kind.equals("photo") || kind.equals("video");
        int dot = name.lastIndexOf('.');
        String type = dot < 0 ? null : MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substring(dot + 1).toLowerCase(Locale.ROOT));
        if (kind.equals("photo")) { // that is what the box gives, whatever it was
            type = "image/jpeg";
            name = (dot < 0 ? name : name.substring(0, dot)) + ".jpg";
            size = null;
        }
        out.newRow().add(Document.COLUMN_DOCUMENT_ID, "one:" + kind + ":" + id + ":" + name).add(Document.COLUMN_DISPLAY_NAME, name)
            .add(Document.COLUMN_MIME_TYPE, type == null ? "application/octet-stream" : type).add(Document.COLUMN_SIZE, size)
            .add(Document.COLUMN_LAST_MODIFIED, when).add(Document.COLUMN_FLAGS, seen ? Document.FLAG_SUPPORTS_THUMBNAIL : 0);
    }

    private static int list(MatrixCursor out, String kind, int skip, int limit, String words) {
        String path = "/api/library?limit=" + limit + "&skip=" + skip + "&kind=" + Uri.encode(kind) + "&words=" + Uri.encode(words);
        HttpURLConnection c = null;
        try {
            c = Sharing.fetch(App.ORIGIN + path);
            JSONArray items;
            try (InputStream in = c.getInputStream()) {
                items = new JSONObject(new String(in.readAllBytes(), StandardCharsets.UTF_8)).getJSONArray("items");
            }
            for (int i = 0; i < items.length(); i++) {
                JSONObject item = items.getJSONObject(i);
                file(out, item.getString("kind"), item.getString("id"), item.getString("name"), item.getLong("size"),
                    Instant.parse(item.getString("date")).toEpochMilli());
            }
            return items.length();
        } catch (Exception e) {
            Bundle say = new Bundle();
            say.putString(DocumentsContract.EXTRA_INFO, "Open YourBook and sign in to see your library here.");
            out.setExtras(say);
            return 0;
        } finally {
            if (c != null) {
                c.disconnect();
            }
        }
    }

    private static String plain(String id) throws FileNotFoundException {
        if (!id.matches("[A-Za-z0-9_-]{1,128}")) {
            throw new FileNotFoundException();
        }
        return id;
    }

    /** Other apps want to jump around in a file, so it is brought to the phone first, for a day. */
    private File bring(String name, String path, String id, CancellationSignal stop) throws FileNotFoundException {
        File folder = new File(getContext().getCacheDir(), "picked"), f = new File(folder, name);
        folder.mkdirs();
        long now = System.currentTimeMillis();
        File[] all = folder.listFiles();
        for (File old : all == null ? new File[0] : all) {
            if (now - old.lastModified() > KEEP) {
                old.delete();
            }
        }
        if (f.exists()) {
            return f;
        }
        File half = null;
        HttpURLConnection c = null;
        try {
            half = File.createTempFile("half", null, folder);
            c = Sharing.fetch(App.ORIGIN + path + Uri.encode(id));
            try (InputStream in = c.getInputStream(); OutputStream out = new FileOutputStream(half)) {
                byte[] some = new byte[1 << 16];
                for (int n; (n = in.read(some)) >= 0; ) {
                    if (stop != null) {
                        stop.throwIfCanceled();
                    }
                    out.write(some, 0, n);
                }
            }
            if (!half.renameTo(f)) {
                throw new IOException("no room");
            }
            return f;
        } catch (IOException e) {
            throw new FileNotFoundException("Open YourBook and sign in first");
        } finally {
            if (half != null) {
                half.delete();
            }
            if (c != null) {
                c.disconnect();
            }
        }
    }
}
