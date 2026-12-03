package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// Slot types and day statuses as returned by the Yasno API.
const (
	stateDefinite   = "Definite"
	stateNotPlanned = "NotPlanned"
	stateUnknown    = "Unknown" // no slot covers the current time
)

var (
	outageStates     = []string{stateDefinite, stateNotPlanned, stateUnknown}
	scheduleStatuses = []string{"ScheduleApplies", "WaitingForSchedule", "EmergencyShutdowns"}
)

type metrics struct {
	state          *prometheus.GaugeVec
	scheduleStatus *prometheus.GaugeVec
	nextChange     *prometheus.GaugeVec
	updated        *prometheus.GaugeVec
	hourly         *prometheus.GaugeVec
	fetchErrors    prometheus.Counter
}

func newMetrics(reg prometheus.Registerer) *metrics {
	g := func(name, help string, labels ...string) *prometheus.GaugeVec {
		v := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, labels)
		reg.MustRegister(v)
		return v
	}
	m := &metrics{
		state: g("yasno_outage_state",
			"1 for the current Yasno slot type of the group (Definite, NotPlanned, Unknown), 0 for the others",
			"group", "state"),
		scheduleStatus: g("yasno_schedule_status",
			"1 for the Yasno schedule status of the day (today, tomorrow), 0 for the other statuses",
			"group", "day", "status"),
		nextChange: g("yasno_next_change_timestamp_seconds",
			"Unix time of the next change of the outage state; absent when unknown", "group"),
		updated: g("yasno_schedule_updated_timestamp_seconds",
			"Unix time when Yasno last updated the group schedule", "group"),
		hourly: g("yasno_planned_outage_hour_ratio",
			"Share (0 to 1) of the clock hour (Kyiv time) covered by a Definite outage slot; absent while the day has no schedule",
			"group", "day", "hour"),
		fetchErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "yasno_fetch_errors_total",
			Help: "Number of failed schedule fetches or evaluations",
		}),
	}
	reg.MustRegister(m.fetchErrors)
	return m
}

func oneHot(g *prometheus.GaugeVec, current string, all []string, labels ...string) {
	for _, v := range all {
		val := 0.0
		if v == current {
			val = 1
		}
		g.WithLabelValues(append(append([]string{}, labels...), v)...).Set(val)
	}
}

type outageSlot struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Type  string `json:"type"`
}

type outageDay struct {
	Slots  []outageSlot `json:"slots"`
	Date   string       `json:"date"`
	Status string       `json:"status"`
}

type groupSchedule struct {
	Today     outageDay `json:"today"`
	Tomorrow  outageDay `json:"tomorrow"`
	UpdatedOn string    `json:"updatedOn"`
}

var kyiv = mustLoadLocation("Europe/Kyiv")

func mustLoadLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

type span struct {
	start, end time.Time
	typ        string
	dayEnd     bool // slot ends at 24:00 of its day
}

