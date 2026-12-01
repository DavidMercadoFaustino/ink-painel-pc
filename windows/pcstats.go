package main

// The PC tab on the Kindle (painel do PC): every few seconds this PC's numbers go to the server
// (POST /api/pc/stats), which keeps only the newest. While a Kindle shows the tab the server
// answers fast:true and they go every 5 s; otherwise once a minute.
//
//   system      CPU, memory, GPU, disk, network, battery, uptime (pcstats_windows.go)
//   processes   the busiest programs, grouped by name (pcstats_windows.go)
//   AI quotas   Claude Code: its own sign-in (~/.claude/.credentials.json, read only) asks
//               api.anthropic.com/api/oauth/usage every 5 minutes. Codex: the rate limits it
//               writes into its session logs (~/.codex/sessions), no network at all.
//   GitHub      PRs waiting for your review and your open PRs with their CI, through the
//               GitHub CLI (gh) when it is installed and signed in, every 3 minutes.
//
// The Claude token only ever goes to api.anthropic.com; nothing secret goes to the Desk Buddy server.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type pcSnapshot struct {
	At     int64     `json:"at"`
	Host   string    `json:"host"`
	Sys    *pcSys    `json:"sys"`
	Procs  []pcProc  `json:"procs"`
	AI     []pcQuota `json:"ai"`
	GH     *pcGitHub `json:"gh"`
	Screen *pcScreen `json:"screen,omitempty"` // the Tempo tab (screentime.go)
}

type pcSys struct {
	CPU       float64   `json:"cpu"`
	CPUHist   []float64 `json:"cpu_hist"`
	MemUsed   float64   `json:"mem_used"`
	MemTotal  float64   `json:"mem_total"`
	MemHist   []float64 `json:"mem_hist"`
	GPU       float64   `json:"gpu"`
	VRAMUsed  float64   `json:"vram_used"`
	VRAMTotal float64   `json:"vram_total"`
	Disks     []pcDisk  `json:"disks"`
	NetDown   float64   `json:"net_down"`
	NetUp     float64   `json:"net_up"`
	Battery   int       `json:"battery"`
	Charging  bool      `json:"charging"`
	Uptime    int64     `json:"uptime"`
}

type pcDisk struct {
	Name  string  `json:"name"`
	Used  float64 `json:"used"`
	Total float64 `json:"total"`
}

type pcProc struct {
	Name  string  `json:"name"`
	CPU   float64 `json:"cpu"`
	Mem   float64 `json:"mem"`
	Count int     `json:"count"`
}

type pcQuota struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Plan   string    `json:"plan"`
	Limits []pcLimit `json:"limits"`
	Extra  string    `json:"extra,omitempty"`
	Error  string    `json:"error,omitempty"`
	At     int64     `json:"at"`
}

type pcLimit struct {
	Label  string  `json:"label"`
	Pct    float64 `json:"pct"`
	Resets int64   `json:"resets"`
}

type pcGitHub struct {
	User    string `json:"user"`
	Notifs  int    `json:"notifs"`
	Reviews []pcPR `json:"reviews"`
	Mine    []pcPR `json:"mine"`
	Error   string `json:"error,omitempty"`
	At      int64  `json:"at"`
}

type pcPR struct {
	Repo   string `json:"repo"`
	Num    int    `json:"num"`
	Title  string `json:"title"`
	Author string `json:"author,omitempty"`
	CI     string `json:"ci,omitempty"`
	Review string `json:"review,omitempty"`
	Draft  bool   `json:"draft,omitempty"`
}

const (
	pcFastEvery = 5 * time.Second // while a Kindle shows the PC tab
	pcSlowEvery = time.Minute     // otherwise
	pcHistLen   = 60              // samples kept for the small lines (5 min at 5 s)
)

