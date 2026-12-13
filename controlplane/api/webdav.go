package api

import (
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Credentials belong to one request only. URL denotes the target collection.
// The encrypted archive is always a direct child, never a server-provided URL.
type davInput struct {
	URL        string `json:"url"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	Name       string `json:"name"`
	Passphrase string `json:"passphrase"`
}

func davBase(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		strings.ContainsAny(raw, "?#") || strings.HasSuffix(u.Host, ":") ||
		strings.Contains(u.Host, "%") || strings.ContainsAny(u.Path, "\\%") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return nil
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return nil
		}
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		if !transferIP(ip) {
			return nil
		}
	} else if !publicDomain(host) {
		return nil
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return nil
		}
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	u.RawPath = ""
	return u
}

func backupName(name string) bool {
	return len(name) <= 255 && !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".mimoxbak") &&
		strings.TrimSpace(name) == name && !strings.ContainsAny(name, "/\\%?#:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (s *Server) webdavTest(w http.ResponseWriter, r *http.Request)    { s.dav(w, r, "PROPFIND", "0") }
func (s *Server) webdavList(w http.ResponseWriter, r *http.Request)    { s.dav(w, r, "PROPFIND", "1") }
func (s *Server) webdavUpload(w http.ResponseWriter, r *http.Request)  { s.dav(w, r, "PUT", "") }
func (s *Server) webdavRestore(w http.ResponseWriter, r *http.Request) { s.dav(w, r, "GET", "") }

func (s *Server) dav(w http.ResponseWriter, r *http.Request, method, depth string) {
	var in davInput
	if !readJSON(w, r, &in, 32<<10) {
		return
	}
	base := davBase(in.URL)
	if base == nil || strings.TrimSpace(in.Username) == "" || strings.Contains(in.Username, ":") || in.Password == "" ||
		strings.IndexFunc(in.Username+in.Password, unicode.IsControl) >= 0 || len(in.Username) > 1024 || len(in.Password) > 4096 ||
		(depth == "" && (!backupName(in.Name) || strings.TrimSpace(in.Passphrase) == "" || len(in.Passphrase) > 4096)) {
		fail(w, 400, "InvalidRequest", "expected an HTTPS collection, credentials and valid backup options")
		return
	}
	if !s.startTransfer(w) {
		return
	}
	defer s.transferBusy.Store(false)
	var data []byte
	if depth != "" {
		data = []byte(`<propfind xmlns="DAV:"><prop><resourcetype/></prop></propfind>`)
	} else {
		base.Path += in.Name
		if method == "PUT" {
			data = s.backupBytes(w, r.Context(), in.Passphrase)
			if data == nil {
				return
			}
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), method, base.String(), bytes.NewReader(data))
	if err != nil {
		transferFailure(w, err)
		return
	}
	req.SetBasicAuth(in.Username, in.Password)
	if depth != "" {
		req.Header.Set("Depth", depth)
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	} else if method == "PUT" {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	client := s.transferClient(false)
	resp, err := client.Do(req)
	// Create only the selected collection, only on upload. No redirects,
	// server-provided paths or implicit creation of parent directories.
	if err == nil && method == "PUT" && (resp.StatusCode == 404 || resp.StatusCode == 409) && base.Path != "/"+in.Name {
		resp.Body.Close()
		create := req.Clone(r.Context())
		create.URL.Path = strings.TrimSuffix(base.Path, in.Name)
		create.Method = "MKCOL"
		create.Body, create.GetBody, create.ContentLength = nil, nil, 0
		create.Header.Del("Content-Type")
		resp, err = client.Do(create)
		if err == nil && (resp.StatusCode == 201 || resp.StatusCode == 405) {
			resp.Body.Close()
			req.Body = io.NopCloser(bytes.NewReader(data))
			resp, err = client.Do(req)
		}
	}
	if err != nil {
		transferFailure(w, err)
		return
	}
	limit := int64(metadataLimit)
	if method == "GET" {
		limit = MaxArchiveBytes
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		resp.Body.Close()
		fail(w, 502, "WebDAVDenied", "remote collection denied access")
		return
	}
	if !(depth != "" && resp.StatusCode == 207 || method == "GET" && resp.StatusCode == 200 ||
		method == "PUT" && (resp.StatusCode == 200 || resp.StatusCode == 201 || resp.StatusCode == 204)) {
		resp.Body.Close()
		transferFailure(w, errTransfer)
		return
	}
	body, err := readTransfer(resp, limit)
	if err != nil {
		transferFailure(w, err)
		return
	}
	switch method {
	case "GET":
		// Local imports also accept plaintext ZIPs. The cloud path must never do so.
		if !bytes.HasPrefix(body, []byte("MIMOXBK1")) {
			fail(w, 422, "ArchiveRejected", "encrypted backup required")
			return
		}
		s.restoreBackup(w, r.Context(), BackupImportRequest{Data: body, Passphrase: in.Passphrase})
	case "PROPFIND":
		names, err := davNames(base, body)
		if err != nil {
			transferFailure(w, err)
			return
		}
		respond(w, 200, map[string]any{"ok": true, "names": names})
	default:
		respond(w, 200, map[string]bool{"ok": true})
	}
}

func davNames(base *url.URL, data []byte) ([]string, error) {
	var result struct {
		XMLName xml.Name `xml:"DAV: multistatus"`
		Entries []struct {
			Href   string `xml:"DAV: href"`
			Status string `xml:"DAV: status"`
			Props  []struct {
				Status     string    `xml:"DAV: status"`
				Collection *struct{} `xml:"prop>resourcetype>collection"`
			} `xml:"DAV: propstat"`
		} `xml:"DAV: response"`
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	if dec.Decode(&result) != nil || len(result.Entries) == 0 {
		return nil, errTransfer
	}
	if err := dec.Decode(new(struct{})); err != io.EOF {
		return nil, errTransfer
	}
	seen := make(map[string]bool)
	names := []string{}
	valid := false
	for _, entry := range result.Entries {
		ref, err := url.Parse(entry.Href)
		if err != nil || ref.User != nil || ref.RawQuery != "" || ref.Fragment != "" || entry.Href == "" {
			continue
		}
		u := base.ResolveReference(ref)
		if u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) {
			continue
		}
		ok := strings.Contains(entry.Status, " 200 ")
		collection := false
		for _, p := range entry.Props {
			if strings.Contains(p.Status, " 200 ") {
				ok = true
				collection = collection || p.Collection != nil
			}
		}
		if !ok {
			continue
		}
		if strings.TrimSuffix(u.Path, "/") == strings.TrimSuffix(base.Path, "/") {
			valid = true
			continue
		}
		name, child := strings.CutPrefix(u.Path, base.Path)
		if child && !collection && backupName(name) && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	if !valid {
		return nil, errTransfer
	}
	sort.Strings(names)
	return names, nil
}
