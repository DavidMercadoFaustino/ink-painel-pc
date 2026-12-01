package main

// The Tempo tab: screen time on the PC, from StayFree's own records (the PC reads them, read only,
// and sends a summary with its other numbers). Today's total against yesterday and the week, the
// hours of the day, the last seven days and the apps of today.

import (
	"image"
	"math"
	"strings"
	"time"
)

type PCScreen struct {
	Today   float64     `json:"today"` // minutes
	Days    []ScreenDay `json:"days"`  // the last 7, oldest first, today last
	Apps    []ScreenApp `json:"apps"`  // today, most used first
	Hours   []float64   `json:"hours"` // minutes in each hour of today (24)
	Current string      `json:"current"`
	Source  string      `json:"source"`
	Error   string      `json:"error"`
	At      int64       `json:"at"`
}

type ScreenDay struct {
	Date string  `json:"date"` // 2026-12-01
	Min  float64 `json:"min"`
}

type ScreenApp struct {
	Name string  `json:"name"`
	Min  float64 `json:"min"`
}

const (
	tL, tR = pad, 392
	tAL    = 432 // the apps, to LW-pad
)

func tempoView(v *View, d *Desk, st Status) {
	img := v.Img
	top := barH + 2 + pcSwitchH
	var s *PCScreen
	if d.PC != nil {
		s = d.PC.Screen
	}
	if s == nil || (s.At == 0 && s.Error == "") {
		pcEmpty(img, top, "Sem dados de tempo de tela ainda",
			"O Desk Buddy no PC lê o StayFree; abra os dois no Windows.", "Os números aparecem aqui em até um minuto.")
		return
	}
	if s.Error != "" && len(s.Days) == 0 {
		pcEmpty(img, top, "Não consegui ler o StayFree", s.Error, "")
		return
	}
	fillRect(img, image.Rect(tAL-20, top+22, tAL-18, LH-46), grey4)

	// ---- today, in one big number ----
	pcHead(img, tL, top+40, "HOJE")
	bf := face("serifB", 58)
	drawText(img, bf, tL-2, top+112, hmin(s.Today), ink)
	sf := face("ui", 16)
	y := top + 146
	if n := len(s.Days); n >= 2 {
		yest := s.Days[n-2].Min
		diff := s.Today - yest
		sign := "+"
		if diff < 0 {
			sign = "−"
		}
		drawText(img, sf, tL, y, "ontem "+hmin(yest)+" · "+sign+hmin(math.Abs(diff)), grey2)
		y += 24
		var sum float64
		for _, d := range s.Days[:n-1] {
			sum += d.Min
		}
		drawText(img, sf, tL, y, "média dos 6 dias antes "+hmin(sum/float64(n-1)), grey2)
		y += 24
	}
	if s.Current != "" {
		drawText(img, face("uiBold", 16), tL, y+6, "Agora: "+appName(s.Current), ink)
	}

	// ---- the hours of today ----
	hy := top + 250
	pcHead(img, tL, hy, "AO LONGO DO DIA")
	hr := image.Rect(tL, hy+20, tR, hy+96)
	hourBars(img, hr, s.Hours, st.Now.Hour())

	// ---- the last seven days ----
	wy := top + 420
	pcHead(img, tL, wy, "ÚLTIMOS 7 DIAS")
	weekBars(img, image.Rect(tL, wy+34, tR, LH-74), s.Days)

	// ---- apps of today ----
	pcHead(img, tAL, top+40, "APPS HOJE")
	if s.Source != "" {
		drawRight(img, face("ui", 14), LW-pad, top+40, "dados do "+s.Source, grey2)
	}
	maxMin := 1.0
	for _, a := range s.Apps {
		maxMin = math.Max(maxMin, a.Min)
	}
	nf, tf := face("uiBold", 17), face("uiBold", 17)
	ay := top + 82
	w := LW - pad - tAL
	for _, a := range s.Apps {
		if a.Min < 1 || ay > LH-70 {
			break
		}
		drawText(img, nf, tAL, ay, ellipsize(nf, appName(a.Name), w-110), ink)
		drawRight(img, tf, LW-pad, ay, hmin(a.Min), ink)
		bar := image.Rect(tAL, ay+10, LW-pad, ay+20)
		fillRoundRect(img, bar, 5, grey4)
		bw := max(10, int(float64(bar.Dx())*a.Min/maxMin))
		fillRoundRect(img, image.Rect(bar.Min.X, bar.Min.Y, bar.Min.X+bw, bar.Max.Y), 5, ink)
		ay += 62
	}
	if len(s.Apps) == 0 {
		drawText(img, face("ui", 16), tAL, ay, "Nenhum app usado hoje ainda", grey2)
	}

	fresh := ""
	if s.At > 0 {
		if age := st.Now.Unix() - s.At; age > 180 {
			fresh = " · sem notícias do PC há " + ago(age)
		}
	}
	drawText(img, face("ui", 14), pad, LH-16, "Tempo de tela do PC, pelo StayFree"+fresh, grey3)
}

