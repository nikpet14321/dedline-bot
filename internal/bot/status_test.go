package bot

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"dedline-bot/internal/storage"
)

func TestStatusScreen(tt *testing.T) {
	t := newFilesTest(tt)
	t.at("2026-12-24 12:00")
	now := t.b.now()
	t.b.ai, t.b.cfg.AIDailyLimit = &fakeAI{}, 20
	t.b.cfg.DeadlineInterval, t.b.cfg.CoursesInterval, t.b.cfg.ScheduleInterval, t.b.cfg.GradesInterval = 10*time.Minute, 30*time.Minute, time.Hour, time.Hour
	set := func(change func(*storage.State)) { t.b.store.Update(change) }
	// rows — строки «группа/название=значение/оценка», группы по порядку.
	rows := func() string {
		t.Helper()
		_, r := t.c.do(adminID, "GET", "/api/status", "")
		var sb strings.Builder
		for _, g := range r["groups"].([]any) {
			g := g.(map[string]any)
			for _, x := range g["rows"].([]any) {
				x := x.(map[string]any)
				tone, _ := x["tone"].(string)
				fmt.Fprintf(&sb, "%s/%s=%s/%s\n", g["title"], x["label"], x["value"], tone)
			}
		}
		return sb.String()
	}
	set(func(s *storage.State) {
		s.SessionDead = false
		s.LastDeadlineCheck, s.LastCoursesCheck, s.LastGradesCheck, s.LastScheduleCheck = now, now, now, now
		s.AIParsed = map[string]int{"20261224|11": 2, "20261224|11|ask": 3, "20261224|10|ask": 1, "20261224|10|rule": 1, "20261223|10|ask": 9}
	})
	got := rows()
	t.want(got, "Главное/Сессия СДО=работает/ok", "Главное/Проверка СДО=24.12 12:00/\n", "Главное/Запросы к ИИ сегодня=7 из 20/\n", "Главное/Резервная копия=ещё нет/\n",
		"ИИ/Вопросы=4/", "ИИ/Дедлайны обычным текстом=2/", "ИИ/Правила «Как сдавать»=1/")
	if !strings.HasPrefix(got, "Главное/") || strings.Contains(got, "/bad") || strings.Contains(got, "Поддержка=") {
		t.Errorf("спокойный день:\n%s", got)
	}

	if _, err := t.b.store.Backup(now, 7); err != nil {
		t.Fatal(err)
	}
	t.want(rows(), "Резервная копия=24.12, всего 1/\n")

	// Через три дня всё стоит: сессия умерла, проверок и копий нет.
	t.at("2026-12-27 12:00")
	t.b.handleErr(t.Context(), "курсы", errors.New("нет сети"))
	set(func(s *storage.State) { s.SessionDead = true; s.AIParsed = map[string]int{"20261227|11|support": 20} })
	got = rows()
	t.want(got, "Главное/Сессия СДО=истекла/bad", "Проверка СДО=24.12 12:00/bad", "сегодня=20 из 20/bad", "Резервная копия=24.12, всего 1/bad", "Ошибки/курсы=нет сети/bad", "Поддержка=20/")
	if !strings.HasPrefix(got, "Главное/") {
		t.Errorf("главное не первым:\n%s", got)
	}

	t.post(adminID, "settings", `{"ai":false}`, 200)
	t.want(rows(), "сегодня=ИИ выключен, было 20/\n")
	t.b.ai = nil
	t.want(rows(), "сегодня=ИИ не подключён/\n")
}
