package metricsposthog_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	settings "github.com/jeffersongoncalves/laravel-go-settings"

	ph "github.com/jeffersongoncalves/laravel-go-metrics-posthog"
)

func newApp(t *testing.T) (*laraveltest.Client, *httpclienttest.Fake) {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{settings.New(), ph.New()},
	}, laraveltest.Env(map[string]string{
		"DATABASE_URL":       "sqlite::memory:",
		"APP_KEY":            "base64:YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE=",
		"POSTHOG_PROJECT_ID": "99",
	}), laraveltest.RefreshDatabase)
	return client, httpclienttest.New(client)
}

func posthog() *ph.PostHog {
	return ph.WithSettings(ph.Settings{PersonalAPIKey: "phx_key", ProjectID: "42", Host: "https://us.posthog.com"})
}

func hogql(t *testing.T, req *httpclienttest.Request) (kind, query string) {
	t.Helper()
	var body struct {
		Query struct{ Kind, Query string } `json:"query"`
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		t.Fatal(err)
	}
	return body.Query.Kind, body.Query.Query
}

func TestParsesRows(t *testing.T) {
	var response map[string]any
	if err := json.Unmarshal([]byte(`{"columns": ["label", "visitors", "pageviews"], "results": [["/", 10, "12"], [null, "x", 1.5]]}`), &response); err != nil {
		t.Fatal(err)
	}
	rows := ph.Rows(response)
	if rows[0].Label != "/" || rows[0].Pageviews() != 12 || rows[1].Label != "" {
		t.Errorf("rows = %+v", rows)
	}
	if _, ok := rows[1].Metric("visitors"); ok {
		t.Error("visitors should be empty")
	}
	if v, ok := rows[1].Metric("pageviews"); !ok || v != 1.5 {
		t.Errorf("pageviews = %v", v)
	}
}

func TestAggregateMergesTrafficAndSessions(t *testing.T) {
	client, fake := newApp(t)
	fake.Respond("*", httpclienttest.JSON(map[string]any{"columns": []any{"visitors", "pageviews"}, "results": []any{[]any{5, 9}}}))
	stats, err := posthog().Aggregate(client.Context(), 7)
	if err != nil || stats.Visitors() != 5 || stats.Pageviews() != 9 {
		t.Fatalf("stats = %+v, %v", stats, err)
	}

	sent := fake.Sent()
	if len(sent) != 2 || !strings.HasSuffix(sent[0].URL, "/api/projects/42/query/") || sent[0].Header.Get("Authorization") != "Bearer phx_key" {
		t.Fatalf("sent = %d %s %v", len(sent), sent[0].URL, sent[0].Header)
	}
	if kind, query := hogql(t, sent[0]); kind != "HogQLQuery" || !strings.Contains(query, "INTERVAL 7 DAY") {
		t.Errorf("traffic = %s %s", kind, query)
	}
	if _, query := hogql(t, sent[1]); !strings.Contains(query, "FROM sessions") {
		t.Errorf("sessions = %s", query)
	}
}

func TestBreakdownValidatesAndReportsErrors(t *testing.T) {
	client, fake := newApp(t)
	ctx := client.Context()
	fake.Respond("*", httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
		switch _, query := hogql(t, req); {
		case strings.Contains(query, "5 MINUTE"):
			return httpclienttest.JSON(map[string]any{}).WithStatus(403)
		case query == "SELECT":
			return httpclienttest.JSON(map[string]any{"detail": "bad query"}).WithStatus(400)
		}
		return httpclienttest.JSON(map[string]any{"columns": []any{"label", "visitors", "pageviews"}, "results": []any{[]any{"/blog", 3, 4}}})
	}))

	rows, err := posthog().Pages(ctx, 30, 10)
	if err != nil || rows[0].Label != "/blog" {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	if _, query := hogql(t, fake.Sent()[0]); !strings.Contains(query, "properties.$pathname") || !strings.HasSuffix(query, "LIMIT 10") {
		t.Errorf("query = %s", query)
	}

	var invalid ph.InvalidArgumentError
	if _, err := posthog().Breakdown(ctx, "x; DROP", 30, 10); !errors.As(err, &invalid) {
		t.Errorf("bad property = %v", err)
	}
	if _, err := posthog().Aggregate(ctx, 0); !errors.As(err, &invalid) {
		t.Errorf("zero days = %v", err)
	}
	if _, err := posthog().RealtimeVisitors(ctx); !errors.Is(err, ph.ErrForbidden) {
		t.Errorf("realtime = %v", err)
	}
	if _, err := posthog().Query(ctx, "SELECT"); err == nil || err.Error() != "PostHog API error (400): bad query" {
		t.Errorf("query = %v", err)
	}
	if _, err := ph.WithSettings(ph.Settings{}).Query(ctx, "SELECT 1"); !errors.Is(err, ph.ErrMissingAPIKey) {
		t.Errorf("no key = %v", err)
	}
}

func TestFromSettingsDecryptsTheKeyAndFallsBackToEnv(t *testing.T) {
	client, _ := newApp(t)
	ctx := client.Context()
	if err := settings.Save(ctx, ph.Settings{PersonalAPIKey: "phx_secret"}); err != nil {
		t.Fatal(err)
	}
	stored, err := model.Query[settings.Setting]().WhereEq("name", "personal_api_key").First(ctx)
	if err != nil || strings.Contains(string(stored.Payload.V), "phx_secret") {
		t.Fatalf("stored = %s, %v", stored.Payload.V, err)
	}
	api, err := ph.FromSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := api.Settings(); got != (ph.Settings{PersonalAPIKey: "phx_secret", ProjectID: "99", Host: "https://us.posthog.com"}) {
		t.Errorf("settings = %+v", got)
	}
}
