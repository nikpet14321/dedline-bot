package bot

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"dedline-bot/internal/storage"
)

func gradesPage(rows ...string) string {
	return `<table class="user-grade">` + strings.Join(rows, "") + `</table>`
}

func gradeRow(id, name, grade, rng string, total bool) string {
	cls := "level2 item column-itemname"
	if total {
		cls = "level1 baggt column-itemname"
	}
	return fmt.Sprintf(`<tr><th id="row_%s_77" class="%s">%s</th><td class="column-grade">%s</td><td class="column-range">%s</td></tr>`, id, cls, name, grade, rng)
}

func TestGradesAndNotifications(t *testing.T) {
	f := &fakeSDO{alive: true, events: map[int64]int64{}, grades: map[string]string{
		"5": gradesPage(gradeRow("1", "ПР 1", "10,0", "0–20", false), gradeRow("2", "ПР 2", "-", "0–20", false), gradeRow("9", "Итог", "10,0", "0–100", true)),
	}}
	b, out := newTestBot(t, f)
	ctx := context.Background()
	b.store.Update(func(s *storage.State) {
		s.Courses["5"] = &storage.Course{ID: 5, Name: "Физика"}
	})
	notif := func(id int, typ, subj string) string {
		return fmt.Sprintf(`{"id":%d,"subject":%q,"smallmessage":"Преподаватель оставил отзыв &quot;отлично&quot;","contexturl":"https://sdo/mod/assign/view.php?id=3","contexturlname":"ПР 2","timecreated":1,"component":"mod_assign","eventtype":%q}`, id, subj, typ)
	}
	f.notifs = []string{notif(10, "assign_due_soon", "Скоро срок")}

	// Первый запуск: только запоминаем.
	b.checkNotifications(ctx)
	b.checkGrades(ctx)
	if got := take(out); len(got) != 0 {
		t.Fatalf("первый запуск должен быть молчаливым: %+v", got)
	}

	// Появились оценка, изменение итога, уведомление об оценке и ещё одно напоминание.
	f.mu.Lock()
	f.grades["5"] = gradesPage(gradeRow("1", "ПР 1", "12,0", "0–20", false), gradeRow("2", "ПР 2", "18,5", "0–20", false), gradeRow("9", "Итог", "30,5", "0–100", true))
	f.notifs = []string{notif(12, "assign_due_digest", "Сроки на неделе"), notif(11, "assign_notification", "Ваша работа оценена"), notif(10, "assign_due_soon", "Скоро срок")}
	f.mu.Unlock()

	b.checkNotifications(ctx)
	got := take(out)
	if len(got) != 1 || got[0].chat != adminID {
		t.Fatalf("ожидалось одно уведомление владельцу: %+v", got)
	}
	txt := got[0].text
	if !strings.Contains(txt, "Ваша работа оценена") || !strings.Contains(txt, "отзыв &#34;отлично&#34;") || strings.Contains(txt, "Сроки на неделе") {
		t.Fatalf("уведомление:\n%s", txt)
	}

	b.checkGrades(ctx)
	got = take(out)
	if len(got) != 1 {
		t.Fatalf("ожидалось одно сообщение об оценках: %+v", got)
	}
	txt = got[0].text
	t.Logf("\n%s", txt)
	for _, want := range []string{"Физика", "✏️ ПР 1: <b>12,0</b> / 20 (было 10,0)", "🆕 ПР 2: <b>18,5</b> / 20", "Σ Итог: <b>30,5</b> / 100"} {
		if !strings.Contains(txt, want) {
			t.Errorf("нет %q", want)
		}
	}
	var w storage.WeekStats
	b.store.View(func(s *storage.State) { w = s.Week })
	if w.NewGrades != 2 || w.Notifications != 1 {
		t.Fatalf("счётчики недели: оценок %d, уведомлений %d", w.NewGrades, w.Notifications)
	}

	// Повторная проверка без изменений — тишина.
	b.checkNotifications(ctx)
	b.checkGrades(ctx)
	if got := take(out); len(got) != 0 {
		t.Fatalf("без изменений писать нечего: %+v", got)
	}
}
