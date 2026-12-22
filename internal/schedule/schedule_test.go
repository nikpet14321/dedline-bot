package schedule

import (
	"dedline-bot/internal/storage"
	"os"
	"strings"
	"testing"
	"time"
)

func load(t *testing.T) (*time.Location, map[string]storage.Lesson) {
	t.Helper()
	loc, _ := time.LoadLocation("Europe/Moscow")
	data, err := os.ReadFile("testdata/ikbo-10-24.ics")
	if err != nil {
		t.Fatal(err)
	}
	return loc, ParseICS(string(data), loc)
}

func TestParseICS(t *testing.T) {
	_, lessons := load(t)
	// 94 события, из них 18 недель + «Сессия» служебные (TRANSPARENT)
	if len(lessons) < 50 {
		t.Fatalf("слишком мало пар: %d", len(lessons))
	}
	l, ok := lessons["9db83eae-4f42-598e-a302-5c8d298f0f41"]
	if !ok {
		t.Fatal("нет пары по UID")
	}
	if l.Summary != "ЛК Интерфейсы прикладного программирования" {
		t.Errorf("summary = %q", l.Summary)
	}
	if l.Teacher != "Алпатов Алексей Николаевич" {
		t.Errorf("teacher = %q", l.Teacher)
	}
	if l.Location != "Г-112 (В-78)" || l.Start != "20260914T090000" || l.End != "20260914T103000" {
		t.Errorf("поля: %+v", l)
	}
	for _, x := range lessons {
		if strings.Contains(x.Summary, "неделя") {
			t.Errorf("служебное событие попало в пары: %q", x.Summary)
		}
	}
}

func day(loc *time.Location, s string) time.Time {
	d, _ := time.ParseInLocation("2006-01-02", s, loc)
	return d
}

func has(occ []Occurrence, uid string) bool {
	for _, o := range occ {
		if o.Lesson.UID == uid {
			return true
		}
	}
	return false
}

func TestLessonsOn(t *testing.T) {
	loc, lessons := load(t)
	const api = "9db83eae-4f42-598e-a302-5c8d298f0f41" // с 14.09, раз в 2 недели
	const mbp = "8fb26d10-adea-5eb3-83e9-a05d93086e0e" // с 07.09, раз в 2 недели, 28.12 исключена

	cases := []struct {
		uid  string
		date string
		want bool
	}{
		{api, "2026-09-14", true},
		{api, "2026-09-21", false},
		{api, "2026-09-28", true},
		{api, "2026-09-07", false}, // раньше начала
		{mbp, "2026-09-07", true},
		{mbp, "2026-12-14", true},
		{mbp, "2026-12-28", false}, // EXDATE
		{mbp, "2026-09-08", false}, // другой день недели
	}
	for _, c := range cases {
		occ := LessonsOn(lessons, day(loc, c.date), loc)
		if got := has(occ, c.uid); got != c.want {
			t.Errorf("%s %s: got %v want %v", c.uid[:8], c.date, got, c.want)
		}
	}
	occ := LessonsOn(lessons, day(loc, "2026-09-14"), loc)
	for i := 1; i < len(occ); i++ {
		if occ[i].Start.Before(occ[i-1].Start) {
			t.Fatal("пары не отсортированы по времени")
		}
	}
	if len(occ) > 0 && occ[0].Start.Format("15:04") != "09:00" {
		t.Logf("первая пара 14.09: %s", occ[0].Start.Format("15:04"))
	}
}

func TestDiff(t *testing.T) {
	loc, old := load(t)
	cur := map[string]storage.Lesson{}
	for k, v := range old {
		cur[k] = v
	}
	const api = "9db83eae-4f42-598e-a302-5c8d298f0f41"
	l := cur[api]
	l.Location = "А-1 (В-78)"
	l.ExDates = append(append([]string{}, l.ExDates...), "20261012T090000")
	cur[api] = l

	// смена UID с тем же названием и днём — должна показаться как изменение, а не удаление+добавление
	const mbp = "8fb26d10-adea-5eb3-83e9-a05d93086e0e"
	m := cur[mbp]
	delete(cur, mbp)
	m.UID = "new-uid"
	m.Teacher = "Иванов Иван Иванович"
	cur["new-uid"] = m

	ch := Diff(old, cur, loc)
	if len(ch) != 2 {
		t.Fatalf("ожидалось 2 изменения, получено %d:\n%s", len(ch), strings.Join(ch, "\n---\n"))
	}
	all := strings.Join(ch, "\n")
	for _, want := range []string{"аудитория: Г-112 (В-78) → А-1 (В-78)", "отменена: 12.10", "преподаватель:", "Иванов"} {
		if !strings.Contains(all, want) {
			t.Errorf("нет %q в:\n%s", want, all)
		}
	}
	if strings.Contains(all, "➕") || strings.Contains(all, "➖") {
		t.Errorf("смена UID показана как добавление/удаление:\n%s", all)
	}
	if len(Diff(old, old, loc)) != 0 {
		t.Error("одинаковые расписания дают изменения")
	}
}

func TestParseDescription(t *testing.T) {
	for desc, want := range map[string][2]string{
		"Преподаватель: Иванов Иван Иванович\n\nГруппы:\nИКБО-10-24\nИКБО-12-24\n": {"Иванов Иван Иванович", "ИКБО-10-24|ИКБО-12-24"},
		"Преподаватели:\nИванов И. И.\nПетров П. П.\n\nГруппа: ИКБО-20-23\n":       {"Иванов И. И.|Петров П. П.", "ИКБО-20-23"},
		"Преподаватели:\nИванов И. И.\nПетров П. П.\n":                             {"Иванов И. И.|Петров П. П.", ""},
		"ИКБО-10-24\nИКМО-01-25\n":                   {"", "ИКБО-10-24|ИКМО-01-25"},
		"Примечание: принести ноутбук\nпросто текст": {"", ""},
		"": {"", ""},
	} {
		teachers, groups := parseDescription(desc)
		if a, b := strings.Join(teachers, "|"), strings.Join(groups, "|"); a != want[0] || b != want[1] {
			t.Errorf("%q: преподаватели %q, группы %q", desc, a, b)
		}
	}
}