// spans converts the slots of the given days to absolute time spans, ordered by start.
// Slot offsets are minutes since local midnight in Kyiv.
func spans(days ...outageDay) ([]span, error) {
	var out []span
	for _, d := range days {
		if len(d.Slots) == 0 {
			continue
		}
		if len(d.Date) < 10 {
			return nil, fmt.Errorf("invalid date %q", d.Date)
		}
		day, err := time.ParseInLocation("2006-01-02", d.Date[:10], kyiv)
		if err != nil {
			return nil, fmt.Errorf("parse date %q: %w", d.Date, err)
		}
		y, mo, dd := day.Date()
		for _, s := range d.Slots {
			out = append(out, span{
				start:  time.Date(y, mo, dd, 0, s.Start, 0, 0, kyiv),
				end:    time.Date(y, mo, dd, 0, s.End, 0, 0, kyiv),
				typ:    s.Type,
				dayEnd: s.End >= 1440,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].start.Before(out[j].start) })
	return out, nil
}

// evaluate returns the slot type at now and the time of the next change.
// next is zero when it cannot be determined, for example when the current
// state continues until the end of the last published day.
func evaluate(s groupSchedule, now time.Time) (state string, next time.Time, err error) {
	all, err := spans(s.Today, s.Tomorrow)
	if err != nil {
		return stateUnknown, time.Time{}, err
	}
	for i, sp := range all {
		if now.Before(sp.start) || !now.Before(sp.end) {
			continue
		}
		state = sp.typ
		if state != stateDefinite && state != stateNotPlanned {
			slog.Warn("unknown slot type", "type", sp.typ)
			state = stateUnknown
		}
		end, dayEnd := sp.end, sp.dayEnd
		for _, n := range all[i+1:] {
			if !n.start.Equal(end) || n.typ != sp.typ {
				break
			}
			end, dayEnd = n.end, n.dayEnd
		}
		if dayEnd && end.Equal(all[len(all)-1].end) {
			return state, time.Time{}, nil
		}
		return state, end, nil
	}
	return stateUnknown, time.Time{}, nil
}

// hourlyOutage returns, for each hour of the day, the share of that hour that
// is covered by Definite slots.
func hourlyOutage(d outageDay) [24]float64 {
	var out [24]float64
	for _, sl := range d.Slots {
		if sl.Type != stateDefinite {
			continue
		}
		for h := range out {
			lo, hi := max(sl.Start, h*60), min(sl.End, (h+1)*60)
			if hi > lo {
				out[h] += float64(hi-lo) / 60
			}
		}
	}
	for h := range out {
		out[h] = min(out[h], 1)
	}
	return out
}

type collector struct {
	client *http.Client
	url    string
	groups []string // optional filter; empty means all groups in the response
	m      *metrics
	known  map[string]struct{}
}

func (c *collector) fetch(ctx context.Context) (map[string]groupSchedule, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %s", resp.Status)
	}
	var out map[string]groupSchedule
	if err := json.NewDecoder(io.LimitReader(resp.Body, 10<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return out, nil
}

// collect updates metrics for all groups. On failure the previous values are kept.
func (c *collector) collect(ctx context.Context, now time.Time) {
	data, err := c.fetch(ctx)
	if err != nil {
		c.m.fetchErrors.Inc()
		slog.Error("fetch failed", "error", err)
		return
	}
	keys := c.groups
	if len(keys) == 0 {
		keys = make([]string, 0, len(data))
		for k := range data {
			keys = append(keys, k)
		}
	}
	seen := make(map[string]struct{}, len(keys))
	for _, group := range keys {
		sched, ok := data[group]
		if !ok {
			c.m.fetchErrors.Inc()
			slog.Error("group not in response", "group", group)
			continue
		}
		state, next, err := evaluate(sched, now)
		if err != nil {
			c.m.fetchErrors.Inc()
			slog.Error("evaluate failed", "group", group, "error", err)
			continue
		}
		slog.Debug("group state", "group", group, "state", state, "next_change", next)
		seen[group] = struct{}{}
		oneHot(c.m.state, state, outageStates, group)
		for day, d := range map[string]outageDay{"today": sched.Today, "tomorrow": sched.Tomorrow} {
			if d.Status != "" && !slices.Contains(scheduleStatuses, d.Status) {
				slog.Warn("unknown schedule status", "status", d.Status)
			}
			oneHot(c.m.scheduleStatus, d.Status, scheduleStatuses, group, day)
			if len(d.Slots) == 0 {
				c.m.hourly.DeletePartialMatch(prometheus.Labels{"group": group, "day": day})
				continue
			}
			for h, ratio := range hourlyOutage(d) {
				c.m.hourly.WithLabelValues(group, day, fmt.Sprintf("%02d", h)).Set(ratio)
			}
		}
		if next.IsZero() {
			c.m.nextChange.DeleteLabelValues(group)
		} else {
			c.m.nextChange.WithLabelValues(group).Set(float64(next.Unix()))
		}
		if t, err := time.Parse(time.RFC3339, sched.UpdatedOn); err == nil {
			c.m.updated.WithLabelValues(group).Set(float64(t.Unix()))
		}
	}
	// Drop series of groups that Yasno no longer returns.
	for group := range c.known {
		if _, ok := seen[group]; !ok && len(c.groups) == 0 {
			c.m.forget(group)
		}
	}
	c.known = seen
}

func (m *metrics) forget(group string) {
	match := prometheus.Labels{"group": group}
	m.state.DeletePartialMatch(match)
	m.scheduleStatus.DeletePartialMatch(match)
	m.nextChange.DeletePartialMatch(match)
	m.updated.DeletePartialMatch(match)
	m.hourly.DeletePartialMatch(match)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getenvInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		slog.Warn("invalid value, using default", "key", key, "value", v, "default", def)
		return def
	}
	return n
}

func setupLogging() {
	var lvl slog.Level
	switch strings.ToUpper(os.Getenv("LOG_LEVEL")) {
	case "DEBUG":
		lvl = slog.LevelDebug
	case "WARNING", "WARN":
		lvl = slog.LevelWarn
	case "ERROR":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})))
}

func main() {
	setupLogging()
	port := getenvInt("EXPORTER_PORT", 9090)
	interval := time.Duration(getenvInt("COLLECTING_INTERVAL", 300)) * time.Second
	region := envOr("YASNO_REGION_ID", "25")
	dso := envOr("YASNO_DSO_ID", "902")
	url := envOr("YASNO_API_URL", fmt.Sprintf(
		"https://app.yasno.ua/api/blackout-service/public/shutdowns/regions/%s/dsos/%s/planned-outages", region, dso))
	var groups []string
	for _, g := range strings.Split(os.Getenv("YASNO_GROUPS"), ",") {
		if g = strings.TrimSpace(g); g != "" {
			groups = append(groups, g)
		}
	}

	reg := prometheus.NewRegistry()
	c := &collector{
		client: &http.Client{Timeout: 15 * time.Second},
		url:    url,
		groups: groups,
		m:      newMetrics(reg),
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	srv := &http.Server{Addr: fmt.Sprintf(":%d", port), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server failed", "error", err)
			stop()
		}
	}()
	slog.Info("exporter started", "version", version, "port", port, "interval", interval)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		c.collect(ctx, time.Now())
		select {
		case <-ctx.Done():
			slog.Info("shutting down")
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutdownCtx)
			return
		case <-ticker.C:
		}
	}
}
