![Laravel Go Metrics PostHog](banners/laravel-go-metrics-posthog.png)

# Laravel Go Metrics PostHog

[![Release](https://img.shields.io/github/v/release/jeffersongoncalves/laravel-go-metrics-posthog?style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-metrics-posthog/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/jeffersongoncalves/laravel-go-metrics-posthog/tests.yml?branch=main&label=tests&style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-metrics-posthog/actions/workflows/tests.yml)
[![License](https://img.shields.io/github/license/jeffersongoncalves/laravel-go-metrics-posthog?style=flat-square)](LICENSE.md)

[PostHog](https://posthog.com) web analytics for [Laravel for Go](https://go.laravel.com), through HogQL: visitors, visits, pageviews, bounce rate, visit duration, daily timeseries, breakdowns by any event property and realtime visitors. Same shape as the other metrics modules. Only `$pageview` events count as traffic.

The credentials are stored in the database with [laravel-go-settings](https://github.com/jeffersongoncalves/laravel-go-settings), in the same rows as the PHP package (group `metrics-posthog`, personal API key encrypted with your `APP_KEY`).

Go port of [jeffersongoncalves/laravel-metrics-posthog](https://github.com/jeffersongoncalves/laravel-metrics-posthog). Where the PHP package returns `null`/`[]` on failure, every call here returns an `error`.

> Laravel for Go is in beta (0.x). This module follows it and may break with it until 1.0.

## Installation

```bash
go get github.com/jeffersongoncalves/laravel-go-metrics-posthog
```

```go
import (
	settings "github.com/jeffersongoncalves/laravel-go-settings"
	metricsposthog "github.com/jeffersongoncalves/laravel-go-metrics-posthog"
)

laravel.Options{
	Packages: []laravel.Package{settings.New(), metricsposthog.New()},
}
```

## Configuration

| Setting | Env fallback | Default |
|---|---|---|
| `personal_api_key` (encrypted) | `POSTHOG_PERSONAL_API_KEY` | |
| `project_id` | `POSTHOG_PROJECT_ID` | |
| `host` | `POSTHOG_HOST` | `https://us.posthog.com` |

The personal API key (`phx_...`) needs the `query:read` scope. Use `https://eu.posthog.com` for the EU cloud. An empty setting uses its env var, like the PHP settings migration that seeds them from `.env`. Change them with `settings.Save(ctx, metricsposthog.Settings{...})`.

## Usage

```go
posthog, err := metricsposthog.FromSettings(r)

stats, err := posthog.Aggregate(r, 30)
stats.Visitors(); stats.Visits(); stats.Pageviews(); stats.BounceRate(); stats.VisitDuration()

days, err := posthog.Timeseries(r, 30) // labels are Y-m-d
pages, err := posthog.Pages(r, 7, 10)  // []StatsRow
pages[0].Label; pages[0].Visitors()

posthog.Breakdown(r, "$os", 30, 20)
posthog.RealtimeVisitors(r)
posthog.Query(r, "SELECT count() FROM events") // raw HogQL, map[string]any
```

Breakdowns: `Pages`, `Sources`, `Countries`, `Browsers`, `Devices`, or `Breakdown(ctx, property, days, limit)` for any property name (`[$A-Za-z0-9_]`). `metricsposthog.WithSettings(s)` builds a client without the database.

## Errors

`ErrMissingAPIKey`, `ErrMissingProjectID`, `ErrInvalidAPIKey` (401), `ErrForbidden` (403), `ErrRateLimited` (429) (check with `errors.Is`), `*APIError{Status, Message}`, `InvalidArgumentError` (bad property name, days or limit) and wrapped transport errors.

## Testing

```bash
go test ./...
```

## License

The MIT License (MIT). See [LICENSE](LICENSE.md).
