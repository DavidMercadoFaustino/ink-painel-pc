package main

// The PC tab: a PhoneBox-style panel for the Windows PC, drawn for e-ink.
//
//   SISTEMA       CPU, RAM, GPU and disk rings, the last minutes of CPU / RAM as small lines,
//                 network, battery and uptime
//   COTAS DE IA   Claude Code and Codex limits (the 5-hour session and the week) with when they reset
//   PROCESSOS     the busiest programs right now
//   GITHUB        pull requests waiting for your review, and yours with their CI state
//
// Desk Buddy on the PC sends a snapshot (POST /api/pc/stats). While this tab is open the Kindle
// asks with ?pc=1, the server tells the PC, and the PC sends every few seconds; otherwise once a
// minute. Nothing here is drawn faster than e-ink likes: numbers, bars and rings, no animation.

import (
	"fmt"
	"image"
	"math"
	"strings"
	"time"
)

type PCStats struct {
	At     int64     `json:"at"`   // when the PC took this snapshot (unix seconds)
	Host   string    `json:"host"` // the PC's name
	Sys    *PCSys    `json:"sys"`
	Procs  []PCProc  `json:"procs"`
	AI     []PCQuota `json:"ai"`
	GH     *PCGitHub `json:"gh"`
	Screen *PCScreen `json:"screen"` // the Tempo tab (tempoview.go)
}

type PCSys struct {
	CPU       float64   `json:"cpu"`      // %, all cores
	CPUHist   []float64 `json:"cpu_hist"` // oldest first, one per sample
	MemUsed   float64   `json:"mem_used"` // GB
	MemTotal  float64   `json:"mem_total"`
	MemHist   []float64 `json:"mem_hist"` // % used, oldest first
	GPU       float64   `json:"gpu"`      // %, -1 when unknown
	VRAMUsed  float64   `json:"vram_used"`
	VRAMTotal float64   `json:"vram_total"`
	Disks     []PCDisk  `json:"disks"`
	NetDown   float64   `json:"net_down"` // bytes per second
	NetUp     float64   `json:"net_up"`
	Battery   int       `json:"battery"` // %, -1 without a battery
	Charging  bool      `json:"charging"`
	Uptime    int64     `json:"uptime"` // seconds
}

type PCDisk struct {
	Name  string  `json:"name"`  // "C:"
	Used  float64 `json:"used"`  // GB
	Total float64 `json:"total"` // GB
}

type PCProc struct {
	Name  string  `json:"name"`
	CPU   float64 `json:"cpu"` // %, all cores
	Mem   float64 `json:"mem"` // MB
	Count int     `json:"count"`
}

type PCQuota struct {
	ID     string    `json:"id"` // claude, codex
	Name   string    `json:"name"`
	Plan   string    `json:"plan"`
	Limits []PCLimit `json:"limits"`
	Extra  string    `json:"extra"`
	Error  string    `json:"error"`
	At     int64     `json:"at"`
}

type PCLimit struct {
	Label  string  `json:"label"`
	Pct    float64 `json:"pct"`
	Resets int64   `json:"resets"` // unix seconds, 0 = unknown
}

type PCGitHub struct {
	User    string `json:"user"`
	Notifs  int    `json:"notifs"`
	Reviews []PCPR `json:"reviews"` // waiting for my review
	Mine    []PCPR `json:"mine"`    // my open PRs
	Error   string `json:"error"`
	At      int64  `json:"at"`
}

type PCPR struct {
	Repo   string `json:"repo"`
	Num    int    `json:"num"`
	Title  string `json:"title"`
	Author string `json:"author"`
	CI     string `json:"ci"`     // SUCCESS, FAILURE, ERROR, PENDING, EXPECTED, "" (none)
	Review string `json:"review"` // APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED, ""
	Draft  bool   `json:"draft"`
}

// the three columns
const (
	pcC1L, pcC1R = pad, 344
	pcC2L, pcC2R = 374, 682
	pcC3L, pcC3R = 712, LW - pad
)

