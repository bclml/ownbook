package online

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/bclml/yourbook/src/backup"
)

const maxFiles = 2_000_000

// remote is a file as a site lists it.
type remote struct {
	path     string
	size     int64 // -1 if the site doesn't say
	modified time.Time
	open     request
}

// Copy brings everything new or changed from online storage into a backup.
// Before is the last copy. Its unchanged files aren't fetched again, and those
// that are gone from the site stay. At the time in until it stops early, and
// more is true.
func (s *Service) Copy(ctx context.Context, id string, before *backup.Snapshot, to backup.Pieces, until time.Time) (snap backup.Snapshot, changed, more bool, err error) {
	a, err := s.fresh(ctx, id)
	if err != nil {
		return snap, false, false, err
	}
	site, err := siteOf(a.Site)
	if err != nil || !site.Files {
		return snap, false, false, errors.Join(err, errors.New("there are no files to copy there"))
	}
	files, err := s.list(ctx, a)
	if err != nil {
		return snap, false, false, err
	}
	snap = backup.Snapshot{Source: Source(a), Import: site.Name, Files: []backup.File{}}
	had := map[string]backup.File{}
	if before != nil {
		for _, f := range before.Files {
			had[f.Path] = f
		}
	}
	used := map[string]bool{}
	for _, r := range files {
		// Two names can become the same one when they are made safe.
		for plain, n := r.path, 2; r.path == "" || used[r.path]; n++ {
			ext := path.Ext(plain)
			r.path = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(plain, ext), n, ext)
		}
		used[r.path] = true
		if err := ctx.Err(); err != nil {
			return snap, false, false, err
		}
		if old, ok := had[r.path]; ok && old.Modified.Equal(r.modified) && (r.size < 0 || r.size == old.Size) && hasAll(to, old) {
			snap.Files = append(snap.Files, old)
			delete(had, r.path)
			continue
		}
		if time.Now().After(until) {
			more = true
			continue
		}
		f := backup.File{Path: r.path, Size: r.size, Modified: r.modified}
		err := s.fetch(ctx, id, r, &f, to)
		if backup.IsStoreError(err) {
			return snap, false, false, err
		}
		if err != nil {
			if len(snap.Problems) < 100 {
				snap.Problems = append(snap.Problems, backup.Problem{Path: r.path, Reason: err.Error()})
			}
			continue
		}
		snap.Files = append(snap.Files, f)
		delete(had, r.path)
		changed = true
	}
	// What is left was deleted there, or couldn't be fetched this time.
	for _, old := range had {
		snap.Files = append(snap.Files, old)
	}
	slices.SortFunc(snap.Files, func(a, b backup.File) int { return strings.Compare(a.Path, b.Path) })
	if len(files) > 0 && len(snap.Files) == 0 {
		return snap, false, more, errors.New("none of the files could be fetched")
	}
	return snap, changed, more, nil
}

// Source names an account's copies in the backup.
func Source(a Account) string { return SourcePrefix + a.Site + " " + a.Server + " " + a.Name }

// SourcePrefix marks copies of online accounts, of which only the newest counts.
const SourcePrefix = "online: "

// SourceOf is Source for a connected account.
func (s *Service) SourceOf(id string) (string, error) {
	a, err := s.account(id)
	return Source(a), err
}

// Note remembers how a copy went.
func (s *Service) Note(id string, files int, problem error) error {
	return s.update(id, func(a *Account) {
		a.Problem = ""
		if problem != nil {
			a.Problem = problem.Error()
			return
		}
		a.Copied, a.Files = time.Now().UTC(), files
	})
}

// Due lists accounts with files that were not copied for a while.
func (s *Service) Due(every time.Duration) []Account {
	out := []Account{}
	for _, a := range s.Accounts() {
		if site, err := siteOf(a.Site); err == nil && site.Files && time.Since(a.Copied) > every {
			out = append(out, a)
		}
	}
	return out
}

func hasAll(to backup.Pieces, f backup.File) bool {
	for _, p := range f.Pieces {
		if !to.Has(p) {
			return false
		}
	}
	return true
}

