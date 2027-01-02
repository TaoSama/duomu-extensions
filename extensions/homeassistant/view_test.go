package main

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMetricDisplayPrecision(t *testing.T) {
	for _, tc := range []struct {
		name, state, registry, want string
	}{
		{"float tail", `{"state":"24.700001"}`, `{}`, "24.7 °C"},
		{"configured zero wins", `{"state":"24.7"}`, `{"display_precision":0,"suggested_display_precision":3}`, "25 °C"},
		{"suggested precision", `{"state":"24.7"}`, `{"suggested_display_precision":3}`, "24.700 °C"},
		{"negative midpoint", `{"state":"-24.5"}`, `{"display_precision":0}`, "-25 °C"},
		{"default negative zero", `{"state":"-0.001"}`, `{}`, "0 °C"},
		{"fixed negative zero", `{"state":"-0.04"}`, `{"display_precision":1}`, "0.0 °C"},
		{"negative zero state", `{"state":"-0"}`, `{}`, "0 °C"},
		{"negative zero state with explicit precision", `{"state":"-0"}`, `{"display_precision":2}`, "0.00 °C"},
		{"default integer scientific notation", `{"state":"1e6"}`, `{}`, "1e+06 °C"},
		{"fixed integer below scientific limit", `{"state":"999999999999999"}`, `{"display_precision":2}`, "999999999999999.00 °C"},
		{"large negative value", `{"state":"-1e15"}`, `{"display_precision":2}`, "-1e+15 °C"},
		{"default fraction above scientific limit", `{"state":"1000000000000000.5"}`, `{}`, "1.0000000000000005e+15 °C"},
		{"maximum precision", `{"state":"24.7"}`, `{"display_precision":12}`, "24.700000000000 °C"},
		{"state precision", `{"state":"-24.700001","attributes":{"display_precision":1}}`, `{}`, "-24.7 °C"},
		{"bad metadata", `{"state":"24.700001","attributes":{"display_precision":"invalid"}}`, `{"display_precision":13}`, "24.7 °C"},
		{"unavailable", `{"state":"unavailable"}`, `{"display_precision":1}`, noData},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state haState
			if err := json.Unmarshal([]byte(tc.state), &state); err != nil {
				t.Fatal(err)
			}
			var registry sensorDisplayOptions
			if err := json.Unmarshal([]byte(tc.registry), &registry); err != nil {
				t.Fatal(err)
			}
			if got := metricValue(metric{Unit: "°C"}, state, registry); got != tc.want {
				t.Fatalf("metric value = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDailyFigureCarriesItsDay(t *testing.T) {
	updated := time.Date(2026, 12, 29, 23, 43, 0, 0, time.UTC)
	for _, tc := range []struct{ name, attributes, detail, line string }{
		{"daily figure", `{"date":"2026-12-28"}`, "数据日期 · 2026-12-28", "（2026-12-28）"},
		{"no day", `{}`, "数据时间 · 2026-12-29T23:43:00Z", "（2026-12-29T23:43:00Z）"},
		{"not a calendar day", `{"date":"2026-02-31"}`, "数据时间 · 2026-12-29T23:43:00Z", "（2026-12-29T23:43:00Z）"},
		{"other text", `{"date":"last week"}`, "数据时间 · 2026-12-29T23:43:00Z", "（2026-12-29T23:43:00Z）"},
		{"other type", `{"date":20261228,"display_precision":1}`, "数据时间 · 2026-12-29T23:43:00Z", "（2026-12-29T23:43:00Z）"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config{metrics: []metric{{ID: fixtureSensor, Label: "用电", Unit: "kWh", Share: true}}}
			state := haState{ID: fixtureSensor, Value: "8.32", Updated: updated}
			if err := json.Unmarshal([]byte(tc.attributes), &state.Attributes); err != nil {
				t.Fatal(err)
			}
			s := &session{config: c, status: wsReady, zone: time.UTC, states: map[string]haState{fixtureSensor: state}}
			if got := s.render().Sections[0].Rows[0].Detail; got != tc.detail {
				t.Fatalf("detail = %q, want %q", got, tc.detail)
			}
			read, rpcErr := s.read("agent")
			if rpcErr != nil || !strings.Contains(read.Markdown, tc.line) || !read.DataAt.Equal(updated) {
				t.Fatalf("read = %+v, %v, want %q", read, rpcErr, tc.line)
			}
		})
	}
}

func TestDayTotalNotInYetIsNoZero(t *testing.T) {
	home, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	// The computer runs on UTC, the home eight hours ahead of it.
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	at := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, home).UTC()
	}
	for _, tc := range []struct {
		name, value, class, date string
		updated                  time.Time
		want                     string
	}{
		{"placeholder the next morning", "0.0", "energy", "2026-12-29", at(12, 30, 7, 0), noData},
		{"first minute of the next day", "0", "energy", "2026-12-29", at(12, 30, 0, 0), noData},
		{"last minute of the next day", "0", "energy", "2026-12-29", at(12, 30, 23, 59), noData},
		{"zero written again a day later", "0.0", "energy", "2026-12-29", at(12, 31, 0, 0), "0 kWh"},
		{"zero of the running day", "0.0", "energy", "2026-12-30", at(12, 30, 7, 0), "0 kWh"},
		{"last minute of the running day", "0.0", "energy", "2026-12-30", at(12, 30, 23, 59), "0 kWh"},
		{"placeholder on New Year's Day", "0.0", "energy", "2026-12-31", at(12, 32, 0, 5), noData},
		{"zero on New Year's Eve", "0.0", "energy", "2026-12-31", at(12, 31, 23, 55), "0 kWh"},
		{"zero written again on January 2", "0.0", "energy", "2026-12-31", at(12, 33, 0, 5), "0 kWh"},
		{"total", "8.32", "energy", "2026-12-29", at(12, 30, 7, 0), "8.32 kWh"},
		{"live meter", "0.0", "energy", "", at(12, 30, 7, 0), "0 kWh"},
		{"no meter", "0.0", "precipitation", "2026-12-29", at(12, 30, 7, 0), "0 kWh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := dailySession(home)
			s.update(dailyState(tc.value, tc.class, tc.date, tc.updated))
			row := s.render().Sections[0].Rows[0]
			if row.Value != tc.want {
				t.Fatalf("value = %q, want %q", row.Value, tc.want)
			}
			wantReading := ""
			if tc.class == "energy" && tc.date != "" {
				wantReading = dailyElectricityReading
			}
			if row.Reading != wantReading {
				t.Fatalf("reading = %q, want %q", row.Reading, wantReading)
			}
			if tc.date != "" && row.Detail != "数据日期 · "+tc.date {
				t.Fatalf("detail = %q", row.Detail)
			}
			missing := tc.want == noData
			read, rpcErr := s.read("snapshot")
			if rpcErr != nil || missing != (read.Markdown == "") || missing != (len(s.trends[fixtureSensor]) == 0) {
				t.Fatalf("snapshot %+v, trend %v, error %v", read, s.trends[fixtureSensor], rpcErr)
			}
			if read, rpcErr = s.read("agent"); rpcErr != nil ||
				missing != strings.Contains(read.Markdown, "用电："+noData+"（"+tc.date+"）") {
				t.Fatalf("agent read %+v, error %v", read, rpcErr)
			}
		})
	}
}

