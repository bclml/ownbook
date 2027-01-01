package channel

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Payments go through the creator's own Stripe account. The viewer pays on
// Stripe's page, and the channel then asks Stripe whether it was paid. It never
// believes the viewer's browser, and it needs no messages from Stripe, so
// there is nothing extra to set up. To use another provider, replace this file;
// a creator can also sell in any other way and hand out gift codes.

// stripeAPI is where Stripe answers. Trial runs replace it.
var stripeAPI = "https://api.stripe.com/v1/"

const (
	askAgain  = 24 * time.Hour     // how often a subscription is checked
	spare     = 3 * 24 * time.Hour // extra time in case the check fails
	giveUp    = 48 * time.Hour     // for checkouts nobody finished
	maxAnswer = 4 << 20
)

// Purchase is a checkout that was started.
type Purchase struct {
	Viewer string    `json:"viewer"` // hash
	What   string    `json:"what"`
	Code   string    `json:"code"`
	Days   int       `json:"days"`
	At     time.Time `json:"at"`
}

// Sale is money that came in.
type Sale struct {
	ID     string    `json:"id"` // at the provider, so nothing counts twice
	What   string    `json:"what"`
	Amount int64     `json:"amount"`
	At     time.Time `json:"at"`
	Code   string    `json:"code,omitempty"`
	Kind   string    `json:"kind"` // "once", "new", "first", "renewed", "failed" or "cancelled"
}

func (c *Channel) stripe(ctx context.Context, method, path string, form url.Values, out any) error {
	c.mu.Lock()
	key := c.s.Stripe
	c.mu.Unlock()
	if key == "" {
		return errors.New("this channel doesn't take payments yet")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, stripeAPI+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Idempotency-Key", rand.Text())
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("the payment provider can't be reached right now")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		var problem struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(data, &problem)
		return fmt.Errorf("the payment provider said: %s", problem.Error.Message)
	}
	return json.Unmarshal(data, out)
}

// SetStripe stores the creator's key after trying it. An empty key turns
// payments off.
func (c *Channel) SetStripe(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	if key != "" && !strings.HasPrefix(key, "sk_") && !strings.HasPrefix(key, "rk_") {
		return errors.New("a Stripe secret key starts with sk_ or rk_")
	}
	var before string
	if err := c.change(func(s *state) error { before, s.Stripe = s.Stripe, key; return nil }); err != nil || key == "" {
		return err
	}
	var any struct{}
	if err := c.stripe(ctx, http.MethodGet, "checkout/sessions?limit=1", nil, &any); err != nil {
		return errors.Join(err, c.change(func(s *state) error { s.Stripe = before; return nil }))
	}
	return nil
}

// Buy starts a checkout and returns the page where the viewer pays.
func (c *Channel) Buy(ctx context.Context, viewer, what, code string) (string, error) {
	if !viewerOK(viewer) {
		return "", errors.New("reload the page and try again")
	}
	c.mu.Lock()
	if !c.sells() || !c.s.exists(what) {
		c.mu.Unlock()
		return "", errors.New("this can't be bought here")
	}
	if slices.ContainsFunc(c.s.Grants[hash(viewer)], func(g Grant) bool { return g.What == what && g.Sub != "" && g.good() && !g.Ends }) {
		c.mu.Unlock()
		return "", errors.New("you have this subscription already")
	}
	kind, id, _ := strings.Cut(what, ":")
	p := Purchase{Viewer: hash(viewer), What: what, At: time.Now().UTC()}
	var name string
	var price int64
	var trial int
	if kind == "video" {
		v := c.s.Videos[id]
		name, price, p.Days = v.Title, v.Price, v.Days
	} else {
		t := c.s.Tiers[slices.IndexFunc(c.s.Tiers, func(t Tier) bool { return t.ID == id })]
		name, price, trial = c.s.Name+": "+t.Name, t.Price, t.Trial
	}
	if i := slices.IndexFunc(c.s.Codes, func(o Code) bool { return o.ID == code }); i >= 0 && c.s.Codes[i].usable() {
		p.Code = code
		price -= price * int64(c.s.Codes[i].Discount) / 100
		trial = max(trial, c.s.Codes[i].Trial)
	}
	currency := c.s.Currency
	c.mu.Unlock()
	if kind == "video" && price <= 0 {
		return "", errors.New("this video can't be bought on its own")
	}
	amount := max(50, toProvider(price, currency)) // the least a provider accepts
	form := url.Values{
		"success_url":                                   {c.base + "/paid?session={CHECKOUT_SESSION_ID}"},
		"cancel_url":                                    {c.base + "/"},
		"line_items[0][quantity]":                       {"1"},
		"line_items[0][price_data][currency]":           {currency},
		"line_items[0][price_data][unit_amount]":        {strconv.FormatInt(amount, 10)},
		"line_items[0][price_data][product_data][name]": {name},
		"mode": {"payment"},
	}
	if kind == "tier" {
		form.Set("mode", "subscription")
		form.Set("line_items[0][price_data][recurring][interval]", "month")
		if trial > 0 {
			form.Set("subscription_data[trial_period_days]", strconv.Itoa(trial))
		}
	}
	var session struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	}
	if err := c.stripe(ctx, http.MethodPost, "checkout/sessions", form, &session); err != nil {
		return "", err
	}
	if session.ID == "" || !strings.HasPrefix(session.URL, "https://") {
		return "", errors.New("the payment provider gave no payment page")
	}
	return session.URL, c.change(func(s *state) error { s.Pending[session.ID] = p; return nil })
}