func (s *Service) fetch(ctx context.Context, id string, r remote, f *backup.File, to backup.Pieces) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Hour) // a long film on a slow line
	defer cancel()
	a, err := s.fresh(ctx, id) // a long copy outlives the first access
	if err != nil {
		return err
	}
	ask := r.open
	ask.header = s.entry(a)
	for k, v := range r.open.header {
		ask.header[k] = v
	}
	res, err := s.send(ctx, ask)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, err = backup.Fill(ctx, f, res.Body, to)
	return err
}

func (s *Service) entry(a Account) map[string]string {
	if a.Site == "webdav" {
		return basic(a)
	}
	return bearer(a.Secret)
}

func (s *Service) list(ctx context.Context, a Account) ([]remote, error) {
	switch a.Site {
	case "google":
		return s.listGoogle(ctx, a)
	case "microsoft":
		return s.listMicrosoft(ctx, a)
	case "dropbox":
		return s.listDropbox(ctx, a)
	case "webdav":
		var out []remote
		folders := []string{""}
		for len(folders) > 0 {
			next := folders[0]
			folders = folders[1:]
			found, err := s.listDAV(ctx, a, next)
			if err != nil {
				return nil, err
			}
			for _, d := range found {
				if d.folder {
					folders = append(folders, d.path)
				} else {
					out = append(out, d.remote)
				}
			}
			if len(out)+len(folders) > maxFiles {
				return nil, errors.New("there are too many files")
			}
		}
		return out, nil
	}
	return nil, errors.New("there are no files to copy there")
}

// inside makes a safe path. Names on other sites may hold anything.
func inside(names ...string) string {
	for i, n := range names {
		n = strings.Map(func(r rune) rune {
			if r < ' ' || strings.ContainsRune(`\:*?"<>|`, r) {
				return '_'
			}
			return r
		}, n)
		names[i] = strings.ReplaceAll(n, "..", "__")
	}
	return strings.TrimPrefix(path.Clean("/"+path.Join(names...)), "/")
}

