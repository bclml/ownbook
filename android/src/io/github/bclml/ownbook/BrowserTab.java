package io.github.bclml.ownbook;

import android.graphics.Bitmap;
import android.net.Uri;
import android.net.http.SslError;
import android.os.Message;
import android.view.View;
import android.webkit.CookieManager;
import android.webkit.GeolocationPermissions;
import android.webkit.PermissionRequest;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.SslErrorHandler;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceError;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import java.io.ByteArrayInputStream;

/**
 * One tab. Its web view only exists while it is needed, because many of them
 * fill a phone's memory. Pages here get no bridge to the app.
 */
final class BrowserTab {
    final BrowserActivity in;
    WebView web; // null for a new tab, and for one that wasn't opened since the start
    String url = "", title = "";
    int progress = 100;
    boolean desktop;
    boolean fromApp; // another app opened it, and going back returns there
    boolean fromPage; // the same for a page in another tab
    private boolean failed;

    BrowserTab(BrowserActivity in) {
        this.in = in;
    }

    void open(String address) {
        url = address;
        title = "";
        wake().loadUrl(address);
    }

    /** The view of this tab, which loads its page again if it was put away. */
    WebView wake() {
        if (web == null) {
            web = new WebView(in);
            WebSettings s = web.getSettings();
            s.setJavaScriptEnabled(true);
            s.setDomStorageEnabled(true);
            s.setAllowFileAccess(false);
            s.setAllowContentAccess(false);
            s.setSupportMultipleWindows(true);
            s.setBuiltInZoomControls(true);
            s.setDisplayZoomControls(false);
            s.setUseWideViewPort(true);
            s.setLoadWithOverviewMode(true);
            s.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
            agent();
            // Most of these only follow people from site to site.
            CookieManager.getInstance().setAcceptThirdPartyCookies(web, false);
            web.setWebViewClient(new Pages());
            web.setWebChromeClient(new Chrome());
            web.setDownloadListener((address, agent, disposition, kind, size) -> in.download(address, agent, disposition, kind));
            web.setOnLongClickListener(v -> in.held(web.getHitTestResult()));
        }
        return web;
    }

    /** Sites treat a page inside an app differently, and this is a whole browser. */
    private void agent() {
        String own = WebSettings.getDefaultUserAgent(in).replace("; wv)", ")").replaceFirst(" Version/\\d+\\.\\d+", "");
        if (desktop) {
            own = own.replaceFirst("\\([^)]*\\)", "(X11; Linux x86_64)").replace(" Mobile ", " ");
        }
        web.getSettings().setUserAgentString(own);
    }

    void desktop(boolean on) {
        desktop = on;
        if (web != null) {
            agent();
            web.reload();
        }
    }

    /** Frees the memory. The address stays. */
    void sleep() {
        if (web != null) {
            in.detach(web);
            web.destroy();
            web = null;
            progress = 100;
        }
    }

    private class Pages extends WebViewClient {
        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            String to = request.getUrl().toString();
            if (Address.web(to)) {
                return false;
            }
            if (request.hasGesture()) { // a page can't open apps by itself
                in.otherApp(to);
            }
            return true;
        }

        @Override
        public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
            // YourBook's own page is not for websites. It also has a key that no
            // site knows, so this is only a second lock.
            Uri u = request.getUrl();
            String host = u.getHost();
            if (host != null && u.getPort() == Uri.parse(App.ORIGIN).getPort() && (host.equals("localhost") || host.startsWith("127.") || host.contains(":"))) {
                return new WebResourceResponse("text/plain", "utf-8", 403, "Forbidden", null, new ByteArrayInputStream(new byte[0]));
            }
            return null;
        }

        @Override
        public void onReceivedError(WebView view, WebResourceRequest request, WebResourceError error) {
            failed |= request.isForMainFrame();
        }

        @Override
        public void onPageStarted(WebView view, String address, Bitmap icon) {
            failed = false;
            url = address;
            in.changed(BrowserTab.this);
        }

        @Override
        public void doUpdateVisitedHistory(WebView view, String address, boolean again) {
            url = address;
            in.changed(BrowserTab.this);
        }

        @Override
        public void onPageFinished(WebView view, String address) {
            progress = 100;
            if (!failed) {
                in.shelf.visit(address, view.getTitle());
            }
            in.changed(BrowserTab.this);
        }

        @Override
        public void onReceivedSslError(WebView view, SslErrorHandler handler, SslError error) {
            handler.cancel();
            in.unsafe(Uri.parse(error.getUrl()).getHost());
        }

        @Override
        public boolean onRenderProcessGone(WebView view, RenderProcessGoneDetail detail) {
            in.crashed(BrowserTab.this);
            return true;
        }
    }

    private class Chrome extends WebChromeClient {
        @Override
        public void onProgressChanged(WebView view, int percent) {
            progress = percent;
            in.changed(BrowserTab.this);
        }

        @Override
        public void onReceivedTitle(WebView view, String text) {
            title = text;
            in.changed(BrowserTab.this);
        }

        @Override
        public boolean onCreateWindow(WebView view, boolean dialog, boolean touched, Message result) {
            if (!touched) {
                return false; // an advertisement
            }
            BrowserTab tab = in.add(true);
            tab.fromPage = true;
            ((WebView.WebViewTransport) result.obj).setWebView(tab.wake());
            result.sendToTarget();
            in.show(tab);
            return true;
        }

        @Override
        public void onCloseWindow(WebView view) {
            in.close(BrowserTab.this);
        }

        @Override
        public void onGeolocationPermissionsShowPrompt(String origin, GeolocationPermissions.Callback callback) {
            in.allow.place(BrowserTab.this, origin, callback);
        }

        @Override
        public void onPermissionRequest(PermissionRequest request) {
            in.runOnUiThread(() -> in.allow.ask(BrowserTab.this, request));
        }

        @Override
        public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback, FileChooserParams params) {
            return in.choose(callback, params);
        }

        @Override
        public void onShowCustomView(View view, CustomViewCallback callback) {
            in.fullScreen(view, callback);
        }

        @Override
        public void onHideCustomView() {
            in.fullScreen(null, null);
        }
    }
}