// Paid asks the provider whether a checkout was paid, and if so lets the viewer
// watch. It can be asked any number of times.
func (c *Channel) Paid(ctx context.Context, session string) error {
	c.mu.Lock()
	p, ok := c.s.Pending[session]
	c.mu.Unlock()
	if !ok {
		return nil // done before, or never ours
	}
	var got struct {
		Status        string `json:"status"`
		PaymentStatus string `json:"payment_status"`
		AmountTotal   int64  `json:"amount_total"`
		Currency      string `json:"currency"`
		Subscription  string `json:"subscription"`
	}
	if err := c.stripe(ctx, http.MethodGet, "checkout/sessions/"+url.PathEscape(session), nil, &got); err != nil {
		return err
	}
	if got.Status != "complete" || got.PaymentStatus != "paid" && got.PaymentStatus != "no_payment_required" {
		if got.Status == "expired" || time.Since(p.At) > giveUp {
			return c.change(func(s *state) error { delete(s.Pending, session); return nil })
		}
		return errors.New("the payment has not gone through yet")
	}
	return c.change(func(s *state) error {
		if _, ok := s.Pending[session]; !ok {
			return nil // another request was first
		}
		delete(s.Pending, session)
		sale := Sale{ID: session, What: p.What, Amount: fromProvider(got.AmountTotal, cmp.Or(got.Currency, s.Currency)), At: time.Now().UTC(), Code: p.Code, Kind: "once"}
		g := Grant{What: p.What, Until: until(p.Days), Code: p.Code}
		if got.Subscription != "" {
			// Its payments are counted from the invoices, in renew.
			g.Until, g.Sub, g.Next = time.Now().UTC().Add(askAgain+spare), got.Subscription, time.Now().UTC()
			sale.Kind, sale.Amount = "new", 0
		}
		s.grantHash(p.Viewer, g)
		s.sell(sale)
		if i := slices.IndexFunc(s.Codes, func(o Code) bool { return o.ID == p.Code }); i >= 0 {
			s.Codes[i].Buyers++
		}
		return nil
	})
}

// sell counts a sale once.
func (s *state) sell(sale Sale) {
	if slices.ContainsFunc(s.Sales, func(o Sale) bool { return o.ID == sale.ID }) {
		return
	}
	s.Sales = append(s.Sales, sale)
	if i := slices.IndexFunc(s.Codes, func(o Code) bool { return o.ID == sale.Code }); i >= 0 && sale.Code != "" {
		s.Codes[i].Income += sale.Amount
	}
}