// watchPC: the loop. System numbers every 5 s (cheap, and the small lines need them),
// processes only when they'll be sent, quotas and GitHub on their own slower clocks.
func watchPC() {
	time.Sleep(10 * time.Second) // let the app and its server start first
	host, _ := os.Hostname()
	var cpuHist, memHist []float64
	var lastSent time.Time
	fast := false
	push := func(h []float64, v float64) []float64 {
		h = append(h, round1(v))
		if len(h) > pcHistLen {
			h = h[len(h)-pcHistLen:]
		}
		return h
	}
	go watchQuotas()
	go watchGitHub()
	go watchScreenTime()
	for {
		c := current()
		if !connected() || c.Paused {
			time.Sleep(pcFastEvery)
			continue
		}
		sys := sampleSystem()
		if sys != nil {
			cpuHist = push(cpuHist, sys.CPU)
			if sys.MemTotal > 0 {
				memHist = push(memHist, sys.MemUsed/sys.MemTotal*100)
			}
			sys.CPUHist, sys.MemHist = cpuHist, memHist
		}
		every := pcSlowEvery
		if fast {
			every = pcFastEvery
		}
		if time.Since(lastSent) >= every-time.Second {
			snap := pcSnapshot{At: time.Now().Unix(), Host: host, Sys: sys, Procs: topProcesses(6), AI: quotasNow(), GH: githubNow(), Screen: screenNow()}
			var r struct {
				Fast bool `json:"fast"`
			}
			if err := call(quick, "POST", "/api/pc/stats", snap, &r); err == nil {
				fast = r.Fast
				lastSent = time.Now()
			} else if !strings.Contains(err.Error(), "404") { // an older server without the PC tab: stay quiet
				fast = false
			}
		}
		time.Sleep(pcFastEvery)
	}
}

func round1(v float64) float64 { return float64(int(v*10+0.5)) / 10 }

// ---------- AI quotas ----------

var (
	quotaMu sync.Mutex
	quotas  = map[string]pcQuota{}
)

func quotasNow() []pcQuota {
	quotaMu.Lock()
	defer quotaMu.Unlock()
	var out []pcQuota
	for _, id := range []string{"claude", "codex"} {
		if q, ok := quotas[id]; ok {
			out = append(out, q)
		}
	}
	return out
}

func setQuota(q pcQuota) {
	quotaMu.Lock()
	defer quotaMu.Unlock()
	if prev, ok := quotas[q.ID]; ok && len(q.Limits) == 0 && q.Error != "" {
		// keep the last good numbers, with the error under them
		prev.Error, prev.Plan = q.Error, firstNonEmpty(q.Plan, prev.Plan)
		quotas[q.ID] = prev
		return
	}
	quotas[q.ID] = q
}