// Google's own documents have no content of their own, so they are fetched in
// a form that other programs open.
var exports = map[string][2]string{
	"application/vnd.google-apps.document":     {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".docx"},
	"application/vnd.google-apps.spreadsheet":  {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", ".xlsx"},
	"application/vnd.google-apps.presentation": {"application/vnd.openxmlformats-officedocument.presentationml.presentation", ".pptx"},
	"application/vnd.google-apps.drawing":      {"image/png", ".png"},
}

func (s *Service) listGoogle(ctx context.Context, a Account) ([]remote, error) {
	type file struct {
		ID       string    `json:"id"`
		Name     string    `json:"name"`
		Kind     string    `json:"mimeType"`
		Modified time.Time `json:"modifiedTime"`
		Size     int64     `json:"size,string"`
		Parents  []string  `json:"parents"`
	}
	const drive = "https://www.googleapis.com/drive/v3/files"
	folders, files := map[string]file{}, []file{}
	for page := ""; ; {
		q := url.Values{"pageSize": {"1000"}, "q": {"trashed=false and 'me' in owners"}, "fields": {"nextPageToken,files(id,name,mimeType,modifiedTime,size,parents)"}}
		if page != "" {
			q.Set("pageToken", page)
		}
		var out struct {
			Next  string `json:"nextPageToken"`
			Files []file `json:"files"`
		}
		if err := s.ask(ctx, request{method: "GET", address: drive + "?" + q.Encode(), header: bearer(a.Secret)}, &out); err != nil {
			return nil, err
		}
		for _, f := range out.Files {
			if f.Kind == "application/vnd.google-apps.folder" {
				folders[f.ID] = f
			} else {
				files = append(files, f)
			}
		}
		if page = out.Next; page == "" || len(files) > maxFiles {
			break
		}
	}
	seen := map[string]bool{}
	var out []remote
	for _, f := range files {
		r := remote{size: f.Size, modified: f.Modified.UTC()}
		r.open = request{method: "GET", address: drive + "/" + url.PathEscape(f.ID) + "?alt=media"}
		if strings.HasPrefix(f.Kind, "application/vnd.google-apps.") {
			as, ok := exports[f.Kind]
			if !ok {
				continue // forms, maps and shortcuts can't be fetched
			}
			f.Name, r.size = f.Name+as[1], -1
			r.open.address = drive + "/" + url.PathEscape(f.ID) + "/export?" + url.Values{"mimeType": {as[0]}}.Encode()
		}
		names := []string{strings.ReplaceAll(f.Name, "/", "_")}
		for up, depth := f.Parents, 0; len(up) > 0 && depth < 100; depth++ {
			folder, ok := folders[up[0]]
			if !ok {
				break
			}
			names, up = append([]string{strings.ReplaceAll(folder.Name, "/", "_")}, names...), folder.Parents
		}
		r.path = inside(names...)
		if seen[r.path] { // Google allows two files with the same name
			ext := path.Ext(r.path)
			r.path = strings.TrimSuffix(r.path, ext) + " " + f.ID[:min(8, len(f.ID))] + ext
		}
		seen[r.path] = true
		out = append(out, r)
	}
	return out, nil
}

func (s *Service) listMicrosoft(ctx context.Context, a Account) ([]remote, error) {
	const graph = "https://graph.microsoft.com/v1.0/"
	var out []remote
	place := map[string]int{} // the same file can be listed again; the last one counts
	gone := map[string]bool{}
	for next := graph + "me/drive/root/delta?$select=id,name,size,file,parentReference,fileSystemInfo,deleted"; next != ""; {
		if !strings.HasPrefix(next, graph) {
			return nil, errors.New("the site's answer was not understood")
		}
		var page struct {
			Next  string `json:"@odata.nextLink"`
			Value []struct {
				ID      string          `json:"id"`
				Name    string          `json:"name"`
				Size    int64           `json:"size"`
				File    json.RawMessage `json:"file"`
				Deleted json.RawMessage `json:"deleted"`
				Parent  struct {
					Path string `json:"path"`
				} `json:"parentReference"`
				Info struct {
					Modified time.Time `json:"lastModifiedDateTime"`
				} `json:"fileSystemInfo"`
			} `json:"value"`
		}
		if err := s.ask(ctx, request{method: "GET", address: next, header: bearer(a.Secret)}, &page); err != nil {
			return nil, err
		}
		for _, f := range page.Value {
			at, again := place[f.ID]
			if f.File == nil || f.Deleted != nil {
				if again {
					gone[f.ID] = true
				}
				continue
			}
			delete(gone, f.ID)
			_, folder, _ := strings.Cut(f.Parent.Path, "root:")
			if plain, err := url.PathUnescape(folder); err == nil {
				folder = plain
			}
			one := remote{
				path: inside(folder, f.Name), size: f.Size, modified: f.Info.Modified.UTC(),
				open: request{method: "GET", address: graph + "me/drive/items/" + url.PathEscape(f.ID) + "/content"},
			}
			if again {
				out[at] = one
				continue
			}
			place[f.ID] = len(out)
			out = append(out, one)
		}
		if next = page.Next; len(out) > maxFiles {
			return nil, errors.New("there are too many files")
		}
	}
	left := make([]remote, 0, len(out))
	dropped := map[int]bool{}
	for id := range gone {
		dropped[place[id]] = true
	}
	for i, r := range out {
		if !dropped[i] {
			left = append(left, r)
		}
	}
	return left, nil
}

func (s *Service) listDropbox(ctx context.Context, a Account) ([]remote, error) {
	var out []remote
	body, kind := asJSON(map[string]any{"path": "", "recursive": true, "limit": 2000})
	address := "https://api.dropboxapi.com/2/files/list_folder"
	for {
		var page struct {
			Entries []struct {
				Tag      string    `json:".tag"`
				ID       string    `json:"id"`
				Path     string    `json:"path_display"`
				Size     int64     `json:"size"`
				Modified time.Time `json:"client_modified"`
				Ready    *bool     `json:"is_downloadable"`
			} `json:"entries"`
			Cursor string `json:"cursor"`
			More   bool   `json:"has_more"`
		}
		if err := s.ask(ctx, request{method: "POST", address: address, body: body, kind: kind, header: bearer(a.Secret)}, &page); err != nil {
			return nil, err
		}
		for _, f := range page.Entries {
			if f.Tag != "file" || f.Ready != nil && !*f.Ready {
				continue
			}
			arg, _ := asJSON(map[string]string{"path": f.ID})
			out = append(out, remote{
				path: inside(f.Path), size: f.Size, modified: f.Modified.UTC(),
				open: request{method: "POST", address: "https://content.dropboxapi.com/2/files/download", header: map[string]string{"Dropbox-API-Arg": string(arg)}},
			})
		}
		if !page.More || len(out) > maxFiles {
			return out, nil
		}
		address = "https://api.dropboxapi.com/2/files/list_folder/continue"
		body, kind = asJSON(map[string]string{"cursor": page.Cursor})
	}
}

type davEntry struct {
	remote
	folder bool
}

func basic(a Account) map[string]string {
	r := http.Request{Header: http.Header{}}
	r.SetBasicAuth(a.User, a.Secret)
	return map[string]string{"Authorization": r.Header.Get("Authorization")}
}

// davRoot is where a server keeps this person's files. Nextcloud's address is
// known from its front page; for others the person gives the full address.
func davRoot(a Account) string {
	u, err := url.Parse(a.Server)
	if err == nil && (u.Path == "" || u.Path == "/") {
		return a.Server + "/remote.php/dav/files/" + url.PathEscape(a.User)
	}
	return a.Server
}

func (s *Service) listDAV(ctx context.Context, a Account, folder string) ([]davEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	root := davRoot(a)
	at, err := url.Parse(root)
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(folder, "/") {
		at = at.JoinPath(url.PathEscape(name))
	}
	if !strings.HasSuffix(at.Path, "/") {
		at = at.JoinPath("/")
	}
	header := basic(a)
	header["Depth"] = "1"
	res, err := s.send(ctx, request{method: "PROPFIND", address: at.String(), header: header, kind: "application/xml",
		body: []byte(`<?xml version="1.0"?><propfind xmlns="DAV:"><prop><resourcetype/><getcontentlength/><getlastmodified/></prop></propfind>`)})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		Responses []struct {
			Href  string `xml:"href"`
			Props []struct {
				Status string `xml:"status"`
				Prop   struct {
					Folder   *struct{} `xml:"resourcetype>collection"`
					Size     int64     `xml:"getcontentlength"`
					Modified string    `xml:"getlastmodified"`
				} `xml:"prop"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, 4*maxAnswer)).Decode(&out); err != nil {
		return nil, errors.New("that address has no files to copy")
	}
	base, err := url.Parse(root)
	if err != nil {
		return nil, err
	}
	var found []davEntry
	for _, r := range out.Responses {
		href, err := at.Parse(r.Href)
		if err != nil || href.Host != base.Host || href.Scheme != base.Scheme {
			continue // never send the password anywhere else
		}
		name, ok := strings.CutPrefix(strings.Trim(href.Path, "/")+"/", strings.Trim(base.Path, "/")+"/")
		name = strings.Trim(name, "/")
		if !ok || name == strings.Trim(folder, "/") || name == "" {
			continue // the folder itself
		}
		e := davEntry{remote: remote{path: name, size: -1, open: request{method: "GET", address: href.String()}}}
		for _, p := range r.Props {
			if !strings.Contains(p.Status, " 200") {
				continue
			}
			e.folder = e.folder || p.Prop.Folder != nil
			if when, err := http.ParseTime(p.Prop.Modified); err == nil {
				e.modified, e.size = when.UTC(), p.Prop.Size
			}
		}
		if !e.folder {
			e.path = inside(name)
		} else if strings.Count(name, "/") > 60 {
			return nil, fmt.Errorf("the folders in %s go too deep", folder)
		}
		found = append(found, e)
	}
	return found, nil
}
