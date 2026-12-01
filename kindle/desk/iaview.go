package main

// The IA tab: the Claude Code sessions running on the PC, the ones waiting for you first and drawn
// black so they show from across the room, then those working, then those done and waiting for
// your next message; the AI quotas on the right. A dot on the tab's icon says a session waits for
// you, whatever tab is open.
//
// The PC sends the list when it changes (that wakes the Kindle at once) and every minute.

import (
	"image"
	"strings"
)

type AISession struct {
	ID         string `json:"id"`
	Project    string `json:"project"`
	Title      string `json:"title"`
	Status     string `json:"status"` // busy, waiting, idle
	WaitingFor string `json:"waiting_for"`
	Since      int64  `json:"since"`
	Started    int64  `json:"started"`
}

// iaWaiting: how many sessions wait for you, for the dot on the tab (set by render).
var iaWaiting int

func countWaiting(d *Desk) int {
	if d == nil { // nothing from the server yet
		return 0
	}
	n := 0
	for _, s := range d.Sessions {
		if s.Status == "waiting" {
			n++
		}
	}
	return n
}

const (
	iaL, iaR = pad, 640 // the sessions
	iaQL     = 672      // the quotas, to LW-pad
)

func iaView(v *View, d *Desk, st Status) {
	img := v.Img
	top := barH + 2 + pcSwitchH
	now := st.Now.Unix()
	fillRect(img, image.Rect(iaQL-16, top+22, iaQL-14, LH-46), grey4)
	if d.PC != nil {
		quotasAt(img, d.PC.AI, top, now, iaQL, LW-pad)
	} else {
		pcHead(img, iaQL, top+40, "COTAS DE IA")
	}

	pcHead(img, iaL, top+40, "SESSÕES DO CLAUDE CODE")
	ss := d.Sessions
	if n := len(ss); n > 0 {
		s := itoa(n) + " abertas"
		if n == 1 {
			s = "1 aberta"
		}
		drawRight(img, face("ui", 14), iaR, top+40, s, grey2)
	}
	if len(ss) == 0 {
		cy := (top + LH) / 2
		title, sub := "Nenhuma sessão aberta", "Quando você abrir o Claude Code no PC, ela aparece aqui."
		if d.SessionsAt == 0 {
			title, sub = "O PC ainda não enviou sessões", "Abra o Desk Buddy no Windows (a versão com a aba IA)."
		}
		drawCentered(img, face("serifB", 26), (iaL+iaR)/2, cy-20, title, ink)
		for i, l := range wrap(face("ui", 16), sub, iaR-iaL-40, 2) {
			drawCentered(img, face("ui", 16), (iaL+iaR)/2, cy+18+i*24, l, grey2)
		}
		return
	}

	y := top + 62
	const h, gap = 100, 12
	for i, s := range ss {
		if y+h > LH-44 {
			drawText(img, face("ui", 15), iaL, y+18, "+ "+itoa(len(ss)-i)+" sessões", grey2)
			break
		}
		iaCard(img, image.Rect(iaL-4, y, iaR, y+h), s, now)
		y += h + gap
	}
	drawText(img, face("ui", 14), pad, LH-16, "Responda no PC · a tela acorda quando uma sessão espera você", grey3)
}

func iaCard(img *image.Gray, r image.Rectangle, s AISession, now int64) {
	lc, pc, tc := grey2, ink, grey2
	label := "PRONTO · SUA VEZ"
	sub := s.Title
	switch s.Status {
	case "waiting":
		fillRoundRect(img, r, 12, ink)
		lc, pc, tc = grey4, paper, paper
		label = "ESPERANDO VOCÊ"
		sub = waitingText(s.WaitingFor)
		if s.Title != "" {
			sub += " · " + s.Title
		}
	case "busy":
		strokeRoundRect(img, r, 12, 2.5, ink)
		label = "TRABALHANDO"
	default:
		strokeRoundRect(img, r, 12, 1.5, grey3)
		pc = grey2
	}
	if s.Since > 0 && now > s.Since {
		label += " · HÁ " + strings.ToUpper(ago(now-s.Since))
	}
	x := r.Min.X + 20
	w := r.Dx() - 40
	drawSpaced(img, face("uiBold", 13), x, r.Min.Y+28, label, 2, lc)
	pf := face("serifB", 25)
	drawText(img, pf, x, r.Min.Y+62, ellipsize(pf, s.Project, w), pc)
	if sub != "" {
		sf := face("ui", 15)
		drawText(img, sf, x, r.Min.Y+86, ellipsize(sf, sub, w), tc)
	}
	if s.Status == "busy" { // three dots: still going
		for i := 0; i < 3; i++ {
			fillCircle(img, float64(r.Max.X-60+i*16), float64(r.Min.Y+26), 4, ink)
		}
	}
}

// waitingText: what Claude Code is waiting for, in words.
func waitingText(w string) string {
	l := strings.ToLower(w)
	switch {
	case strings.Contains(l, "permission"):
		return "Pedindo permissão"
	case strings.Contains(l, "plan"):
		return "Plano pronto para aprovar"
	case strings.Contains(l, "dialog"), strings.Contains(l, "question"):
		return "Fez uma pergunta"
	case l == "":
		return "Esperando sua resposta"
	}
	return "Esperando: " + w
}

// iaGlyph: the tab's icon, a sparkle.
func iaGlyph(img *image.Gray, cx, cy float64, c uint8) {
	star := func(x, y, r, t float64) {
		line(img, x, y-r, x, y+r, t, c)
		line(img, x-r, y, x+r, y, t, c)
		fillCircle(img, x, y, t*1.2, c)
	}
	star(cx-2, cy+1, 10, 2.4)
	line(img, cx-2-4, cy+1-4, cx-2+4, cy+1+4, 2, c)
	line(img, cx-2+4, cy+1-4, cx-2-4, cy+1+4, 2, c)
	star(cx+8, cy-8, 4.5, 1.8)
}