func watchQuotas() {
	var claudeNext, codexNext time.Time
	for {
		if time.Now().After(claudeNext) {
			wait := claudeQuota()
			claudeNext = time.Now().Add(wait)
		}
		if time.Now().After(codexNext) {
			codexQuota()
			codexNext = time.Now().Add(time.Minute)
		}
		time.Sleep(10 * time.Second)
	}
}

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// claudeQuota asks Anthropic for this account's Claude Code limits, with Claude Code's own
// sign-in (read only: an expired token is left for Claude Code to renew). It returns when to ask
// again: 5 minutes, or longer when told to slow down.
func claudeQuota() time.Duration {
	login := claudeLogin(readGenericCredential)
	if !login.found {
		return 10 * time.Minute // no Claude Code on this PC: nothing to show, look again later
	}
	q := pcQuota{ID: "claude", Name: "Claude Code", At: time.Now().Unix(), Plan: claudePlan(login.sub, login.tier)}
	if login.token == "" {
		q.Error = "Claude Code sem login de assinatura neste PC"
		if login.readErr != "" {
			q.Error = "Não consegui ler o login do Claude Code (" + login.readErr + ")"
		}
		setQuota(q)
		return 2 * time.Minute // it may log in any minute
	}
	if login.exp > 0 && time.Now().UnixMilli() > login.exp {
		q.Error = "Login expirado: abra o Claude Code para renovar"
		setQuota(q)
		return 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.anthropic.com/api/oauth/usage", nil)
	req.Header.Set("Authorization", "Bearer "+login.token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", userAgent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		q.Error = "Sem conexão com a Anthropic"
		setQuota(q)
		return 5 * time.Minute
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 429 || resp.StatusCode == 503:
		q.Error = "Anthropic pediu para esperar"
		setQuota(q)
		if s := resp.Header.Get("Retry-After"); s != "" {
			var sec int
			if _, err := fmt.Sscan(s, &sec); err == nil && sec > 0 {
				return max(time.Duration(sec)*time.Second, 5*time.Minute)
			}
		}
		return 15 * time.Minute
	case resp.StatusCode == 401:
		q.Error = "Login recusado: abra o Claude Code para renovar"
		setQuota(q)
		return 10 * time.Minute
	case resp.StatusCode != 200:
		q.Error = fmt.Sprintf("Cota indisponível (HTTP %d)", resp.StatusCode)
		setQuota(q)
		return 10 * time.Minute
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	q.Limits, q.Extra = parseClaudeUsage(body)
	if len(q.Limits) == 0 {
		q.Error = "Resposta sem limites"
	}
	setQuota(q)
	return 5 * time.Minute
}

// parseClaudeUsage reads both the newer {limits: [...]} answer and the older
// {five_hour: {...}, seven_day: {...}} one.
func parseClaudeUsage(body []byte) ([]pcLimit, string) {
	var u struct {
		Limits []struct {
			Kind     string   `json:"kind"`
			Percent  *float64 `json:"percent"`
			ResetsAt string   `json:"resets_at"`
			Scope    struct {
				Model struct {
					DisplayName string `json:"display_name"`
				} `json:"model"`
			} `json:"scope"`
		} `json:"limits"`
		FiveHour *struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    string  `json:"resets_at"`
		} `json:"five_hour"`
		SevenDay *struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    string  `json:"resets_at"`
		} `json:"seven_day"`
		SevenDayOpus *struct {
			Utilization float64 `json:"utilization"`
			ResetsAt    string  `json:"resets_at"`
		} `json:"seven_day_opus"`
		Extra *struct {
			Enabled     bool    `json:"is_enabled"`
			Utilization float64 `json:"utilization"`
		} `json:"extra_usage"`
	}
	if json.Unmarshal(body, &u) != nil {
		return nil, ""
	}
	var out []pcLimit
	for _, l := range u.Limits {
		label := l.Kind
		switch l.Kind {
		case "session":
			label = "Sessão de 5 h"
		case "weekly_all":
			label = "Semanal"
		case "weekly_scoped":
			label = "Semanal · " + firstNonEmpty(l.Scope.Model.DisplayName, "modelo")
		}
		pct := 0.0
		if l.Percent != nil {
			pct = *l.Percent
		}
		out = append(out, pcLimit{Label: label, Pct: pct, Resets: isoUnix(l.ResetsAt)})
	}
	if len(out) == 0 {
		if u.FiveHour != nil {
			out = append(out, pcLimit{"Sessão de 5 h", u.FiveHour.Utilization, isoUnix(u.FiveHour.ResetsAt)})
		}
		if u.SevenDay != nil {
			out = append(out, pcLimit{"Semanal", u.SevenDay.Utilization, isoUnix(u.SevenDay.ResetsAt)})
		}
		if u.SevenDayOpus != nil {
			out = append(out, pcLimit{"Semanal · Opus", u.SevenDayOpus.Utilization, isoUnix(u.SevenDayOpus.ResetsAt)})
		}
	}
	extra := ""
	if u.Extra != nil && u.Extra.Enabled {
		extra = fmt.Sprintf("Uso extra ligado · %.0f%%", u.Extra.Utilization)
	}
	return out, extra
}

type claudeLoginInfo struct {
	token, sub, tier string
	exp              int64  // Unix ms, 0 = unknown
	found            bool   // Claude Code's login store exists on this PC
	readErr          string // the file was there but couldn't be read
}

