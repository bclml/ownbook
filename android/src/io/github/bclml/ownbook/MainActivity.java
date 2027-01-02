package io.github.bclml.ownbook;

import android.Manifest;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.res.Configuration;
import android.graphics.Color;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Environment;
import android.provider.Settings;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.GeolocationPermissions;
import android.webkit.PermissionRequest;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.Toast;
import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;

/** What the app opens with: YourBook's page, the same one as on a computer, with the browser's address bar above it. */
public class MainActivity extends Activity {
    static volatile boolean visible;
    private static final int PHONE = 1, CALL = 2, CHOOSE = 3, MUSIC = 5;

    private WebView web;
    private FrameLayout root, page;
    private HomeBar bar;
    private String opened; // the address the page was opened with
    private String room = "";
    private PermissionRequest asking;
    private boolean askedByPage, askingPhone; // the page, and not the app's first start; a question is open
    private ValueCallback<Uri[]> choosing;
    private View fullScreen;
    private Remover remover;
    private TextView starting;
    private final Place place = new Place();
    private final RadioPick radio = new RadioPick(this, this::say, chosen -> web.evaluateJavascript("yourbookRadio(" + chosen + ")", null));

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        startForegroundService(new Intent(this, BoxService.class));
        root = new FrameLayout(this);
        web = new WebView(this);
        web.setBackgroundColor(Color.TRANSPARENT);
        page = new FrameLayout(this);
        page.addView(web, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        bar = new HomeBar(this, this::browse);
        LinearLayout all = new LinearLayout(this);
        all.setOrientation(LinearLayout.VERTICAL);
        all.addView(bar.view);
        all.addView(page, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1));
        root.addView(all);
        starting = new TextView(this);
        starting.setText("YourBook is starting\u2026");
        starting.setTextSize(18);
        starting.setGravity(android.view.Gravity.CENTER);
        page.addView(starting);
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
        // Only YourBook's own page ever loads here; everything else opens in
        // BrowserActivity. So only that page can use the bridge.
        web.addJavascriptInterface(new Bridge(), "YourBookApp");
        web.setWebViewClient(new Pages());
        web.setWebChromeClient(new Chrome());
        web.setDownloadListener((url, agent, disposition, kind, size) -> Sharing.save(this, url, disposition, kind, this::say));
        room(getIntent());
        Opening.welcome(this, this::askForPhone);
        waitForPage();
    }

    /** Dark icons in the phone's bars on a light page, and light ones on a dark page. */
    private void bars(Configuration now) {
        boolean dark = (now.uiMode & Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES;
        int both = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
        getWindow().getInsetsController().setSystemBarsAppearance(dark ? 0 : both, both);
        int back = Color.parseColor(dark ? "#14151c" : "#f4f5fb"); // --bg in look.css
        root.setBackgroundColor(back);
        getWindow().setStatusBarColor(back);
        getWindow().setNavigationBarColor(back);
        bar.colours(dark);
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
        bar.count();
        waitForPage(); // it has a new address if it started again
        tellPhotos(); // perhaps allowed in the settings just now
        keepPage();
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

    private final Runnable check = this::waitForPage, keepLater = this::keepPage;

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

    private void askForPhone() {
        if (!askingPhone) { // a second question would close the first
            askingPhone = true;
            requestPermissions(Photos.wanted(), PHONE);
        }
    }

    private void tellPhotos() {
        web.evaluateJavascript("if (typeof yourbookPhotos === 'function') yourbookPhotos()", null);
    }

    /** Saves the page that someone chose to keep in BrowserActivity. Other apps can't write that file. */
    private void keepPage() {
        File file = new File(getFilesDir(), BrowserActivity.KEEP);
        try {
            String address = new String(Files.readAllBytes(file.toPath()), StandardCharsets.UTF_8);
            web.evaluateJavascript("typeof yourbookKeep === 'function' && yourbookKeep(" + JSONObject.quote(address) + ")", done -> {
                if ("true".equals(done)) {
                    file.delete();
                } else if (visible) {
                    root.removeCallbacks(keepLater);
                    root.postDelayed(keepLater, 1000); // the page isn't ready yet
                }
            });
        } catch (IOException e) {
            // there is none
        }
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
        if (code == RadioPick.ALLOW) {
            radio.allowed(answers);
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
        } else if (code == RadioPick.SWITCH || code == RadioPick.CHOOSE) {
            radio.answered(code, result, data);
        } else if (code == CHOOSE && choosing != null) {
            choosing.onReceiveValue(WebChromeClient.FileChooserParams.parseResult(result, data));
            choosing = null;
        } else if (code == Installer.ALLOW && getPackageManager().canRequestPackageInstalls()) {
            installApp(); // the person has just allowed it
        }
    }

    private void installApp() {
        new Thread(() -> {
            try {
                if (!Installer.start(this)) {
                    say("Allow YourBook here, then go back.");
                }
            } catch (Exception e) {
                say("The new version could not be installed.");
            }
        }).start();
    }

    @Override
    public void onBackPressed() {
        if (bar.typing()) {
            bar.leave();
        } else if (web.canGoBack()) {
            web.goBack();
        } else {
            moveTaskToBack(true);
        }
    }

    /** Opens an address in the browser, or the browser as it was. */
    private void browse(String address) {
        Intent to = new Intent(this, BrowserActivity.class);
        startActivity(address.isEmpty() ? to : to.setAction(Intent.ACTION_VIEW).setData(Uri.parse(address)));
    }

    static boolean ours(Uri u) {
        return "http".equals(u.getScheme()) && App.WEB.equals(u.getAuthority());
    }

    private class Pages extends WebViewClient {
        @Override
        public void onPageCommitVisible(WebView view, String url) {
            page.removeView(starting);
        }

        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri u = request.getUrl();
            if (ours(u)) {
                return false;
            }
            boolean number = "tel".equals(u.getScheme()); // such as an emergency number
            if (number || "https".equals(u.getScheme()) || "http".equals(u.getScheme())) {
                try {
                    startActivity(number ? new Intent(Intent.ACTION_DIAL, u) : new Intent(Intent.ACTION_VIEW, u, MainActivity.this, BrowserActivity.class));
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

    /** What the page may ask the app to do. Each of these asks the person. */
    private class Bridge {
        @JavascriptInterface
        public void share(String text, String items) {
            new Thread(() -> {
                try {
                    Sharing.send(MainActivity.this, text, new JSONArray(items));
                } catch (Exception e) {
                    say("That could not be shared.");
                }
            }).start();
        }

        @JavascriptInterface
        public void remove(String files) {
            new Thread(() -> {
                remover = new Remover(MainActivity.this, (n, trashed) ->
                        web.evaluateJavascript("yourbookRemoved(" + n + "," + trashed + ")", null));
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

        /** Whether this phone can have a MeshCore radio of its own. */
        @JavascriptInterface
        public boolean radio() {
            return Radio.possible(MainActivity.this);
        }

        @JavascriptInterface
        public void radioPick() {
            runOnUiThread(radio::start);
        }

        @JavascriptInterface
        public void radioForget() {
            Radio.choose(MainActivity.this, "");
        }

        /** Installs the new version that the page downloaded. */
        @JavascriptInterface
        public void install() {
            installApp();
        }

        @JavascriptInterface
        public void browse() {
            runOnUiThread(() -> MainActivity.this.browse(""));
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
                    say("YourBook can already read all your files. Choose the folders above.");
                    return;
                }
                startActivity(new Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION, Uri.parse("package:" + getPackageName())));
            });
        }
    }
}
