package catalog

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrSourceRejected marks a source whose content cannot be used. Any
	// other failure of an import or refresh is not the content's fault.
	ErrSourceRejected = errors.New("source is unusable")
	// ErrFetchFailed means the subscription could not be downloaded.
	ErrFetchFailed = errors.New("fetch subscription")
	// ErrStaleEpoch indicates that all refreshes in an earlier epoch expired.
	ErrStaleEpoch = errors.New("refresh catalog epoch changed")
	// ErrSourceChanged indicates that the requested source or parameters changed.
	ErrSourceChanged = errors.New("refresh source or request changed")
	// ErrSuperseded indicates that a newer request was admitted for this profile.
	ErrSuperseded = errors.New("refresh superseded")
	// ErrRevisionConflict indicates that the catalog needs a fresh preview.
	ErrRevisionConflict = errors.New("refresh catalog revision changed")
	// ErrRefreshNotDue means a scheduled scan was superseded or disabled before admission.
	ErrRefreshNotDue = errors.New("automatic refresh is no longer due")
	// ErrRefreshProxyUnavailable means an explicitly proxied subscription has no confirmed route.
	ErrRefreshProxyUnavailable = errors.New("subscription proxy is unavailable")
	// ErrRefreshProxyChanged means the runtime proxy changed after admission.
	ErrRefreshProxyChanged = fmt.Errorf("subscription proxy changed: %w", ErrSourceChanged)
)

// rejected marks err as the content's fault.
func rejected(err error) error { return fmt.Errorf("%w: %w", ErrSourceRejected, err) }

// RefreshOptions controls validation and runtime integration for refreshes.
type RefreshOptions struct {
	// CurrentProxy provides the optional local proxy. It is sampled at
	// acceptance and commit and must be fast, non-blocking, and safe to
	// call concurrently.
	CurrentProxy func() string
	// RequireProxy fails closed when a source opts in to proxy updates.
	RequireProxy bool
	Scheduled    *ScheduledRefresh
	// ActiveDeployment is a fast, non-blocking callback that returns the ID
	// of a verified deployment for this profile, or an empty string.
	ActiveDeployment func() string
	// Validate checks the candidate inside the commit transaction. Use a
	// pure check such as compiler.ValidateSource. It must not use external
	// engines, run scripts, or reenter the store.
	Validate func(context.Context, Snapshot) error
	// BeforeAccept, when set, runs before a download is admitted: before
	// the refresh sequence and the attempt time are written and before any
	// request goes out. It may block like BeforeCommit and returns the
	// release to call once the admission is recorded; an error refuses the
	// refresh with nothing changed.
	BeforeAccept func(context.Context) (func(), error)
	// BeforeCommit, when set, runs after the download and parse and before
	// any write to the catalog or its data directory. It may block (such as
	// on a lock shared with restores) and returns the release to call once
	// the write is done; an error abandons the refresh.
	BeforeCommit func(context.Context) (func(), error)
}

// beforeCommit enters opts.BeforeCommit; the release is a no-op without it.
func (opts RefreshOptions) beforeCommit(ctx context.Context) (func(), error) {
	if opts.BeforeCommit == nil {
		return func() {}, nil
	}
	return opts.BeforeCommit(ctx)
}

// RefreshReport identifies the matching decisions and allocated node IDs.
type RefreshReport struct {
	IdentityPlan
	Inserted map[int]int64
	// ReviewNodeIDs are the nodes left for the user to confirm: patched
	// nodes whose upstream changed, and removed nodes kept for review.
	ReviewNodeIDs []int64
	Warnings      []string
	RawRelPath    string
}

type refreshSource struct {
	kind, name                   string
	url, ua, ruleSource, rawPath *string
	useProxy                     bool
}

func (s refreshSource) request(opts RefreshOptions) FetchRequest {
	r := FetchRequest{UserAgent: "clash.meta"}
	if s.url != nil {
		r.URL = *s.url
	}
	if s.ua != nil {
		r.UserAgent = *s.ua
	}
	if s.useProxy && opts.CurrentProxy != nil {
		r.ViaProxy = opts.CurrentProxy()
	}
	return r
}

