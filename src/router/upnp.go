package router

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	everyone = "239.255.255.250:1900"
	maxPage  = 1 << 20
	maxTries = 4 // routers looked at
)

// web talks only to the router itself: no proxy, and no being sent elsewhere.
var web = &http.Client{
	Timeout:       5 * time.Second,
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// control is where a router takes commands.
type control struct {
	address string
	service string
	own     netip.Addr // this computer, as the router sees it
}

func openUPnP(ctx context.Context, port uint16) (Port, error) {
	pages, err := findRouters(ctx)
	if err != nil {
		return Port{}, err
	}
	last := ErrNone
	for _, page := range pages {
		c, err := readRouter(ctx, page)
		if err == nil {
			var p Port
			if p, err = c.open(ctx, port); err == nil {
				return p, nil
			}
		}
		last = err
	}
	return Port{}, last
}

// findRouters asks the home network for routers. Only an answer that points to
// the device that sent it is used, and only on a home address.
func findRouters(ctx context.Context) ([]string, error) {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	to, err := net.ResolveUDPAddr("udp4", everyone)
	if err != nil {
		return nil, err
	}
	for _, kind := range []string{"urn:schemas-upnp-org:device:InternetGatewayDevice:1", "urn:schemas-upnp-org:device:InternetGatewayDevice:2"} {
		question := "M-SEARCH * HTTP/1.1\r\nHOST: " + everyone + "\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: " + kind + "\r\n\r\n"
		if _, err := conn.WriteToUDP([]byte(question), to); err != nil {
			return nil, err
		}
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	stop := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })
	defer stop()
	var out []string
	seen := map[string]bool{}
	buf := make([]byte, 4096)
	for len(out) < maxTries {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			break
		}
		answer, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(buf[:n])), nil)
		if err != nil {
			continue
		}
		page := answer.Header.Get("Location")
		u, err := url.Parse(page)
		if err != nil || u.Scheme != "http" || seen[page] || !from.Addr().Unmap().IsPrivate() || u.Hostname() != from.Addr().Unmap().String() {
			continue
		}
		seen[page] = true
		out = append(out, page)
	}
	if len(out) == 0 {
		return nil, ErrNone
	}
	return out, nil
}

type device struct {
	Services []struct {
		Type    string `xml:"serviceType"`
		Control string `xml:"controlURL"`
	} `xml:"serviceList>service"`
	Devices []device `xml:"deviceList>device"`
}

// connection finds the service that can open ports, however deep it is.
func (d device) connection(depth int) (service, address string) {
	for _, s := range d.Services {
		if strings.HasPrefix(s.Type, "urn:schemas-upnp-org:service:WANIPConnection:") || strings.HasPrefix(s.Type, "urn:schemas-upnp-org:service:WANPPPConnection:") {
			return s.Type, s.Control
		}
	}
	for _, inner := range d.Devices {
		if depth > 0 {
			if service, address = inner.connection(depth - 1); service != "" {
				return service, address
			}
		}
	}
	return "", ""
}

func readRouter(ctx context.Context, page string) (control, error) {
	base, err := url.Parse(page)
	if err != nil {
		return control{}, err
	}
	// The address this computer uses towards the router.
	conn, err := net.Dial("udp4", net.JoinHostPort(base.Hostname(), "9"))
	if err != nil {
		return control{}, err
	}
	own := conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	conn.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, page, nil)
	if err != nil {
		return control{}, err
	}
	res, err := web.Do(req)
	if err != nil {
		return control{}, err
	}
	defer res.Body.Close()
	var root struct {
		Device device `xml:"device"`
	}
	if err := xml.NewDecoder(io.LimitReader(res.Body, maxPage)).Decode(&root); err != nil {
		return control{}, err
	}
	service, address := root.Device.connection(4)
	if service == "" {
		return control{}, ErrNone
	}
	to, err := base.Parse(address)
	if err != nil || to.Scheme != "http" || to.Hostname() != base.Hostname() {
		return control{}, errors.New("the router gave a wrong address")
	}
	return control{to.String(), service, own}, nil
}

// fault is why a router refused. Some only allow ports without a time limit.
type fault int

func (f fault) Error() string { return fmt.Sprintf("the router refused (%d)", int(f)) }

const onlyForever fault = 725

// call gives the router one command and returns one value of its answer.
func (c control) call(ctx context.Context, action, want string, args ...string) (string, error) {
	var body strings.Builder
	fmt.Fprintf(&body, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:%s xmlns:u="`, action)
	xml.EscapeText(&body, []byte(c.service))
	body.WriteString(`">`)
	for i := 0; i+1 < len(args); i += 2 {
		fmt.Fprintf(&body, "<%s>", args[i])
		xml.EscapeText(&body, []byte(args[i+1]))
		fmt.Fprintf(&body, "</%s>", args[i])
	}
	fmt.Fprintf(&body, "</u:%s></s:Body></s:Envelope>", action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.address, strings.NewReader(body.String()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+c.service+"#"+action+`"`)
	res, err := web.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	value, code := "", 0
	in := xml.NewDecoder(io.LimitReader(res.Body, maxPage))
	for {
		t, err := in.Token()
		if err != nil {
			break
		}
		start, ok := t.(xml.StartElement)
		switch {
		case !ok:
		case want != "" && start.Name.Local == want:
			in.DecodeElement(&value, &start)
		case start.Name.Local == "errorCode":
			in.DecodeElement(&code, &start)
		}
	}
	if res.StatusCode != http.StatusOK || code != 0 {
		return "", fault(code)
	}
	return strings.TrimSpace(value), nil
}

func (c control) open(ctx context.Context, port uint16) (Port, error) {
	text, err := c.call(ctx, "GetExternalIPAddress", "NewExternalIPAddress")
	if err != nil {
		return Port{}, err
	}
	outside, err := netip.ParseAddr(text)
	if err != nil {
		return Port{}, ErrShared // connected, but without an address of its own
	}
	number := fmt.Sprint(port)
	add := func(lease time.Duration) error {
		_, err := c.call(ctx, "AddPortMapping", "",
			"NewRemoteHost", "", "NewExternalPort", number, "NewProtocol", "UDP", "NewInternalPort", number,
			"NewInternalClient", c.own.String(), "NewEnabled", "1", "NewPortMappingDescription", "YourBook",
			"NewLeaseDuration", fmt.Sprint(int(lease/time.Second)))
		return err
	}
	if err = add(Lease); errors.Is(err, onlyForever) {
		err = add(0) // Close still removes it
	}
	if err != nil {
		return Port{}, err
	}
	return Port{
		Outside: netip.AddrPortFrom(outside, port),
		close: func(ctx context.Context) error {
			_, err := c.call(ctx, "DeletePortMapping", "", "NewRemoteHost", "", "NewExternalPort", number, "NewProtocol", "UDP")
			return err
		},
	}, nil
}