func pcView(v *View, d *Desk, st Status) {
	img := v.Img
	top := barH + 2 + pcSwitchH
	p := d.PC
	now := st.Now.Unix()
	if p == nil || p.At == 0 {
		pcEmpty(img, top, "Sem dados do PC ainda",
			"Abra o Desk Buddy no Windows (a versão com o painel do PC).", "Os números aparecem aqui em alguns segundos.")
		return
	}
	age := now - p.At
	for _, x := range []int{pcC2L - 15, pcC3L - 15} {
		fillRect(img, image.Rect(x, top+22, x+2, LH-46), grey4)
	}
	pcSystem(img, p.Sys, top)
	y := pcQuotas(img, p.AI, top, now)
	pcProcs(img, p.Procs, y+10)
	pcGitHub(img, p.GH, top, now)

	// footer: which PC, and how fresh this is
	ff := face("ui", 14)
	fy := LH - 16
	host := p.Host
	if host == "" {
		host = "PC"
	}
	fresh := "atualizado agora"
	if age >= 5 {
		fresh = "atualizado há " + ago(age)
	}
	c := grey2
	if age > 120 {
		fresh, c = "sem notícias do PC há "+ago(age)+" (ele está ligado?)", ink
	}
	drawText(img, ff, pad, fy, host+" · "+fresh, c)
}

func pcEmpty(img *image.Gray, top int, title, l1, l2 string) {
	cy := (top + LH) / 2
	drawCentered(img, face("serifB", 30), LW/2, cy-30, title, ink)
	drawCentered(img, face("ui", 18), LW/2, cy+14, l1, grey2)
	drawCentered(img, face("ui", 18), LW/2, cy+42, l2, grey2)
}

func pcHead(img *image.Gray, x, y int, s string) {
	drawSpaced(img, face("uiBold", 14), x, y, s, 2, grey2)
}

// ---------- SISTEMA ----------

func pcSystem(img *image.Gray, s *PCSys, top int) {
	pcHead(img, pcC1L, top+40, "SISTEMA")
	if s == nil {
		drawText(img, face("ui", 16), pcC1L, top+80, "Esperando o PC…", grey2)
		return
	}
	type ring struct {
		label, sub string
		pct        float64 // -1: not known
	}
	memPct := pctOf(s.MemUsed, s.MemTotal)
	disk := ring{"Disco", "", -1}
	if len(s.Disks) > 0 {
		dk := s.Disks[0]
		disk = ring{"Disco " + dk.Name, gb(dk.Used) + " / " + gb(dk.Total), pctOf(dk.Used, dk.Total)}
	}
	gpuSub := ""
	if s.VRAMTotal > 0 {
		gpuSub = gb(s.VRAMUsed) + " / " + gb(s.VRAMTotal)
	} else if s.VRAMUsed > 0 {
		gpuSub = gb(s.VRAMUsed) + " de vídeo"
	}
	rings := []ring{
		{"CPU", "", s.CPU},
		{"RAM", gb(s.MemUsed) + " / " + gb(s.MemTotal), memPct},
		{"GPU", gpuSub, s.GPU},
		disk,
	}
	const r = 54.0
	for i, rg := range rings {
		cx := float64(pcC1L + 74 + (i%2)*170)
		cy := float64(top + 122 + (i/2)*170)
		ringCircle(img, cx, cy, r, 11, grey4)
		val := "–"
		if rg.pct >= 0 {
			arc(img, cx, cy, r-5.5, math.Min(1, rg.pct/100), 11, ink)
			val = itoa(int(math.Round(rg.pct))) + "%"
		}
		vf := face("serifB", 28)
		drawCentered(img, vf, int(cx), int(cy)+capHeight(vf)/2, val, ink)
		drawCentered(img, face("uiBold", 15), int(cx), int(cy+r)+24, rg.label, ink)
		if rg.sub != "" {
			drawCentered(img, face("ui", 13), int(cx), int(cy+r)+42, rg.sub, grey2)
		}
	}

	// the last few minutes, as two small lines
	y := top + 440
	lf := face("ui", 14)
	spark := func(label string, hist []float64, y int) {
		drawText(img, lf, pcC1L, y, label, grey2)
		r := image.Rect(pcC1L+52, y-22, pcC1R, y+6)
		sparkline(img, r, hist)
	}
	spark("CPU", s.CPUHist, y)
	spark("RAM", s.MemHist, y+40)

	bf := face("ui", 16)
	y += 86
	drawText(img, face("uiBold", 15), pcC1L, y, "Rede", ink)
	ay := float64(y - capHeight(bf)/2)
	chevron(img, float64(pcC1L+64), ay, 5, "down", ink)
	x := drawText(img, bf, pcC1L+76, y, rate(s.NetDown), ink)
	chevron(img, float64(x+22), ay, 5, "up", ink)
	drawText(img, bf, x+34, y, rate(s.NetUp), ink)
	y += 30
	if s.Battery >= 0 {
		b := "Bateria " + itoa(s.Battery) + "%"
		if s.Charging {
			b += " · carregando"
		}
		drawText(img, bf, pcC1L, y, b, ink)
		y += 26
	}
	if s.Uptime > 0 {
		drawText(img, face("ui", 14), pcC1L, y, "Ligado há "+ago(s.Uptime), grey2)
	}
}

