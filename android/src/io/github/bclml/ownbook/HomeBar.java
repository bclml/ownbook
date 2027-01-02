package io.github.bclml.ownbook;

import android.graphics.Color;
import android.graphics.drawable.GradientDrawable;
import android.text.InputType;
import android.view.Gravity;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputMethodManager;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;
import java.util.function.Consumer;

/**
 * The browser's address bar above YourBook's own page, so that both are there
 * when the app opens. Websites never load here: what is typed goes to
 * BrowserActivity, which keeps them apart from YourBook.
 */
final class HomeBar {
    final LinearLayout view;
    private final MainActivity in;
    private final EditText address;
    private final TextView tabs;

    /** Browse gets an address, or nothing for the tabs that are open. */
    HomeBar(MainActivity in, Consumer<String> browse) {
        this.in = in;
        address = new EditText(in);
        address.setSingleLine(true);
        address.setHint("Search or type an address");
        address.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        address.setImeOptions(EditorInfo.IME_ACTION_GO | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        address.setTextSize(16);
        address.setPadding(dp(16), 0, dp(16), 0);
        address.setOnEditorActionListener((v, action, key) -> {
            String to = Address.of(address.getText().toString());
            if (!to.isEmpty()) {
                address.setText("");
                leave();
                browse.accept(to);
            }
            return true;
        });
        tabs = new TextView(in);
        tabs.setTextSize(16);
        tabs.setGravity(Gravity.CENTER);
        tabs.setOnClickListener(v -> browse.accept(""));
        view = new LinearLayout(in);
        view.setGravity(Gravity.CENTER_VERTICAL);
        view.setPadding(dp(12), dp(6), dp(8), dp(6));
        view.addView(address, new LinearLayout.LayoutParams(0, dp(44), 1));
        LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(dp(36), dp(36));
        at.setMargins(dp(8), 0, dp(4), 0);
        view.addView(tabs, at);
        // Something else must be able to have the focus, or the keyboard opens at once.
        view.setFocusableInTouchMode(true);
        view.setDefaultFocusHighlightEnabled(false);
    }

    /** The colours are those of look.css. */
    void colours(boolean dark) {
        int text = Color.parseColor(dark ? "#eef0f6" : "#1c1f2b"), quiet = Color.parseColor(dark ? "#a3a8b8" : "#5d6375");
        address.setTextColor(text);
        address.setHintTextColor(quiet);
        address.setBackground(round(Color.parseColor(dark ? "#20222c" : "#ffffff"), 22));
        tabs.setTextColor(text);
        GradientDrawable frame = round(Color.TRANSPARENT, 9);
        frame.setStroke(dp(2), quiet);
        tabs.setBackground(frame);
    }

    /** The browser saves its tabs when it goes out of sight. */
    void count() {
        int n = new BrowserShelf(in).tabs.size();
        tabs.setText(n == 0 ? "+" : String.valueOf(n));
        tabs.setContentDescription(n == 0 ? "New tab" : n == 1 ? "1 tab" : n + " tabs");
    }

    boolean typing() {
        return address.hasFocus();
    }

    void leave() {
        in.getSystemService(InputMethodManager.class).hideSoftInputFromWindow(address.getWindowToken(), 0);
        view.requestFocus();
    }

    private GradientDrawable round(int colour, int radius) {
        GradientDrawable d = new GradientDrawable();
        d.setColor(colour);
        d.setCornerRadius(dp(radius));
        return d;
    }

    private int dp(int n) {
        return Math.round(n * in.getResources().getDisplayMetrics().density);
    }
}
