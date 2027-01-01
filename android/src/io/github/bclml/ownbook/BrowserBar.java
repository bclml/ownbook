package io.github.bclml.ownbook;

import android.app.AlertDialog;
import android.content.Context;
import android.content.res.Configuration;
import android.graphics.Color;
import android.graphics.drawable.GradientDrawable;
import android.text.Editable;
import android.text.InputType;
import android.text.TextUtils;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputMethodManager;
import android.webkit.WebView;
import android.widget.ArrayAdapter;
import android.widget.AutoCompleteTextView;
import android.widget.EditText;
import android.widget.Filter;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.List;

/** The bar above a page: YourBook, the address, the tabs and the menu. */
final class BrowserBar {
    final LinearLayout view;
    final int background, card, text, quiet, tone;
    private final BrowserActivity in;
    private final AutoCompleteTextView address;
    private final TextView tabs;
    private final ProgressBar progress;
    private final LinearLayout finder;
    private final EditText wanted;
    private WebView searched;
    private final FrameLayout page;

    BrowserBar(BrowserActivity in, FrameLayout page) {
        this.in = in;
        this.page = page;
        boolean dark = dark(in); // the colours are those of look.css
        background = Color.parseColor(dark ? "#14151c" : "#f4f5fb");
        card = Color.parseColor(dark ? "#20222c" : "#ffffff");
        text = Color.parseColor(dark ? "#eef0f6" : "#1c1f2b");
        quiet = Color.parseColor(dark ? "#a3a8b8" : "#5d6375");
        tone = Color.parseColor(dark ? "#8fa2ff" : "#4a5ce0");

        address = new AutoCompleteTextView(in);
        address.setSingleLine(true);
        address.setHint("Search or type an address");
        address.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        address.setImeOptions(EditorInfo.IME_ACTION_GO | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        address.setSelectAllOnFocus(true);
        address.setTextColor(text);
        address.setHintTextColor(quiet);
        address.setTextSize(16);
        address.setBackground(round(card, 22));
        address.setPadding(dp(16), 0, dp(16), 0);
        address.setThreshold(1);
        address.setAdapter(new Ideas());
        address.setOnItemClickListener((list, v, at, id) -> go(((BrowserShelf.Page) list.getItemAtPosition(at)).url));
        address.setOnEditorActionListener((v, action, key) -> {
            go(address.getText().toString());
            return true;
        });
        address.setOnFocusChangeListener((v, focused) -> {
            if (focused && in.current() != null) {
                address.setText(in.current().url, false); // all of it, to change or copy
                address.selectAll();
            } else {
                draw();
            }
        });

        tabs = button("1", "Tabs", v -> showTabs());
        LinearLayout row = new LinearLayout(in);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(dp(4), dp(6), dp(4), dp(6));
        row.addView(button("⌂", "YourBook", v -> in.home("")), dp(44), dp(44));
        row.addView(address, new LinearLayout.LayoutParams(0, dp(44), 1));
        row.addView(tabs, dp(44), dp(44));
        row.addView(button("⋮", "More", in::menu), dp(40), dp(44));

        progress = new ProgressBar(in, null, android.R.attr.progressBarStyleHorizontal);
        progress.setMax(100);

        wanted = new EditText(in);
        wanted.setSingleLine(true);
        wanted.setHint("Find on this page");
        wanted.setTextColor(text);
        wanted.setHintTextColor(quiet);
        finder = new LinearLayout(in);
        finder.setGravity(Gravity.CENTER_VERTICAL);
        finder.setPadding(dp(12), 0, dp(4), 0);
        finder.addView(wanted, new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1));
        finder.addView(button("↑", "The one before", v -> searched.findNext(false)), dp(44), dp(44));
        finder.addView(button("↓", "The next one", v -> searched.findNext(true)), dp(44), dp(44));
        finder.addView(button("✕", "Close", v -> stopFinding()), dp(44), dp(44));
        finder.setVisibility(View.GONE);
        wanted.addTextChangedListener(new TextWatcher() {
            @Override
            public void beforeTextChanged(CharSequence s, int a, int b, int c) {}

            @Override
            public void onTextChanged(CharSequence s, int a, int b, int c) {}

            @Override
            public void afterTextChanged(Editable s) {
                if (searched != null) {
                    searched.findAllAsync(s.toString());
                }
            }
        });

        view = new LinearLayout(in);
        view.setOrientation(LinearLayout.VERTICAL);
        view.addView(row);
        view.addView(finder);
        view.addView(progress, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, dp(3)));
        view.addView(page, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1));
        // Something else must be able to have the focus, or the keyboard opens at once.
        page.setFocusableInTouchMode(true);
        page.requestFocus();
    }

    static boolean dark(Context c) {
        return (c.getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES;
    }

    int dp(int n) {
        return Math.round(n * in.getResources().getDisplayMetrics().density);
    }

    GradientDrawable round(int colour, int radius) {
        GradientDrawable d = new GradientDrawable();
        d.setColor(colour);
        d.setCornerRadius(dp(radius));
        return d;
    }

    TextView label(String words, int size, int colour) {
        TextView v = new TextView(in);
        v.setText(words);
        v.setTextSize(size);
        v.setTextColor(colour);
        return v;
    }

    private TextView button(String sign, String name, View.OnClickListener does) {
        TextView b = label(sign, 20, text);
        b.setGravity(Gravity.CENTER);
        b.setContentDescription(name);
        b.setOnClickListener(does);
        return b;
    }

    void draw() {
        BrowserTab t = in.current();
        if (t == null) {
            return;
        }
        if (!address.hasFocus()) {
            address.setText(Address.shown(t.url), false);
        }
        int n = in.tabs().size();
        tabs.setText(String.valueOf(n));
        tabs.setContentDescription(n == 1 ? "1 tab" : n + " tabs");
        progress.setProgress(t.progress);
        progress.setVisibility(t.progress < 100 ? View.VISIBLE : View.INVISIBLE);
        if (searched != null && searched != t.web) {
            stopFinding();
        }
    }

    void go(String typed) {
        address.dismissDropDown();
        in.getSystemService(InputMethodManager.class).hideSoftInputFromWindow(address.getWindowToken(), 0);
        page.requestFocus(); // not a button, which would stay marked
        in.go(typed);
    }

    void find(WebView web) {
        searched = web;
        finder.setVisibility(View.VISIBLE);
        wanted.setText("");
        wanted.requestFocus();
        in.getSystemService(InputMethodManager.class).showSoftInput(wanted, 0);
    }

    boolean finding() {
        return finder.getVisibility() == View.VISIBLE;
    }

    void stopFinding() {
        if (searched != null && searched == in.current().web) {
            searched.clearMatches();
        }
        searched = null;
        finder.setVisibility(View.GONE);
        in.getSystemService(InputMethodManager.class).hideSoftInputFromWindow(wanted.getWindowToken(), 0);
    }

    private void showTabs() {
        LinearLayout list = new LinearLayout(in);
        list.setOrientation(LinearLayout.VERTICAL);
        list.setPadding(dp(12), dp(8), dp(12), dp(8));
        ScrollView scroll = new ScrollView(in);
        scroll.addView(list);
        AlertDialog box = new AlertDialog.Builder(in).setTitle("Tabs").setView(scroll)
                .setPositiveButton("New tab", (d, w) -> in.show(in.add(false))).setNegativeButton("Close", null).create();
        for (BrowserTab t : List.copyOf(in.tabs())) {
            LinearLayout row = new LinearLayout(in);
            row.setGravity(Gravity.CENTER_VERTICAL);
            TextView name = label(t.url.isEmpty() ? "New tab" : t.title.isEmpty() ? Address.shown(t.url) : t.title, 16, t == in.current() ? tone : text);
            name.setSingleLine(true);
            name.setEllipsize(TextUtils.TruncateAt.END);
            name.setGravity(Gravity.CENTER_VERTICAL);
            name.setPadding(dp(8), 0, dp(8), 0);
            name.setOnClickListener(v -> {
                in.show(t);
                box.dismiss();
            });
            row.addView(name, new LinearLayout.LayoutParams(0, dp(48), 1));
            row.addView(button("✕", "Close this tab", v -> {
                in.close(t);
                list.removeView(row);
                if (list.getChildCount() == 0) {
                    box.dismiss();
                }
            }), dp(48), dp(48));
            list.addView(row);
        }
        box.show();
    }

    /** Pages that fit what someone types. Nothing is sent anywhere for this. */
    private class Ideas extends ArrayAdapter<BrowserShelf.Page> {
        Ideas() {
            super(in, android.R.layout.simple_list_item_1);
        }

        @Override
        public Filter getFilter() {
            return new Filter() {
                @Override
                protected FilterResults performFiltering(CharSequence typed) {
                    return new FilterResults(); // the lists belong to the main thread, so it looks below
                }

                @Override
                protected void publishResults(CharSequence typed, FilterResults none) {
                    clear();
                    if (typed != null && address.hasFocus()) {
                        addAll(in.shelf.like(typed.toString()));
                    }
                    notifyDataSetChanged();
                }

                @Override
                public CharSequence convertResultToString(Object page) {
                    return ((BrowserShelf.Page) page).url;
                }
            };
        }
    }
}
