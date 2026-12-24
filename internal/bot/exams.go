package bot

// /exams — зачёты, экзамены, консультации и курсовые из расписания и отсчёт до сессии.

import (
	"context"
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
		sb.WriteString(controlLine(o.Lesson, o.Start) + "\n")
	}
	return sb.String()
}

func (b *Bot) examsScreen() screen {
	return screen{b.examsText(), keyboard(
		b.materialsButton(len(b.examFiles()) > 0),
		row(btn("🔄 Обновить", "ex"), btn("📋 Дедлайны", "dl")),
		row(btn("📅 Неделя", "w:this"), btn("☰ Меню", "menu")),
	)}
}

// ---------- напоминания ----------

// За сколько дней можно напоминать о зачётах и экзаменах. О консультациях — только накануне.
var examMarks = []int{14, 7, 3, 2, 1}

// extraExamMark — отметки, которых нет, пока владелец их не включит.
var extraExamMark = map[int]bool{14: true, 2: true}

const examRemindHour = 9 // раньше не пишем, даже если тихие часы выключены; владелец может поменять

// examMark — какая отметка наступила последней, если осталось days дней. 0 — ещё ни одна. on — какие считать.
func examMark(days int, kind string, on func(int) bool) (mark int) {
	for _, m := range examMarks {
		if days <= m && on(m) && (kind != "консультация" || m == 1) {
			mark = m
		}
	}
	return mark
}

// remindExams пишет в группу о приближающихся зачётах и экзаменах: одним сообщением обо всех сразу.
func (b *Bot) remindExams(ctx context.Context) {
	now, loc := b.now(), b.cfg.Location
	today := startOfDay(now)
	// Если выбранный час попал на тихие часы, пишем сразу, как только они закончатся.
	hour := b.examHour()
	if b.quietNow() || now.Hour() < hour && !b.quietAt(today.Add(time.Duration(hour)*time.Hour)) {
		return
	}
	lessons, _ := b.scheduleData()
	var due []block
	b.store.Update(func(s *storage.State) {
		for key := range s.ExamSent { // прошедшее больше не нужно
			if day, _, _ := strings.Cut(key, "|"); day < today.Format(dateKey) {
				delete(s.ExamSent, key)
			}
		}
		// Две пары подряд — это один экзамен, поэтому берём уже склеенные.
		fresh := map[string]int{}
		for _, bl := range buildBlocks(upcomingControls(lessons, now, loc, examMarks[0]+1)) {
			if !bl.start.After(now) {
				continue
			}
			var pending []storage.Lesson
			for _, l := range bl.lessons {
				t, title := splitType(l)
				days := int(startOfDay(bl.start).Sub(today).Hours()/24 + 0.5)
				key := bl.start.Format(dateKey) + "|" + t.name + "|" + title
				sent := s.ExamSent[key]
				// Запоминаем и выключенные отметки: иначе после включения пришло бы старое.
				if passed := examMark(days, t.name, func(int) bool { return true }); passed != 0 && (sent == 0 || passed < sent) {
					fresh[key] = passed
				}
				if mark := examMark(days, t.name, b.examMarkOn); mark != 0 && (sent == 0 || mark < sent) {
					pending = append(pending, l)
				}
			}
			if len(pending) > 0 {
				bl.lessons = pending
				due = append(due, bl)
			}
		}
		for key, mark := range fresh {
			s.ExamSent[key] = mark
		}
	})
	if len(due) == 0 || b.muted(muteExams) {
		return
	}
	var sb strings.Builder
	sb.WriteString("🎓 <b>Скоро зачёты и экзамены</b>\n")
	lastDay, has := "", false // has — к какому-то из этих экзаменов есть материалы
	for _, bl := range due {
		if day := bl.start.Format(dateKey); day != lastDay {
			lastDay = day
			when := relDay(bl.start, now)
			if when == "" {
				when = "через " + daysWord(int(startOfDay(bl.start).Sub(today).Hours()/24+0.5))
			}
			fmt.Fprintf(&sb, "\n📌 <b>%s</b> · %s\n", capitalize(dayTitle(bl.start)), when)
		}
		for _, l := range bl.lessons {
			sb.WriteString(controlLine(l, bl.start) + "\n")
			_, title := splitType(l)
			has = has || b.countMaterials(title) > 0
		}
	}
	b.sendGroupKB(ctx, sb.String(), keyboard(b.materialsButton(has), row(btn("🎓 Все зачёты и экзамены", "ex"))))
}

// controlLine — «📝 09:00 · Экзамен — Физика» и вторая строка: где и у кого.
func controlLine(l storage.Lesson, start time.Time) string {
	t, title := splitType(l)
	line := fmt.Sprintf("%s %s · <b>%s</b> — %s", t.emoji, start.Format("15:04"), capitalize(t.name), esc(title))
	var extra []string
	if l.Location != "" {
		extra = append(extra, "📍 "+esc(l.Location))
	}
	if l.Teacher != "" {
		extra = append(extra, "👤 "+esc(l.Teacher))
	}
	if len(extra) > 0 {
		line += "\n   " + strings.Join(extra, " · ")
	}
	return line
}
