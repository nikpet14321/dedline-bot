package bot

import (
	"os"
	"strings"
	"testing"
	"time"

	"dedline-bot/internal/schedule"
)

func realSchedule(t *testing.T) (*time.Location, *schedule.Calendar) {
	t.Helper()
	loc, _ := time.LoadLocation("Europe/Moscow")
	data, err := os.ReadFile("../schedule/testdata/ikbo-10-24.ics")
	if err != nil {
		t.Fatal(err)
	}
	return loc, &schedule.Calendar{Lessons: schedule.ParseICS(string(data), loc), Weeks: schedule.ParseWeeks(string(data), loc)}
}

func TestDayView(t *testing.T) {
	loc, cal := realSchedule(t)
	mon := time.Date(2026, 12, 14, 0, 0, 0, 0, loc)
	now := time.Date(2026, 12, 14, 9, 30, 0, 0, loc) // идёт первая пара

	text := dayView(schedule.LessonsOn(cal.Lessons, mon, loc), mon, now, schedule.WeekTitle(cal.Weeks, mon))
	t.Logf("\n%s", text)
	for _, want := range []string{
		"Понедельник, 14 декабря</b> · сегодня",
		"<i>16 неделя</i>",
		"<b>1 пара</b> · 09:00–10:30  ▶️ <b>идёт сейчас</b>",
		"📖 <b>Моделирование бизнес-процессов</b>",
		"<i>лекция</i> · 📍 А-16 (В-78) · 👤 Геращенко Людмила Андреевна",
		"⏭ через",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("нет %q", want)
		}
	}
	if strings.Contains(text, "ЛК Моделирование") {
		t.Error("тип занятия не убран из названия")
	}

	// вторник 15.12: четыре одинаковые пары подряд должны склеиться в одну запись
	tue := mon.AddDate(0, 0, 1)
	text = dayView(schedule.LessonsOn(cal.Lessons, tue, loc), tue, now, schedule.WeekTitle(cal.Weeks, tue))
	t.Logf("\n%s", text)
	if !strings.Contains(text, "<b>1–4 пары</b> · 09:00–15:50") || strings.Count(text, "Учебная практика") != 1 {
		t.Errorf("пары не склеились")
	}
	if !strings.Contains(text, "4 пары · 09:00–15:50") {
		t.Errorf("неверный итог")
	}

	sun := mon.AddDate(0, 0, 6)
	text = dayView(schedule.LessonsOn(cal.Lessons, sun, loc), sun, now, "")
	if !strings.Contains(text, "Пар нет") {
		t.Errorf("пустой день: %s", text)
	}
}

func TestWeekView(t *testing.T) {
	loc, cal := realSchedule(t)
	mon := time.Date(2026, 12, 21, 0, 0, 0, 0, loc)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, loc)
	text := weekView(cal.Lessons, cal.Weeks, mon, now, loc, nil)
	t.Logf("\n%s", text)
	for _, want := range []string{"📅 <b>Неделя 21–27 декабря</b>", "17 неделя", "<b>Вт, 22.12</b> · сегодня", "Всего"} {
		if !strings.Contains(text, want) {
			t.Errorf("нет %q", want)
		}
	}
	if len([]rune(text)) > 4000 {
		t.Errorf("слишком длинно для одного сообщения: %d", len([]rune(text)))
	}
}

func TestHelpers(t *testing.T) {
	if got := shortName("Алпатов Алексей Николаевич"); got != "Алпатов А. Н." {
		t.Errorf("shortName = %q", got)
	}
	if got := shortName("Иванов Иван Иванович, Петров Пётр"); got != "Иванов И. И., Петров П." {
		t.Errorf("shortName = %q", got)
	}
	for n, want := range map[int]string{1: "пара", 2: "пары", 4: "пары", 5: "пар", 11: "пар", 21: "пара", 22: "пары"} {
		if got := plural(n, "пара", "пары", "пар"); got != want {
			t.Errorf("plural(%d) = %q", n, got)
		}
	}
}
