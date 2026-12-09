// Package metricsposthog is PostHog web analytics through HogQL for Laravel for Go, with its
// credentials stored in the database (the personal API key encrypted). Only $pageview events
// count as traffic.
package metricsposthog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/httpclient"

	settings "github.com/jeffersongoncalves/laravel-go-settings"
)

// Settings is the metrics-posthog settings group. Empty values fall back to the POSTHOG_* env
// vars read by the [Package] (the PHP migration seeds them from there).
type Settings struct {
	PersonalAPIKey string `json:"personal_api_key"` // POSTHOG_PERSONAL_API_KEY, phx_... with query:read, stored encrypted
	ProjectID      string `json:"project_id"`       // POSTHOG_PROJECT_ID, numeric
	Host           string `json:"host"`             // POSTHOG_HOST, default https://us.posthog.com
}

func (Settings) Group() string { return "metrics-posthog" }

func (Settings) Defaults() Settings { return Settings{Host: "https://us.posthog.com"} }

func (Settings) Encrypted() []string { return []string{"personal_api_key"} }

var (
	ErrMissingAPIKey    = errors.New("PostHog personal API key is not configured.")
	ErrMissingProjectID = errors.New("PostHog project id is not configured.")
	ErrInvalidAPIKey    = errors.New("PostHog rejected the personal API key. Check the key and the host (US or EU cloud).")                          // HTTP 401
	ErrForbidden        = errors.New("The personal API key cannot query this project. It needs the \"query:read\" scope and access to the project.") // HTTP 403
	ErrRateLimited      = errors.New("PostHog query rate limit exceeded. Try again later.")                                                          // HTTP 429
)

// APIError is any other failed call.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("PostHog API error (%d): %s", e.Status, e.Message)
}

// InvalidArgumentError is a property name, day count or limit rejected before querying.
type InvalidArgumentError string

func (e InvalidArgumentError) Error() string { return string(e) }

// Cast reads a numeric value as PHP casts it: numbers as-is, numeric strings parsed, anything
// else nil.
func Cast(value any) *float64 {
	switch v := value.(type) {
	case float64:
		return &v
	case string:
		if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return &n
		}
	}
	return nil
}

func label(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	data, _ := json.Marshal(value)
	return string(data)
}

func list(value any) []any { l, _ := value.([]any); return l }

func columns(response map[string]any) []string {
	var out []string
	for _, c := range list(response["columns"]) {
		out = append(out, label(c))
	}
	return out
}

func at(values []any, i int) any {
	if i < len(values) {
		return values[i]
	}
	return nil
}

// FirstRow returns the named columns of the first row of a HogQL response (nil = no value).
func FirstRow(response map[string]any) map[string]*float64 {
	results := list(response["results"])
	row := list(at(results, 0))
	out := map[string]*float64{}
	for i, name := range columns(response) {
		out[name] = Cast(at(row, i))
	}
	return out
}

func get(metrics map[string]*float64, name string) (float64, bool) {
	if v := metrics[name]; v != nil {
		return *v, true
	}
	return 0, false
}

func value(metrics map[string]*float64, name string) float64 {
	v, _ := get(metrics, name)
	return v
}

// StatsRow is one breakdown/timeseries row: the first column is the label, the others are
// metrics.
type StatsRow struct {
	Label   string
	Metrics map[string]*float64
}

// Rows returns every row of a HogQL response.
func Rows(response map[string]any) []StatsRow {
	names := columns(response)
	var rows []StatsRow
	for _, result := range list(response["results"]) {
		values, ok := result.([]any)
		if !ok {
			continue
		}
		row := StatsRow{Label: label(at(values, 0)), Metrics: map[string]*float64{}}
		for i := 1; i < len(names); i++ {
			row.Metrics[names[i]] = Cast(at(values, i))
		}
		rows = append(rows, row)
	}
	return rows
}

// Metric returns a metric and whether it has a value.
func (r StatsRow) Metric(name string) (float64, bool) { return get(r.Metrics, name) }
func (r StatsRow) Visitors() int64                    { return int64(value(r.Metrics, "visitors")) }
func (r StatsRow) Pageviews() int64                   { return int64(value(r.Metrics, "pageviews")) }