// claudeLogin finds Claude Code's claude.ai login: ~/.claude/.credentials.json (or
// CLAUDE_CONFIG_DIR's), and when that holds no token, Windows Credential Manager, where newer
// Claude Code builds on Windows keep it (the file is then left empty or with only mcpOAuth).
// readCred reads one generic credential (credman_windows.go; tests pass their own).
func claudeLogin(readCred func(string) (string, bool)) claudeLoginInfo {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	custom := dir
	if dir == "" {
		dir = filepath.Join(homeDir(), ".claude")
	}
	var info claudeLoginInfo
	fill := func(o map[string]any) {
		token, _ := o["accessToken"].(string)
		sub, _ := o["subscriptionType"].(string)
		tier, _ := o["rateLimitTier"].(string)
		if token != "" || info.token == "" {
			info.token = token
			info.exp = expiryMillis(o["expiresAt"])
		}
		info.sub = firstNonEmpty(sub, info.sub)
		info.tier = firstNonEmpty(tier, info.tier)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ".credentials.json")); err == nil {
		info.found = true
		if o, err := claudeOAuth(b); err != nil {
			info.readErr = shortErr(err)
		} else {
			fill(o)
		}
	}
	if info.token == "" {
		if js, ok := credManJSON(custom, readCred); ok {
			info.found = true
			if o, err := claudeOAuth([]byte(js)); err == nil {
				info.readErr = ""
				fill(o)
			}
		}
	}
	return info
}

// claudeOAuth: the claudeAiOauth object of a login store, read loosely (expiresAt has been a
// number, a float and an ISO date over time, and one odd field must not hide the token).
func claudeOAuth(b []byte) (map[string]any, error) {
	var raw struct {
		OAuth map[string]any `json:"claudeAiOauth"`
	}
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")) // a BOM, if an editor added one
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	return raw.OAuth, nil
}

// credManJSON: Claude Code's login as it writes it into Credential Manager (through Bun.secrets):
// the generic credential "<service>/claude-code-user", service "Claude Code-credentials" (with
// "-" and the first 8 hex digits of SHA-256 of CLAUDE_CONFIG_DIR when that is set). A value over
// 2400 bytes is base64, split across "#0".."#n-1" beside a "#m" manifest {"n": chunks, "l": length}.
func credManJSON(configDir string, read func(string) (string, bool)) (string, bool) {
	service := "Claude Code-credentials"
	if configDir != "" {
		sum := sha256.Sum256([]byte(configDir))
		service += "-" + hex.EncodeToString(sum[:4])
	}
	target := func(suffix string) string { return service + "/claude-code-user" + suffix }
	m, ok := read(target("#m"))
	if !ok {
		return read(target(""))
	}
	var man struct {
		N int `json:"n"`
		L int `json:"l"`
	}
	if json.Unmarshal([]byte(m), &man) != nil || man.N <= 0 || man.N > 256 {
		return "", false
	}
	var enc strings.Builder
	for i := 0; i < man.N; i++ {
		part, ok := read(target(fmt.Sprintf("#%d", i)))
		if !ok {
			return "", false
		}
		enc.WriteString(part)
	}
	if enc.Len() != man.L {
		return "", false
	}
	dec, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(enc.String(), "="))
	if err != nil {
		return "", false
	}
	return string(dec), true
}

// expiryMillis: expiresAt as Unix milliseconds, whether it came as a number (ms or s) or an ISO date.
func expiryMillis(v any) int64 {
	switch x := v.(type) {
	case float64:
		if x < 1e11 { // seconds
			return int64(x * 1000)
		}
		return int64(x)
	case string:
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t.UnixMilli()
		}
		var n float64
		if _, err := fmt.Sscan(x, &n); err == nil {
			return expiryMillis(n)
		}
	}
	return 0
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 60 {
		s = s[:60] + "…"
	}
	return s
}

