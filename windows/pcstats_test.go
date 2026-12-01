package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseClaudeUsageNew(t *testing.T) {
	body := []byte(`{"limits":[
		{"kind":"session","percent":42.5,"resets_at":"2026-12-01T15:00:00Z"},
		{"kind":"weekly_all","percent":67,"resets_at":"2026-12-04T10:00:00.123Z"},
		{"kind":"weekly_scoped","percent":23,"resets_at":"2026-12-04T10:00:00Z","scope":{"model":{"display_name":"Opus"}}}],
		"extra_usage":{"is_enabled":true,"utilization":12}}`)
	ls, extra := parseClaudeUsage(body)
	if len(ls) != 3 {
		t.Fatalf("got %d limits", len(ls))
	}
	if ls[0].Label != "Sessão de 5 h" || ls[0].Pct != 42.5 || ls[0].Resets != time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC).Unix() {
		t.Errorf("session: %+v", ls[0])
	}
	if ls[1].Label != "Semanal" || ls[1].Resets == 0 {
		t.Errorf("weekly: %+v", ls[1])
	}
	if ls[2].Label != "Semanal · Opus" {
		t.Errorf("scoped: %+v", ls[2])
	}
	if extra != "Uso extra ligado · 12%" {
		t.Errorf("extra: %q", extra)
	}
}

func TestParseClaudeUsageLegacy(t *testing.T) {
	ls, extra := parseClaudeUsage([]byte(`{"five_hour":{"utilization":10,"resets_at":"2026-12-01T15:00:00Z"},"seven_day":{"utilization":55,"resets_at":null}}`))
	if len(ls) != 2 || ls[0].Label != "Sessão de 5 h" || ls[1].Pct != 55 || ls[1].Resets != 0 || extra != "" {
		t.Fatalf("legacy: %+v %q", ls, extra)
	}
	if ls, _ := parseClaudeUsage([]byte(`not json`)); ls != nil {
		t.Fatal("bad json should give nothing")
	}
}

