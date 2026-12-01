package main

// Screen time for the Kindle's Tempo tab, from StayFree (stayfreeapps.com), which already records
// which app is in front and for how long. Its records are a SQLite file, usage.db, with one row per
// stretch of use: the app, when it started and when it ended (no end yet for the one going on).
//
// Read only, and never StayFree's own files: every minute the database and its write-ahead log are
// copied to a temporary folder and read there, so nothing here can lock or change StayFree's data.
// Only a summary goes to the server: minutes per day (7 days), per hour of today and per app today.

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
)

type pcScreen struct {
	Today   float64     `json:"today"`
	Days    []screenDay `json:"days"`
	Apps    []screenApp `json:"apps"`
	Hours   []float64   `json:"hours"`
	Current string      `json:"current"`
	Source  string      `json:"source"`
	Error   string      `json:"error,omitempty"`
	At      int64       `json:"at"`
}

type screenDay struct {
	Date string  `json:"date"`
	Min  float64 `json:"min"`
}

type screenApp struct {
	Name string  `json:"name"`
	Min  float64 `json:"min"`
}

// Windows' own pieces that StayFree sees in front for a moment: not time anyone spent on them.
var screenNoise = map[string]bool{
	"ShellHost": true, "SearchHost": true, "Search": true, "Windows Shell Experience Host": true,
	"StartMenuExperienceHost": true, "LockApp": true, "Windows Default Lock Screen": true,
	"Selecionar um aplicativo": true, "Select an app": true, "Task Switching": true, "Alternância de Tarefas": true,
}

var (
	screenMu   sync.Mutex
	screenSnap *pcScreen
)

func screenNow() *pcScreen {
	screenMu.Lock()
	defer screenMu.Unlock()
	return screenSnap
}

func watchScreenTime() {
	for {
		if db := stayFreeDB(); db != "" {
			s, err := readScreenTime(db, time.Now())
			if err != nil {
				s = &pcScreen{Source: "StayFree", Error: err.Error(), At: time.Now().Unix()}
				if prev := screenNow(); prev != nil && len(prev.Days) > 0 {
					prev.Error = err.Error() // keep the last good numbers
					s = prev
				}
			}
			screenMu.Lock()
			screenSnap = s
			screenMu.Unlock()
		}
		time.Sleep(time.Minute)
	}
}

// stayFreeDB: StayFree's usage.db, from the Microsoft Store install (its data sits in the app's
// package folder) or a regular one; the most recently written if there are several.
func stayFreeDB() string {
	var found []string
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		m, _ := filepath.Glob(filepath.Join(la, "Packages", "*StayFree*", "LocalCache", "Roaming", "StayFree", "usage.db"))
		found = append(found, m...)
	}
	if ad := os.Getenv("APPDATA"); ad != "" {
		found = append(found, filepath.Join(ad, "StayFree", "usage.db"))
	}
	best, bestT := "", time.Time{}
	for _, p := range found {
		t := latestWrite(p)
		if !t.IsZero() && t.After(bestT) {
			best, bestT = p, t
		}
	}
	return best
}

// latestWrite: when the database last changed (its log is written far more often than the file).
func latestWrite(db string) time.Time {
	var t time.Time
	for _, p := range []string{db, db + "-wal"} {
		if info, err := os.Stat(p); err == nil && info.ModTime().After(t) {
			t = info.ModTime()
		}
	}
	return t
}

func readScreenTime(dbPath string, now time.Time) (*pcScreen, error) {
	tmp, err := os.MkdirTemp("", "deskbuddy-stayfree-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	copyDB := filepath.Join(tmp, "usage.db")
	if err := copyFile(dbPath, copyDB); err != nil {
		return nil, fmt.Errorf("não consegui copiar o banco do StayFree")
	}
	copyFile(dbPath+"-wal", copyDB+"-wal") // the newest records are here; SQLite folds them in on open

	db, err := sql.Open("sqlite3", "file:"+filepath.ToSlash(copyDB))
	if err != nil {
		return nil, err
	}
	defer db.Close()

	loc := now.Location()
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	from := day0.AddDate(0, 0, -6)
	nowMs := now.UnixMilli()
	rows, err := db.Query(`select appId, startedAt, endedAt from sessions where coalesce(endedAt, ?) > ? order by startedAt`, nowMs, from.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("o formato do StayFree mudou (%s)", shortErr(err))
	}
	defer rows.Close()
	type span struct {
		app        string
		start, end int64
	}
	var spans []span
	var open *span // the stretch going on: the newest one without an end
	for rows.Next() {
		var app sql.NullString
		var start int64
		var end sql.NullInt64
		if rows.Scan(&app, &start, &end) != nil || !app.Valid {
			continue
		}
		if !end.Valid {
			s := span{app.String, start, nowMs}
			if open == nil || start > open.start {
				open = &s
			}
			continue // an older one left open by a crash is not counted
		}
		spans = append(spans, span{app.String, start, end.Int64})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if open != nil && nowMs-open.start < 12*3600*1000 {
		spans = append(spans, *open)
	}

	s := &pcScreen{Source: "StayFree", At: now.Unix(), Hours: make([]float64, 24)}
	overlap := func(a, b, x, y int64) float64 {
		lo, hi := max(a, x), min(b, y)
		if hi <= lo {
			return 0
		}
		return float64(hi-lo) / 60000
	}
	apps := map[string]float64{}
	for i := 0; i < 7; i++ {
		d0 := from.AddDate(0, 0, i)
		d1 := d0.AddDate(0, 0, 1)
		var m float64
		for _, sp := range spans {
			if !screenNoise[sp.app] {
				m += overlap(sp.start, sp.end, d0.UnixMilli(), d1.UnixMilli())
			}
		}
		s.Days = append(s.Days, screenDay{d0.Format("2006-01-02"), round1(m)})
	}
	t0 := day0.UnixMilli()
	for _, sp := range spans {
		if screenNoise[sp.app] {
			continue
		}
		if m := overlap(sp.start, sp.end, t0, nowMs); m > 0 {
			apps[sp.app] += m
		}
		for h := 0; h < 24; h++ {
			a := day0.Add(time.Duration(h) * time.Hour).UnixMilli()
			s.Hours[h] += overlap(sp.start, sp.end, a, a+3600*1000)
		}
	}
	for h := range s.Hours {
		s.Hours[h] = round1(s.Hours[h])
	}
	s.Today = s.Days[6].Min
	for name, m := range apps {
		s.Apps = append(s.Apps, screenApp{name, round1(m)})
	}
	sort.Slice(s.Apps, func(i, j int) bool { return s.Apps[i].Min > s.Apps[j].Min })
	if len(s.Apps) > 8 {
		s.Apps = s.Apps[:8]
	}
	if open != nil && !screenNoise[open.app] && nowMs-open.start < 12*3600*1000 {
		s.Current = open.app
	}
	return s, nil
}
