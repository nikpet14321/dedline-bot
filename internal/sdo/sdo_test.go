package sdo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const courseHTML = `<html><body class="format-topics"><div class="course-content"><ul>
<li id="section-0" class="section course-section main" data-number="0">
  <h3 class="sectionname">Балльно-рейтинговая система</h3>
  <ul>
    <li class="activity activity-wrapper forum modtype_forum hasinfo" id="module-923188" data-id="923188">
      <div data-activityname="Консультационный форум"><a class="aalink" href="https://sdo/mod/forum/view.php?id=923188"><span class="instancename">Консультационный форум <span class="accesshide">Форум</span></span></a></div>
    </li>
  </ul>
</li>
<li id="section-1" class="section course-section main" data-number="1">
  <h3 class="sectionname">Материалы по дисциплине</h3>
  <ul>
    <li class="activity activity-wrapper assign modtype_assign" id="module-964307" data-id="964307">
      <div data-activityname="Практическое задание 3"><a class="aalink" href="https://sdo/mod/assign/view.php?id=964307">x</a></div>
    </li>
    <li class="activity activity-wrapper resource modtype_resource" id="module-949344">
      <a class="aalink" href="https://sdo/mod/resource/view.php?id=949344"><span class="instancename">Памятка <span class="accesshide">Файл</span></span></a>
    </li>
  </ul>
</li>
</ul></div></body></html>`

// fakeMoodle имитирует нужные боту части СДО.
func fakeMoodle(t *testing.T, goodCookie string) *httptest.Server {
	mux := http.NewServeMux()
	authed := func(r *http.Request) bool {
		c, err := r.Cookie("MoodleSession")
		return err == nil && c.Value == goodCookie
	}
	mux.HandleFunc("/my/", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			http.Redirect(w, r, "/login/index.php", http.StatusSeeOther)
			return
		}
		io.WriteString(w, `<html><body class="path-my"><script>M.cfg = {"wwwroot":"x","sesskey":"KEY123","sessiontimeout":"7200"};</script></body></html>`)
	})
	mux.HandleFunc("/login/index.php", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html><body class="notloggedin">login</body></html>`)
	})
	mux.HandleFunc("/course/view.php", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			http.Redirect(w, r, "/login/index.php", http.StatusSeeOther)
			return
		}
		io.WriteString(w, courseHTML)
	})
	mux.HandleFunc("/lib/ajax/service.php", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) || r.URL.Query().Get("sesskey") != "KEY123" {
			io.WriteString(w, `[{"error":true,"exception":{"message":"login","errorcode":"servicerequireslogin"}}]`)
			return
		}
		var req []struct {
			MethodName string         `json:"methodname"`
			Args       map[string]any `json:"args"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		switch req[0].MethodName {
		case "core_calendar_get_calendar_monthly_view":
			ev := `{"id":1,"name":"Практическое задание 3 - срок сдачи","activityname":"Практическое задание 3","eventtype":"due","modulename":"assign","timestart":1797109140,"url":"https://sdo/mod/assign/view.php?id=964307","course":{"id":5,"fullname":"Алгоритмы и структуры данных_Зачет (часть 1/3) [I.26-27]"}}`
			open := `{"id":2,"name":"Тест открывается","eventtype":"open","modulename":"quiz","timestart":1797000000}`
			// одно и то же событие в двух днях — должно схлопнуться
			io.WriteString(w, `[{"error":false,"data":{"weeks":[{"days":[{"events":[`+ev+`,`+open+`]},{"events":[`+ev+`]}]}]}}]`)
		case "core_course_get_enrolled_courses_by_timeline_classification":
			io.WriteString(w, `[{"error":false,"data":{"courses":[{"id":5,"fullname":"АСД_Зачет","viewurl":"https://sdo/course/view.php?id=5"}],"nextoffset":0}}]`)
		default:
			io.WriteString(w, `[{"error":true,"exception":{"message":"no","errorcode":"servicenotavailable"}}]`)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestSessionAndCalendar(t *testing.T) {
	srv := fakeMoodle(t, "good")
	c, _ := New(srv.URL)
	ctx := context.Background()

	if err := c.Check(ctx); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("без cookie ожидалась ErrSessionExpired, получено %v", err)
	}
	c.SetSession("MoodleSession=bad")
	if _, err := c.MonthEvents(ctx, 2026, 12); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("с плохой cookie ожидалась ErrSessionExpired, получено %v", err)
	}
	c.SetSession("good")
	if err := c.Check(ctx); err != nil {
		t.Fatalf("Check: %v", err)
	}
	evs, err := c.MonthEvents(ctx, 2026, 12)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("ожидалось 2 уникальных события, получено %d", len(evs))
	}
	var dl []Event
	for _, e := range evs {
		if IsDeadline(e) {
			dl = append(dl, e)
		}
	}
	if len(dl) != 1 || dl[0].ActivityName != "Практическое задание 3" || dl[0].Course.FullName == "" {
		t.Fatalf("дедлайны: %+v", dl)
	}

	// sesskey протух — клиент должен сам перечитать его и повторить запрос
	c.mu.Lock()
	c.sesskey = "stale"
	c.mu.Unlock()
	if _, err := c.MonthEvents(ctx, 2026, 12); err != nil {
		t.Fatalf("не восстановился после протухшего sesskey: %v", err)
	}
}

