package bot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dedline-bot/internal/config"
	"dedline-bot/internal/storage"
)

func TestExamsText(t *testing.T) {
	loc, cal := realSchedule(t)
	store, _ := storage.Open(filepath.Join(t.TempDir(), "state.json"))
	store.Update(func(s *storage.State) {
		s.Lessons = cal.Lessons
		s.ScheduleWeeks = cal.Weeks
	})
	b := &Bot{cfg: &config.Config{Location: loc}, store: store}

	clock := time.Date(2026, 12, 14, 12, 0, 0, 0, loc)
	b.clock = func() time.Time { return clock }
	txt := b.examsText()
	t.Logf("\n%s", stripTags(txt))
	for _, want := range []string{
		"До сессии <b>9 дней</b> (23.12 – 01.02.2027)",
		"Среда, 23 декабря",
		"<b>Зачёт</b>",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("нет %q", want)
		}
	}

	clock = time.Date(2027, 1, 10, 12, 0, 0, 0, loc)
	if txt := b.examsText(); !strings.Contains(txt, "Идёт сессия, осталось <b>23 дня</b> (по 01.02.2027)") {
		t.Errorf("во время сессии:\n%s", txt)
	}
	clock = time.Date(2027, 3, 1, 12, 0, 0, 0, loc)
	if txt := b.examsText(); strings.Contains(txt, "сессии") || !strings.Contains(txt, "нет зачётов") {
		t.Errorf("после сессии:\n%s", txt)
	}
}

func TestBackupRotation(t *testing.T) {
	store, _ := storage.Open(filepath.Join(t.TempDir(), "state.json"))
	store.Update(func(s *storage.State) { s.MoodleSession = "x" })
	day := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	for i := 0; i < 9; i++ {
		p, err := store.Backup(day.AddDate(0, 0, i), 7)
		if err != nil || p == "" {
			t.Fatalf("копия %d: %q %v", i, p, err)
		}
		if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
			t.Fatalf("права копии %v — в ней cookie, должно быть 0600", st.Mode().Perm())
		}
	}
	if p, _ := store.Backup(day.AddDate(0, 0, 8), 7); p != "" {
		t.Fatal("вторая копия за тот же день не нужна")
	}
	bk := store.Backups()
	if len(bk) != 7 || bk[0] != "state-2026-12-03.json" || bk[6] != "state-2026-12-09.json" {
		t.Fatalf("копии: %v", bk)
	}
}

func TestReportPoint(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Moscow")
	cases := map[time.Time]time.Time{
		time.Date(2026, 12, 13, 20, 5, 0, 0, loc):  time.Date(2026, 12, 13, 20, 0, 0, 0, loc), // вс 20:05
		time.Date(2026, 12, 13, 19, 59, 0, 0, loc): time.Date(2026, 12, 6, 20, 0, 0, 0, loc),  // вс 19:59 — прошлое воскресенье
		time.Date(2026, 12, 16, 9, 0, 0, 0, loc):   time.Date(2026, 12, 13, 20, 0, 0, 0, loc), // ср
	}
	for now, want := range cases {
		if got := reportPoint(now); !got.Equal(want) {
			t.Errorf("%v → %v, ждали %v", now, got, want)
		}
	}
}

func TestWeeklyReport(t *testing.T) {
	f := &fakeSDO{alive: true, events: map[int64]int64{}}
	b, out := newTestBot(t, f)
	b.cfg.DeadlineInterval = 10 * time.Minute
	loc := b.cfg.Location
	ctx := context.Background()

	clock := time.Date(2026, 12, 14, 10, 0, 0, 0, loc) // понедельник
	b.clock = func() time.Time { return clock }
	b.maybeWeeklyReport(ctx)
	if len(take(out)) != 0 {
		t.Fatal("при первом запуске отчёт не нужен")
	}

	b.store.Update(func(s *storage.State) {
		s.Week.NewDeadlines, s.Week.Moved, s.Week.Reminders, s.Week.Relogins = 3, 1, 12, 2
		s.Week.Checks["дедлайны"] = 950
		s.Week.Errors["дедлайны"] = 4
	})
	clock = time.Date(2026, 12, 20, 19, 0, 0, 0, loc) // воскресенье, ещё рано
	b.maybeWeeklyReport(ctx)
	if len(take(out)) != 0 {
		t.Fatal("отчёт раньше 20:00")
	}

	clock = time.Date(2026, 12, 20, 20, 7, 0, 0, loc)
	b.maybeWeeklyReport(ctx)
	got := take(out)
	if len(got) != 1 || got[0].chat != adminID {
		t.Fatalf("ожидался один отчёт владельцу: %+v", got)
	}
	txt := got[0].text
	t.Logf("\n%s", stripTags(txt))
	for _, want := range []string{"14.12 – 20.12", "новых заданий: 3, переносов срока: 1", "напоминаний в группу: 12",
		"на связи ~", "дедлайны 4 из 954", "через SSO: 2 раза"} {
		if !strings.Contains(txt, want) {
			t.Errorf("нет %q", want)
		}
	}
	var w storage.WeekStats
	b.store.View(func(s *storage.State) { w = s.Week })
	if w.NewDeadlines != 0 || len(w.Checks) != 0 {
		t.Fatalf("счётчики не обнулены: %+v", w)
	}

	b.maybeWeeklyReport(ctx)
	if len(take(out)) != 0 {
		t.Fatal("второй отчёт за ту же неделю")
	}
}

func TestDowntime(t *testing.T) {
	f := &fakeSDO{alive: true, events: map[int64]int64{}}
	b, out := newTestBot(t, f)
	loc := b.cfg.Location
	ctx := context.Background()
	clock := time.Date(2026, 12, 14, 10, 0, 0, 0, loc)
	b.clock = func() time.Time { return clock }

	b.touchAlive(ctx) // первый запуск — сообщать нечего
	clock = clock.Add(12 * time.Minute)
	b.touchAlive(ctx) // обычный интервал проверок
	if got := take(out); len(got) != 0 {
		t.Fatalf("без перерыва писать нечего: %+v", got)
	}

	clock = time.Date(2026, 12, 15, 9, 40, 0, 0, loc) // ноутбук спал ночь
	b.touchAlive(ctx)
	got := take(out)
	if len(got) != 1 || got[0].chat != adminID || !strings.Contains(got[0].text, "с 14.12 10:12 до 15.12 09:40") {
		t.Fatalf("сообщение о перерыве: %+v", got)
	}
	b.started = time.Date(2026, 12, 15, 9, 40, 0, 0, loc)
	clock = clock.Add(2 * time.Hour)
	var st string
	b.store.View(func(s *storage.State) { st = b.uptimeLines(s) })
	if !strings.Contains(st, "без перезапуска: 2 ч (с 15.12 09:40)") || !strings.Contains(st, "Последний перерыв: с 14.12 10:12 до 15.12 09:40 (≈ 23 ч 28 мин)") {
		t.Fatalf("статус:\n%s", st)
	}
	var w storage.WeekStats
	b.store.View(func(s *storage.State) { w = s.Week })
	if w.Downtimes != 1 || w.DowntimeSec != int64((23*time.Hour+28*time.Minute).Seconds()) {
		t.Fatalf("счётчики: %+v", w)
	}
}