func dailySession(zone *time.Location) *session {
	m := metric{ID: fixtureSensor, Label: "用电", Unit: "kWh", Trend: true, Share: true, Snapshot: true}
	return &session{config: config{metrics: []metric{m}, sensors: map[string]metric{m.ID: m}}, status: wsReady,
		zone: zone, states: map[string]haState{}, trends: map[string][]float64{}}
}

func dailyState(value, class, date string, updated time.Time) haState {
	return haState{ID: fixtureSensor, Value: value, Updated: updated,
		Attributes: stateAttributes{Class: class, Date: dataDay(date)}}
}

func TestConfirmedZeroJoinsTheTrendOnce(t *testing.T) {
	s := dailySession(time.UTC)
	morning := time.Date(2026, 12, 30, 7, 0, 0, 0, time.UTC)
	for _, state := range []haState{
		dailyState("8.32", "energy", "2026-12-28", morning.Add(-time.Hour)),
		dailyState("0.0", "energy", "2026-12-29", morning),
		dailyState("0.0", "energy", "2026-12-29", morning.AddDate(0, 0, 1)),
		dailyState("0.0", "energy", "2026-12-29", morning.AddDate(0, 0, 1).Add(time.Hour)),
	} {
		s.update(state)
	}
	if got := s.trends[fixtureSensor]; !slices.Equal(got, []float64{8.32, 0}) {
		t.Fatalf("trend = %v, want the total and one confirmed zero", got)
	}
}

