package homelink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// ErrAway means the box could not be reached at all.
var ErrAway = errors.New("can't reach your household's box")

// Call sends a request to the box and decodes its JSON answer. In can be
// []byte, to send as it is, or anything else, to send as JSON; nil makes it a
// GET. Out can be *[]byte or nil.
func (r *Remote) Call(ctx context.Context, path string, header http.Header, in, out any) error {
	method, body := http.MethodGet, []byte(nil)
	switch in := in.(type) {
	case nil:
	case []byte:
		method, body = http.MethodPost, in
	default:
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://box/api/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if header != nil {
		req.Header = header.Clone()
	}
	res, err := r.client.RoundTrip(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrAway
	}
	defer res.Body.Close()
	if res.Header.Get(unlinkedHeader) != "" {
		return errNotLinked
	}
	if res.StatusCode != http.StatusOK {
		var problem struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&problem) != nil || problem.Error == "" {
			return errors.New("the box answered: " + res.Status)
		}
		return errors.New(problem.Error)
	}
	switch out := out.(type) {
	case nil:
		_, err = io.Copy(io.Discard, res.Body)
	case *[]byte:
		*out, err = io.ReadAll(res.Body)
	default:
		err = json.NewDecoder(res.Body).Decode(out)
	}
	return err
}

// WithSession adds a browser's sign-in, so a request acts for that person.
func WithSession(from *http.Request, cookie string) http.Header {
	h := http.Header{}
	if c, err := from.Cookie(cookie); err == nil {
		h.Set("Cookie", (&http.Cookie{Name: SessionCookie, Value: c.Value}).String())
	}
	return h
}