// sparkline: values 0–100, oldest first, filling r (a light baseline at 0 and a frame at 100).
func sparkline(img *image.Gray, r image.Rectangle, vals []float64) {
	fillRect(img, image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y+1), grey4)
	if len(vals) < 2 {
		return
	}
	w, h := float64(r.Dx()), float64(r.Dy())
	n := len(vals)
	pt := func(i int) (float64, float64) {
		v := math.Max(0, math.Min(100, vals[i]))
		return float64(r.Min.X) + w*float64(i)/float64(n-1), float64(r.Max.Y) - h*v/100
	}
	// a light fill under the line, then the line
	for i := 0; i < n; i++ {
		x, y := pt(i)
		line(img, x, y, x, float64(r.Max.Y), math.Max(1.5, w/float64(n-1)+0.5), grey4)
	}
	px, py := pt(0)
	for i := 1; i < n; i++ {
		x, y := pt(i)
		line(img, px, py, x, y, 2.2, ink)
		px, py = x, y
	}
}

// ---------- COTAS DE IA ----------

func pcQuotas(img *image.Gray, qs []PCQuota, top int, now int64) int {
	return quotasAt(img, qs, top, now, pcC2L, pcC2R)
}

// quotasAt: the AI quota bars in the column x0..x1 (the PC tab's middle column, the IA tab's right one).
func quotasAt(img *image.Gray, qs []PCQuota, top int, now int64, pcC2L, pcC2R int) int {
	pcHead(img, pcC2L, top+40, "COTAS DE IA")
	y := top + 74
	if len(qs) == 0 {
		for _, l := range wrap(face("ui", 15), "Claude Code e Codex não encontrados neste PC.", pcC2R-pcC2L, 2) {
			drawText(img, face("ui", 15), pcC2L, y, l, grey2)
			y += 22
		}
		return y + 16
	}
	nf, pf := face("uiBold", 18), face("ui", 14)
	lf, rf := face("ui", 15), face("ui", 13)
	for _, q := range qs {
		drawText(img, nf, pcC2L, y, q.Name, ink)
		if q.Plan != "" {
			drawRight(img, pf, pcC2R, y, q.Plan, grey2)
		}
		y += 14
		if len(q.Limits) == 0 {
			msg := q.Error
			if msg == "" {
				msg = "Sem dados de cota ainda"
			}
			for _, l := range wrap(rf, msg, pcC2R-pcC2L, 2) {
				y += 20
				drawText(img, rf, pcC2L, y, l, grey2)
			}
			y += 42
			continue
		}
		for i, l := range q.Limits {
			if i == 3 {
				break
			}
			y += 22
			drawText(img, lf, pcC2L, y, l.Label, ink)
			drawRight(img, face("uiBold", 15), pcC2R, y, itoa(int(math.Round(l.Pct)))+"%", ink)
			bar := image.Rect(pcC2L, y+8, pcC2R, y+18)
			fillRoundRect(img, bar, 5, grey4)
			if f := math.Max(0, math.Min(1, l.Pct/100)); f > 0 {
				w := max(10, int(float64(bar.Dx())*f))
				fillRoundRect(img, image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+w, bar.Max.Y), 5, ink)
			}
			y += 18
			if l.Resets > now {
				y += 16
				drawText(img, rf, pcC2L, y, "reinicia em "+ago(l.Resets-now), grey2)
			}
		}
		extra := q.Extra
		if q.Error != "" {
			extra = q.Error
		}
		if extra != "" {
			y += 18
			drawText(img, rf, pcC2L, y, ellipsize(rf, extra, pcC2R-pcC2L), grey2)
		}
		y += 34
	}
	return y
}

// ---------- PROCESSOS ----------

func pcProcs(img *image.Gray, ps []PCProc, y int) {
	if y > LH-120 {
		return // no room left under the quotas
	}
	pcHead(img, pcC2L, y, "PROCESSOS")
	hf := face("ui", 13)
	drawRight(img, hf, pcC2R-88, y, "CPU", grey2)
	drawRight(img, hf, pcC2R, y, "RAM", grey2)
	nf, vf := face("ui", 15), face("uiBold", 15)
	for _, p := range ps {
		y += 27
		if y > LH-40 {
			break
		}
		name := p.Name
		if p.Count > 1 {
			name += " (" + itoa(p.Count) + ")"
		}
		drawText(img, nf, pcC2L, y, ellipsize(nf, name, pcC2R-pcC2L-170), ink)
		drawRight(img, vf, pcC2R-88, y, pct1(p.CPU), ink)
		drawRight(img, nf, pcC2R, y, mb(p.Mem), ink)
	}
}

