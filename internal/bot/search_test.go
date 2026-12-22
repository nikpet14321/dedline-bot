package bot

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dedline-bot/internal/schedule"
	"dedline-bot/internal/storage"
)

func TestWebSubjects(t *testing.T) {
	b, _, _, c := newWebTest(t)
	loc, cal := realSchedule(t)
	b.clock = func() time.Time { return time.Date(2026, 12, 14, 9, 30, 0, 0, loc) }
	b.store.Update(func(s *storage.State) { s.Lessons, s.ScheduleWeeks = cal.Lessons, cal.Weeks })

	_, r := c.do(999, "GET", "/api/subjects", "")
	var found map[string]any
	for _, x := range r["subjects"].([]any) {
		if s := x.(map[string]any); s["title"] == "Моделирование бизнес-процессов" {
			found = s
		}
	}
	if found == nil || found["count"].(float64) < 1 || len(found["teachers"].([]any)) == 0 {
		t.Fatalf("предмет: %v", found)
	}
	if n := found["next"].(map[string]any); n["day"] != "20261214" || n["from"] != "09:00" { // идёт прямо сейчас
		t.Errorf("ближайшая пара: %v", n)
	}

	_, r = c.do(999, "GET", "/api/subject?title="+strings.ReplaceAll("Моделирование бизнес-процессов", " ", "%20"), "")
	days := r["days"].([]any)
	if len(days) == 0 {
		t.Fatal("нет занятий по предмету")
	}
	for _, d := range days {
		for _, bl := range d.(map[string]any)["blocks"].([]any) {
			for _, l := range bl.(map[string]any)["lessons"].([]any) {
				if l.(map[string]any)["title"] != "Моделирование бизнес-процессов" {
					t.Errorf("чужой предмет: %v", l)
				}
			}
		}
	}
}

const teacherICS = `BEGIN:VCALENDAR
BEGIN:VEVENT
UID:1
CATEGORIES:ПР
SUMMARY:ПР Физика
DESCRIPTION:ИКБО-10-24\n
LOCATION:А-1
DTSTART;TZID=Europe/Moscow:20261214T090000
DTEND;TZID=Europe/Moscow:20261214T103000
END:VEVENT
BEGIN:VEVENT
UID:2
CATEGORIES:ПР
SUMMARY:ПР Физика
DESCRIPTION:ИКБО-12-24\n
LOCATION:А-1
DTSTART;TZID=Europe/Moscow:20261214T104000
DTEND;TZID=Europe/Moscow:20261214T121000
END:VEVENT
END:VCALENDAR
`

func TestWebTeachers(t *testing.T) {
	b, _, _, c := newWebTest(t)
	var calls atomic.Int32
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch {
		case down.Load():
			w.WriteHeader(500)
		case r.URL.Path == "/schedule/api/search":
			fmt.Fprint(w, `{"data":[{"id":929,"targetTitle":"Иванов И. И.","fullTitle":"Иванов Иван Иванович","scheduleTarget":2},{"id":5,"targetTitle":"ИВАН-01-24","scheduleTarget":1}]}`)
		case r.URL.Path == "/schedule/api/ical/2/929":
			fmt.Fprint(w, teacherICS)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	b.sched = schedule.New(srv.URL, b.cfg.Location)

	_, r := c.do(999, "GET", "/api/teachers?q=Иванов", "")
	list := r["teachers"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["name"] != "Иванов Иван Иванович" || list[0].(map[string]any)["id"] != 929.0 {
		t.Fatalf("поиск: %v", list)
	}
	c.do(999, "GET", "/api/teachers?q=иванов", "")
	if n := calls.Load(); n != 1 {
		t.Errorf("повторный поиск должен браться из памяти, запросов: %d", n)
	}
	if code, _ := c.do(999, "GET", "/api/teachers?q=ив", ""); code != 400 {
		t.Errorf("слишком короткий запрос: %d", code)
	}

	_, r = c.do(999, "GET", "/api/teacher/929?from=20261214&days=7", "")
	blocks := r["days"].([]any)[0].(map[string]any)["blocks"].([]any)
	if len(blocks) != 2 { // пары подряд у разных групп не сливаются
		t.Fatalf("пары преподавателя: %v", blocks)
	}
	if g := blocks[1].(map[string]any)["lessons"].([]any)[0].(map[string]any)["groups"].([]any); len(g) != 1 || g[0] != "ИКБО-12-24" {
		t.Errorf("группы: %v", g)
	}
	if code, _ := c.do(999, "GET", "/api/teacher/1?from=20261214&days=7", ""); code != 404 {
		t.Errorf("нет такого преподавателя: %d", code)
	}

	// Сайт упал: старый ответ ещё показываем, нового взять неоткуда.
	down.Store(true)
	b.teachers.cals[929] = cachedCal{b.teachers.cals[929].cal, time.Now().Add(-2 * teacherTTL)}
	if code, _ := c.do(999, "GET", "/api/teacher/929?from=20261214&days=7", ""); code != 200 {
		t.Errorf("прошлый ответ при сбое сайта: %d", code)
	}
	if code, _ := c.do(999, "GET", "/api/teachers?q=петров", ""); code != 502 {
		t.Errorf("сбой сайта: %d", code)
	}
	for i := 0; i < teacherPerMin; i++ {
		c.do(777, "GET", fmt.Sprintf("/api/teachers?q=имя%d", i), "")
	}
	if code, _ := c.do(777, "GET", "/api/teachers?q=ещёодин", ""); code != 429 {
		t.Errorf("ограничение частоты: %d", code)
	}
}
