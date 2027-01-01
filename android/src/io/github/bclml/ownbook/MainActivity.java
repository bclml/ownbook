package io.github.bclml.ownbook;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.ContentValues;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.content.res.Configuration;
import android.graphics.Color;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.provider.MediaStore;
import android.provider.Settings;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.GeolocationPermissions;
import android.webkit.PermissionRequest;
import android.webkit.URLUtil;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import android.widget.Toast;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;

/** Shows Ownbook's page, which is the same one as on a computer. */
public class MainActivity extends Activity {
    static volatile boolean visible;
    private static final int PHONE = 1, CALL = 2, CHOOSE = 3, MUSIC = 5;

    private WebView web;
    private FrameLayout root;
    private String opened; // the address the page was opened with
    private String room = "";
    private PermissionRequest asking;
    private boolean askedByPage, askingPhone; // the page, and not the app's first start; a question is open
    private ValueCallback<Uri[]> choosing;
    private View fullScreen;
    private Remover remover;
    private final Place place = new Place();

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        root = new FrameLayout(this);
        web = new WebView(this);
        web.setBackgroundColor(Color.TRANSPARENT);
        root.addView(web, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        setContentView(root);
        bars(getResources().getConfiguration());
        root.setOnApplyWindowInsetsListener((v, insets) -> {
            android.graphics.Insets in = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.ime() | WindowInsets.Type.displayCutout());
            if (fullScreen == null) {
                v.setPadding(in.left, in.top, in.right, in.bottom);
            } else {
                v.setPadding(0, 0, 0, 0);
            }
            return WindowInsets.CONSUMED;
        });

        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setAllowFileAccess(false);
        s.setAllowContentAccess(false);
        s.setMediaPlaybackRequiresUserGesture(false); // friends' voices
        CookieManager.getInstance().setAcceptThirdPartyCookies(web, false);
        // Only Ownbook's own page ever loads here; everything else opens in the
        // browser. So only that page can use the bridge.
        web.addJavascriptInterface(new Bridge(), "OwnbookApp");
        web.setWebViewClient(new Pages());
        web.setWebChromeClient(new Chrome());
        web.setDownloadListener((url, agent, disposition, kind, size) -> save(url, disposition, kind));
        room(getIntent());
        startForegroundService(new Intent(this, BoxService.class));
        firstTime();
        waitForPage();
    }

    /** Dark icons in the phone's bars on a light page, and light ones on a dark page. */
    private void bars(Configuration now) {
        boolean dark = (now.uiMode & Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES;
        int both = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
        getWindow().getInsetsController().setSystemBarsAppearance(dark ? 0 : both, both);
        int page = Color.parseColor(dark ? "#111315" : "#ffffff"); // --bg in style.css
        root.setBackgroundColor(page);
        getWindow().setStatusBarColor(page);
        getWindow().setNavigationBarColor(page);
    }

    @Override
    public void onConfigurationChanged(Configuration now) {
        super.onConfigurationChanged(now);
        bars(now);
    }

    private void room(Intent intent) {
        String wanted = intent.getStringExtra("room");
        room = wanted != null && wanted.matches("[a-z]{1,12}") ? wanted : "";
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        room(intent);
        if (opened != null && !room.isEmpty()) {
            web.evaluateJavascript("location.hash='" + room + "'", null);
        }
    }

    @Override
    protected void onStart() {
        super.onStart();
        visible = true;
        waitForPage(); // it has a new address if it started again
        tellPhotos(); // perhaps allowed in the settings just now
    }

    @Override
    protected void onStop() {
        visible = false;
        CookieManager.getInstance().flush();
        super.onStop();
    }

    @Override
    protected void onDestroy() {
        root.removeCallbacks(check);
        web.destroy();
        super.onDestroy();
    }

    private final Runnable check = this::waitForPage;

    private void waitForPage() {
        root.removeCallbacks(check);
        String address = App.pageAddress(this);
        if (address != null && !address.equals(opened)) {
            opened = address;
            web.loadUrl(address);
        }
        if (visible || opened == null) {
            root.postDelayed(check, opened == null ? 300 : 3000);
        }
    }

    /** Explains first, then lets Android ask. */
    private void firstTime() {
        SharedPreferences seen = getSharedPreferences("app", MODE_PRIVATE);
        if (seen.getBoolean("asked", false)) {
            return;
        }
        new AlertDialog.Builder(this).setTitle("Welcome to Ownbook")
                .setMessage("Ownbook can back up this phone's photos and videos, and tell you about messages. Android now asks you to allow that. For photos, choose \"Allow all\", or the rest won't be backed up.\n\nNothing is sent to any company.")
                .setPositiveButton("Next", (d, w) -> askForPhone()).setOnDismissListener(d -> seen.edit().putBoolean("asked", true).apply()).show();
    }

    private void askForPhone() {
        if (!askingPhone) { // a second question would close the first
            askingPhone = true;
            requestPermissions(Photos.wanted(), PHONE);
        }
    }

    private void tellPhotos() {
        web.evaluateJavascript("if (typeof ownbookPhotos === 'function') ownbookPhotos()", null);
    }

    /** Android asks only a few times. After that, only its settings help. */
    private void photosAnswered() {
        if (askedByPage && Photos.refused(this)) {
            say("Tap Permissions, then Photos and videos, and choose Always allow all.");
            startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:" + getPackageName())));
        }
        askedByPage = false;
        tellPhotos();
    }

    @Override
    public void onRequestPermissionsResult(int code, String[] names, int[] answers) {
        if (code == PHONE) {
            askingPhone = false;
            photosAnswered();
            return;
        }
        if (code == Place.ASKED) {
            place.answered(this);
            return;
        }
        if (code != CALL || asking == null) {
            return;
        }
        PermissionRequest r = asking;
        asking = null;
        if (answers.length == 0) { // the question went away without an answer
            r.deny();
            return;
        }
        for (int a : answers) {
            if (a != PackageManager.PERMISSION_GRANTED) {
                r.deny();
                return;
            }
        }
        r.grant(r.getResources());
    }

    @Override
    protected void onActivityResult(int code, int result, Intent data) {
        if (code == Remover.ASK && remover != null) {
            remover.answered(result == RESULT_OK);
        } else if (code == CHOOSE && choosing != null) {
            choosing.onReceiveValue(WebChromeClient.FileChooserParams.parseResult(result, data));
            choosing = null;
        }
    }

    @Override
    public void onBackPressed() {
        if (web.canGoBack()) {
            web.goBack();
        } else {
            moveTaskToBack(true);
        }
    }

    private static boolean ours(Uri u) {
        return "http".equals(u.getScheme()) && App.WEB.equals(u.getAuthority());
    }

    private class Pages extends WebViewClient {
        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri u = request.getUrl();
            if (ours(u)) {
                return false;
            }
            boolean number = "tel".equals(u.getScheme()); // such as an emergency number
            if (number || "https".equals(u.getScheme()) || "http".equals(u.getScheme())) {
                try {
                    startActivity(new Intent(number ? Intent.ACTION_DIAL : Intent.ACTION_VIEW, u));
                } catch (ActivityNotFoundException e) {
                    say("There is no app to open that.");
                }
            }
            return true;
        }

        @Override
        public void onPageFinished(WebView view, String url) {
            if (!room.isEmpty()) {
                view.evaluateJavascript("location.hash='" + room + "'", null);
                room = "";
            }
        }

        @Override
        public void onReceivedError(WebView view, WebResourceRequest request, android.webkit.WebResourceError error) {
            if (request.isForMainFrame()) {
                opened = null; // try again when the program is ready
            }
        }
    }

    private class Chrome extends WebChromeClient {
        @Override
        public void onGeolocationPermissionsShowPrompt(String origin, GeolocationPermissions.Callback callback) {
            if (ours(Uri.parse(origin).buildUpon().path(null).build())) {
                place.ask(MainActivity.this, origin, callback);
            } else {
                callback.invoke(origin, false, false);
            }
        }

        @Override
        public void onPermissionRequest(PermissionRequest request) {
            runOnUiThread(() -> {
                List<String> wanted = new ArrayList<>();
                for (String r : request.getResources()) {
                    if (PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(r)) {
                        wanted.add(Manifest.permission.RECORD_AUDIO);
                    } else if (PermissionRequest.RESOURCE_VIDEO_CAPTURE.equals(r)) {
                        wanted.add(Manifest.permission.CAMERA);
                    } else {
                        request.deny();
                        return;
                    }
                }
                if (!ours(request.getOrigin().buildUpon().path(null).build()) || asking != null) {
                    request.deny();
                    return;
                }
                asking = request;
                requestPermissions(wanted.toArray(new String[0]), CALL);
            });
        }

        @Override
        public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback, FileChooserParams params) {
            if (choosing != null) {
                choosing.onReceiveValue(null);
            }
            choosing = callback;
            try {
                startActivityForResult(params.createIntent(), CHOOSE);
            } catch (ActivityNotFoundException e) {
                choosing = null;
                return false;
            }
            return true;
        }

        @Override
        public void onShowCustomView(View view, CustomViewCallback callback) {
            fullScreen = view;
            root.addView(view);
            web.setVisibility(View.GONE);
            getWindow().getInsetsController().hide(WindowInsets.Type.systemBars());
        }

        @Override
        public void onHideCustomView() {
            root.removeView(fullScreen);
            fullScreen = null;
            web.setVisibility(View.VISIBLE);
            getWindow().getInsetsController().show(WindowInsets.Type.systemBars());
        }
    }

    private void say(String text) {
        runOnUiThread(() -> Toast.makeText(this, text, Toast.LENGTH_LONG).show());
    }

    private static HttpURLConnection fetch(String address) throws IOException {
        if (!ours(Uri.parse(address))) {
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
    private void save(String url, String disposition, String kind) {
        say("Saving to Downloads.");
        new Thread(() -> {
            ContentValues v = new ContentValues();
            v.put(MediaStore.Downloads.DISPLAY_NAME, URLUtil.guessFileName(url, disposition, kind));
            v.put(MediaStore.Downloads.IS_PENDING, 1);
            Uri to = null;
            try (InputStream in = fetch(url).getInputStream()) {
                to = getContentResolver().insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, v);
                try (OutputStream out = getContentResolver().openOutputStream(to)) {
                    in.transferTo(out);
                }
                v.clear();
                v.put(MediaStore.Downloads.IS_PENDING, 0);
                getContentResolver().update(to, v, null, null);
                say("Saved in Downloads.");
            } catch (Exception e) {
                if (to != null) {
                    getContentResolver().delete(to, null, null);
                }
                say("That could not be saved.");
            }
        }).start();
    }

    /** What the page may ask the app to do. Each of these asks the person. */
    private class Bridge {
        @JavascriptInterface
        public void share(String text, String items) {
            new Thread(() -> {
                try {
                    send(text, new JSONArray(items));
                } catch (Exception e) {
                    say("That could not be shared.");
                }
            }).start();
        }

        @JavascriptInterface
        public void remove(String files) {
            new Thread(() -> {
                remover = new Remover(MainActivity.this, (n, trashed) ->
                        web.evaluateJavascript("ownbookRemoved(" + n + "," + trashed + ")", null));
                try {
                    remover.start(files);
                } catch (Exception e) {
                    say("Nothing was removed.");
                }
            }).start();
        }

        /** Calls go on while the screen is off or another app is open. */
        @JavascriptInterface
        public void talking(boolean on) {
            startForegroundService(new Intent(MainActivity.this, BoxService.class).setAction(BoxService.TALK).putExtra("on", on));
        }

        @JavascriptInterface
        public String photos() {
            return Photos.seen(MainActivity.this);
        }

        @JavascriptInterface
        public void askPhotos() {
            runOnUiThread(() -> {
                askedByPage = true;
                askForPhone();
            });
        }

        /** Only for someone who backs up their music too. */
        @JavascriptInterface
        public void askMusic() {
            if (Build.VERSION.SDK_INT >= 33) {
                runOnUiThread(() -> requestPermissions(new String[] {Manifest.permission.READ_MEDIA_AUDIO}, MUSIC));
            }
        }

        @JavascriptInterface
        public void allFiles() {
            runOnUiThread(() -> {
                if (Environment.isExternalStorageManager()) {
                    say("Ownbook can already read all your files. Choose the folders above.");
                    return;
                }
                startActivity(new Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION, Uri.parse("package:" + getPackageName())));
            });
        }
    }

    private void send(String text, JSONArray items) throws Exception {
        File folder = ShareProvider.folder(this);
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
            String name = "ownbook-" + (i + 1) + (video ? ".mp4" : ".jpg");
            try (InputStream in = fetch(App.ORIGIN + "/api/library/shared?id=" + Uri.encode(item.getString("id"))).getInputStream();
                    OutputStream out = new FileOutputStream(new File(folder, name))) {
                in.transferTo(out);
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
        runOnUiThread(() -> startActivity(Intent.createChooser(intent, "Share with")));
    }
}