// checkPayments finishes checkouts whose viewer closed the page, and asks about
// subscriptions that are due.
func (c *Channel) checkPayments(ctx context.Context) {
	c.mu.Lock()
	if c.s.Stripe == "" {
		c.mu.Unlock()
		return
	}
	sessions := sortedKeys(c.s.Pending)
	type due struct{ viewer, sub string }
	subs := []due{}
	for viewer, list := range c.s.Grants {
		for _, g := range list {
			if g.Sub != "" && time.Now().After(g.Next) {
				subs = append(subs, due{viewer, g.Sub})
			}
		}
	}
	c.mu.Unlock()
	for _, id := range sessions {
		if ctx.Err() != nil {
			return
		}
		c.Paid(ctx, id)
	}
	for _, d := range subs {
		if ctx.Err() != nil {
			return
		}
		c.renew(ctx, d.viewer, d.sub)
	}
}

// renew extends a subscription that is still paid, and notes its payments.
func (c *Channel) renew(ctx context.Context, viewer, sub string) error {
	var got struct {
		Status string `json:"status"`
		Ends   bool   `json:"cancel_at_period_end"`
	}
	if err := c.stripe(ctx, http.MethodGet, "subscriptions/"+url.PathEscape(sub), nil, &got); err != nil {
		return err
	}
	var invoices struct {
		Data []struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Paid    int64  `json:"amount_paid"`
			Money   string `json:"currency"`
			Created int64  `json:"created"`
			Reason  string `json:"billing_reason"`
			Tries   int    `json:"attempt_count"`
		} `json:"data"`
	}
	query := url.Values{"subscription": {sub}, "limit": {"24"}}
	if err := c.stripe(ctx, http.MethodGet, "invoices?"+query.Encode(), nil, &invoices); err != nil {
		return err
	}
	return c.change(func(s *state) error {
		i := slices.IndexFunc(s.Grants[viewer], func(g Grant) bool { return g.Sub == sub })
		if i < 0 {
			return nil
		}
		g := &s.Grants[viewer][i]
		now := time.Now().UTC()
		g.Next = now.Add(askAgain)
		for _, v := range invoices.Data {
			sale := Sale{ID: v.ID, What: g.What, Amount: fromProvider(v.Paid, cmp.Or(v.Money, s.Currency)), At: time.Unix(v.Created, 0).UTC(), Code: g.Code, Kind: "renewed"}
			switch {
			case v.Status == "paid" && v.Paid > 0:
				if v.Reason == "subscription_create" {
					sale.Kind = "first"
				}
			case v.Status == "open" && v.Tries > 0:
				sale.ID, sale.Amount, sale.Kind = v.ID+" failed", 0, "failed"
			default:
				continue
			}
			s.sell(sale)
		}
		switch got.Status {
		case "active", "trialing":
			g.Until, g.Ends = now.Add(askAgain+spare), got.Ends
		case "past_due":
			// Runs out after the grace period, unless it is paid after all.
			if last := now.AddDate(0, 0, s.Grace); g.Until.After(last) {
				g.Until = last
			}
		default:
			if g.Until.After(now) {
				g.Until = now
			}
			g.Sub = ""
			s.sell(Sale{ID: sub + " cancelled", What: g.What, At: now, Kind: "cancelled"})
		}
		return nil
	})
}

// Cancel stops a viewer's subscription at the end of the month they paid for.
func (c *Channel) Cancel(ctx context.Context, viewer, tier string) error {
	if !viewerOK(viewer) {
		return errors.New("reload the page and try again")
	}
	id := hash(viewer)
	c.mu.Lock()
	i := slices.IndexFunc(c.s.Grants[id], func(g Grant) bool { return g.What == "tier:"+tier && g.Sub != "" && !g.Ends })
	sub := ""
	if i >= 0 {
		sub = c.s.Grants[id][i].Sub
	}
	c.mu.Unlock()
	if sub == "" {
		return errors.New("there is no subscription to cancel")
	}
	var ignored struct{}
	if err := c.stripe(ctx, http.MethodPost, "subscriptions/"+url.PathEscape(sub), url.Values{"cancel_at_period_end": {"true"}}, &ignored); err != nil {
		return err
	}
	return c.change(func(s *state) error {
		for i := range s.Grants[id] {
			if s.Grants[id][i].Sub == sub {
				s.Grants[id][i].Ends = true
			}
		}
		return nil
	})
}
