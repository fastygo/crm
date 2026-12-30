package crm

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/store/sqlstore"
)

// DefaultIntakeRetention is how long un-promoted intake records keep their personal data.
const DefaultIntakeRetention = 30 * 24 * time.Hour

const redactedValue = "[redacted]"
const scrubbedKeyPrefix = "scrubbed-sha256:"

var knownContactKeys = map[string]bool{
	"email": true, "emails": true, "emailaddress": true, "contactemail": true,
	"senderemail": true, "requesteremail": true, "customeremail": true,
	"phone": true, "phones": true, "phonenumber": true, "telephone": true, "tel": true,
	"mobile": true, "mobilephone": true, "contactphone": true, "customerphone": true,
	"name": true, "fullname": true, "firstname": true, "lastname": true, "middlename": true,
	"givenname": true, "familyname": true, "surname": true, "contactname": true,
	"customername": true, "leadname": true, "sendername": true, "requestername": true,
	"address": true, "streetaddress": true, "postaladdress": true, "birthdate": true,
}

func normalizeKey(k string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(k) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ParseRetention parses a duration such as 720h, or a number of days such as 30d.
// Zero disables retention-based scrubbing.
func ParseRetention(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "0" {
		return 0, nil
	}
	var d time.Duration
	var err error
	if strings.HasSuffix(s, "d") {
		var n int
		n, err = strconv.Atoi(strings.TrimSuffix(s, "d"))
		d = time.Duration(n) * 24 * time.Hour
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%w: invalid intake retention %q (use a duration such as 720h or 30d, or 0 to disable)", domain.ErrValidation, s)
	}
	return d, nil
}

// PrivacyStore wraps a SQL store so that privacy cleanup runs once the outermost
// transaction commits, and so that retries still find idempotency keys that were hashed.
type PrivacyStore struct {
	*sqlstore.Store
}

type privacyTxKey struct{}

type privacyTx struct {
	mu    sync.Mutex
	after []func(context.Context) error
}

// WrapPrivacyStore returns a PrivacyStore for SQL stores, and any other store unchanged.
func WrapPrivacyStore(st ports.Store) ports.Store {
	if s, ok := st.(*sqlstore.Store); ok {
		return &PrivacyStore{Store: s}
	}
	return st
}

func (w *PrivacyStore) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	if _, ok := ctx.Value(privacyTxKey{}).(*privacyTx); ok {
		return w.Store.WithinTx(ctx, fn)
	}
	tx := &privacyTx{}
	err := w.Store.WithinTx(context.WithValue(ctx, privacyTxKey{}, tx), fn)
	if err != nil {
		return err
	}
	var errs []error
	for _, cb := range tx.after {
		if err := cb(context.WithoutCancel(ctx)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func hashedKey(key string) string {
	if strings.HasPrefix(key, scrubbedKeyPrefix) {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return scrubbedKeyPrefix + hex.EncodeToString(sum[:])
}

func (w *PrivacyStore) RecordIdempotency(ctx context.Context, datasetID, key, recordID string) (string, bool, error) {
	keys, err := w.Store.ExportIdempotency(ctx, datasetID)
	if err != nil {
		return "", false, err
	}
	if id, ok := keys[hashedKey(key)]; ok {
		return id, true, nil
	}
	return w.Store.RecordIdempotency(ctx, datasetID, key, recordID)
}

type privacyState struct {
	store     ports.Store
	retention time.Duration
	set       bool
}

// AttachStore gives the module direct access to persistence, so intake fields can be
// removed completely and copied data in the outbox and idempotency records can be scrubbed.
func (m *Module) AttachStore(st ports.Store) {
	m.privacy.store = st
}

// SetIntakeRetention sets the default retention of un-promoted intake when CRM_INTAKE_RETENTION is unset. Zero disables it.
func (m *Module) SetIntakeRetention(d time.Duration) error {
	if d < 0 {
		return fmt.Errorf("%w: intake retention cannot be negative", domain.ErrValidation)
	}
	m.privacy.retention = d
	m.privacy.set = true
	return nil
}

// IntakeRetention returns the effective retention for un-promoted intake.
// CRM_INTAKE_RETENTION is the single environment setting and takes precedence
// over programmatic defaults.
func (m *Module) IntakeRetention() time.Duration {
	if v := strings.TrimSpace(os.Getenv("CRM_INTAKE_RETENTION")); v != "" {
		if d, err := ParseRetention(v); err == nil {
			return d
		}
	}
	if m.privacy.set {
		return m.privacy.retention
	}
	if m.profile.Intake.Retention != 0 {
		if m.profile.Intake.Retention < 0 {
			return 0
		}
		return m.profile.Intake.Retention
	}
	return DefaultIntakeRetention
}

// ValidateIntakeRetention checks CRM_INTAKE_RETENTION before the host starts.
func (m *Module) ValidateIntakeRetention() error {
	if v := strings.TrimSpace(os.Getenv("CRM_INTAKE_RETENTION")); v != "" {
		if _, err := ParseRetention(v); err != nil {
			return fmt.Errorf("CRM_INTAKE_RETENTION: %w", err)
		}
	}
	return nil
}

type scrubPolicy struct {
	keys      map[string]bool
	protected map[string]bool
	values    []string
	dropAll   bool
}

func (m *Module) policy(ctx context.Context, datasetID string) (*scrubPolicy, error) {
	model, err := m.svc.DatasetModel(ctx, domain.OfflinePrincipal{}, datasetID)
	if err != nil {
		return nil, err
	}
	in := m.profile.Intake
	p := &scrubPolicy{keys: map[string]bool{}, protected: map[string]bool{}}
	for k := range knownContactKeys {
		p.keys[k] = true
	}
	for _, name := range []string{in.SourceCollection, in.TargetCollection, in.DedupeCollection} {
		if name == "" {
			continue
		}
		col, ok := model.CollectionByName(name)
		if !ok {
			continue
		}
		for _, f := range col.Fields {
			if f.IsPII() {
				p.keys[normalizeKey(f.Name)] = true
			}
		}
		if name == in.SourceCollection && col.PII {
			p.dropAll = true
		}
	}
	addMapping := func(colName string, mapping map[string]string) {
		if colName == "" {
			return
		}
		col, ok := model.CollectionByName(colName)
		if !ok {
			return
		}
		for dst, src := range mapping {
			f, exists := col.FieldByName(dst)
			if (exists && (f.IsPII() || col.PII)) || knownContactKeys[normalizeKey(dst)] {
				p.keys[normalizeKey(src)] = true
			}
		}
	}
	addMapping(in.TargetCollection, in.FieldMap)
	addMapping(in.DedupeCollection, in.DedupeFieldMap)
	for _, f := range []string{in.SourceStatusField, in.PromotedRefField} {
		if f != "" && !p.keys[normalizeKey(f)] {
			p.protected[f] = true
		}
	}
	return p, nil
}

func (p *scrubPolicy) sensitive(k string) bool {
	return p.keys[normalizeKey(k)]
}

func collectValues(v any, out *[]string) {
	switch x := v.(type) {
	case nil:
	case string:
		if s := strings.TrimSpace(x); s != "" && s != redactedValue {
			*out = append(*out, s)
		}
	case float64:
		*out = append(*out, strconv.FormatFloat(x, 'f', -1, 64))
	case json.Number:
		*out = append(*out, x.String())
	case int:
		*out = append(*out, strconv.Itoa(x))
	case map[string]any:
		for _, item := range x {
			collectValues(item, out)
		}
	case []any:
		for _, item := range x {
			collectValues(item, out)
		}
	}
}

func (p *scrubPolicy) remember(data any) {
	var vals []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, item := range x {
				if p.sensitive(k) {
					collectValues(item, &vals)
				} else {
					walk(item)
				}
			}
		case []any:
			for _, item := range x {
				walk(item)
			}
		case string:
			if parsed, ok := parseJSONContainer(x); ok {
				walk(parsed)
			}
		}
	}
	walk(data)
	p.addValues(vals...)
}

func (p *scrubPolicy) addValues(vals ...string) {
	seen := map[string]bool{}
	for _, v := range p.values {
		seen[v] = true
	}
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v != "" && v != redactedValue && !seen[v] {
			seen[v] = true
			p.values = append(p.values, v)
		}
	}
	sort.Slice(p.values, func(i, j int) bool { return len(p.values[i]) > len(p.values[j]) })
}

func parseJSONContainer(s string) (any, bool) {
	t := strings.TrimSpace(s)
	if len(t) < 2 || (t[0] != '{' && t[0] != '[') {
		return nil, false
	}
	var v any
	if json.Unmarshal([]byte(t), &v) != nil {
		return nil, false
	}
	return v, true
}

func (p *scrubPolicy) containsValue(s string) bool {
	lower := strings.ToLower(s)
	for _, v := range p.values {
		lv := strings.ToLower(v)
		if strings.EqualFold(strings.TrimSpace(s), v) {
			return true
		}
		if len([]rune(lv)) >= 3 && strings.Contains(lower, lv) {
			return true
		}
	}
	return false
}

func (p *scrubPolicy) redactString(s string) string {
	out := s
	for _, v := range p.values {
		if strings.EqualFold(strings.TrimSpace(out), v) {
			return redactedValue
		}
		if len([]rune(v)) >= 3 {
			re := regexp.MustCompile("(?i)" + regexp.QuoteMeta(v))
			out = re.ReplaceAllLiteralString(out, redactedValue)
		}
	}
	return out
}

func (p *scrubPolicy) clean(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			if p.sensitive(k) {
				continue
			}
			out[k] = p.clean(item)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = p.clean(item)
		}
		return out
	case string:
		if parsed, ok := parseJSONContainer(x); ok {
			cleaned := p.clean(parsed)
			if !reflect.DeepEqual(parsed, cleaned) {
				b, _ := json.Marshal(cleaned)
				return string(b)
			}
		}
		return p.redactString(x)
	case float64:
		s := strconv.FormatFloat(x, 'f', -1, 64)
		for _, val := range p.values {
			if s == val {
				return nil
			}
		}
		return x
	default:
		return v
	}
}

