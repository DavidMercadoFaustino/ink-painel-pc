package main

import (
	"os"
	"testing"
	"time"
)

// Against a real copy of David's StayFree database (staged for the test, not in the repo).
func TestReadScreenTimeRealDB(t *testing.T) {
	db := os.Getenv("STAYFREE_TEST_DB")
	if db == "" {
		t.Skip("STAYFREE_TEST_DB not set")
	}
	loc := time.FixedZone("BRT", -3*3600)
	now := time.Date(2026, 12, 1, 15, 1, 50, 0, loc)
	s, err := readScreenTime(db, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("today %.0f min, days %v", s.Today, s.Days)
	t.Logf("apps %v", s.Apps)
	t.Logf("current %q, hours %v", s.Current, s.Hours)
	if len(s.Days) != 7 || s.Days[6].Date != "2026-12-01" || len(s.Hours) != 24 {
		t.Fatalf("shape: %+v", s)
	}
	if s.Today < 300 || s.Today > 340 || s.Apps[0].Name != "Google Chrome" {
		t.Errorf("today: %.1f, top %v", s.Today, s.Apps[0])
	}
	var sum float64
	for _, h := range s.Hours {
		sum += h
	}
	if d := sum - s.Today; d > 1 || d < -1 {
		t.Errorf("hours add up to %.1f, today is %.1f", sum, s.Today)
	}
}