func TestClaudePlan(t *testing.T) {
	for _, c := range [][3]string{{"max", "default_claude_max_5x", "Max 5x"}, {"max", "default_claude_max_20x", "Max 20x"}, {"pro", "", "Pro"}, {"", "", ""}} {
		if got := claudePlan(c[0], c[1]); got != c[2] {
			t.Errorf("claudePlan(%q,%q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestParseCodexLimits(t *testing.T) {
	mod := time.Unix(1_800_000_000, 0)
	line := []byte(`{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"plan_type":"plus",
		"primary":{"used_percent":12.5,"window_minutes":300,"resets_in_seconds":3600},
		"secondary":{"used_percent":31,"window_minutes":10080,"resets_at":1800400000}}}}`)
	q, ok := parseCodexLimits(line, mod)
	if !ok || q.Plan != "Plus" || len(q.Limits) != 2 {
		t.Fatalf("codex: %+v %v", q, ok)
	}
	if q.Limits[0].Label != "Sessão de 5 h" || q.Limits[0].Resets != 1_800_003_600 || q.Limits[0].Pct != 12.5 {
		t.Errorf("primary: %+v", q.Limits[0])
	}
	if q.Limits[1].Label != "Semanal" || q.Limits[1].Resets != 1_800_400_000 {
		t.Errorf("secondary: %+v", q.Limits[1])
	}
	if _, ok := parseCodexLimits([]byte(`{"payload":{}}`), mod); ok {
		t.Error("no rate_limits should not parse")
	}
}

func TestParseGitHub(t *testing.T) {
	b := []byte(`{"data":{"viewer":{"login":"david","pullRequests":{"nodes":[
		{"number":31,"title":"SMC","isDraft":false,"reviewDecision":"APPROVED","repository":{"nameWithOwner":"david/redistricting"},
		 "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"SUCCESS"}}}]}},
		{"number":2,"title":"sem CI","isDraft":true,"reviewDecision":null,"repository":{"nameWithOwner":"david/x"},
		 "commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}]}},
		"search":{"nodes":[{"number":142,"title":"Ajusta","author":{"login":"gibson"},"repository":{"nameWithOwner":"camara/painel"}},{}]}}}`)
	g, err := parseGitHub(b)
	if err != nil {
		t.Fatal(err)
	}
	if g.User != "david" || len(g.Mine) != 2 || g.Mine[0].CI != "SUCCESS" || g.Mine[1].CI != "" || !g.Mine[1].Draft {
		t.Errorf("mine: %+v", g.Mine)
	}
	if len(g.Reviews) != 1 || g.Reviews[0].Author != "gibson" || g.Reviews[0].Num != 142 {
		t.Errorf("reviews: %+v", g.Reviews)
	}
	if _, err := parseGitHub([]byte(`{"errors":[{"message":"Bad credentials"}]}`)); err == nil {
		t.Error("errors without data should fail")
	}
}

func TestSetQuotaKeepsLastGood(t *testing.T) {
	quotas = map[string]pcQuota{}
	setQuota(pcQuota{ID: "claude", Name: "Claude Code", Plan: "Max", Limits: []pcLimit{{"Semanal", 50, 0}}})
	setQuota(pcQuota{ID: "claude", Name: "Claude Code", Error: "Sem conexão"})
	q := quotasNow()
	if len(q) != 1 || len(q[0].Limits) != 1 || q[0].Error != "Sem conexão" || q[0].Plan != "Max" {
		t.Fatalf("kept: %+v", q)
	}
}

func TestExpiryMillis(t *testing.T) {
	for _, c := range []struct {
		in   any
		want int64
	}{{1796140000000.0, 1796140000000}, {1796140000.0, 1796140000000}, {"1796140000000", 1796140000000},
		{"2026-12-01T12:00:00Z", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli()}, {nil, 0}, {true, 0}} {
		if got := expiryMillis(c.in); got != c.want {
			t.Errorf("expiryMillis(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestClaudeQuotaReadsCredentials(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	write := func(s string) {
		os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(s), 0o600)
	}
	quotas = map[string]pcQuota{}
	// expired, with expiresAt written as a float and extra fields (scopes): must read the token
	write(`{"claudeAiOauth":{"accessToken":"sk-ant-oat01-x","refreshToken":"r","expiresAt":1.7e12,"scopes":["user:inference"],"subscriptionType":"pro","rateLimitTier":null}}`)
	claudeQuota()
	if q := quotasNow(); len(q) != 1 || q[0].Error != "Login expirado: abra o Claude Code para renovar" || q[0].Plan != "Pro" {
		t.Fatalf("expired: %+v", q)
	}
	quotas = map[string]pcQuota{}
	write("\xef\xbb\xbf{\"claudeAiOauth\":{\"refreshToken\":\"r\"}}")
	claudeQuota()
	if q := quotasNow(); len(q) != 1 || q[0].Error != "Claude Code sem login de assinatura neste PC" {
		t.Fatalf("no token: %+v", q)
	}
}

// David's PC: the file keeps the fields with empty tokens, the real login is in Credential Manager.
func TestClaudeLoginFromCredentialManager(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"),
		[]byte(`{"claudeAiOauth":{"accessToken":"","refreshToken":"","expiresAt":0,"scopes":[],"subscriptionType":"pro","rateLimitTier":"default_claude_ai"}}`), 0o600)
	store := map[string]string{
		"Claude Code-credentials/claude-code-user": `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-real","expiresAt":4102444800000,"subscriptionType":"pro"},"mcpOAuth":{}}`,
	}
	read := func(k string) (string, bool) { v, ok := store[k]; return v, ok }
	l := claudeLogin(read)
	if !l.found || l.token != "sk-ant-oat01-real" || l.exp != 4102444800000 || l.sub != "pro" {
		t.Fatalf("login: %+v", l)
	}
	// nothing in Credential Manager either: found, but no token
	l = claudeLogin(func(string) (string, bool) { return "", false })
	if !l.found || l.token != "" || l.sub != "pro" {
		t.Fatalf("empty: %+v", l)
	}
	// no file at all, login only in Credential Manager
	os.Remove(filepath.Join(home, ".claude", ".credentials.json"))
	if l = claudeLogin(read); !l.found || l.token != "sk-ant-oat01-real" {
		t.Fatalf("credman only: %+v", l)
	}
	// neither: Claude Code isn't on this PC
	if l = claudeLogin(func(string) (string, bool) { return "", false }); l.found {
		t.Fatalf("none: %+v", l)
	}
}

func TestCredManJSONChunks(t *testing.T) {
	big := `{"claudeAiOauth":{"accessToken":"t"},"pad":"` + strings.Repeat("x", 3000) + `"}`
	enc := base64.StdEncoding.EncodeToString([]byte(big))
	sum := sha256.Sum256([]byte(`D:\claude`))
	service := "Claude Code-credentials-" + hex.EncodeToString(sum[:4])
	store := map[string]string{}
	n := 0
	for i := 0; i < len(enc); i += 2400 {
		store[fmt.Sprintf("%s/claude-code-user#%d", service, n)] = enc[i:min(i+2400, len(enc))]
		n++
	}
	store[service+"/claude-code-user#m"] = fmt.Sprintf(`{"n":%d,"l":%d}`, n, len(enc))
	read := func(k string) (string, bool) { v, ok := store[k]; return v, ok }
	if got, ok := credManJSON(`D:\claude`, read); !ok || got != big {
		t.Fatalf("chunks: ok=%v len=%d", ok, len(got))
	}
	if _, ok := credManJSON("", read); ok {
		t.Fatal("the default entry is a different one")
	}
	store[service+"/claude-code-user#m"] = fmt.Sprintf(`{"n":%d,"l":%d}`, n, len(enc)+1)
	if _, ok := credManJSON(`D:\claude`, read); ok {
		t.Fatal("a wrong length must not pass")
	}
}
