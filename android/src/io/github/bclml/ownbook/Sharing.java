package io.github.bclml.ownbook;

import android.app.Activity;
import android.content.ClipData;
import android.content.ContentValues;
import android.content.Intent;
import android.net.Uri;
import android.provider.MediaStore;
import android.webkit.CookieManager;
import android.webkit.URLUtil;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.ArrayList;
import java.util.function.Consumer;
import org.json.JSONArray;
import org.json.JSONObject;

/** Hands things from the library to another app. */
final class Sharing {
    private Sharing() {}

    static HttpURLConnection fetch(String address) throws IOException {
        if (!MainActivity.ours(Uri.parse(address))) {
            throw new IOException("not from here");
        }
        HttpURLConnection c = (HttpURLConnection) new URL(address).openConnection();
        c.setRequestProperty("Cookie", CookieManager.getInstance().getCookie(App.ORIGIN));
        if (c.getResponseCode() != 200) {
            throw new IOException("the box could not give that file");
        }
        return c;
    }

    /** Saves something from the library in the phone's Downloads. */
    static void save(Activity in, String url, String disposition, String kind, Consumer<String> say) {
        say.accept("Saving to Downloads.");
        new Thread(() -> {
            ContentValues v = new ContentValues();
            v.put(MediaStore.Downloads.DISPLAY_NAME, URLUtil.guessFileName(url, disposition, kind));
            v.put(MediaStore.Downloads.IS_PENDING, 1);
            Uri to = null;
            try (InputStream from = fetch(url).getInputStream()) {
                to = in.getContentResolver().insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, v);
                try (OutputStream out = in.getContentResolver().openOutputStream(to)) {
                    from.transferTo(out);
                }
                v.clear();
                v.put(MediaStore.Downloads.IS_PENDING, 0);
                in.getContentResolver().update(to, v, null, null);
                say.accept("Saved in Downloads.");
            } catch (Exception e) {
                if (to != null) {
                    in.getContentResolver().delete(to, null, null);
                }
                say.accept("That could not be saved.");
            }
        }).start();
    }

    static void send(Activity in, String text, JSONArray items) throws Exception {
        File folder = ShareProvider.folder(in);
        folder.mkdirs();
        for (File old : folder.listFiles()) {
            old.delete();
        }
        ArrayList<Uri> files = new ArrayList<>();
        boolean videos = false;
        for (int i = 0; i < items.length(); i++) {
            JSONObject item = items.getJSONObject(i);
            boolean video = "video".equals(item.getString("kind"));
            videos |= video;
            String name = "yourbook-" + (i + 1) + (video ? ".mp4" : ".jpg");
            try (InputStream from = fetch(App.ORIGIN + "/api/library/shared?id=" + Uri.encode(item.getString("id"))).getInputStream();
                    OutputStream out = new FileOutputStream(new File(folder, name))) {
                from.transferTo(out);
            }
            files.add(ShareProvider.address(name));
        }
        Intent intent = new Intent(files.size() > 1 ? Intent.ACTION_SEND_MULTIPLE : Intent.ACTION_SEND);
        intent.setType(files.isEmpty() ? "text/plain" : videos ? (files.size() == 1 ? "video/mp4" : "*/*") : "image/jpeg");
        intent.putExtra(Intent.EXTRA_TEXT, text);
        if (files.size() > 1) {
            intent.putParcelableArrayListExtra(Intent.EXTRA_STREAM, files);
        } else if (files.size() == 1) {
            intent.putExtra(Intent.EXTRA_STREAM, files.get(0));
        }
        if (!files.isEmpty()) {
            ClipData clip = ClipData.newRawUri("", files.get(0));
            for (Uri u : files.subList(1, files.size())) {
                clip.addItem(new ClipData.Item(u));
            }
            intent.setClipData(clip);
            intent.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION);
        }
        in.runOnUiThread(() -> in.startActivity(Intent.createChooser(intent, "Share with")));
    }
}