// hourBars: minutes in each hour (0–60), the current hour outlined; ticks at 0, 6, 12 and 18 h.
func hourBars(img *image.Gray, r image.Rectangle, hours []float64, nowH int) {
	n := 24
	cw := float64(r.Dx()) / float64(n)
	base := r.Max.Y - 22
	h := float64(base - r.Min.Y)
	fillRect(img, image.Rect(r.Min.X, base, r.Max.X, base+2), grey3)
	for i := 0; i < n; i++ {
		x0 := r.Min.X + int(float64(i)*cw) + 1
		x1 := r.Min.X + int(float64(i+1)*cw) - 2
		m := 0.0
		if i < len(hours) {
			m = math.Min(60, hours[i])
		}
		if m > 0.5 {
			top := base - max(3, int(h*m/60))
			c := grey2
			if i == nowH {
				c = ink
			}
			fillRect(img, image.Rect(x0, top, x1, base), c)
		}
		if i%6 == 0 {
			drawText(img, face("ui", 13), x0, base+20, itoa(i)+"h", grey2)
		}
	}
	if nowH >= 0 && nowH < n { // a small mark under now
		x := r.Min.X + int((float64(nowH)+0.5)*cw)
		fillRect(img, image.Rect(x-1, base+2, x+1, base+7), ink)
	}
}

// weekBars: one bar a day, today black, with its hours over it and the weekday under it.
func weekBars(img *image.Gray, r image.Rectangle, days []ScreenDay) {
	if len(days) == 0 {
		return
	}
	maxMin := 60.0
	for _, d := range days {
		maxMin = math.Max(maxMin, d.Min)
	}
	base := r.Max.Y - 26
	h := float64(base - r.Min.Y - 24)
	cw := float64(r.Dx()) / float64(len(days))
	fillRect(img, image.Rect(r.Min.X, base, r.Max.X, base+2), grey3)
	for i, d := range days {
		cx := r.Min.X + int((float64(i)+0.5)*cw)
		bw := int(cw * 0.56)
		top := base - max(3, int(h*d.Min/maxMin))
		c := grey3
		vc := grey2
		if i == len(days)-1 {
			c, vc = ink, ink
		}
		fillRoundRect(img, image.Rect(cx-bw/2, top, cx+bw/2, base), 4, c)
		drawCentered(img, face("uiBold", 13), cx, top-8, hShort(d.Min), vc)
		drawCentered(img, face("ui", 14), cx, base+22, weekday(d.Date), vc)
	}
}

// hm: minutes as "5 h 22" (or "38 min").
func hmin(m float64) string {
	t := int(math.Round(m))
	if t < 60 {
		return itoa(t) + " min"
	}
	if t%60 == 0 {
		return itoa(t/60) + " h"
	}
	mm := itoa(t % 60)
	if t%60 < 10 {
		mm = "0" + mm
	}
	return itoa(t/60) + " h " + mm
}

// hShort: "11h", "5h", "40m" over a day's bar.
func hShort(m float64) string {
	if m < 60 {
		return itoa(int(math.Round(m))) + "m"
	}
	return itoa(int(math.Round(m/60))) + "h"
}

func weekday(date string) string {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return ""
	}
	return []string{"dom", "seg", "ter", "qua", "qui", "sex", "sáb"}[t.Weekday()]
}

// appName: Windows' long names, shorter.
func appName(n string) string {
	switch n {
	case "Windows Explorer":
		return "Explorador de Arquivos"
	case "Windows Terminal Host", "WindowsTerminal":
		return "Terminal"
	case "Desk Buddy for Windows":
		return "Desk Buddy"
	case "Conexão de Área de Trabalho Remota":
		return "Área de Trabalho Remota"
	}
	return strings.TrimSuffix(n, ".exe")
}

// tempoGlyph: the tab's icon, an hourglass.
func tempoGlyph(img *image.Gray, cx, cy float64, c uint8) {
	line(img, cx-8, cy-11, cx+8, cy-11, 2.4, c)
	line(img, cx-8, cy+11, cx+8, cy+11, 2.4, c)
	line(img, cx-6, cy-10, cx+6, cy+10, 2.2, c)
	line(img, cx+6, cy-10, cx-6, cy+10, 2.2, c)
	fillCircle(img, cx, cy+7, 3.2, c)
}