// AggregateStats are the totals: visitors, pageviews, visits, bounce_rate, visit_duration.
type AggregateStats struct {
	Metrics map[string]*float64
}

// Get returns a metric and whether it has a value.
func (s AggregateStats) Get(metric string) (float64, bool) { return get(s.Metrics, metric) }
func (s AggregateStats) Visitors() int64                   { return int64(value(s.Metrics, "visitors")) }
func (s AggregateStats) Visits() int64                     { return int64(value(s.Metrics, "visits")) }
func (s AggregateStats) Pageviews() int64                  { return int64(value(s.Metrics, "pageviews")) }

// BounceRate is a percentage (0..100).
func (s AggregateStats) BounceRate() float64 { return value(s.Metrics, "bounce_rate") }

// VisitDuration is the average session duration in seconds.
func (s AggregateStats) VisitDuration() float64 { return value(s.Metrics, "visit_duration") }

func positive(n int) error {
	if n < 1 {
		return InvalidArgumentError("Expected a positive number of days/rows.")
	}
	return nil
}

// Package reads the POSTHOG_* env vars, the fallback for empty settings.
type Package struct{ env Settings }

// New returns the package: add it to laravel.Options.Packages, next to settings.New().
func New() *Package { return &Package{} }

// Register reads POSTHOG_PERSONAL_API_KEY, POSTHOG_PROJECT_ID and POSTHOG_HOST.
func (p *Package) Register(app *laravel.Registrar) error {
	env := app.Env()
	p.env = Settings{
		PersonalAPIKey: env.String("POSTHOG_PERSONAL_API_KEY", ""),
		ProjectID:      env.String("POSTHOG_PROJECT_ID", ""),
		Host:           env.String("POSTHOG_HOST", Settings{}.Defaults().Host),
	}
	app.Services(p)
	return nil
}

// PostHog is the HogQL client.
type PostHog struct{ settings Settings }

// WithSettings returns a client for s (for use without the database).
func WithSettings(s Settings) *PostHog { return &PostHog{settings: s} }

// FromSettings returns a client from the stored settings, empty values filled from the
// POSTHOG_* env vars. The [Package] must be registered.
func FromSettings(ctx context.Context) (*PostHog, error) {
	s, err := settings.Get[Settings](ctx)
	if err != nil {
		return nil, err
	}
	env := laravel.ServicesOf[*Package](ctx).env
	for _, f := range []struct{ value, fallback *string }{
		{&s.PersonalAPIKey, &env.PersonalAPIKey}, {&s.ProjectID, &env.ProjectID}, {&s.Host, &env.Host},
	} {
		if *f.value == "" {
			*f.value = *f.fallback
		}
	}
	return WithSettings(s), nil
}

// Settings returns the client's settings.
func (p *PostHog) Settings() Settings { return p.settings }

// Query runs a raw HogQL query: {results, columns, ...}.
func (p *PostHog) Query(ctx context.Context, hogql string) (map[string]any, error) {
	if p.settings.PersonalAPIKey == "" {
		return nil, ErrMissingAPIKey
	}
	if p.settings.ProjectID == "" {
		return nil, ErrMissingProjectID
	}
	endpoint := strings.TrimRight(p.settings.Host, "/") + "/api/projects/" + url.PathEscape(p.settings.ProjectID) + "/query/"
	res, err := httpclient.AcceptJSON().Token(p.settings.PersonalAPIKey).
		JSON(map[string]any{"query": map[string]string{"kind": "HogQLQuery", "query": hogql}}).
		Post(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("PostHog request failed: %w", err)
	}
	switch res.Status {
	case http.StatusUnauthorized:
		return nil, ErrInvalidAPIKey
	case http.StatusForbidden:
		return nil, ErrForbidden
	case http.StatusTooManyRequests:
		return nil, ErrRateLimited
	}
	var data any
	_ = json.Unmarshal(res.Body, &data)
	object, _ := data.(map[string]any)
	if res.Failed() {
		message := res.Text()
		if detail, ok := object["detail"]; ok && detail != nil {
			message = label(detail)
		}
		return nil, &APIError{Status: res.Status, Message: message}
	}
	if object == nil {
		object = map[string]any{}
	}
	return object, nil
}

