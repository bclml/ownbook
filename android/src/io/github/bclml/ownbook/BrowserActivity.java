package io.github.bclml.ownbook;

import android.app.Activity;
import android.app.AlertDialog;
import android.app.DownloadManager;
import android.app.role.RoleManager;
import android.content.ActivityNotFoundException;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.graphics.Color;
import android.net.Uri;
import android.os.Bundle;
import android.os.Environment;
import android.text.TextUtils;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.webkit.CookieManager;
import android.webkit.URLUtil;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebStorage;
import android.webkit.WebView;
import android.widget.FrameLayout;
import android.widget.PopupMenu;
import android.widget.Toast;
import java.io.File;
import java.io.IOException;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.ArrayList;
import java.util.List;

/**
 * YourBook's browser on a phone. Android can use it instead of Chrome.
 *
 * It runs in a process of its own with its own cookies (see App), and no page
 * here has a bridge to the app. So a website is as far away from someone's
 * backup as it is in any other browser. The engine is Android's own, which
 * Android keeps up to date.
 */
public class BrowserActivity extends Activity {
    static final String KEEP = "keep-page"; // a page to save in YourBook, for MainActivity
    private static final int CHOOSE = 20, ROLE = 22, AWAKE = 4;

    BrowserShelf shelf;
    BrowserAllow allow;
    private BrowserBar bar;
    private FrameLayout root, page;
    private final List<BrowserTab> tabs = new ArrayList<>();
    private final List<BrowserTab> recent = new ArrayList<>(); // the newest last; the oldest are put to sleep
    private BrowserTab now;
    private ValueCallback<Uri[]> choosing;
    private View fullScreen;
    private WebChromeClient.CustomViewCallback leaveFullScreen;

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        shelf = new BrowserShelf(this);
        allow = new BrowserAllow(this);
        root = new FrameLayout(this);
        page = new FrameLayout(this);
        bar = new BrowserBar(this, page);
        root.addView(bar.view);
        setContentView(root);
        boolean dark = BrowserBar.dark(this);
        int both = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
        getWindow().getInsetsController().setSystemBarsAppearance(dark ? 0 : both, both);
        root.setBackgroundColor(bar.background);
        getWindow().setStatusBarColor(bar.background);
        getWindow().setNavigationBarColor(bar.background);
        root.setOnApplyWindowInsetsListener((v, insets) -> {
            android.graphics.Insets in = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.ime() | WindowInsets.Type.displayCutout());
            bar.view.setPadding(in.left, in.top, in.right, in.bottom);
            return WindowInsets.CONSUMED;
        });
        for (BrowserShelf.Page p : shelf.tabs) {
            BrowserTab t = add(false);
            t.url = p.url;
            t.title = p.title;
        }
        if (!opens(getIntent(), saved != null)) {
            show(tabs.isEmpty() ? add(false) : tabs.get(Math.max(0, Math.min(shelf.current, tabs.size() - 1))));
        }
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        opens(intent, false);
    }

    /** Opens what another app, or YourBook, wants to show. */
    private boolean opens(Intent intent, boolean again) {
        String address = intent.getDataString();
        if (again || !Intent.ACTION_VIEW.equals(intent.getAction()) || !Address.web(address)
                || (intent.getFlags() & Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY) != 0) {
            return false;
        }
        BrowserTab t = now != null && now.web == null && now.url.isEmpty() ? now : add(false);
        t.fromApp = true;
        t.open(address);
        show(t);
        return true;
    }

    BrowserTab add(boolean besideThis) {
        BrowserTab t = new BrowserTab(this);
        tabs.add(besideThis && now != null ? tabs.indexOf(now) + 1 : tabs.size(), t);
        return t;
    }

    boolean isShown(BrowserTab t) {
        return t == now && !isFinishing();
    }

    List<BrowserTab> tabs() {
        return tabs;
    }

    BrowserTab current() {
        return now;
    }

    void show(BrowserTab t) {
        if (now != null && now != t && now.web != null) {
            now.web.onPause();
        }
        now = t;
        recent.remove(t);
        recent.add(t);
        while (recent.size() > AWAKE) {
            recent.remove(0).sleep();
        }
        page.requestFocus(); // or the address bar takes it from the page that goes away
        page.removeAllViews();
        if (!t.url.isEmpty() || t.web != null) {
            boolean asleep = t.web == null;
            WebView web = t.wake();
            page.addView(web, new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
            web.onResume();
            web.requestFocus();
            if (asleep) {
                web.loadUrl(t.url);
            }
        } else {
            page.addView(BrowserStart.view(this, bar));
        }
        bar.draw();
    }

    void detach(WebView web) {
        page.removeView(web);
    }

    void changed(BrowserTab t) {
        if (t == now) {
            bar.draw();
        }
    }

    void close(BrowserTab t) {
        int at = tabs.indexOf(t);
        if (at < 0) {
            return;
        }
        tabs.remove(t);
        recent.remove(t);
        t.sleep();
        if (t == now) {
            now = null;
            show(tabs.isEmpty() ? add(false) : tabs.get(Math.max(0, at - 1)));
        } else {
            bar.draw();
        }
    }

    void go(String typed) {
        String address = Address.of(typed);
        if (!address.isEmpty()) {
            now.open(address);
            show(now);
        }
    }

    void crashed(BrowserTab t) {
        t.sleep();
        recent.remove(t);
        say("That page used too much memory. Open it again to continue.");
        if (t == now) {
            page.removeAllViews();
            page.addView(BrowserStart.view(this, bar));
        }
    }

    void unsafe(String host) {
        if (!isFinishing()) {
            new AlertDialog.Builder(this).setTitle("This page isn't safe")
                    .setMessage("YourBook can't be sure that this really is " + host + ". Someone could be reading along, so it wasn't opened.")
                    .setPositiveButton("OK", null).show();
        }
    }

    /** Opens YourBook itself, in one of the rooms in app.js, or where it was. */
    void home(String room) {
        startActivity(new Intent(this, MainActivity.class).putExtra("room", room));
    }

    void menu(View at) {
        PopupMenu m = new PopupMenu(this, at);
        boolean open = Address.web(now.url);
        if (now.web != null && now.web.canGoForward()) {
            item(m, "Forward", () -> now.web.goForward());
        }
        item(m, "New tab", () -> show(add(false)));
        if (open) {
            item(m, "Reload", () -> {
                now.wake().reload();
                show(now);
            });
            item(m, shelf.favourite(now.url) ? "Remove from favourites" : "Add to favourites", () -> shelf.toggle(now.url, now.title));
            item(m, "Save in YourBook", () -> keep(now.url));
            item(m, "Share", () -> share(now.url));
            item(m, "Find on this page", () -> bar.find(now.web));
            item(m, now.desktop ? "Show the phone version" : "Show the computer version", () -> now.desktop(!now.desktop));
        }
        if (canBeDefault()) {
            item(m, "Use instead of my other browser", this::beDefault);
        }
        item(m, "Forget what I visited", this::forget);
        m.show();
    }

    private static void item(PopupMenu m, String name, Runnable does) {
        m.getMenu().add(name).setOnMenuItemClickListener(i -> {
            does.run();
            return true;
        });
    }

    boolean canBeDefault() {
        RoleManager roles = getSystemService(RoleManager.class);
        return roles.isRoleAvailable(RoleManager.ROLE_BROWSER) && !roles.isRoleHeld(RoleManager.ROLE_BROWSER);
    }

    void beDefault() {
        startActivityForResult(getSystemService(RoleManager.class).createRequestRoleIntent(RoleManager.ROLE_BROWSER), ROLE);
    }

    private void forget() {
        new AlertDialog.Builder(this).setTitle("Forget what you visited?")
                .setMessage("This closes all tabs, and signs you out of websites. Your favourites stay.")
                .setNegativeButton("Cancel", null)
                .setPositiveButton("Forget", (d, w) -> {
                    WebView any = now.wake();
                    any.clearCache(true);
                    CookieManager.getInstance().removeAllCookies(null);
                    WebStorage.getInstance().deleteAllData();
                    for (BrowserTab t : tabs) {
                        t.sleep();
                    }
                    tabs.clear();
                    recent.clear();
                    now = null;
                    shelf.visited.clear();
                    show(add(false));
                    remember();
                }).show();
    }

    /** YourBook's page does the saving, as only it knows who this person is. */
    private void keep(String address) {
        try {
            Files.write(new File(getFilesDir(), KEEP).toPath(), address.getBytes(StandardCharsets.UTF_8));
            home("");
        } catch (IOException e) {
            say("That could not be saved.");
        }
    }

    private void share(String address) {
        startActivity(Intent.createChooser(new Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, address), "Share with"));
    }

    /** A long press on a link or a picture. */
    boolean held(WebView.HitTestResult on) {
        String to = on.getExtra();
        int type = on.getType();
        boolean picture = type == WebView.HitTestResult.IMAGE_TYPE || type == WebView.HitTestResult.SRC_IMAGE_ANCHOR_TYPE;
        if (!Address.web(to) || !picture && type != WebView.HitTestResult.SRC_ANCHOR_TYPE) {
            return false;
        }
        List<String> names = new ArrayList<>(List.of("Open in a new tab", "Copy the address", "Share"));
        if (picture) {
            names.add("Save the picture");
        }
        new AlertDialog.Builder(this).setTitle(Address.shown(to)).setItems(names.toArray(new String[0]), (d, which) -> {
            if (which == 0) {
                BrowserTab t = add(true);
                t.open(to);
                show(t);
            } else if (which == 1) {
                getSystemService(ClipboardManager.class).setPrimaryClip(ClipData.newPlainText("", to));
            } else if (which == 2) {
                share(to);
            } else {
                download(to, null, null, null);
            }
        }).show();
        return true;
    }

    void download(String address, String agent, String disposition, String kind) {
        if (!Address.web(address)) {
            say("This site makes the file in a way that YourBook can't save yet.");
            return;
        }
        String name = URLUtil.guessFileName(address, disposition, kind);
        new AlertDialog.Builder(this).setTitle("Save this file?").setMessage(name + "\nfrom " + Uri.parse(address).getHost())
                .setNegativeButton("Cancel", null)
                .setPositiveButton("Save", (d, w) -> {
                    try {
                        DownloadManager.Request r = new DownloadManager.Request(Uri.parse(address)).setTitle(name).setMimeType(kind)
                                .setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED)
                                .setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, name);
                        String cookies = CookieManager.getInstance().getCookie(address);
                        if (cookies != null) {
                            r.addRequestHeader("Cookie", cookies);
                        }
                        if (agent != null) {
                            r.addRequestHeader("User-Agent", agent);
                        }
                        getSystemService(DownloadManager.class).enqueue(r);
                        say("Saving to Downloads.");
                    } catch (RuntimeException e) {
                        say("That could not be saved.");
                    }
                }).show();
    }

    /** A link to something that isn't a web page, such as mail or a map. */
    void otherApp(String link) {
        Intent intent;
        try {
            intent = Intent.parseUri(link, Intent.URI_INTENT_SCHEME);
        } catch (URISyntaxException e) {
            return;
        }
        // A site must not reach the hidden parts of any app, nor of this one.
        intent.addCategory(Intent.CATEGORY_BROWSABLE);
        intent.setComponent(null);
        intent.setSelector(null);
        intent.setClipData(null);
        intent.setFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        String scheme = intent.getScheme(), instead = intent.getStringExtra("browser_fallback_url");
        if (getPackageName().equals(intent.getPackage()) || scheme == null || List.of("file", "content", "javascript", "data").contains(scheme)) {
            return;
        }
        new AlertDialog.Builder(this).setTitle("Open another app?").setMessage("This link opens in another app.")
                .setNegativeButton("Stay here", null)
                .setPositiveButton("Open", (d, w) -> {
                    try {
                        startActivity(intent);
                    } catch (ActivityNotFoundException | SecurityException e) {
                        if (Address.web(instead)) {
                            go(instead);
                        } else {
                            say("There is no app to open that.");
                        }
                    }
                }).show();
    }

    boolean choose(ValueCallback<Uri[]> callback, WebChromeClient.FileChooserParams params) {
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
    protected void onActivityResult(int code, int result, Intent data) {
        if (code == CHOOSE && choosing != null) {
            choosing.onReceiveValue(WebChromeClient.FileChooserParams.parseResult(result, data));
            choosing = null;
        } else if (code == ROLE) {
            if (result == RESULT_OK) {
                say("Links now open in YourBook.");
            }
            if (now.web == null) {
                show(now); // without the button
            }
        }
    }

    @Override
    public void onRequestPermissionsResult(int code, String[] names, int[] answers) {
        if (code == BrowserAllow.ASKED) {
            allow.answered(answers);
        }
    }

    void fullScreen(View view, WebChromeClient.CustomViewCallback leave) {
        if (fullScreen != null) {
            root.removeView(fullScreen);
        }
        fullScreen = view;
        leaveFullScreen = leave;
        bar.view.setVisibility(view == null ? View.VISIBLE : View.GONE);
        WindowInsetsController bars = getWindow().getInsetsController();
        if (view == null) {
            bars.show(WindowInsets.Type.systemBars());
            return;
        }
        view.setBackgroundColor(Color.BLACK);
        root.addView(view);
        bars.hide(WindowInsets.Type.systemBars());
    }

    @Override
    public void onBackPressed() {
        if (fullScreen != null) {
            leaveFullScreen.onCustomViewHidden();
        } else if (bar.finding()) {
            bar.stopFinding();
        } else if (now.web != null && now.web.canGoBack()) {
            now.web.goBack();
        } else if (now.fromApp) {
            close(now);
            moveTaskToBack(true);
        } else if (now.fromPage) {
            close(now);
        } else if (!now.url.isEmpty()) {
            now.sleep();
            now.url = now.title = "";
            show(now);
        } else {
            moveTaskToBack(true);
        }
    }

    private void remember() {
        shelf.tabs.clear();
        for (BrowserTab t : tabs) {
            if (!t.url.isEmpty()) {
                if (t == now) {
                    shelf.current = shelf.tabs.size();
                }
                shelf.tabs.add(new BrowserShelf.Page(t.url, t.title));
            }
        }
        shelf.save();
        CookieManager.getInstance().flush();
    }

    @Override
    protected void onStart() {
        super.onStart();
        if (now != null && now.web != null) {
            now.web.onResume();
        }
    }

    @Override
    protected void onStop() {
        if (now != null && now.web != null) {
            now.web.onPause();
        }
        remember();
        super.onStop();
    }

    @Override
    protected void onDestroy() {
        for (BrowserTab t : tabs) {
            t.sleep();
        }
        super.onDestroy();
    }

    void say(String text) {
        if (!TextUtils.isEmpty(text)) {
            Toast.makeText(this, text, Toast.LENGTH_LONG).show();
        }
    }
}
