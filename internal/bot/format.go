package bot

import (
	"fmt"
	"html"
	"sort"
	"strings"
	"time"

	"dedline-bot/internal/storage"
)

var (
	weekdayShort = [...]string{"вс", "пн", "вт", "ср", "чт", "пт", "сб"}
	weekdayFull  = [...]string{"воскресенье", "понедельник", "вторник", "среда", "четверг", "пятница", "суббота"}
	monthGen     = [...]string{"", "января", "февраля", "марта", "апреля", "мая", "июня", "июля",
		"августа", "сентября", "октября", "ноября", "декабря"}
)

func esc(s string) string { return html.EscapeString(s) }

func kindText(kind string) string {
	switch kind {
	case "close":
		return "тест закрывается"
	case "cutoff":
		return "последний срок"
	case manualKind:
		return "✍️ своё"
	case personalKind:
		return "🔒 личное"
	}
	return "срок сдачи"
}

// humanLeft — «2 дн. 5 ч», «3 ч 10 мин», «25 мин».
func humanLeft(d time.Duration) string {
	if d < 0 {
		return "срок прошёл"
	}
	mins := int(d.Minutes())
	days, hours, m := mins/(24*60), (mins/60)%24, mins%60
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%d дн. %d ч", days, hours)
	case days > 0:
		return fmt.Sprintf("%d дн.", days)
	case hours > 0 && m > 0:
		return fmt.Sprintf("%d ч %d мин", hours, m)
	case hours > 0:
		return fmt.Sprintf("%d ч", hours)
	}
	return fmt.Sprintf("%d мин", m)
}

func shortDate(t time.Time) string {
	return weekdayShort[t.Weekday()] + " " + t.Format("02.01 15:04")
}

func dayTitle(t time.Time) string {
	return fmt.Sprintf("%s, %d %s", weekdayFull[t.Weekday()], t.Day(), monthGen[t.Month()])
}

// deadlineLine — одна строка о дедлайне.
func deadlineLine(d *storage.Deadline, loc *time.Location, now time.Time) string {
	t := time.Unix(d.Time, 0).In(loc)
	name := esc(d.Name)
	if d.URL != "" {
		name = fmt.Sprintf(`<a href="%s">%s</a>`, esc(d.URL), name)
	}
	line := fmt.Sprintf("• <b>%s</b> — %s (%s)\n   до %s · осталось %s",
		esc(d.Course), name, kindText(d.Kind), shortDate(t), humanLeft(t.Sub(now)))
	if p := placeOf(d.Place); p.id != "" {
		line += "\n   " + p.icon + " " + p.title
		if d.PlaceNote != "" {
			line += ": " + esc(d.PlaceNote)
		}
	}
	return line
}

func sortDeadlines(ds []*storage.Deadline) {
	sort.Slice(ds, func(i, j int) bool {
		if ds[i].Time != ds[j].Time {
			return ds[i].Time < ds[j].Time
		}
		return ds[i].Course < ds[j].Course
	})
}

const noDeadlines = "🎉 Ближайших дедлайнов в СДО нет."

// deadlinesByDay — список для команды /deadlines, сгруппированный по дням.
func deadlinesByDay(ds []*storage.Deadline, loc *time.Location, now time.Time) string {
	if len(ds) == 0 {
		return noDeadlines
	}
	sortDeadlines(ds)
	var b strings.Builder
	b.WriteString("📋 <b>Дедлайны</b>\n")
	lastDay := ""
	known, unknown := false, false // указано ли, как сдавать
	for _, d := range ds {
		t := time.Unix(d.Time, 0).In(loc)
		if day := t.Format("2006-01-02"); day != lastDay {
			lastDay = day
			left := ""
			if days := int(t.Sub(now).Hours() / 24); days >= 1 {
				left = fmt.Sprintf(" (через %d дн.)", days)
			}
			fmt.Fprintf(&b, "\n📌 <b>%s</b>%s\n", dayTitle(t), left)
		}
		name := esc(d.Name)
		if d.URL != "" {
			name = fmt.Sprintf(`<a href="%s">%s</a>`, esc(d.URL), name)
		}
		fmt.Fprintf(&b, "%s — <b>%s</b>: %s", t.Format("15:04"), esc(d.Course), name)
		switch d.Kind {
		case "close":
			b.WriteString(" (тест закрывается)")
		case manualKind:
			b.WriteString(" ✍️")
		case personalKind:
			b.WriteString(" 🔒")
		}
		if p := placeOf(d.Place); p.id != "" {
			b.WriteString(" " + p.icon)
			known = true
		} else if d.Kind != personalKind {
			unknown = true
		}
		b.WriteString("\n")
	}
	if known {
		b.WriteString("\n<i>🏫 лично · 🏠 из дома · 🏠🏫 из дома и защита")
		if unknown {
			b.WriteString(" · без значка: не указано")
		}
		b.WriteString("</i>\n")
	}
	return b.String()
}

// splitMessage режет длинный текст по строкам, чтобы уложиться в лимит Telegram.
func splitMessage(text string, limit int) []string {
	if len([]rune(text)) <= limit {
		return []string{text}
	}
	var parts []string
	var cur strings.Builder
	curLen := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		l := len([]rune(line))
		if curLen+l > limit && curLen > 0 {
			parts = append(parts, cur.String())
			cur.Reset()
			curLen = 0
		}
		for l > limit { // очень длинная строка — режем по символам
			r := []rune(line)
			parts = append(parts, string(r[:limit]))
			line = string(r[limit:])
			l = len([]rune(line))
		}
		cur.WriteString(line)
		curLen += l
	}
	if curLen > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}