// Aggregate returns the totals over the last days days.
func (p *PostHog) Aggregate(ctx context.Context, days int) (AggregateStats, error) {
	if err := positive(days); err != nil {
		return AggregateStats{}, err
	}
	traffic, err := p.Query(ctx, fmt.Sprintf("SELECT count(DISTINCT person_id) AS visitors, count() AS pageviews FROM events WHERE event = '$pageview' AND timestamp >= now() - INTERVAL %d DAY", days))
	if err != nil {
		return AggregateStats{}, err
	}
	sessions, err := p.Query(ctx, fmt.Sprintf("SELECT count() AS visits, countIf($is_bounce) * 100 / greatest(count(), 1) AS bounce_rate, ifNull(avg($session_duration), 0) AS visit_duration FROM sessions WHERE $start_timestamp >= now() - INTERVAL %d DAY", days))
	if err != nil {
		return AggregateStats{}, err
	}
	metrics := FirstRow(traffic)
	for key, v := range FirstRow(sessions) {
		if _, ok := metrics[key]; !ok {
			metrics[key] = v
		}
	}
	return AggregateStats{Metrics: metrics}, nil
}

func (p *PostHog) rows(ctx context.Context, hogql string) ([]StatsRow, error) {
	response, err := p.Query(ctx, hogql)
	if err != nil {
		return nil, err
	}
	return Rows(response), nil
}

// Timeseries returns daily buckets over the last days days (including today); labels are Y-m-d.
func (p *PostHog) Timeseries(ctx context.Context, days int) ([]StatsRow, error) {
	if err := positive(days); err != nil {
		return nil, err
	}
	return p.rows(ctx, fmt.Sprintf("SELECT toDate(timestamp) AS day, count(DISTINCT person_id) AS visitors, count() AS pageviews FROM events WHERE event = '$pageview' AND timestamp >= toStartOfDay(now()) - INTERVAL %d DAY GROUP BY day ORDER BY day", days-1))
}

func validProperty(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range []byte(name) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// Breakdown returns the top values of an event property (e.g. $pathname), ordered by visitors.
func (p *PostHog) Breakdown(ctx context.Context, property string, days, limit int) ([]StatsRow, error) {
	if !validProperty(strings.TrimPrefix(property, "$")) {
		return nil, InvalidArgumentError(fmt.Sprintf("Invalid PostHog property name [%s].", property))
	}
	if err := positive(days); err != nil {
		return nil, err
	}
	if err := positive(limit); err != nil {
		return nil, err
	}
	return p.rows(ctx, fmt.Sprintf("SELECT properties.%s AS label, count(DISTINCT person_id) AS visitors, count() AS pageviews FROM events WHERE event = '$pageview' AND timestamp >= now() - INTERVAL %d DAY GROUP BY label ORDER BY visitors DESC LIMIT %d", property, days, limit))
}

func (p *PostHog) Pages(ctx context.Context, days, limit int) ([]StatsRow, error) {
	return p.Breakdown(ctx, "$pathname", days, limit)
}

func (p *PostHog) Sources(ctx context.Context, days, limit int) ([]StatsRow, error) {
	return p.Breakdown(ctx, "$referring_domain", days, limit)
}

func (p *PostHog) Countries(ctx context.Context, days, limit int) ([]StatsRow, error) {
	return p.Breakdown(ctx, "$geoip_country_name", days, limit)
}

func (p *PostHog) Browsers(ctx context.Context, days, limit int) ([]StatsRow, error) {
	return p.Breakdown(ctx, "$browser", days, limit)
}

func (p *PostHog) Devices(ctx context.Context, days, limit int) ([]StatsRow, error) {
	return p.Breakdown(ctx, "$device_type", days, limit)
}

// RealtimeVisitors returns the distinct people with any event in the last 5 minutes.
func (p *PostHog) RealtimeVisitors(ctx context.Context) (int64, error) {
	response, err := p.Query(ctx, "SELECT count(DISTINCT person_id) AS visitors FROM events WHERE timestamp >= now() - INTERVAL 5 MINUTE")
	if err != nil {
		return 0, err
	}
	return int64(value(FirstRow(response), "visitors")), nil
}
