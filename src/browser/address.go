package browser

import (
	"net/url"
	"strings"
)

// searchAt is where words typed in the address bar go. It doesn't follow people.
const searchAt = "https://duckduckgo.com/?q="

// Address turns what someone typed into an address, or a search.
func Address(typed string) string {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return ""
	}
	search := searchAt + url.QueryEscape(typed)
	if strings.ContainsAny(typed, " \t\n") {
		return search
	}
	if lower := strings.ToLower(typed); strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		if u, err := url.Parse(typed); err == nil && u.Host != "" {
			return typed
		}
		return search
	}
	u, err := url.Parse("https://" + typed)
	if err != nil || u.User != nil || u.Hostname() == "" {
		return search
	}
	host := u.Hostname()
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.Trim(host, "0123456789.") == "" && strings.Count(host, ".") == 3 {
		return "http://" + typed // things at home rarely have a certificate
	}
	if at := strings.LastIndex(host, "."); at > 0 && len(host)-at > 2 && strings.Trim(host[at+1:], "0123456789") != "" {
		return u.Scheme + "://" + typed
	}
	return search
}