func TestCourses(t *testing.T) {
	srv := fakeMoodle(t, "good")
	c, _ := New(srv.URL)
	c.SetSession("good")
	ctx := context.Background()

	cs, err := c.Courses(ctx)
	if err != nil || len(cs) != 1 || cs[0].ID != 5 {
		t.Fatalf("Courses: %v %+v", err, cs)
	}
	acts, err := c.CourseActivities(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) != 3 {
		t.Fatalf("ожидалось 3 элемента, получено %d: %+v", len(acts), acts)
	}
	a := acts["964307"]
	if a.Name != "Практическое задание 3" || a.Type != "assign" || a.Section != "Материалы по дисциплине" || !strings.Contains(a.URL, "964307") {
		t.Errorf("задание: %+v", a)
	}
	if r := acts["949344"]; r.Name != "Памятка" || r.Type != "resource" {
		t.Errorf("файл без data-id/data-activityname: %+v", r)
	}
	if f := acts["923188"]; f.Section != "Балльно-рейтинговая система" {
		t.Errorf("раздел форума: %+v", f)
	}
}

func TestShortCourseName(t *testing.T) {
	cases := map[string]string{
		"Алгоритмы и структуры данных_Зачет (часть 1/3) [I.26-27]": "Алгоритмы и структуры данных",
		"Информатика_Экзамен_ЭВБО_ЭФБО (часть 1/1) [I.26-27]":      "Информатика",
		"Физкультура [I.26-27]": "Физкультура",
		"Просто курс":           "Просто курс",
	}
	for in, want := range cases {
		if got := ShortCourseName(in); got != want {
			t.Errorf("%q → %q, ожидалось %q", in, got, want)
		}
	}
}

func TestRetryAndCleanError(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, `<script>M.cfg={"sesskey":"K"};</script>`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	c.retry = []time.Duration{time.Millisecond, time.Millisecond}
	c.SetSession("x")
	if err := c.Check(context.Background()); err != nil {
		t.Fatalf("после двух 503 должен был пройти: %v", err)
	}
	if calls != 3 {
		t.Fatalf("ожидалось 3 попытки, было %d", calls)
	}

	// Сервер недоступен: ошибка без sesskey в тексте
	dead, _ := New("http://127.0.0.1:1")
	dead.retry = []time.Duration{time.Millisecond}
	dead.SetSession("x")
	dead.sesskey = "SECRET"
	err := dead.call(context.Background(), "core_calendar_get_calendar_monthly_view", map[string]any{}, nil)
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "СДО не отвечает") {
		t.Fatalf("ошибка: %v", err)
	}
	t.Logf("текст ошибки: %v", err)
}