// ---------- GITHUB ----------

func pcGitHub(img *image.Gray, g *PCGitHub, top int, now int64) {
	pcHead(img, pcC3L, top+40, "GITHUB")
	y := top + 74
	if g == nil {
		for _, l := range wrap(face("ui", 15), "Instale o GitHub CLI (gh) no PC e faça login com gh auth login.", pcC3R-pcC3L, 3) {
			drawText(img, face("ui", 15), pcC3L, y, l, grey2)
			y += 22
		}
		return
	}
	if g.User != "" {
		drawRight(img, face("ui", 14), pcC3R, top+40, "@"+g.User, grey2)
	}
	if g.Error != "" && len(g.Reviews) == 0 && len(g.Mine) == 0 {
		for _, l := range wrap(face("ui", 15), g.Error, pcC3R-pcC3L, 4) {
			drawText(img, face("ui", 15), pcC3L, y, l, grey2)
			y += 22
		}
		return
	}
	// two counts, big
	box := func(x0, x1 int, n int, label string) {
		r := image.Rect(x0, y-22, x1, y+46)
		strokeRoundRect(img, r, 10, 2, ink)
		nf := face("serifB", 30)
		drawCentered(img, nf, (x0+x1)/2, y+12, itoa(n), ink)
		drawCentered(img, face("ui", 13), (x0+x1)/2, y+36, label, grey2)
	}
	mid := (pcC3L + pcC3R) / 2
	box(pcC3L, mid-6, len(g.Reviews), "para revisar")
	box(mid+6, pcC3R, g.Notifs, "notificações")
	y += 86

	tf, sf := face("uiBold", 15), face("ui", 13)
	w := pcC3R - pcC3L
	if len(g.Reviews) > 0 {
		pcHead(img, pcC3L, y, "PARA REVISAR")
		for i, pr := range g.Reviews {
			if i == 3 {
				break
			}
			y += 26
			drawText(img, tf, pcC3L, y, ellipsize(tf, pr.Title, w), ink)
			y += 18
			sub := shortRepo(pr.Repo) + "#" + itoa(pr.Num)
			if pr.Author != "" {
				sub += " · " + pr.Author
			}
			drawText(img, sf, pcC3L, y, ellipsize(sf, sub, w), grey2)
		}
		y += 36
	}
	pcHead(img, pcC3L, y, "MEUS PRS")
	if len(g.Mine) == 0 {
		drawText(img, sf, pcC3L, y+26, "Nenhum PR aberto", grey2)
		return
	}
	for _, pr := range g.Mine {
		if y+46 > LH-36 {
			break
		}
		y += 26
		ciGlyph(img, float64(pcC3L+10), float64(y-6), pr.CI)
		drawText(img, tf, pcC3L+28, y, ellipsize(tf, pr.Title, w-28), ink)
		y += 18
		sub := shortRepo(pr.Repo) + "#" + itoa(pr.Num)
		if s := reviewText(pr); s != "" {
			sub += " · " + s
		}
		drawText(img, sf, pcC3L+28, y, ellipsize(sf, sub, w-28), grey2)
	}
}

// ciGlyph: a filled circle with a tick (passed), a filled circle with a cross (failed),
// a ring with a dot (running), or a small grey ring (no checks).
func ciGlyph(img *image.Gray, cx, cy float64, ci string) {
	switch ci {
	case "SUCCESS":
		fillCircle(img, cx, cy, 9, ink)
		line(img, cx-4.5, cy, cx-1.5, cy+3.5, 2.2, paper)
		line(img, cx-1.5, cy+3.5, cx+4.5, cy-3.5, 2.2, paper)
	case "FAILURE", "ERROR":
		fillCircle(img, cx, cy, 9, ink)
		line(img, cx-3.5, cy-3.5, cx+3.5, cy+3.5, 2.2, paper)
		line(img, cx+3.5, cy-3.5, cx-3.5, cy+3.5, 2.2, paper)
	case "PENDING", "EXPECTED":
		ringCircle(img, cx, cy, 9, 2.2, ink)
		fillCircle(img, cx, cy, 3, ink)
	default:
		ringCircle(img, cx, cy, 7, 1.8, grey3)
	}
}

func reviewText(pr PCPR) string {
	var parts []string
	if pr.Draft {
		parts = append(parts, "rascunho")
	}
	switch pr.Review {
	case "APPROVED":
		parts = append(parts, "aprovado")
	case "CHANGES_REQUESTED":
		parts = append(parts, "mudanças pedidas")
	case "REVIEW_REQUIRED":
		parts = append(parts, "aguardando revisão")
	}
	switch pr.CI {
	case "FAILURE", "ERROR":
		parts = append(parts, "CI falhou")
	case "PENDING", "EXPECTED":
		parts = append(parts, "CI rodando")
	}
	return strings.Join(parts, " · ")
}

