package main

// Claude Code sessions for the Kindle's IA tab. Claude Code keeps one small status file per running
// session, ~/.claude/sessions/<pid>.json, with the session's folder, its state (busy, waiting for you,
// idle) and since when. Desk Buddy reads them every 2 s (read only: nothing in Claude Code's settings
// changes) and sends the list when it changes, and once a minute as a sign of life.
//
// The only thing read from a conversation is its title (the "custom-title" / "ai-title" records at the
// end of the transcript): no prompts, replies or commands leave the PC.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type claudeSession struct {
	ID         string `json:"id"`
	Project    string `json:"project"`
	Title      string `json:"title"`
	Status     string `json:"status"` // busy, waiting, idle
	WaitingFor string `json:"waiting_for"`
	Since      int64  `json:"since"`   // unix seconds: when it got into this state
	Started    int64  `json:"started"` // unix seconds
}

const (
	sessionsEvery = 2 * time.Second
	sessionsAlive = time.Minute // resend unchanged, so the server knows the PC is still there
)

func claudeHome() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(homeDir(), ".claude")
}

func watchClaudeSessions() {
	time.Sleep(8 * time.Second)
	var last []byte
	var sent time.Time
	for {
		c := current()
		if !connected() || c.Paused {
			time.Sleep(5 * time.Second)
			continue
		}
		list := readClaudeSessions(claudeHome(), processAlive)
		sig, _ := json.Marshal(list)
		if !bytes.Equal(sig, last) || time.Since(sent) >= sessionsAlive {
			err := call(quick, "POST", "/api/claude/sessions", map[string]any{"sessions": list}, nil)
			switch {
			case err == nil:
				last, sent = sig, time.Now()
			case strings.Contains(err.Error(), "404"):
				time.Sleep(10 * time.Minute) // a server without the IA tab
				continue
			}
		}
		time.Sleep(sessionsEvery)
	}
}

// readClaudeSessions: the running sessions, the ones waiting for you first, then working, then idle.
// alive says whether the process that wrote a file still runs (and is the same one: Windows reuses PIDs).
func readClaudeSessions(home string, alive func(pid int, procStart string) bool) []claudeSession {
	files, _ := filepath.Glob(filepath.Join(home, "sessions", "*.json"))
	out := []claudeSession{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var r map[string]any
		if json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &r) != nil {
			continue // being written: next pass
		}
		pid := int(num(r["pid"]))
		if pid == 0 || !alive(pid, str(r["procStart"])) {
			continue // ended (or killed and left its file behind)
		}
		cwd := str(r["cwd"])
		project := filepath.Base(strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/"))
		if project == "." || project == "/" || project == "" {
			project = "Claude Code"
		}
		if strings.Contains(strings.ReplaceAll(cwd, `\`, "/"), "/.claude-mem/") {
			continue // a memory plugin's own background sessions
		}
		status := str(r["status"])
		if status != "busy" && status != "waiting" {
			status = "idle"
		}
		since := ms(r["statusUpdatedAt"])
		if since == 0 {
			since = ms(r["updatedAt"])
		}
		if since == 0 {
			if info, err := os.Stat(f); err == nil {
				since = info.ModTime().Unix()
			}
		}
		s := claudeSession{
			ID:         firstNonEmpty(str(r["sessionId"]), strconv.Itoa(pid)),
			Project:    project,
			Status:     status,
			WaitingFor: str(r["waitingFor"]),
			Since:      since,
			Started:    ms(r["startedAt"]),
		}
		if name := str(r["name"]); name != "" && str(r["nameSource"]) != "derived" && name != project {
			s.Title = name
		} else if id := str(r["sessionId"]); id != "" {
			s.Title = claudeTitle(home, cwd, id)
		}
		if len(s.Title) > 120 {
			s.Title = s.Title[:120]
		}
		out = append(out, s)
	}
	rank := map[string]int{"waiting": 0, "busy": 1, "idle": 2}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].Status] != rank[out[j].Status] {
			return rank[out[i].Status] < rank[out[j].Status]
		}
		return out[i].Since > out[j].Since
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

var (
	titleMu    sync.Mutex
	titleCache = map[string]titleEntry{}
	nonAlnum   = regexp.MustCompile(`[^A-Za-z0-9]`)
)

type titleEntry struct {
	size       int64
	mod        time.Time
	custom, ai string
}

// claudeTitle: the chat's title, from the end of its transcript (Claude Code names the folder after
// the working directory with every other character turned into "-"). Only the title records are read.
func claudeTitle(home, cwd, id string) string {
	if strings.ContainsAny(id, `/\.`) {
		return ""
	}
	path := filepath.Join(home, "projects", nonAlnum.ReplaceAllString(cwd, "-"), id+".jsonl")
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	titleMu.Lock()
	e, ok := titleCache[path]
	titleMu.Unlock()
	if ok && e.size == info.Size() && e.mod.Equal(info.ModTime()) {
		return firstNonEmpty(e.custom, e.ai)
	}
	custom, ai := "", ""
	if ok && info.Size() >= e.size && info.Size() > 512<<10 { // a title that scrolled out of the part read stays, while the file only grows
		custom, ai = e.custom, e.ai
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if info.Size() > 512<<10 {
		f.Seek(info.Size()-512<<10, 0)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		line := sc.Bytes()
		isCustom := bytes.Contains(line, []byte(`"custom-title"`))
		if !isCustom && !bytes.Contains(line, []byte(`"ai-title"`)) {
			continue
		}
		var rec struct {
			Type        string `json:"type"`
			CustomTitle string `json:"customTitle"`
			AITitle     string `json:"aiTitle"`
		}
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		switch {
		case rec.Type == "custom-title" && strings.TrimSpace(rec.CustomTitle) != "":
			custom = strings.TrimSpace(rec.CustomTitle)
		case rec.Type == "ai-title" && strings.TrimSpace(rec.AITitle) != "":
			ai = strings.TrimSpace(rec.AITitle)
		}
	}
	titleMu.Lock()
	titleCache[path] = titleEntry{info.Size(), info.ModTime(), custom, ai}
	titleMu.Unlock()
	return firstNonEmpty(custom, ai)
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

// ms: a time Claude Code wrote in milliseconds (or seconds, or an ISO date), as unix seconds.
func ms(v any) int64 {
	if m := expiryMillis(v); m > 0 {
		return m / 1000
	}
	return 0
}