func readRefreshSource(ctx context.Context, tx *sql.Tx, id int64) (refreshSource, error) {
	var src refreshSource
	err := tx.QueryRowContext(ctx, `SELECT kind,name,url,user_agent,use_proxy_update,rule_source,raw_rel_path FROM profiles WHERE id=?`, id).
		Scan(&src.kind, &src.name, &src.url, &src.ua, &src.useProxy, &src.ruleSource, &src.rawPath)
	if err != nil {
		return src, fmt.Errorf("read refresh source: %w", err)
	}
	return src, nil
}

type refreshTicket struct {
	sourceID, seq, epoch  int64
	key                   [32]byte
	revision              string
	proxy                 string
	network, requireProxy bool
}

func (s *Store) sourceKey(src refreshSource, r FetchRequest) ([32]byte, error) {
	var via *string
	if r.ViaProxy != "" {
		via = &r.ViaProxy
	}
	key, err := CanonicalJSON([]any{src.kind, src.url, r.UserAgent, src.useProxy, via})
	if err != nil {
		return [32]byte{}, err
	}
	h := hmac.New(sha256.New, s.requestKey[:])
	h.Write([]byte(key))
	return [32]byte(h.Sum(nil)), nil
}

// admit accepts a download inside opts.BeforeAccept.
func (s *Store) admit(ctx context.Context, id int64, opts RefreshOptions) (refreshTicket, FetchRequest, error) {
	if opts.BeforeAccept != nil {
		release, err := opts.BeforeAccept(ctx)
		if err != nil {
			return refreshTicket{}, FetchRequest{}, err
		}
		defer release()
	}
	return s.accept(ctx, id, true, opts)
}

