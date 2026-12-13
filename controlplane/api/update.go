package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const releasesURL = "https://api.github.com/repos/seweratian/mimox/releases"
const latestRelease = releasesURL + "/latest"

type githubRelease struct {
	Tag               string `json:"tag_name"`
	Body              string `json:"body"`
	Draft, Prerelease bool
	Assets            []struct {
		Name, Digest, State string
		Size                int64
	}
}

var betaVersion = regexp.MustCompile(`^v?([0-9]+\.[0-9]+\.[0-9]+)-beta\.([1-9][0-9]{0,8})$`)

// Beta installations also follow numbered betas of their current series.
// A stable release wins over any beta of the same version.
func newerRelease(tag, current string) bool {
	if stableTag(tag) {
		return newerStable(tag, current)
	}
	a, b := betaVersion.FindStringSubmatch(tag), betaVersion.FindStringSubmatch(current)
	if a == nil || b == nil || a[1] != b[1] {
		return false
	}
	x, _ := strconv.Atoi(a[2])
	y, _ := strconv.Atoi(b[2])
	return x > y
}

const maxUpdateBytes = 512 << 20

var appVersion = regexp.MustCompile(`^v?(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})(-[a-zA-Z0-9.-]+)?(\+[a-zA-Z0-9.-]+)?$`)
var assetName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,180}\.(apk|zip|exe)$`)
var digestHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

type updateInput struct {
	Current string `json:"currentVersion"`
	Tag     string `json:"tag"`
	Name    string `json:"name"`
	SHA256  string `json:"sha256"`
}
type releaseFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type releaseInfo struct {
	Available bool          `json:"available"`
	Tag       string        `json:"tag"`
	Notes     string        `json:"notes"`
	Assets    []releaseFile `json:"assets"`
}

func stableTag(tag string) bool {
	parts := appVersion.FindStringSubmatch(tag)
	return parts != nil && parts[4] == "" && parts[5] == ""
}

// Only a stable release can be the target. For equal triples, any
// prerelease precedes stable and the Flutter build number has no effect.
func newerStable(tag, current string) bool {
	a, b := appVersion.FindStringSubmatch(tag), appVersion.FindStringSubmatch(current)
	if a == nil || b == nil || a[4] != "" || a[5] != "" {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return b[4] != ""
}

func checkRelease(client *http.Client, r *http.Request, current string) (releaseInfo, error) {
	info := releaseInfo{Assets: []releaseFile{}}
	endpoint := latestRelease
	if betaVersion.MatchString(current) {
		endpoint = releasesURL
	}
	req, err := http.NewRequestWithContext(r.Context(), "GET", endpoint, nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return info, err
	}
	if resp.StatusCode == 404 {
		resp.Body.Close()
		return info, nil
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return info, errTransfer
	}
	data, err := readTransfer(resp, metadataLimit)
	if err != nil {
		return info, err
	}
	var release githubRelease
	if endpoint == releasesURL {
		var list []githubRelease
		if json.Unmarshal(data, &list) != nil {
			return info, errTransfer
		}
		best := current
		for _, candidate := range list {
			if candidate.Draft || candidate.Prerelease != betaVersion.MatchString(candidate.Tag) || !newerRelease(candidate.Tag, best) {
				continue
			}
			release = candidate
			best = candidate.Tag
		}
		if release.Tag == "" {
			return info, nil
		}
	} else if json.Unmarshal(data, &release) != nil || release.Draft || release.Prerelease || !stableTag(release.Tag) {
		return info, errTransfer
	}
	info.Tag = release.Tag
	info.Notes = release.Body
	info.Available = newerRelease(info.Tag, current)
	seen := map[string]bool{}
	for _, a := range release.Assets {
		sum, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !assetName.MatchString(a.Name) || !ok || !digestHex.MatchString(sum) || a.Size <= 0 || a.Size > maxUpdateBytes || a.State != "uploaded" {
			continue
		}
		if seen[a.Name] {
			return info, errTransfer
		}
		seen[a.Name] = true
		info.Assets = append(info.Assets, releaseFile{Name: a.Name, Size: a.Size, SHA256: sum})
	}
	return info, nil
}

func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request)    { s.updateRequest(w, r, false) }
func (s *Server) updateDownload(w http.ResponseWriter, r *http.Request) { s.updateRequest(w, r, true) }

func (s *Server) updateRequest(w http.ResponseWriter, r *http.Request, download bool) {
	var in updateInput
	if !readJSON(w, r, &in, 4096) {
		return
	}
	if !appVersion.MatchString(in.Current) || download && (!newerRelease(in.Tag, in.Current) || !assetName.MatchString(in.Name) || !digestHex.MatchString(in.SHA256)) {
		fail(w, 400, "InvalidRequest", "invalid version or release asset")
		return
	}
	if !s.startTransfer(w) {
		return
	}
	defer s.transferBusy.Store(false)
	info, err := checkRelease(s.transferClient(false), r, in.Current)
	if err != nil {
		transferFailure(w, err)
		return
	}
	if !download {
		respond(w, 200, info)
		return
	}

	// Never use a URL supplied by the caller or the release body. Re-read the
	// trusted digest and compare with the exact selection shown at check time.
	idx := slices.IndexFunc(info.Assets, func(f releaseFile) bool { return f.Name == in.Name && f.SHA256 == in.SHA256 })
	if !info.Available || info.Tag != in.Tag || idx < 0 {
		fail(w, 409, "ReleaseChanged", "check for updates again")
		return
	}
	asset := info.Assets[idx]
	target := "https://github.com/seweratian/mimox/releases/download/" + info.Tag + "/" + asset.Name
	req, err := http.NewRequestWithContext(r.Context(), "GET", target, nil)
	if err != nil {
		transferFailure(w, err)
		return
	}
	resp, err := s.transferClient(true).Do(req)
	if err != nil {
		transferFailure(w, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || (resp.ContentLength >= 0 && resp.ContentLength != asset.Size) {
		transferFailure(w, errTransfer)
		return
	}
	// Avoid buffering large installers in RAM or emitting unverified bytes.
	tmp, err := os.CreateTemp(s.store.DataDir(), ".update-*")
	if err != nil {
		fail(w, 500, "UpdateStorageFailed", "cannot stage update")
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, asset.Size+1))
	if err != nil || n != asset.Size || hex.EncodeToString(h.Sum(nil)) != asset.SHA256 {
		fail(w, 502, "VerificationFailed", "update size or SHA-256 mismatch")
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		fail(w, 500, "UpdateStorageFailed", "cannot read update")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	w.Header().Set("X-Content-SHA256", asset.SHA256)
	_, _ = io.Copy(w, tmp)
}
