// Package webpage turns a page from the internet into one safe file that still
// looks like the page: text, pictures and styles, but no scripts, forms, frames
// or anything that could contact the internet again. It is shown in a sandbox
// besides that, because pages are written by strangers.
package webpage

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/bclml/yourbook/src/channel"
)

const (
	// MaxSize is the most one saved page may take.
	MaxSize  = 15 << 20
	maxPart  = 4 << 20
	maxParts = 300
	maxText  = 20000
	// Policy is what a browser must be told when it shows a saved page.
	Policy = "sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline' data:; font-src data:; media-src data:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
)

// Part is a picture or style of a page.
type Part struct {
	Type string
	Data []byte
}

// Parts finds them by their full address.
type Parts func(address string) (Part, bool)

// Page is what was made of one.
type Page struct {
	Title string
	Text  string
	HTML  []byte
}

var (
	styleURL = regexp.MustCompile(`(?i)url\(\s*(?:"([^"]*)"|'([^']*)'|([^)'"\s]*))\s*\)`)
	imports  = regexp.MustCompile(`(?i)@import[^;]*;?`)
	shown    = regexp.MustCompile(`^(image/(png|jpeg|gif|webp|avif|svg\+xml|x-icon|vnd\.microsoft\.icon|bmp)|font/[a-z0-9.+-]+|application/(font-woff2?|x-font-[a-z]+|vnd\.ms-fontobject))$`)
)

// gone lists what is left out, with everything inside it.
var gone = map[atom.Atom]bool{atom.Script: true, atom.Noscript: true, atom.Iframe: true, atom.Frame: true, atom.Frameset: true, atom.Object: true, atom.Embed: true, atom.Applet: true, atom.Base: true, atom.Template: true, atom.Audio: true, atom.Video: true, atom.Canvas: true}

// kept lists the attributes that stay. Anything else goes, above all the ones
// that run something.
var kept = map[string]bool{"class": true, "id": true, "style": true, "title": true, "alt": true, "lang": true, "dir": true, "width": true, "height": true, "colspan": true, "rowspan": true, "align": true, "valign": true, "bgcolor": true, "color": true, "role": true, "type": true, "start": true, "value": true, "media": true, "hidden": true, "open": true,
	// of drawings
	"d": true, "fill": true, "stroke": true, "stroke-width": true, "stroke-linecap": true, "stroke-linejoin": true, "viewbox": true, "cx": true, "cy": true, "r": true, "rx": true, "ry": true, "x": true, "y": true, "x1": true, "x2": true, "y1": true, "y2": true, "points": true, "transform": true, "fill-rule": true, "clip-rule": true, "opacity": true}

type builder struct {
	base  *url.URL
	parts Parts
	size  int
	text  strings.Builder
	title string
}

// Build makes the safe file. Parts that aren't found are left out.
func Build(page []byte, address string, parts Parts) (Page, error) {
	base, err := url.Parse(address)
	if err != nil {
		return Page{}, err
	}
	root, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return Page{}, err
	}
	b := &builder{base: base, parts: parts}
	b.clean(root)
	var out bytes.Buffer
	if err := html.Render(&out, root); err != nil {
		return Page{}, err
	}
	if out.Len() > MaxSize {
		return Page{}, errors.New("this page is too big to save")
	}
	text := strings.Join(strings.Fields(b.text.String()), " ")
	return Page{Title: clip(strings.Join(strings.Fields(b.title), " "), 300), Text: clip(text, maxText), HTML: out.Bytes()}, nil
}

func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// address makes a full one. Only real pages on the internet stay.
func (b *builder) address(s string) string {
	u, err := b.base.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "cid" {
		return ""
	}
	return u.String()
}

// inline puts a picture or font into the page itself.
func (b *builder) inline(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		kind, _, _ := strings.Cut(s[5:min(len(s), 105)], ";")
		kind, _, _ = strings.Cut(kind, ",")
		if !shown.MatchString(strings.ToLower(kind)) || b.size+len(s) > MaxSize {
			return ""
		}
		b.size += len(s)
		return s
	}
	at := b.address(s)
	if at == "" {
		return ""
	}
	p, ok := b.parts(at)
	kind, _, _ := mime.ParseMediaType(p.Type)
	if !ok || !shown.MatchString(kind) || b.size+len(p.Data)*4/3 > MaxSize {
		return ""
	}
	b.size += len(p.Data) * 4 / 3
	return "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(p.Data)
}

func (b *builder) style(css string) string {
	css = imports.ReplaceAllString(css, "")
	return styleURL.ReplaceAllStringFunc(css, func(found string) string {
		m := styleURL.FindStringSubmatch(found)
		return `url("` + b.inline(m[1]+m[2]+m[3]) + `")`
	})
}

func (b *builder) clean(n *html.Node) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		switch {
		case c.Type == html.CommentNode, c.Type == html.ElementNode && (gone[c.DataAtom] || c.DataAtom == atom.Meta):
			n.RemoveChild(c)
		case c.Type == html.ElementNode && c.DataAtom == atom.Link:
			if s := b.sheet(c); s != nil {
				n.InsertBefore(s, c)
			}
			n.RemoveChild(c)
		case c.Type == html.TextNode:
			switch n.DataAtom {
			case atom.Style:
				// A style can't end early: what would end it was parsed already.
				c.Data = b.style(c.Data)
			case atom.Title:
				if b.title == "" {
					b.title = c.Data
				}
			default:
				if b.text.Len() < 4*maxText {
					b.text.WriteString(c.Data)
					b.text.WriteByte(' ')
				}
			}
		case c.Type == html.ElementNode:
			b.attributes(c)
			b.clean(c)
		}
		c = next
	}
}