func claudePlan(sub, tier string) string {
	t := strings.ToLower(tier)
	switch {
	case strings.Contains(t, "max_20x"):
		return "Max 20x"
	case strings.Contains(t, "max_5x"):
		return "Max 5x"
	}
	switch strings.ToLower(sub) {
	case "max":
		return "Max"
	case "pro":
		return "Pro"
	case "team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	}
	return ""
}

func isoUnix(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// codexQuota reads the newest rate limits Codex wrote into its session logs.
func codexQuota() {
	root := os.Getenv("CODEX_HOME")
	if root == "" {
		root = filepath.Join(homeDir(), ".codex")
	}
	root = filepath.Join(root, "sessions")
	if _, err := os.Stat(root); err != nil {
		return // no Codex on this PC
	}
	type file struct {
		path string
		mod  time.Time
	}
	var files []file
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), ".jsonl") {
			if info, err := d.Info(); err == nil {
				files = append(files, file{p, info.ModTime()})
			}
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	for i, f := range files {
		if i == 5 {
			break
		}
		line := lastLineWith(f.path, `"rate_limits"`)
		if line == nil {
			continue
		}
		if q, ok := parseCodexLimits(line, f.mod); ok {
			setQuota(q)
			return
		}
	}
}

func parseCodexLimits(line []byte, mod time.Time) (pcQuota, bool) {
	type window struct {
		Used     float64  `json:"used_percent"`
		Minutes  int64    `json:"window_minutes"`
		ResetsAt *int64   `json:"resets_at"`
		ResetsIn *float64 `json:"resets_in_seconds"`
	}
	var ev struct {
		Payload struct {
			RL *struct {
				Primary   *window `json:"primary"`
				Secondary *window `json:"secondary"`
				Plan      string  `json:"plan_type"`
			} `json:"rate_limits"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.Payload.RL == nil {
		return pcQuota{}, false
	}
	rl := ev.Payload.RL
	q := pcQuota{ID: "codex", Name: "Codex", At: mod.Unix()}
	if rl.Plan != "" {
		q.Plan = strings.ToUpper(rl.Plan[:1]) + rl.Plan[1:]
	}
	for _, w := range []*window{rl.Primary, rl.Secondary} {
		if w == nil {
			continue
		}
		label := "Limite"
		switch {
		case w.Minutes == 300:
			label = "Sessão de 5 h"
		case w.Minutes == 10080:
			label = "Semanal"
		case w.Minutes >= 1440:
			label = fmt.Sprintf("%d dias", w.Minutes/1440)
		case w.Minutes > 0:
			label = fmt.Sprintf("%d h", w.Minutes/60)
		}
		var resets int64
		if w.ResetsAt != nil {
			resets = *w.ResetsAt
		} else if w.ResetsIn != nil {
			resets = mod.Unix() + int64(*w.ResetsIn)
		}
		q.Limits = append(q.Limits, pcLimit{label, w.Used, resets})
	}
	return q, len(q.Limits) > 0
}

// lastLineWith: the last line of a (possibly big) file that contains needle, from its last 512 kB.
func lastLineWith(path, needle string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > 512<<10 {
		f.Seek(info.Size()-512<<10, io.SeekStart)
	}
	var last []byte
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		if bytes.Contains(sc.Bytes(), []byte(needle)) {
			last = append(last[:0], sc.Bytes()...)
		}
	}
	return last
}

// ---------- GitHub ----------

var (
	ghMu   sync.Mutex
	ghSnap *pcGitHub
)

func githubNow() *pcGitHub {
	ghMu.Lock()
	defer ghMu.Unlock()
	return ghSnap
}

const ghQuery = `query {
  viewer {
    login
    pullRequests(states: OPEN, first: 6, orderBy: {field: UPDATED_AT, direction: DESC}) {
      nodes {
        number title isDraft reviewDecision
        repository { nameWithOwner }
        commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
      }
    }
  }
  search(query: "is:pr is:open archived:false review-requested:@me", type: ISSUE, first: 6) {
    nodes { ... on PullRequest { number title author { login } repository { nameWithOwner } } }
  }
}`

func watchGitHub() {
	for {
		gh, err := exec.LookPath("gh")
		if err != nil {
			time.Sleep(10 * time.Minute) // no GitHub CLI: the tab says how to add it
			continue
		}
		snap, err := fetchGitHub(gh)
		ghMu.Lock()
		if err != nil {
			if ghSnap == nil {
				ghSnap = &pcGitHub{}
			}
			ghSnap.Error = err.Error()
		} else {
			ghSnap = snap
		}
		ghMu.Unlock()
		time.Sleep(3 * time.Minute)
	}
}

func runGh(gh string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, gh, args...)
	hideWindow(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(strings.SplitN(errb.String(), "\n", 2)[0])
		if strings.Contains(strings.ToLower(msg), "auth login") || strings.Contains(strings.ToLower(msg), "not logged") {
			return nil, fmt.Errorf("Faça login no GitHub CLI: gh auth login")
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("gh: %s", msg)
	}
	return out.Bytes(), nil
}

func fetchGitHub(gh string) (*pcGitHub, error) {
	b, err := runGh(gh, "api", "graphql", "-f", "query="+ghQuery)
	if err != nil {
		return nil, err
	}
	snap, err := parseGitHub(b)
	if err != nil {
		return nil, err
	}
	if nb, err := runGh(gh, "api", "notifications?per_page=50"); err == nil {
		var list []json.RawMessage
		if json.Unmarshal(nb, &list) == nil {
			snap.Notifs = len(list)
		}
	}
	return snap, nil
}

func parseGitHub(b []byte) (*pcGitHub, error) {
	var r struct {
		Data struct {
			Viewer struct {
				Login string `json:"login"`
				PRs   struct {
					Nodes []struct {
						Number int    `json:"number"`
						Title  string `json:"title"`
						Draft  bool   `json:"isDraft"`
						Review string `json:"reviewDecision"`
						Repo   struct {
							Name string `json:"nameWithOwner"`
						} `json:"repository"`
						Commits struct {
							Nodes []struct {
								Commit struct {
									Rollup *struct {
										State string `json:"state"`
									} `json:"statusCheckRollup"`
								} `json:"commit"`
							} `json:"nodes"`
						} `json:"commits"`
					} `json:"nodes"`
				} `json:"pullRequests"`
			} `json:"viewer"`
			Search struct {
				Nodes []struct {
					Number int    `json:"number"`
					Title  string `json:"title"`
					Author *struct {
						Login string `json:"login"`
					} `json:"author"`
					Repo *struct {
						Name string `json:"nameWithOwner"`
					} `json:"repository"`
				} `json:"nodes"`
			} `json:"search"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("gh: resposta inesperada")
	}
	if len(r.Errors) > 0 && r.Data.Viewer.Login == "" {
		return nil, fmt.Errorf("gh: %s", r.Errors[0].Message)
	}
	g := &pcGitHub{User: r.Data.Viewer.Login, At: time.Now().Unix(), Reviews: []pcPR{}, Mine: []pcPR{}}
	for _, n := range r.Data.Viewer.PRs.Nodes {
		pr := pcPR{Repo: n.Repo.Name, Num: n.Number, Title: n.Title, Draft: n.Draft, Review: n.Review}
		if len(n.Commits.Nodes) > 0 && n.Commits.Nodes[0].Commit.Rollup != nil {
			pr.CI = n.Commits.Nodes[0].Commit.Rollup.State
		}
		g.Mine = append(g.Mine, pr)
	}
	for _, n := range r.Data.Search.Nodes {
		if n.Number == 0 || n.Repo == nil {
			continue // not a pull request
		}
		pr := pcPR{Repo: n.Repo.Name, Num: n.Number, Title: n.Title}
		if n.Author != nil {
			pr.Author = n.Author.Login
		}
		g.Reviews = append(g.Reviews, pr)
	}
	return g, nil
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