func (s *Store) accept(ctx context.Context, id int64, requireNetwork bool, opts RefreshOptions) (refreshTicket, FetchRequest, error) {
	ticket := refreshTicket{sourceID: id, network: requireNetwork}
	var req FetchRequest
	err := s.Write(ctx, func(tx *sql.Tx) error {
		src, err := readRefreshSource(ctx, tx, id)
		if err != nil {
			return err
		}
		if requireNetwork && (src.kind != "subscription" || src.url == nil) ||
			(!requireNetwork && src.kind != "subscription" && src.kind != "local_yaml") {
			return rejected(errors.New("source cannot accept subscription content"))
		}
		req = src.request(opts)
		ticket.proxy, ticket.requireProxy = req.ViaProxy, src.useProxy && opts.RequireProxy
		ticket.key, err = s.sourceKey(src, req)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT catalog_epoch FROM mimox_control_meta WHERE singleton=1`).Scan(&ticket.epoch); err != nil {
			return err
		}
		if opts.Scheduled != nil {
			if err := checkDue(ctx, tx, id, ticket.epoch, *opts.Scheduled); err != nil {
				return err
			}
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO mimox_source_refresh(profile_id,refresh_seq) VALUES(?,1)
            ON CONFLICT(profile_id) DO UPDATE SET refresh_seq=refresh_seq+1 WHERE refresh_seq<9223372036854775807
            RETURNING refresh_seq`, id).Scan(&ticket.seq); err != nil {
			return fmt.Errorf("reserve refresh sequence: %w", err)
		}
		if requireNetwork {
			now := time.Now()
			if opts.Scheduled != nil && opts.Scheduled.DueAt.After(now) {
				now = opts.Scheduled.DueAt
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO mimox_refresh_status(profile_id,last_attempt_at) VALUES(?,?)
                ON CONFLICT(profile_id) DO UPDATE SET last_attempt_at=MAX(last_attempt_at,excluded.last_attempt_at)`, id, now.UnixMilli()); err != nil {
				return fmt.Errorf("record refresh admission: %w", err)
			}
		}
		ticket.revision, err = Revision(ctx, tx)
		return err
	})
	return ticket, req, err
}

func (s *Store) checkTicket(ctx context.Context, tx *sql.Tx, t refreshTicket, opts RefreshOptions, allowProxyChange bool) (refreshSource, error) {
	var epoch, seq int64
	if err := tx.QueryRowContext(ctx, `SELECT catalog_epoch FROM mimox_control_meta WHERE singleton=1`).Scan(&epoch); err != nil {
		return refreshSource{}, err
	}
	if epoch != t.epoch {
		return refreshSource{}, ErrStaleEpoch
	}
	src, err := readRefreshSource(ctx, tx, t.sourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return src, ErrSourceChanged
	}
	if err != nil {
		return src, err
	}
	var requestOptions RefreshOptions
	if !allowProxyChange {
		requestOptions.CurrentProxy = opts.CurrentProxy
	}
	request := src.request(requestOptions)
	currentProxy := request.ViaProxy
	request.ViaProxy = t.proxy
	key, err := s.sourceKey(src, request)
	if err != nil {
		return src, err
	}
	if !hmac.Equal(key[:], t.key[:]) {
		return src, ErrSourceChanged
	}
	if err := tx.QueryRowContext(ctx, `SELECT refresh_seq FROM mimox_source_refresh WHERE profile_id=?`, t.sourceID).Scan(&seq); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return src, ErrSuperseded
		}
		return src, err
	}
	if seq != t.seq {
		return src, ErrSuperseded
	}
	rev, err := Revision(ctx, tx)
	if err != nil {
		return src, err
	}
	if rev != t.revision {
		return src, ErrRevisionConflict
	}
	if !allowProxyChange && currentProxy != t.proxy {
		return src, ErrRefreshProxyChanged
	}
	return src, nil
}

// RefreshSubscription downloads and conditionally commits a subscription. A
// newer accepted request supersedes earlier requests even if its fetch fails.
func (s *Store) RefreshSubscription(ctx context.Context, id int64, fetcher Fetcher, opts RefreshOptions) (RefreshReport, error) {
	if fetcher == nil {
		fetcher = HTTPFetcher{}
	}
	ticket, request, err := s.admit(ctx, id, opts)
	if err != nil {
		return RefreshReport{}, err
	}
	if ticket.requireProxy && request.ViaProxy == "" {
		return RefreshReport{}, s.refreshFailure(ctx, ticket, opts, "ProxyUnavailable", ErrRefreshProxyUnavailable)
	}
	body, err := fetcher.Fetch(ctx, request)
	if err != nil {
		return RefreshReport{}, s.refreshFailure(ctx, ticket, opts, "FetchFailed", fmt.Errorf("%w: %w", ErrFetchFailed, err))
	}
	report, err := s.applyContent(ctx, ticket, body, opts)
	if errors.Is(err, ErrRefreshProxyChanged) {
		return RefreshReport{}, s.refreshFailure(ctx, ticket, opts, "ProxyChanged", err)
	}
	if err != nil && !errors.Is(err, ErrStaleEpoch) && !errors.Is(err, ErrSourceChanged) &&
		!errors.Is(err, ErrSuperseded) && !errors.Is(err, ErrRevisionConflict) {
		code := "RefreshFailed"
		if errors.Is(err, ErrSourceRejected) {
			code = "SourceRejected"
		}
		return RefreshReport{}, s.refreshFailure(ctx, ticket, opts, code, err)
	}
	return report, err
}

// refreshFailure only publishes a bounded status for the latest unchanged
// ticket. A restore or a newer request cannot receive older error metadata.
func (s *Store) refreshFailure(ctx context.Context, t refreshTicket, opts RefreshOptions, code string, cause error) error {
	if ctx.Err() != nil {
		return cause
	}
	release, err := opts.beforeCommit(ctx)
	if err != nil {
		return errors.Join(cause, err)
	}
	defer release()
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := s.checkTicket(ctx, tx, t, opts, true); err != nil {
			return err
		}
		return changeRow(ctx, tx, `UPDATE profiles SET last_error=? WHERE id=?`, code, t.sourceID)
	})
	return errors.Join(cause, err)
}

// ApplySubscriptionContent imports supplied bytes into a subscription or a
// local YAML source, with the same conflict checks as a downloaded refresh.
func (s *Store) ApplySubscriptionContent(ctx context.Context, id int64, res FetchResult, opts RefreshOptions) (RefreshReport, error) {
	opts.CurrentProxy = nil
	opts.Scheduled = nil
	ticket, _, err := s.accept(ctx, id, false, opts)
	if err != nil {
		return RefreshReport{}, err
	}
	return s.applyContent(ctx, ticket, res, opts)
}

// parseContent parses a source body and prepares its nodes. Its errors are
// ErrSourceRejected.
func parseContent(body []byte) (Subscription, []preparedNode, error) {
	if len(body) > maxSubscriptionBytes {
		return Subscription{}, nil, rejected(errors.New("subscription content exceeds size limit"))
	}
	sub, err := ParseSubscription(body)
	if err != nil {
		return Subscription{}, nil, rejected(fmt.Errorf("parse subscription: %w", err))
	}
	incoming, err := prepareNodes(sub.Nodes)
	if err != nil {
		return Subscription{}, nil, rejected(err)
	}
	return sub, incoming, nil
}

func (s *Store) applyContent(ctx context.Context, t refreshTicket, res FetchResult, opts RefreshOptions) (RefreshReport, error) {
	sub, incoming, err := parseContent(res.Body)
	if err != nil {
		return RefreshReport{}, err
	}
	var old []StoredIdentity
	err = s.Read(ctx, func(tx *sql.Tx) error {
		src, err := readRefreshSource(ctx, tx, t.sourceID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if src.kind == "local_yaml" && sub.Format != FormatClashYAML {
			return rejected(errors.New("local YAML source requires Clash YAML"))
		}
		old, err = readIdentities(ctx, tx, t.sourceID)
		return err
	})
	if err != nil {
		return RefreshReport{}, err
	}
	plan := PlanUpdate(old, identitiesOf(incoming))
	if err := ctx.Err(); err != nil {
		return RefreshReport{}, err
	}
	release, err := opts.beforeCommit(ctx)
	if err != nil {
		return RefreshReport{}, err
	}
	defer release()
	root, err := os.OpenRoot(s.dataDir)
	if err != nil {
		return RefreshReport{}, fmt.Errorf("open catalog data root: %w", err)
	}
	// Closing the directory handle cannot lose data (stageRaw synced it), and an
	// error there must not turn a committed import into a failure.
	defer root.Close()
	path, err := stageRaw(root, strconv.FormatInt(t.sourceID, 10), res.Body)
	if err != nil {
		return RefreshReport{}, err
	}
	var previous *string
	report := RefreshReport{IdentityPlan: plan, Inserted: map[int]int64{}, Warnings: append([]string{}, sub.Warnings...), RawRelPath: path}
	err = s.Write(ctx, func(tx *sql.Tx) error {
		src, err := s.checkTicket(ctx, tx, t, opts, false)
		if err != nil {
			return err
		}
		previous = src.rawPath
		if err := writeContent(ctx, tx, t.sourceID, src, sub, incoming, plan, res, path, opts, &report); err != nil {
			return err
		}
		if t.network {
			var pending *string
			if opts.ActiveDeployment != nil {
				if deployment := opts.ActiveDeployment(); deployment != "" {
					pending = &deployment
				}
			}
			if err := changeRow(ctx, tx, `UPDATE mimox_refresh_status SET pending_deployment=? WHERE profile_id=?`, pending, t.sourceID); err != nil {
				return fmt.Errorf("record refresh application status: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		s.discardRaw(context.WithoutCancel(ctx), &path)
		return RefreshReport{}, err
	}
	s.discardRaw(ctx, previous)
	return report, nil
}

func identitiesOf(nodes []preparedNode) []IncomingIdentity {
	out := make([]IncomingIdentity, len(nodes))
	for i, n := range nodes {
		out[i] = n.identity
	}
	return out
}

// writeContent stores a parsed source as profile id's nodes, layers and
// source row, then validates the candidate, all in the caller's
// transaction.
func writeContent(ctx context.Context, tx *sql.Tx, id int64, src refreshSource, sub Subscription, incoming []preparedNode, plan IdentityPlan,
	res FetchResult, path string, opts RefreshOptions, report *RefreshReport) error {
	nameIDs, err := applyNodes(ctx, tx, id, plan, incoming, report)
	if err != nil {
		return err
	}
	if err := replaceSourceLayers(ctx, tx, id, sub, nameIDs, report); err != nil {
		return err
	}
	if err := updateSource(ctx, tx, id, src, sub, res, path); err != nil {
		return err
	}
	if opts.Validate == nil {
		return nil
	}
	snap, err := loadSnapshot(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := opts.Validate(ctx, snap); err != nil {
		return rejected(fmt.Errorf("validate source candidate: %w", err))
	}
	return nil
}

// generatedRaw matches the source files stageRaw writes, staged (.tmp) or
// published. Nothing else under raw/ — a restore's raw/restore-*
// directory, a file someone put there — is ever removed.
var generatedRaw = regexp.MustCompile(`^raw/(?:[0-9]+|local)-[0-9a-f]{32}\.txt(?:\.tmp)?$`)

// Only release files we generated ourselves, once the write is over and only
// when no profile refers to them: a replaced source after its commit, or a
// new one after a failed write. The database decides, not the error, as a
// commit that reports one may still have taken effect. A file that cannot be
// checked or removed stays; OpenStore removes it if nothing refers to it.
func (s *Store) discardRaw(ctx context.Context, previous *string) {
	if previous == nil || !generatedRaw.MatchString(*previous) || strings.HasSuffix(*previous, ".tmp") {
		return
	}
	_ = s.Read(ctx, func(tx *sql.Tx) error {
		var used bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM profiles WHERE raw_rel_path=?)", *previous).Scan(&used); err != nil || used {
			return err
		}
		root, err := os.OpenRoot(s.dataDir)
		if err != nil {
			return err
		}
		defer root.Close()
		return root.Remove(*previous)
	})
}

// stageRaw writes data as a new source file of owner (a profile ID, or
// "local" for a profile not created yet): a fresh temporary file, synced,
// renamed to a fresh name and the directory entry synced; a raw directory
// it has to make is synced into the data directory first. On error nothing
// of it is left; once it returns, the file outlives a crash, and until a
// committed profile refers to it OpenStore removes it.
func stageRaw(root *os.Root, owner string, data []byte) (_ string, err error) {
	// A raw directory made now must itself outlive a crash before a
	// profile refers to a file in it: its entry in the data directory is
	// synced too.
	if _, err := root.Stat("raw"); errors.Is(err, fs.ErrNotExist) {
		if err := root.Mkdir("raw", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("create raw directory: %w", err)
		}
		if err = failpoint("syncparent"); err == nil {
			err = syncDir(root, ".")
		}
		if err != nil {
			// Taken away again, so the next import makes and syncs it anew.
			return "", errors.Join(fmt.Errorf("sync data directory: %w", err), root.Remove("raw"))
		}
	} else if err != nil {
		return "", fmt.Errorf("stat raw directory: %w", err)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	dest := "raw/" + owner + "-" + hex.EncodeToString(nonce[:]) + ".txt"
	temp := dest + ".tmp"
	if err := failpoint("create"); err != nil {
		return "", fmt.Errorf("stage source: %w", err)
	}
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", fmt.Errorf("stage source: %w", err)
	}
	published := false
	defer func() {
		if err != nil {
			name := temp
			if published {
				name = dest
			}
			if removeErr := root.Remove(name); removeErr != nil {
				err = errors.Join(err, removeErr)
			}
		}
	}()
	if err = failpoint("write"); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		if err = failpoint("sync"); err == nil {
			err = f.Sync()
		}
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return "", fmt.Errorf("write staged source: %w", err)
	}
	if err = failpoint("rename"); err == nil {
		err = root.Rename(temp, dest)
	}
	if err != nil {
		return "", fmt.Errorf("publish staged source: %w", err)
	}
	published = true
	if err = failpoint("syncdir"); err == nil {
		err = syncDir(root, "raw")
	}
	if err != nil {
		return "", fmt.Errorf("sync raw directory: %w", err)
	}
	return dest, nil
}

func updateSource(ctx context.Context, tx *sql.Tx, id int64, src refreshSource, sub Subscription, res FetchResult, path string) error {
	name := src.name
	if src.url != nil {
		fallback := subscriptionName(*src.url)
		rawHost := hostOf(*src.url)
		if name == fallback || name == rawHost {
			name = fallback
			if res.FileName != nil && strings.TrimSpace(*res.FileName) != "" {
				name = strings.TrimSpace(*res.FileName)
			}
		}
	}
	rules := src.ruleSource
	if sub.Format != FormatClashYAML && rules == nil {
		fallback := "template:bypass_cn"
		rules = &fallback
	}
	cfg := sub.BaseExtra
	if cfg == nil {
		cfg = Config{}
	}
	extra, err := CanonicalJSON(cfg)
	if err != nil {
		return rejected(fmt.Errorf("encode source extension: %w", err))
	}
	return changeRow(ctx, tx, `UPDATE profiles SET name=?,source_format=?,rule_source=?,base_extra_json=?,raw_rel_path=?,
        info_upload=?,info_download=?,info_total=?,info_expire=?,update_interval_min=COALESCE(?,update_interval_min),web_page_url=?,last_updated_at=?,last_error=NULL WHERE id=?`,
		name, sub.Format, rules, extra, path, res.Upload, res.Download, res.Total, res.Expire, res.IntervalMinutes, res.WebPageURL, time.Now().UnixMilli(), id)
}