func TestDaysFollowHomeAssistantTimeZone(t *testing.T) {
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	for _, tc := range []struct{ name, zone, want, wantView string }{
		{"named", "Asia/Shanghai", "Asia/Shanghai", "Asia/Shanghai"},
		{"singapore", "Asia/Singapore", "Asia/Singapore", "Asia/Singapore"},
		{"explicit utc", "UTC", "UTC", "UTC"},
		{"local rejected", "Local", "UTC", ""},
		{"unknown", "Nowhere/Land", "UTC", ""},
		{"none", "", "UTC", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureHA(t)
			f.zone = tc.zone
			s := newSession(t.Context(), fixtureApp(t, new(fixtureHost), f.url).config, fixtureToken)
			t.Cleanup(s.close)
			for range 2 {
				if err := s.baseline(restReady); err != nil {
					t.Fatal(err)
				}
			}
			if s.zone.String() != tc.want || s.zoned != (tc.wantView != "") {
				t.Fatalf("zone = %v (known %v), want %s (view %q)", s.zone, s.zoned, tc.want, tc.wantView)
			}
			v := s.render()
			if v.TimeZone != tc.wantView {
				t.Fatalf("view.TimeZone = %q, want %q", v.TimeZone, tc.wantView)
			}
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			hasField := strings.Contains(string(raw), `"time_zone"`)
			if hasField != (tc.wantView != "") {
				t.Fatalf("serialized time_zone present=%v, want %v: %s", hasField, tc.wantView != "", raw)
			}
		})
	}
}

func TestDailyElectricityReadingEmittedOnlyForDatedEnergySensors(t *testing.T) {
	home, err := time.LoadLocation("Asia/Singapore")
	if err != nil {
		t.Fatal(err)
	}
	local := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = local })
	updated := time.Date(2027, 1, 3, 7, 30, 0, 0, home).UTC()
	c := config{
		metrics: []metric{
			{ID: "sensor.daily_1", Label: "每日用电 1", Unit: "kWh"},
			{ID: "sensor.daily_2", Label: "每日用电 2", Unit: "kWh"},
			{ID: "sensor.daily_unavail", Label: "每日用电 3", Unit: "kWh"},
			{ID: "sensor.live_meter", Label: "累计电量", Unit: "kWh"},
			{ID: "sensor.battery", Label: "电池电量", Unit: "%"},
			{ID: "sensor.rain", Label: "日降雨量", Unit: "mm"},
		},
	}
	s := &session{
		config: c,
		status: wsReady,
		zone:   home,
		zoned:  true,
		states: map[string]haState{
			"sensor.daily_1": {
				ID: "sensor.daily_1", Value: "0.0", Updated: updated,
				Attributes: stateAttributes{Class: "energy", Date: "2027-01-02"},
			},
			"sensor.daily_2": {
				ID: "sensor.daily_2", Value: "8.32", Updated: updated,
				Attributes: stateAttributes{Class: "energy", Date: "2027-01-01"},
			},
			"sensor.daily_unavail": {
				ID: "sensor.daily_unavail", Value: "unavailable", Updated: updated,
				Attributes: stateAttributes{Class: "energy", Date: "2026-12-31"},
			},
			"sensor.live_meter": {
				ID: "sensor.live_meter", Value: "128.5", Updated: updated,
				Attributes: stateAttributes{Class: "energy"},
			},
			"sensor.battery": {
				ID: "sensor.battery", Value: "68", Updated: updated,
				Attributes: stateAttributes{Class: "battery"},
			},
			"sensor.rain": {
				ID: "sensor.rain", Value: "12.5", Updated: updated,
				Attributes: stateAttributes{Class: "precipitation", Date: "2027-01-02"},
			},
		},
	}
	v := s.render()
	if v.TimeZone != "Asia/Singapore" {
		t.Fatalf("view.TimeZone = %q, want Asia/Singapore", v.TimeZone)
	}
	rows := v.Sections[0].Rows
	want := []struct {
		reading, value, detail string
	}{
		{dailyElectricityReading, noData, "数据日期 · 2027-01-02"},
		{dailyElectricityReading, "8.32 kWh", "数据日期 · 2027-01-01"},
		{dailyElectricityReading, noData, "数据日期 · 2026-12-31"},
		{"", "128.5 kWh", "数据时间 · " + updated.Format(time.RFC3339)},
		{"", "68 %", "数据时间 · " + updated.Format(time.RFC3339)},
		{"", "12.5 mm", "数据日期 · 2027-01-02"},
	}
	for i, w := range want {
		if rows[i].Reading != w.reading || rows[i].Value != w.value || rows[i].Detail != w.detail {
			t.Fatalf("row[%d] = %+v, want reading=%q value=%q detail=%q", i, rows[i], w.reading, w.value, w.detail)
		}
	}
}

