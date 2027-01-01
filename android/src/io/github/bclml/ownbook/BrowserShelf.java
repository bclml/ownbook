package io.github.bclml.ownbook;

import android.content.Context;
import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** What the browser remembers: favourites, visited pages and open tabs. It stays on the phone. */
final class BrowserShelf {
    private static final int VISITS = 1000;

    static final class Page {
        final String url, title;

        Page(String url, String title) {
            this.url = url;
            this.title = title == null || title.isEmpty() ? Address.shown(url) : title;
        }

        /** Shown in the list under the address bar. */
        @Override
        public String toString() {
            return title + "\n" + url;
        }
    }

    final List<Page> favourites, visited, tabs;
    int current;
    private final File file;

    BrowserShelf(Context c) {
        file = new File(c.getFilesDir(), "browser.json");
        JSONObject all = new JSONObject();
        try {
            all = new JSONObject(new String(Files.readAllBytes(file.toPath()), StandardCharsets.UTF_8));
        } catch (IOException | JSONException e) {
            // the first time
        }
        favourites = read(all.optJSONArray("favourites"));
        visited = read(all.optJSONArray("visited"));
        tabs = read(all.optJSONArray("tabs"));
        current = all.optInt("current");
    }

    private static List<Page> read(JSONArray list) {
        List<Page> out = new ArrayList<>();
        for (int i = 0; list != null && i < list.length(); i++) {
            JSONObject o = list.optJSONObject(i);
            if (o != null) {
                out.add(new Page(o.optString("url"), o.optString("title")));
            }
        }
        return out;
    }

    private static JSONArray write(List<Page> list) throws JSONException {
        JSONArray out = new JSONArray();
        for (Page p : list) {
            out.put(new JSONObject().put("url", p.url).put("title", p.title));
        }
        return out;
    }

    void save() {
        try {
            String all = new JSONObject().put("favourites", write(favourites)).put("visited", write(visited))
                    .put("tabs", write(tabs)).put("current", current).toString();
            File next = new File(file.getPath() + ".new"); // a full phone must not cost anyone their favourites
            Files.write(next.toPath(), all.getBytes(StandardCharsets.UTF_8));
            Files.move(next.toPath(), file.toPath(), StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
        } catch (IOException | JSONException e) {
            // it is tried again the next time
        }
    }

    void visit(String url, String title) {
        if (!Address.web(url)) {
            return;
        }
        visited.removeIf(p -> p.url.equals(url));
        visited.add(0, new Page(url, title));
        while (visited.size() > VISITS) {
            visited.remove(visited.size() - 1);
        }
    }

    boolean favourite(String url) {
        return favourites.stream().anyMatch(p -> p.url.equals(url));
    }

    void toggle(String url, String title) {
        if (!favourites.removeIf(p -> p.url.equals(url))) {
            favourites.add(new Page(url, title));
        }
        save();
    }

    /** Pages for what someone is typing, favourites first. */
    List<Page> like(String typed) {
        String words = typed.toLowerCase();
        List<Page> out = new ArrayList<>();
        for (List<Page> list : List.of(favourites, visited)) {
            for (Page p : list) {
                if (out.size() < 6 && p.toString().toLowerCase().contains(words) && out.stream().noneMatch(o -> o.url.equals(p.url))) {
                    out.add(p);
                }
            }
        }
        return out;
    }
}
