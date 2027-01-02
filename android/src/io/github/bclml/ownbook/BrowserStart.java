package io.github.bclml.ownbook;

import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.io.File;
import java.util.List;

/** What a new tab shows: favourites, and where someone was lately. */
final class BrowserStart {
    private static final int LATELY = 8;

    private BrowserStart() {}

    static View view(BrowserActivity in, BrowserBar look) {
        LinearLayout all = new LinearLayout(in);
        all.setOrientation(LinearLayout.VERTICAL);
        all.setPadding(look.dp(20), look.dp(24), look.dp(20), look.dp(24));
        TextView title = look.label("Where to?", 28, look.text);
        title.setTypeface(title.getTypeface(), android.graphics.Typeface.BOLD);
        all.addView(title);
        mine(in, look, all);
        if (in.canBeDefault()) {
            TextView use = look.label("Use YourBook instead of my other browser", 16, look.background);
            use.setGravity(Gravity.CENTER);
            use.setBackground(look.round(look.tone, 24));
            use.setOnClickListener(v -> in.beDefault());
            LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, look.dp(48));
            at.topMargin = look.dp(20);
            all.addView(use, at);
        }
        list(in, look, all, "Favourites", in.shelf.favourites);
        list(in, look, all, "Lately", in.shelf.visited.subList(0, Math.min(LATELY, in.shelf.visited.size())));
        ScrollView scroll = new ScrollView(in);
        scroll.addView(all);
        return scroll;
    }

    /** The person's own things, above the web. */
    private static void mine(BrowserActivity in, BrowserBar look, LinearLayout all) {
        // An account on this phone, or one on the box at home that it is linked to.
        if (!new File(App.home(in), "people.json").exists() && !new File(App.home(in), "house-box.json").exists()) {
            TextView set = look.label("Set up YourBook: back up this phone", 16, look.background);
            set.setGravity(Gravity.CENTER);
            set.setBackground(look.round(look.tone, 24));
            set.setOnClickListener(v -> in.home(""));
            LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, look.dp(48));
            at.topMargin = look.dp(20);
            all.addView(set, at);
            return;
        }
        String[][] rooms = {{"Feed", "news"}, {"Library", "library"}, {"Chats", "chat"}, {"Backup", "safe"}};
        for (int i = 0; i < rooms.length; i += 2) {
            LinearLayout row = new LinearLayout(in);
            for (int n = i; n < i + 2; n++) {
                String room = rooms[n][1];
                TextView one = look.label(rooms[n][0], 17, look.text);
                one.setGravity(Gravity.CENTER);
                one.setBackground(look.round(look.card, 16));
                one.setOnClickListener(v -> in.home(room));
                LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(0, look.dp(60), 1);
                at.setMargins(n > i ? look.dp(8) : 0, look.dp(i == 0 ? 20 : 8), 0, 0);
                row.addView(one, at);
            }
            all.addView(row);
        }
    }

    private static void list(BrowserActivity in, BrowserBar look, LinearLayout all, String name, List<BrowserShelf.Page> pages) {
        if (pages.isEmpty()) {
            return;
        }
        TextView head = look.label(name, 18, look.text);
        head.setPadding(0, look.dp(28), 0, look.dp(8));
        all.addView(head);
        for (BrowserShelf.Page p : pages) {
            LinearLayout one = new LinearLayout(in);
            one.setOrientation(LinearLayout.VERTICAL);
            one.setBackground(look.round(look.card, 16));
            one.setPadding(look.dp(16), look.dp(10), look.dp(16), look.dp(10));
            for (TextView t : List.of(look.label(p.title, 16, look.text), look.label(Address.shown(p.url), 13, look.quiet))) {
                t.setSingleLine(true);
                t.setEllipsize(TextUtils.TruncateAt.END);
                one.addView(t);
            }
            one.setOnClickListener(v -> look.go(p.url));
            LinearLayout.LayoutParams at = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
            at.bottomMargin = look.dp(8);
            all.addView(one, at);
        }
    }
}
