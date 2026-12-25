package catalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const maxSubscriptionBytes = 32 << 20

// FetchRequest is the frozen request for one source.
type FetchRequest struct {
	URL, UserAgent string
	ViaProxy       string
}

// FetchResult carries the original response and portable subscription metadata.
type FetchResult struct {
	Body                            []byte
	FileName                        *string
	IntervalMinutes                 *int64
	Upload, Download, Total, Expire *int64
	// WebPage is the provider's own website.
	WebPage *string
}

// Fetcher downloads one subscription without using a catalog transaction.
type Fetcher interface {
	Fetch(context.Context, FetchRequest) (FetchResult, error)
}

// HTTPFetcher fetches HTTP(S) sources with bounded response size and redirects.
type HTTPFetcher struct{ Timeout time.Duration }

// Fetch implements Fetcher.
func (f HTTPFetcher) Fetch(ctx context.Context, r FetchRequest) (FetchResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.Hostname() == "" {
		return FetchResult{}, errors.New("invalid HTTP subscription URL")
	}
	req.Header.Set("User-Agent", r.UserAgent)
	req.Header.Set("Accept", "*/*")
	transport := &http.Transport{ForceAttemptHTTP2: true}
	defer transport.CloseIdleConnections()
	if r.ViaProxy != "" {
		raw := r.ViaProxy
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		p, err := url.Parse(raw)
		if err != nil || p.Hostname() == "" {
			return FetchResult{}, errors.New("invalid subscription proxy")
		}
		transport.Proxy = http.ProxyURL(p)
	}
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	client := http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errors.New("too many subscription redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("unsupported redirect scheme")
		}
		return nil
	}}
	response, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return FetchResult{}, ctx.Err()
		}
		var u *url.Error
		if errors.As(err, &u) && u.Timeout() {
			return FetchResult{}, errors.New("subscription request timed out")
		}
		return FetchResult{}, errors.New("subscription request failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return FetchResult{}, fmt.Errorf("subscription server returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxSubscriptionBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return FetchResult{}, ctx.Err()
		}
		return FetchResult{}, errors.New("could not read subscription response")
	}
	if len(body) > maxSubscriptionBytes {
		return FetchResult{}, errors.New("subscription response exceeds size limit")
	}
	out := FetchResult{Body: body, FileName: profileTitle(response.Header.Get("Profile-Title"))}
	if out.FileName == nil {
		_, params, _ := mime.ParseMediaType(response.Header.Get("Content-Disposition"))
		name := strings.TrimSpace(params["filename"])
		lower := strings.ToLower(name)
		for _, suffix := range []string{".yaml", ".yml", ".txt", ".json", ".conf"} {
			if strings.HasSuffix(lower, suffix) {
				name = name[:len(name)-len(suffix)]
				break
			}
		}
		if name != "" {
			out.FileName = &name
		}
	}
	if hours, err := strconv.ParseInt(strings.TrimSpace(response.Header.Get("Profile-Update-Interval")), 10, 64); err == nil && hours > 0 && hours <= (1<<63-1)/60 {
		v := hours * 60
		out.IntervalMinutes = &v
	}
	if page, err := url.Parse(strings.TrimSpace(response.Header.Get("Profile-Web-Page-Url"))); err == nil &&
		(page.Scheme == "http" || page.Scheme == "https") && page.Hostname() != "" {
		v := page.String()
		out.WebPage = &v
	}
	for _, part := range strings.Split(response.Header.Get("Subscription-Userinfo"), ";") {
		key, raw, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			f, e := strconv.ParseFloat(strings.TrimSpace(raw), 64)
			// Checked before truncation: -0.5 would otherwise become 0.
			if e != nil || !(f >= 0 && f < 1<<63) {
				continue
			}
			n = int64(f)
		}
		if n < 0 { // a negative count or expiry is unknown, not stored
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "upload":
			out.Upload = &n
		case "download":
			out.Download = &n
		case "total":
			out.Total = &n
		case "expire":
			out.Expire = &n
		}
	}
	return out, nil
}

func profileTitle(value string) *string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), "base64:") {
		var ok bool
		value, ok = subscriptionBase64(strings.TrimSpace(value[7:]))
		if !ok {
			return nil
		}
		value = strings.TrimSpace(value)
	}
	if value == "" {
		return nil
	}
	return &value
}

func subscriptionName(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "订阅"
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil {
		return host
	}
	labels := strings.FieldsFunc(host, func(r rune) bool { return r == '.' })
	if len(labels) < 2 {
		return host
	}
	i := len(labels) - 2
	if i > 0 && len(labels[i+1]) == 2 {
		switch labels[i] {
		case "com", "net", "org", "co", "edu", "gov", "ac":
			i--
		}
	}
	return labels[i]
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
