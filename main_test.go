package main

import (
	"testing"
	"time"
)

func at(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, kyiv) }

func TestEvaluate(t *testing.T) {
	sched := groupSchedule{
		Today: outageDay{
			Date: "2026-12-03T00:00:00+02:00",
			Slots: []outageSlot{
				{Start: 0, End: 90, Type: "Definite"},
				{Start: 90, End: 420, Type: "NotPlanned"},
				{Start: 420, End: 780, Type: "Definite"},
				{Start: 780, End: 1380, Type: "NotPlanned"},
				{Start: 1380, End: 1440, Type: "NotPlanned"},
			},
		},
		Tomorrow: outageDay{Date: "2026-12-04T00:00:00+02:00", Status: "WaitingForSchedule"},
	}
	tests := []struct {
		name      string
		now       time.Time
		wantState string
		wantNext  time.Time
	}{
		{"start of day", at(3, 0, 0), "Definite", at(3, 1, 30)},
		{"slot end exclusive", at(3, 1, 30), "NotPlanned", at(3, 7, 0)},
		{"second outage", at(3, 8, 0), "Definite", at(3, 13, 0)},
		{"merged adjacent slots, end of published data", at(3, 22, 0), "NotPlanned", time.Time{}},
		{"utc input", time.Date(2026, 12, 3, 6, 0, 0, 0, time.UTC), "Definite", at(3, 13, 0)},
		{"outside published days", at(5, 1, 0), "Unknown", time.Time{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state, next, err := evaluate(sched, tt.now)
			if err != nil {
				t.Fatal(err)
			}
			if state != tt.wantState || !next.Equal(tt.wantNext) {
				t.Fatalf("got %s %v, want %s %v", state, next, tt.wantState, tt.wantNext)
			}
		})
	}
}

func TestEvaluateAcrossMidnight(t *testing.T) {
	sched := groupSchedule{
		Today: outageDay{Date: "2026-12-03T00:00:00+02:00", Slots: []outageSlot{{Start: 1200, End: 1440, Type: "Definite"}}},
		Tomorrow: outageDay{Date: "2026-12-04T00:00:00+02:00", Slots: []outageSlot{
			{Start: 0, End: 120, Type: "Definite"}, {Start: 120, End: 1440, Type: "NotPlanned"}}},
	}
	state, next, err := evaluate(sched, at(3, 21, 0))
	if err != nil || state != "Definite" || !next.Equal(at(4, 2, 0)) {
		t.Fatalf("got %s %v %v", state, next, err)
	}
}

func TestHourlyOutage(t *testing.T) {
	d := outageDay{Slots: []outageSlot{
		{Start: 0, End: 90, Type: "Definite"},
		{Start: 90, End: 420, Type: "NotPlanned"},
		{Start: 420, End: 780, Type: "Definite"},
		{Start: 930, End: 1440, Type: "Definite"},
	}}
	got := hourlyOutage(d)
	want := map[int]float64{0: 1, 1: 0.5, 2: 0, 6: 0, 7: 1, 12: 1, 13: 0, 15: 0.5, 16: 1, 23: 1}
	for h, w := range want {
		if got[h] != w {
			t.Errorf("hour %d: got %v want %v", h, got[h], w)
		}
	}
}