func TestViewAndSnapshotStayWithinProtocolBudget(t *testing.T) {
	c := config{
		devices: make(map[string]entity),
		sensors: make(map[string]metric),
	}
	base, err := parseBaseURL("")
	if err != nil {
		t.Fatal(err)
	}
	c.base = base
	for i := range maxRows {
		c.metrics = append(c.metrics, metric{ID: fmt.Sprintf("sensor.example_%d", i),
			Label: strings.Repeat("<", 80), Unit: strings.Repeat("&", 20), Snapshot: true, Trend: true})
	}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	s := newSession(t.Context(), c, fixtureToken)
	t.Cleanup(s.close)
	s.status = wsReady
	s.zone, s.zoned = time.UTC, true
	now := time.Now().UTC()
	precision := displayPrecision(1)
	for _, m := range c.metrics {
		s.states[m.ID] = haState{ID: m.ID, Value: "1e200", Updated: now,
			Attributes: stateAttributes{sensorDisplayOptions: sensorDisplayOptions{Display: &precision}, Class: "energy", Date: "2027-01-02"}}
		for i := range maxTrend {
			s.trends[m.ID] = append(s.trends[m.ID], math.MaxFloat64-float64(i)*1e299)
		}
	}
	panel := s.render()
	raw, err := json.Marshal(panel)
	if err != nil || len(raw) > maxView || len(panel.Sections[0].Rows) != maxRows ||
		len(panel.Sections[0].Rows[0].Trend) != maxTrend {
		t.Fatalf("invalid view at limits: %d bytes, error %v", len(raw), err)
	}
	snapshot, rpcErr := s.read("snapshot")
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	raw, err = json.Marshal(snapshot)
	if err != nil || len(raw) > maxRead || snapshot.Markdown == "" || !snapshot.DataAt.Equal(now) ||
		strings.Contains(snapshot.Markdown, "连接状态") {
		t.Fatalf("invalid snapshot at limits: %d bytes, error %v", len(raw), err)
	}
}

func TestAddTrendsSkipsEncodingWithoutEligibleSeries(t *testing.T) {
	s := &session{
		config: config{metrics: []metric{{ID: fixtureSensor}, {ID: fixturePrivate}}},
		trends: map[string][]float64{fixtureSensor: {1}, fixturePrivate: {1, 2}},
	}
	rows := []row{{Value: "1"}, {Value: noData}}
	v := panel(wsReady)
	v.add(section{Title: "指标", Rows: rows})

	allocations := testing.AllocsPerRun(100, func() { v.addTrends(s, rows) })
	if allocations != 0 {
		t.Fatalf("addTrends allocated without an eligible series: %g allocations", allocations)
	}
	if len(rows[0].Trend) != 0 || len(rows[1].Trend) != 0 {
		t.Fatalf("unexpected trends: %+v", rows)
	}
}

func TestAddTrendsAtViewBudgetBoundary(t *testing.T) {
	s := &session{
		config: config{metrics: []metric{{ID: fixtureSensor}}},
		trends: map[string][]float64{fixtureSensor: {1, 2}},
	}
	for _, tc := range []struct {
		name  string
		extra int
	}{
		{"exact fit", 0},
		{"one byte over", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []row{{Kind: "metric", Value: "2"}}
			v := panel(wsReady)
			v.add(section{Title: "指标", Rows: rows})
			base, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			rows[0].Label = strings.Repeat("x", maxView-len(base)-len(`,"trend":[1,2]`)+tc.extra)
			v.addTrends(s, rows)

			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			if hasTrend := len(rows[0].Trend) != 0; hasTrend != (tc.extra == 0) ||
				len(raw) > maxView || (hasTrend && len(raw) != maxView) {
				t.Fatalf("encoded view size = %d, trend = %v", len(raw), rows[0].Trend)
			}
		})
	}
}
