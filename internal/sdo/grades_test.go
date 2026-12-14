package sdo

import (
	"strings"
	"testing"
)

// Строки в том виде, в каком их отдаёт «Отчёт по пользователю» СДО МИРЭА (Moodle 4.5).
const userReportHTML = `<table class="generaltable boxaligncenter user-grade"><thead><tr>
<th id="itemname123" class="header column-itemname header c0">Элемент оценивания</th><th class="header column-grade">Оценка</th><th class="header column-range">Диапазон</th></tr></thead>
<tbody>
<tr><th id="row_501_77" class="level2 item b1b column-itemname cell c0"><a href="https://sdo/mod/assign/view.php?id=9"><img alt="Задание"><span class="accesshide">Задание</span> Практическая работа &quot;1&quot;</a></th>
<td class="level2 item b1b itemcenter column-grade cell c1"> 12,5

</td><td class="column-range">0–20</td></tr>
<tr><th id="row_502_77" class="level2 item b1b column-itemname cell c0">Посещаемость</th><td class="column-grade">-</td><td class="column-range">0–10</td></tr>
<tr><td colspan="3">разделитель</td></tr>
<tr><th id="row_600_77" class="level1 d1 baggt b1b column-itemname cell c0">Итоговая оценка за курс</th><td class="column-grade">45,0</td><td class="column-range">0–100</td></tr>
</tbody></table>`

func TestParseGrades(t *testing.T) {
	items, err := ParseGrades([]byte(userReportHTML))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("ожидалось 3 строки, получено %d: %+v", len(items), items)
	}
	a := items[0]
	if a.ID != "501" || a.Name != `Практическая работа "1"` || a.Grade != "12,5" || a.Range != "0–20" ||
		!strings.Contains(a.URL, "assign/view.php?id=9") || a.Total {
		t.Errorf("задание: %+v", a)
	}
	if items[1].Grade != "-" || items[1].URL != "" {
		t.Errorf("без оценки: %+v", items[1])
	}
	if !items[2].Total || items[2].ID != "600" {
		t.Errorf("итог курса: %+v", items[2])
	}
	if none, _ := ParseGrades([]byte(`<html>нет доступа</html>`)); len(none) != 0 {
		t.Error("без таблицы — пустой список")
	}
}

func TestReminderNotifications(t *testing.T) {
	for _, tt := range []string{"assign_due_soon", "assign_due_digest", "quiz_open_soon", "assign_overdue"} {
		if !IsReminderNotification(Notification{EventType: tt}) {
			t.Errorf("%s — напоминание, его дублирует бот", tt)
		}
	}
	for _, tt := range []string{"assign_notification", "posts", "attempt_grading_complete"} {
		if IsReminderNotification(Notification{EventType: tt}) {
			t.Errorf("%s надо пересылать", tt)
		}
	}
}