// pcGlyph: the tab's icon, a small monitor.
func pcGlyph(img *image.Gray, cx, cy float64, c uint8) {
	r := image.Rect(int(cx)-11, int(cy)-9, int(cx)+11, int(cy)+6)
	strokeRoundRect(img, r, 2, 2, c)
	line(img, cx, cy+6, cx, cy+10, 2, c)
	line(img, cx-6, cy+10.5, cx+6, cy+10.5, 2, c)
}

// ---------- numbers, Brazilian style (decimal comma) ----------

func comma(s string) string { return strings.Replace(s, ".", ",", 1) }

func pctOf(used, total float64) float64 {
	if total <= 0 {
		return -1
	}
	return used / total * 100
}

func gb(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f GB", v)
	}
	return comma(fmt.Sprintf("%.1f GB", v))
}

func mb(v float64) string {
	if v >= 1024 {
		return comma(fmt.Sprintf("%.1f GB", v/1024))
	}
	return fmt.Sprintf("%.0f MB", v)
}

func pct1(v float64) string {
	if v < 10 {
		return comma(fmt.Sprintf("%.1f%%", v))
	}
	return fmt.Sprintf("%.0f%%", v)
}

func rate(bps float64) string {
	switch {
	case bps >= 1<<20:
		return comma(fmt.Sprintf("%.1f MB/s", bps/(1<<20)))
	case bps >= 1<<10:
		return fmt.Sprintf("%.0f kB/s", bps/(1<<10))
	default:
		return fmt.Sprintf("%.0f B/s", bps)
	}
}

// ago: a length of time in words ("8 s", "12 min", "2 h 10 min", "3 d 4 h").
func ago(sec int64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", sec)
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 24*time.Hour:
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m == 0 {
			return fmt.Sprintf("%d h", h)
		}
		return fmt.Sprintf("%d h %d min", h, m)
	default:
		days := int(d.Hours()) / 24
		h := int(d.Hours()) % 24
		if h == 0 {
			return fmt.Sprintf("%d d", days)
		}
		return fmt.Sprintf("%d d %d h", days, h)
	}
}

// shortRepo: "owner/name" → "name" (the owner is usually you).
func shortRepo(r string) string {
	if i := strings.LastIndex(r, "/"); i >= 0 {
		return r[i+1:]
	}
	return r
}

// ---------- the PC tab's three pages ----------

// pcSwitchH: how far the pages start lower, for the page switch over them.
const pcSwitchH = 32

func isPCPage(tab string) bool { return tab == "pc" || tab == "ia" || tab == "tempo" }

// pcPages: Sistema · IA · Tempo, a segmented switch at the top of the PC tab (a dot on IA while a
// Claude Code session waits for you). Two-finger swipes go through the pages too.
func pcPages(v *View, ui *UI) {
	img := v.Img
	pages := []struct{ id, name string }{{"pc", "Sistema"}, {"ia", "IA"}, {"tempo", "Tempo"}}
	const cw, h = 150, 38
	x0 := (LW - cw*len(pages)) / 2
	seg := image.Rect(x0, barH+12, x0+cw*len(pages), barH+12+h)
	strokeRoundRect(img, seg, h/2, 2, ink)
	f := face("uiBold", 16)
	for i, p := range pages {
		cell := image.Rect(seg.Min.X+i*cw, seg.Min.Y, seg.Min.X+(i+1)*cw, seg.Max.Y)
		c := ink
		if ui.Tab == p.id {
			fillRoundRect(img, seg, h/2, ink, cell)
			c = paper
		} else if i > 0 && ui.Tab != pages[i-1].id {
			fillRect(img, image.Rect(cell.Min.X-1, cell.Min.Y+8, cell.Min.X+1, cell.Max.Y-8), grey3)
		}
		cx := (cell.Min.X + cell.Max.X) / 2
		drawCentered(img, f, cx, cell.Min.Y+h/2+capHeight(f)/2, p.name, c)
		if p.id == "ia" && iaWaiting > 0 {
			dx := float64(cx + textW(f, p.name)/2 + 10)
			fillCircle(img, dx, float64(cell.Min.Y+h/2-6), 5, c)
		}
		v.add(Target{R: image.Rect(cell.Min.X, barH+2, cell.Max.X, seg.Max.Y+8), Show: cell, Act: "tab", Arg: p.id})
	}
}
