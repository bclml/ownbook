package io.github.bclml.ownbook;

import android.net.Uri;
import java.util.Locale;

/** Turns what someone typed into an address or a search, like src/browser/address.go. */
final class Address {
    // It doesn't follow people.
    private static final String SEARCH = "https://duckduckgo.com/?q=";

    private Address() {}

    static String of(String typed) {
        typed = typed.trim();
        if (typed.isEmpty()) {
            return "";
        }
        String search = SEARCH + Uri.encode(typed);
        if (typed.matches("(?s).*\\s.*")) {
            return search;
        }
        if (web(typed)) {
            return typed;
        }
        Uri u = Uri.parse("https://" + typed);
        String host = u.getHost();
        if (host == null || host.isEmpty() || u.getUserInfo() != null) {
            return search;
        }
        if (host.equals("localhost") || host.endsWith(".local") || host.matches("\\d+(\\.\\d+){3}")) {
            return "http://" + typed; // things at home rarely have a certificate
        }
        int at = host.lastIndexOf('.');
        boolean name = at > 0 && host.length() - at > 2 && !host.substring(at + 1).matches("[0-9]+");
        return name ? "https://" + typed : search;
    }

    /** Only web pages open in the browser, never files or scripts from another app. */
    static boolean web(String address) {
        if (address == null) {
            return false;
        }
        Uri u = Uri.parse(address);
        String scheme = u.getScheme() == null ? "" : u.getScheme().toLowerCase(Locale.ROOT);
        return (scheme.equals("https") || scheme.equals("http")) && u.getHost() != null && !u.getHost().isEmpty();
    }

    /** The part that says whose page it is, which is what people should look at. */
    static String shown(String address) {
        if (!web(address)) {
            return "";
        }
        Uri u = Uri.parse(address);
        String host = u.getHost().startsWith("www.") ? u.getHost().substring(4) : u.getHost();
        return "https".equalsIgnoreCase(u.getScheme()) ? host : "Not secure: " + host;
    }
}
