package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadClaudeSessions(t *testing.T) {
	home := t.TempDir()
	sd := filepath.Join(home, "sessions")
	// waiting for a permission, in C:\Users\david\proj\redistricting
	writeFile(t, filepath.Join(sd, "100.json"), `{"pid":100,"procStart":"133900000000000000","sessionId":"aaa-1","cwd":"C:\\Users\\david\\proj\\redistricting","name":"redistricting","nameSource":"derived","status":"waiting","waitingFor":"permission","statusUpdatedAt":1796140000000,"startedAt":1796130000000}`)
	// working, named by the user
	writeFile(t, filepath.Join(sd, "200.json"), `{"pid":200,"sessionId":"bbb-2","cwd":"C:\\dev\\sage","name":"Carga Oracle","nameSource":"user","status":"busy","statusUpdatedAt":1796140100000}`)
	// idle, with an AI title in its transcript
	writeFile(t, filepath.Join(sd, "300.json"), `{"pid":300,"sessionId":"ccc-3","cwd":"C:\\dev\\desk-buddy","status":"idle","updatedAt":1796139000000}`)
	writeFile(t, filepath.Join(home, "projects", "C--dev-desk-buddy", "ccc-3.jsonl"),
		`{"type":"user","message":{"content":"segredo que não pode sair"}}`+"\n"+
			`{"type":"ai-title","aiTitle":"Aba PC no Kindle"}`+"\n"+
			`{"type":"ai-title","aiTitle":"Aba IA no Kindle"}`+"\n")
	// ended: its process is gone
	writeFile(t, filepath.Join(sd, "400.json"), `{"pid":400,"sessionId":"ddd","cwd":"C:\\x","status":"busy"}`)
	// half written
	writeFile(t, filepath.Join(sd, "500.json"), `{"pid":500,"sess`)
	// a memory plugin's background session
	writeFile(t, filepath.Join(sd, "600.json"), `{"pid":600,"cwd":"C:\\Users\\david\\.claude-mem\\observer-sessions\\1","status":"busy"}`)

	alive := func(pid int, _ string) bool { return pid != 400 }
	got := readClaudeSessions(home, alive)
	if len(got) != 3 {
		t.Fatalf("got %d sessions: %+v", len(got), got)
	}
	w, b, i := got[0], got[1], got[2]
	if w.Status != "waiting" || w.Project != "redistricting" || w.WaitingFor != "permission" || w.Since != 1796140000 || w.Started != 1796130000 || w.Title != "" {
		t.Errorf("waiting: %+v", w)
	}
	if b.Status != "busy" || b.Project != "sage" || b.Title != "Carga Oracle" {
		t.Errorf("busy: %+v", b)
	}
	if i.Status != "idle" || i.Project != "desk-buddy" || i.Title != "Aba IA no Kindle" || i.Since != 1796139000 {
		t.Errorf("idle: %+v", i)
	}
	for _, s := range got {
		if strings.Contains(s.Title+s.Project+s.WaitingFor, "segredo") {
			t.Fatal("conversation text must never be read")
		}
	}
	// the title is cached by size and time; a custom title wins over the AI one
	f, _ := os.OpenFile(filepath.Join(home, "projects", "C--dev-desk-buddy", "ccc-3.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"custom-title","customTitle":"Minha sessão"}` + "\n")
	f.Close()
	if got := claudeTitle(home, `C:\dev\desk-buddy`, "ccc-3"); got != "Minha sessão" {
		t.Errorf("custom title: %q", got)
	}
	// an id can't point outside the projects folder
	if got := claudeTitle(home, `C:\dev\desk-buddy`, `..\..\x`); got != "" {
		t.Errorf("path escape: %q", got)
	}
	// no sessions folder: an empty list, not nil (the server wants a list)
	if got := readClaudeSessions(t.TempDir(), alive); got == nil || len(got) != 0 {
		t.Errorf("empty: %#v", got)
	}
}