func (p *scrubPolicy) cleanIntake(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for k, v := range data {
		if p.protected[k] {
			out[k] = v
			continue
		}
		if p.dropAll || p.sensitive(k) {
			continue
		}
		out[k] = p.clean(v)
	}
	return out
}

type copyScrub struct {
	datasetID string
	ids       map[string]bool
	policy    *scrubPolicy
}

func (p *scrubPolicy) anyValue(v any) bool {
	found := false
	var walk func(any)
	walk = func(v any) {
		if found {
			return
		}
		switch x := v.(type) {
		case map[string]any:
			for _, item := range x {
				walk(item)
			}
		case []any:
			for _, item := range x {
				walk(item)
			}
		case string:
			if p.containsValue(x) {
				found = true
			}
		}
	}
	walk(v)
	return found
}

func references(v any, ids map[string]bool) bool {
	switch x := v.(type) {
	case map[string]any:
		for _, item := range x {
			if references(item, ids) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if references(item, ids) {
				return true
			}
		}
	case string:
		if ids[x] {
			return true
		}
		if parsed, ok := parseJSONContainer(x); ok {
			return references(parsed, ids)
		}
	}
	return false
}

func (m *Module) scrubRecord(ctx context.Context, datasetID string, rec domain.Record, p *scrubPolicy, extraIDs ...string) error {
	p.remember(rec.Data)
	cleaned := p.cleanIntake(rec.Data)
	if !sameJSON(cleaned, rec.Data) {
		if m.privacy.store != nil {
			next := rec
			next.Data = cleaned
			if err := domain.CheckTenantCollection(ctx, datasetID, rec.Collection); err != nil {
				return err
			}
			if _, err := m.privacy.store.UpdateRecord(ctx, next, rec.Version); err != nil {
				return err
			}
		} else {
			admin := domain.OfflinePrincipal{}
			model, err := m.svc.DatasetModel(ctx, admin, datasetID)
			if err != nil {
				return err
			}
			col, _ := model.CollectionByName(rec.Collection)
			patch := map[string]any{}
			for k, v := range rec.Data {
				nv, present := cleaned[k]
				if !present {
					if f, ok := col.FieldByName(k); ok && f.Required {
						if f.Type == "string" || f.Type == "text" {
							patch[k] = redactedValue
							continue
						}
						return fmt.Errorf("%w: cannot scrub required field %q without direct storage access", domain.ErrValidation, k)
					}
					patch[k] = nil
				} else if !sameJSON(nv, v) {
					patch[k] = nv
				}
			}
			if len(patch) > 0 {
				if _, err := m.svc.PatchRecord(ctx, admin, datasetID, rec.Collection, rec.ID, patch, rec.Version); err != nil {
					return err
				}
			}
		}
	}
	ids := map[string]bool{rec.ID: true, promotedID(m.profile.Intake.SourceCollection, rec.ID): true}
	if ref := m.profile.Intake.PromotedRefField; ref != "" {
		if v, ok := rec.Data[ref].(string); ok && v != "" {
			ids[v] = true
		}
	}
	for _, id := range extraIDs {
		if id != "" {
			ids[id] = true
		}
	}
	return m.scheduleCopies(ctx, &copyScrub{datasetID: datasetID, ids: ids, policy: p})
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func (m *Module) scheduleCopies(ctx context.Context, c *copyScrub) error {
	w, ok := m.privacy.store.(*PrivacyStore)
	if !ok {
		return nil
	}
	if tx, ok := ctx.Value(privacyTxKey{}).(*privacyTx); ok {
		tx.mu.Lock()
		tx.after = append(tx.after, func(ctx context.Context) error { return w.scrubCopies(ctx, c) })
		tx.mu.Unlock()
		return nil
	}
	return w.scrubCopies(ctx, c)
}

func (w *PrivacyStore) scrubCopies(ctx context.Context, c *copyScrub) error {
	db := w.Store.DB()
	dialect := w.Store.Dialect()
	q := func(s string) string { return sqlstore.Rebind(s, dialect) }
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	type change struct {
		query string
		args  []any
	}
	var changes []change

	read := func(query string, args []any, fn func(*sql.Rows) error) error {
		rows, err := tx.QueryContext(ctx, q(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := fn(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	p := c.policy

	lock := ""
	if dialect.Name() == "postgres" {
		lock = " FOR UPDATE OF j"
	}
	err = read("SELECT j.seq, j.payload_json, COALESCE(s.idem_key, ''), COALESCE(s.last_error, '') FROM fastygo_jobs j LEFT JOIN fastygo_job_state s ON s.seq = j.seq WHERE j.dataset_id = ?"+lock, []any{c.datasetID}, func(rows *sql.Rows) error {
		var seq int64
		var payload, idem, lastErr string
		if err := rows.Scan(&seq, &payload, &idem, &lastErr); err != nil {
			return err
		}
		var v any
		if err := json.Unmarshal([]byte(payload), &v); err != nil {
			v = payload
		}
		related := references(v, c.ids) || p.anyValue(v) || p.containsValue(idem)
		if !related {
			return nil
		}
		cleaned := p.clean(v)
		if !sameJSON(cleaned, v) {
			b, err := json.Marshal(cleaned)
			if err != nil {
				return err
			}
			changes = append(changes, change{"UPDATE fastygo_jobs SET payload_json = ? WHERE seq = ?", []any{string(b), seq}})
		}
		if p.containsValue(idem) {
			// idem_hash stays unchanged, so the event is still deduplicated.
			changes = append(changes, change{"UPDATE fastygo_job_state SET idem_key = ? WHERE seq = ?", []any{hashedKey(idem), seq}})
		}
		if p.containsValue(lastErr) {
			changes = append(changes, change{"UPDATE fastygo_job_state SET last_error = ? WHERE seq = ?", []any{p.redactString(lastErr), seq}})
		}
		return nil
	})
	if err != nil {
		return err
	}

	err = read("SELECT idem_key, record_id FROM fastygo_idempotency WHERE dataset_id = ?", []any{c.datasetID}, func(rows *sql.Rows) error {
		var key, id string
		if err := rows.Scan(&key, &id); err != nil {
			return err
		}
		if strings.HasPrefix(key, scrubbedKeyPrefix) {
			return nil
		}
		if c.ids[id] || p.containsValue(key) {
			changes = append(changes, change{"UPDATE fastygo_idempotency SET idem_key = ? WHERE dataset_id = ? AND idem_key = ?", []any{hashedKey(key), c.datasetID, key}})
		}
		return nil
	})
	if err != nil {
		return err
	}

	err = read("SELECT conflict_json FROM fastygo_sync_conflicts WHERE dataset_id = ?", []any{c.datasetID}, func(rows *sql.Rows) error {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var cf domain.SyncConflict
		if err := json.Unmarshal([]byte(raw), &cf); err != nil {
			return err
		}
		if !c.ids[cf.ID] {
			return nil
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return err
		}
		changed := false
		for _, side := range []string{"local", "remote"} {
			rec, ok := v[side].(map[string]any)
			if !ok {
				continue
			}
			data, ok := rec["data"].(map[string]any)
			if !ok {
				continue
			}
			cleaned := p.clean(data)
			if !sameJSON(cleaned, data) {
				rec["data"] = cleaned
				changed = true
			}
		}
		if changed {
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			changes = append(changes, change{"UPDATE fastygo_sync_conflicts SET conflict_json = ? WHERE dataset_id = ? AND collection = ? AND id = ?",
				[]any{string(b), c.datasetID, cf.Collection, cf.ID}})
		}
		return nil
	})
	if err != nil {
		return err
	}

	for _, ch := range changes {
		if _, err := tx.ExecContext(ctx, q(ch.query), ch.args...); err != nil {
			return fmt.Errorf("scrub intake copies: %w", err)
		}
	}
	return tx.Commit()
}

func (m *Module) getAny(ctx context.Context, datasetID, collection, id string) (domain.Record, error) {
	if m.privacy.store != nil {
		if err := domain.CheckTenantCollection(ctx, datasetID, collection); err != nil {
			return domain.Record{}, err
		}
		return m.privacy.store.GetRecord(ctx, datasetID, collection, id)
	}
	return m.svc.GetRecord(ctx, domain.OfflinePrincipal{}, datasetID, collection, id)
}

func (m *Module) promoted(ctx context.Context, datasetID string, rec domain.Record) (bool, error) {
	in := m.profile.Intake
	if ref := in.PromotedRefField; ref != "" {
		if v, ok := rec.Data[ref]; ok && v != nil && strings.TrimSpace(fmt.Sprint(v)) != "" {
			return true, nil
		}
	}
	if st := in.SourceStatusField; st != "" && fmt.Sprint(rec.Data[st]) == in.PromotedStatusValue {
		return true, nil
	}
	_, err := m.getAny(ctx, datasetID, in.TargetCollection, promotedID(in.SourceCollection, rec.ID))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return false, err
}

func (m *Module) expired(rec domain.Record, now time.Time) bool {
	d := m.IntakeRetention()
	return d > 0 && !rec.CreatedAt.IsZero() && !rec.CreatedAt.After(now.Add(-d))
}

func (m *Module) handleIntakePromote(ctx context.Context, req ports.ActionRequest) (any, error) {
	var out any
	err := m.svc.Atomic(ctx, func(txCtx context.Context) error {
		var in struct {
			IntakeID string
			SourceID string
		}
		var raw map[string]json.RawMessage
		_ = json.Unmarshal(req.Input, &raw)
		_ = json.Unmarshal(raw["intakeId"], &in.IntakeID)
		_ = json.Unmarshal(raw["sourceId"], &in.SourceID)
		id := strings.TrimSpace(in.IntakeID)
		if id == "" {
			id = strings.TrimSpace(in.SourceID)
		}
		if id != "" && m.profile.Intake.SourceCollection != "" {
			if rec, err := m.svc.GetRecord(txCtx, req.Principal, req.DatasetID, m.profile.Intake.SourceCollection, id); err == nil {
				done, err := m.promoted(txCtx, req.DatasetID, rec)
				if err != nil {
					return err
				}
				if !done && m.expired(rec, time.Now().UTC()) {
					return fmt.Errorf("%w: intake retention period has expired", domain.ErrValidation)
				}
			}
		}
		var err error
		out, err = m.promoteIntake(txCtx, req)
		if err != nil {
			return err
		}
		p, err := m.policy(txCtx, req.DatasetID)
		if err != nil {
			return err
		}
		var rec domain.Record
		if m.privacy.store != nil {
			if err := domain.CheckTenantCollection(txCtx, req.DatasetID, m.profile.Intake.SourceCollection); err != nil {
				return err
			}
			rec, err = m.privacy.store.GetRecord(txCtx, req.DatasetID, m.profile.Intake.SourceCollection, id)
		} else {
			rec, err = m.svc.GetRecord(txCtx, req.Principal, req.DatasetID, m.profile.Intake.SourceCollection, id)
		}
		if err != nil {
			return err
		}
		var extra []string
		if res, ok := out.(map[string]any); ok {
			if d, ok := res["dedupeId"].(string); ok {
				extra = append(extra, d)
			}
		}
		return m.scrubRecord(txCtx, req.DatasetID, rec, p, extra...)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// IntakeRetentionResult reports what a maintenance sweep checked.
type IntakeRetentionResult struct {
	Expired  int `json:"expired"`
	Promoted int `json:"promoted"`
}

// ScrubExpiredIntake scrubs un-promoted intake records older than the retention period.
// It also scrubs previously promoted intake and its copies, which covers data promoted
// by earlier versions and cleanups interrupted after a commit.
func (m *Module) ScrubExpiredIntake(ctx context.Context, datasetID string, now time.Time) (IntakeRetentionResult, error) {
	var res IntakeRetentionResult
	in := m.profile.Intake
	if in.SourceCollection == "" {
		return res, nil
	}
	if err := m.ValidateIntakeRetention(); err != nil {
		return res, err
	}
	admin := domain.OfflinePrincipal{}
	model, err := m.svc.DatasetModel(ctx, admin, datasetID)
	if err != nil {
		return res, err
	}
	if _, ok := model.CollectionByName(in.SourceCollection); !ok {
		return res, nil
	}
	ctx = ports.WithDatasets(ctx, datasetID)
	err = m.svc.Atomic(ctx, func(txCtx context.Context) error {
		var rows []domain.Record
		var err error
		if m.privacy.store != nil {
			if err := domain.CheckTenantCollection(txCtx, datasetID, in.SourceCollection); err != nil {
				return err
			}
			rows, err = m.privacy.store.ListRecords(txCtx, datasetID, in.SourceCollection)
		} else {
			rows, err = m.svc.ListRecords(txCtx, admin, datasetID, in.SourceCollection)
		}
		if err != nil {
			return err
		}
		combined, err := m.policy(txCtx, datasetID)
		if err != nil {
			return err
		}
		combinedIDs := map[string]bool{}
		for _, rec := range rows {
			done, err := m.promoted(txCtx, datasetID, rec)
			if err != nil {
				return err
			}
			if !done && !m.expired(rec, now) {
				continue
			}
			p, err := m.policy(txCtx, datasetID)
			if err != nil {
				return err
			}
			p.remember(rec.Data)
			if !sameJSON(p.cleanIntake(rec.Data), rec.Data) {
				if err := m.scrubRecord(txCtx, datasetID, rec, p); err != nil {
					return err
				}
				if done {
					res.Promoted++
				} else {
					res.Expired++
				}
			}
			combinedIDs[rec.ID] = true
			combinedIDs[promotedID(in.SourceCollection, rec.ID)] = true
			if ref := in.PromotedRefField; ref != "" {
				if v, ok := rec.Data[ref].(string); ok && v != "" {
					combinedIDs[v] = true
				}
			}
			combined.addValues(p.values...)
		}
		if len(combinedIDs) > 0 {
			return m.scheduleCopies(txCtx, &copyScrub{datasetID: datasetID, ids: combinedIDs, policy: combined})
		}
		return nil
	})
	return res, err
}

func (m *Module) handleIntakeScrub(ctx context.Context, req ports.ActionRequest) (any, error) {
	return m.ScrubExpiredIntake(ctx, req.DatasetID, time.Now().UTC())
}

// ScrubErasedContact removes an erased contact's personal data from intake records,
// the outbox and idempotency records. data is the erased contact's stored data.
func (m *Module) ScrubErasedContact(ctx context.Context, datasetID, collection, id string, data map[string]any) error {
	in := m.profile.Intake
	contactCollection := in.DedupeCollection
	if contactCollection == "" {
		contactCollection = in.TargetCollection
	}
	if in.SourceCollection == "" || collection != contactCollection {
		return nil
	}
	ctx = ports.WithDatasets(ctx, datasetID)
	return m.svc.Atomic(ctx, func(txCtx context.Context) error {
		base, err := m.policy(txCtx, datasetID)
		if err != nil {
			return err
		}
		base.remember(data)
		var rows []domain.Record
		if m.privacy.store != nil {
			if err := domain.CheckTenantCollection(txCtx, datasetID, in.SourceCollection); err != nil {
				return err
			}
			rows, err = m.privacy.store.ListRecords(txCtx, datasetID, in.SourceCollection)
		} else {
			rows, err = m.svc.ListRecords(txCtx, domain.OfflinePrincipal{}, datasetID, in.SourceCollection)
		}
		if err != nil {
			return err
		}
		all := map[string]bool{id: true}
		for _, rec := range rows {
			targetID := promotedID(in.SourceCollection, rec.ID)
			if ref := in.PromotedRefField; ref != "" {
				if v, ok := rec.Data[ref].(string); ok && v != "" {
					targetID = v
				}
			}
			linked := false
			if in.TargetCollection == contactCollection {
				linked = targetID == id
			} else if in.TargetDedupeRefField != "" {
				target, err := m.getAny(txCtx, datasetID, in.TargetCollection, targetID)
				if err != nil && !errors.Is(err, domain.ErrNotFound) {
					return err
				}
				linked = err == nil && fmt.Sprint(target.Data[in.TargetDedupeRefField]) == id
			}
			if !linked {
				linked = base.matches(rec.Data)
			}
			if !linked {
				continue
			}
			p, err := m.policy(txCtx, datasetID)
			if err != nil {
				return err
			}
			p.addValues(base.values...)
			if err := m.scrubRecord(txCtx, datasetID, rec, p, id); err != nil {
				return err
			}
			base.addValues(p.values...)
			all[rec.ID] = true
			all[targetID] = true
		}
		return m.scheduleCopies(txCtx, &copyScrub{datasetID: datasetID, ids: all, policy: base})
	})
}

func (p *scrubPolicy) matches(data map[string]any) bool {
	for k, v := range data {
		if !p.sensitive(k) {
			continue
		}
		var vals []string
		collectValues(v, &vals)
		for _, a := range vals {
			for _, b := range p.values {
				if strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) {
					return true
				}
			}
		}
	}
	return false
}
