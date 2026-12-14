package bot

// /exams — зачёты, экзамены, консультации и курсовые из расписания и отсчёт до сессии.

import (
	"fmt"
	"strings"
	"time"

	"dedline-bot/internal/schedule"
	"dedline-bot/internal/storage"
)

const examsHorizon = 200 // на сколько дней вперёд искать контрольные мероприятия

// sessionSpan склеивает недельные отметки «Сессия» в один период [start, end).
// Возвращает ближайший период, который ещё не закончился.
func sessionSpan(weeks []storage.WeekMark, loc *time.Location, now time.Time) (start, end time.Time, ok bool) {
	type span struct{ s, e time.Time }
	var spans []span
	for _, w := range weeks {
		if !strings.Contains(strings.ToLower(w.Title), "сессия") {
			continue
		}
		s, err1 := time.ParseInLocation("20060102", w.Start, loc)
		e, err2 := time.ParseInLocation("20060102", w.End, loc)
		if err1 != nil || err2 != nil {
			continue
		}
		spans = append(spans, span{s, e})
	}
	if len(spans) == 0 {
		return
	}
	// сортировка по началу
	for i := 1; i < len(spans); i++ {
		for j := i; j > 0 && spans[j].s.Before(spans[j-1].s); j-- {
			spans[j], spans[j-1] = spans[j-1], spans[j]
		}
	}
	var merged []span
	for _, sp := range spans {
		if n := len(merged); n > 0 && !sp.s.After(merged[n-1].e) { // стык или перекрытие
			if sp.e.After(merged[n-1].e) {
				merged[n-1].e = sp.e
			}
			continue
		}
		merged = append(merged, sp)
	}
	for _, sp := range merged {
		if sp.e.After(now) {
			return sp.s, sp.e, true
		}
	}
	return
}

// upcomingControls — контрольные мероприятия от начала сегодняшнего дня на examsHorizon дней вперёд.
func upcomingControls(lessons map[string]storage.Lesson, now time.Time, loc *time.Location, days int) []schedule.Occurrence {
	today := startOfDay(now)
	var out []schedule.Occurrence
	for i := 0; i < days; i++ {
		for _, o := range schedule.LessonsOn(lessons, today.AddDate(0, 0, i), loc) {
			if isControl(o.Lesson) && o.End.After(now) {
				out = append(out, o)
			}
		}
	}
	return out
}

func daysWord(n int) string {
	return fmt.Sprintf("%d %s", n, plural(n, "день", "дня", "дней"))
}

func (b *Bot) examsText() string {
	loc := b.cfg.Location
	now := b.now()
	lessons, weeks := b.scheduleData()
	if len(lessons) == 0 {
		return "Расписание ещё не загружено — попробуй через пару минут."
	}

	var sb strings.Builder
	sb.WriteString("🎓 <b>Зачёты и экзамены</b>\n")

	today := startOfDay(now)
	if s, e, ok := sessionSpan(weeks, loc, now); ok {
		last := e.AddDate(0, 0, -1)
		if s.After(now) {
			n := int(s.Sub(today).Hours() / 24)
			fmt.Fprintf(&sb, "\n⏳ До сессии <b>%s</b> (%s – %s)\n", daysWord(n), s.Format("02.01"), last.Format("02.01.2006"))
		} else {
			n := int(e.Sub(today).Hours() / 24) // включая сегодня
			fmt.Fprintf(&sb, "\n🔥 Идёт сессия, осталось <b>%s</b> (по %s)\n", daysWord(n), last.Format("02.01.2006"))
		}
	}

	occ := upcomingControls(lessons, now, loc, examsHorizon)
	if len(occ) == 0 {
		sb.WriteString("\nВ расписании пока нет зачётов и экзаменов.")
		return sb.String()
	}
	lastDay := ""
	for _, o := range occ {
		day := o.Start.Format("2006-01-02")
		if day != lastDay {
			lastDay = day
			when := relDay(o.Start, now)
			if when == "" {
				when = "через " + daysWord(int(startOfDay(o.Start).Sub(today).Hours()/24))
			}
			fmt.Fprintf(&sb, "\n📌 <b>%s</b> · %s\n", capitalize(dayTitle(o.Start)), when)
		}
		t, title := splitType(o.Lesson)
		fmt.Fprintf(&sb, "%s %s · <b>%s</b> — %s", t.emoji, o.Start.Format("15:04"), capitalize(t.name), esc(title))
		var extra []string
		if o.Lesson.Location != "" {
			extra = append(extra, "📍 "+esc(o.Lesson.Location))
		}
		if o.Lesson.Teacher != "" {
			extra = append(extra, "👤 "+esc(o.Lesson.Teacher))
		}
		if len(extra) > 0 {
			sb.WriteString("\n   " + strings.Join(extra, " · "))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

func (b *Bot) examsScreen() screen {
	return screen{b.examsText(), keyboard(
		row(btn("🔄 Обновить", "ex"), btn("📋 Дедлайны", "dl")),
		row(btn("📅 Неделя", "w:this"), btn("☰ Меню", "menu")),
	)}
}