func (b *builder) sheet(link *html.Node) *html.Node {
	rel, href, media := "", "", ""
	for _, a := range link.Attr {
		switch a.Key {
		case "rel":
			rel = strings.ToLower(a.Val)
		case "href":
			href = a.Val
		case "media":
			media = a.Val
		}
	}
	at := b.address(href)
	if rel != "stylesheet" || at == "" {
		return nil
	}
	p, ok := b.parts(at)
	if !ok || b.size+len(p.Data) > MaxSize || strings.Contains(strings.ToLower(string(p.Data)), "</style") {
		return nil
	}
	b.size += len(p.Data)
	// Addresses in a style are relative to the style, not to the page.
	inside := *b
	if u, err := url.Parse(at); err == nil {
		inside.base = u
	}
	css := inside.style(string(p.Data))
	b.size = inside.size
	s := &html.Node{Type: html.ElementNode, Data: "style", DataAtom: atom.Style}
	if media != "" {
		s.Attr = []html.Attribute{{Key: "media", Val: media}}
	}
	s.AppendChild(&html.Node{Type: html.TextNode, Data: css})
	return s
}

func (b *builder) attributes(n *html.Node) {
	out := []html.Attribute{}
	source, set := "", ""
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		switch {
		case a.Namespace != "":
		case key == "style":
			out = append(out, html.Attribute{Key: key, Val: b.style(a.Val)})
		case kept[key]:
			out = append(out, a)
		case key == "href" && n.DataAtom == atom.A:
			if at := b.address(a.Val); at != "" && !strings.HasPrefix(at, "cid:") {
				out = append(out, html.Attribute{Key: "href", Val: at}, html.Attribute{Key: "rel", Val: "noreferrer noopener"})
			}
		case n.DataAtom == atom.Img && (key == "src" || key == "data-src") && a.Val != "":
			if source == "" || key == "src" && !strings.HasPrefix(a.Val, "data:") {
				source = a.Val
			}
		case n.DataAtom == atom.Img && key == "srcset":
			set, _, _ = strings.Cut(strings.TrimSpace(a.Val), " ")
		}
	}
	if n.DataAtom == atom.Img {
		at := b.inline(source)
		if at == "" && set != "" {
			at = b.inline(set)
		}
		out = append(out, html.Attribute{Key: "src", Val: at})
	}
	n.Attr = out
}

// Snapshot reads what a browser saved of a page (MHTML), and makes the safe file.
func Snapshot(data []byte, address string) (Page, error) {
	m, err := mail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		return Page{}, err
	}
	kind, args, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(kind, "multipart/") {
		return Page{}, errors.New("that is not a saved page")
	}
	parts, page := map[string]Part{}, []byte(nil)
	for r := multipart.NewReader(m.Body, args["boundary"]); len(parts) < maxParts*2; {
		p, err := r.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Page{}, err
		}
		var in io.Reader = p
		switch strings.ToLower(p.Header.Get("Content-Transfer-Encoding")) {
		case "quoted-printable":
			in = quotedprintable.NewReader(p)
		case "base64":
			in = base64.NewDecoder(base64.StdEncoding, p)
		}
		content, err := io.ReadAll(io.LimitReader(in, MaxSize))
		if err != nil {
			continue // one bad picture doesn't spoil the page
		}
		kind, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		if page == nil && kind == "text/html" {
			page = content
			continue
		}
		parts[p.Header.Get("Content-Location")] = Part{kind, content}
		if id := strings.Trim(p.Header.Get("Content-ID"), "<>"); id != "" {
			parts["cid:"+id] = Part{kind, content}
		}
	}
	if page == nil {
		return Page{}, errors.New("that is not a saved page")
	}
	return Build(page, address, func(at string) (Part, bool) { p, ok := parts[at]; return p, ok })
}

func get(ctx context.Context, address string, most int64) (Part, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return Part{}, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; YourBook)")
	// This client only connects to real internet addresses, never to something
	// at home, whatever a page asks for.
	res, err := channel.Outward().Do(req)
	if err != nil {
		return Part{}, "", errors.New("that page can't be reached")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Part{}, "", errors.New("that page can't be opened without a browser")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	if err == nil && int64(len(data)) > most {
		err = errors.New("that page is too big")
	}
	return Part{res.Header.Get("Content-Type"), data}, res.Request.URL.String(), err
}

// Fetch saves a page straight from the internet, for when there is no browser
// at hand. Pages that are built by scripts come out empty.
func Fetch(ctx context.Context, address string) (Page, string, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" {
		return Page{}, "", errors.New("the address of a page starts with https://")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	p, at, err := get(ctx, u.String(), maxPart*2)
	if err != nil {
		return Page{}, "", err
	}
	if kind, _, _ := mime.ParseMediaType(p.Type); kind != "text/html" && kind != "application/xhtml+xml" {
		return Page{}, "", errors.New("that is a file, not a page. Download it instead")
	}
	data := p.Data
	if !utf8.Valid(data) { // old pages in western languages
		out := make([]rune, len(data))
		for i, c := range data {
			out[i] = rune(c)
		}
		data = []byte(string(out))
	}
	count, seen := 0, map[string]Part{}
	page, err := Build(data, at, func(address string) (Part, bool) {
		if old, ok := seen[address]; ok {
			return old, old.Data != nil
		}
		if count++; count > maxParts/3 || !strings.HasPrefix(address, "https://") {
			return Part{}, false
		}
		part, _, err := get(ctx, address, maxPart)
		if err != nil {
			part = Part{}
		}
		seen[address] = part
		return part, err == nil
	})
	return page, at, err
}
