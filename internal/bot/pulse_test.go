package bot

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

type fakeLesson struct {
	id, start string
	open      bool
	until     string
}

// pulseTest — бот и Пульс, в котором вход уже выполнен.
type pulseTest struct {
	*filesTest
	lessons []fakeLesson
	present int
	private bool   // отметки группы закрыты
	code    string // ошибка вместо ответа
	calls   int
}

func pbNum(n int, v uint64) string {
	return string(binary.AppendUvarint(binary.AppendUvarint(nil, uint64(n)<<3), v))
}

func pbSub(n int, parts ...string) string {
	s := strings.Join(parts, "")
	return string(binary.AppendUvarint(binary.AppendUvarint(nil, uint64(n)<<3|2), uint64(len(s)))) + s
}

func newPulseTest(tt *testing.T) *pulseTest {
	t := &pulseTest{filesTest: newFilesTest(tt)}
	at := func(n int, s string) string {
		if s == "" {
			return ""
		}
		when, err := time.ParseInLocation("2006-01-02 15:04", s, t.b.cfg.Location)
		if err != nil {
			t.Fatal(err)
		}
		return pbSub(n, pbNum(1, uint64(when.Unix())))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.calls++
		out, mark := "", func(on bool) string {
			if on {
				return pbSub(7, pbSub(2))
			}
			return pbSub(7, pbSub(1))
		}
		req := make([]byte, r.ContentLength)
		r.Body.Read(req)
		switch r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] {
		case "GetAvailableLessonsOfVisitingLogs":
			for _, l := range t.lessons {
				var y, m, d int
				fmt.Sscanf(l.start, "%d-%d-%d", &y, &m, &d)
				if !strings.HasSuffix(string(req), pbNum(1, uint64(y))+pbNum(2, uint64(m))+pbNum(3, uint64(d))) {
					continue
				}
				access := at(1, l.until)
				if l.open {
					access += pbNum(2, 1)
				}
				start, _ := time.Parse("2006-01-02 15:04", l.start)
				out += pbSub(2, pbSub(3, pbSub(1, l.id), at(2, l.start), at(3, start.Add(90*time.Minute).Format("2006-01-02 15:04")),
					pbSub(4, pbSub(2, "Физика <b>")), pbSub(5, pbSub(2, "ПР")), pbSub(6, pbSub(2, "А-101")), pbSub(8, access)))
			}
		case "GetAttendanceInLessonForStudent":
			public := uint64(1)
			if t.private {
				public = 0
			}
			out = pbSub(1, pbSub(1, pbSub(2, pbSub(1, "log"), pbSub(2, "ГР-1")), pbNum(4, 1)), pbSub(2, mark(false))) + pbSub(4, pbNum(15, public))
		case "GetAttendanceForLesson":
			for i := range 5 {
				out += pbSub(1, pbSub(7, mark(i < t.present)))
			}
		case "GetAvailableVisitingLogsOfStudent":
			out = pbSub(2, pbSub(2, pbSub(2, "ГР-1")), pbNum(4, 1))
		default:
			t.Errorf("лишний запрос %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/grpc-web+proto")
		status := t.code
		if status == "" {
			status = "0"
			w.Write(append(binary.BigEndian.AppendUint32([]byte{0}, uint32(len(out))), out...))
		}
		end := "grpc-status: " + status + "\r\n"
		w.Write(append(binary.BigEndian.AppendUint32([]byte{0x80}, uint32(len(end))), end...))
	}))
	t.Cleanup(srv.Close)
	t.b.cfg.PulseURL, t.b.cfg.SSOURL = srv.URL, srv.URL+"/realms/mirea"
	t.b.sdo.SetSSO("tok")
	if err := t.b.initPulse(); err != nil {
		t.Fatal(err)
	}
	t.b.store.Update(func(s *storage.State) { s.Reach[11] = true })
	return t
}

// check проверяет Пульс в это время и возвращает, что бот отправил.
func (t *pulseTest) check(at string) string {
	t.Helper()
	t.at(at)
	t.take()
	t.b.checkPulse(context.Background())
	return t.take()
}

func (t *pulseTest) nothing(got string) {
	t.Helper()
	if strings.Contains(got, "sendMessage") {
		t.Errorf("лишнее сообщение: %s", got)
	}
}

func TestPulseQR(tt *testing.T) {
	t := newPulseTest(tt)
	t.lessons = []fakeLesson{{id: "p-1", start: "2026-12-28 10:40"}, {id: "p-2", start: "2026-12-28 12:40"}}
	t.nothing(t.check("2026-12-28 10:00"))
	t.nothing(t.check("2026-12-28 10:41"))
	t.present = 1
	got := t.check("2026-12-28 10:42")
	t.want(got, "sendMessage|11|", "sendMessage|10|", fmt.Sprintf("sendMessage|%d|", adminID), "Похоже, на паре показали QR", "2 пара", "Физика &lt;b&gt;", "А-101", "p:off:qr")
	if strings.Contains(got, fmt.Sprintf("sendMessage|%d", groupID)) || strings.Contains(got, "sendMessage|12|") {
		t.Errorf("не тому: %s", got)
	}
	t.present = 4 // об одной паре пишем один раз, и после перезапуска тоже
	t.nothing(t.check("2026-12-28 10:43"))
	t.b.watch = pulseWatch{}
	t.nothing(t.check("2026-12-28 10:44"))

	// Следующая пара: 11 выключил, 13 остановил бота, 12 вышел из группы.
	t.want(t.press(11, "p:off:qr"), "Больше не присылаю", "p:on:qr")
	t.status["13"] = "member"
	t.b.store.Update(func(s *storage.State) { s.Reach[12], s.Reach[13] = true, true })
	t.fail["sendMessage 13"] = `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`
	t.present = 2
	got = t.check("2026-12-28 12:41") // отметки уже были при первой же проверке
	if t.want(got, "sendMessage|10|", "sendMessage|13|"); strings.Contains(got, "sendMessage|11|") || strings.Contains(got, "sendMessage|12|") {
		t.Errorf("не тому: %s", got)
	}
	t.b.store.View(func(s *storage.State) {
		if s.Reach[12] || s.Reach[13] || !s.Reach[11] {
			t.Errorf("кому пишем: %v", s.Reach)
		}
	})
	t.want(t.press(11, "p:on:qr"), "Включено")
	if !t.b.pulseWants(11, pulseQR) {
		t.Error("не включилось обратно")
	}
}

func TestPulseHeadMarks(tt *testing.T) {
	for name, steps := range map[string][]fakeLesson{
		"доступ открыт":           {{}, {open: true, until: "2026-12-28 12:00"}},
		"доступ только закрыли":   {{open: true}, {}},
		"успели открыть и убрать": {{until: "2026-12-28 10:44"}},
	} {
		tt.Run(name, func(tt *testing.T) {
			t := newPulseTest(tt)
			for i, l := range steps {
				l.id, l.start = "p", "2026-12-28 10:40"
				t.lessons, t.present = []fakeLesson{l}, 0
				if i == len(steps)-1 {
					t.present = 3
				}
				if got := t.check(fmt.Sprintf("2026-12-28 10:%d", 45+i)); strings.Contains(got, "показали QR") {
					t.Errorf("отметил староста: %s", got)
				}
			}
			// Доступа давно нет, а отметок прибавилось.
			t.lessons = []fakeLesson{{id: "p", start: "2026-12-28 10:40"}}
			t.check("2026-12-28 10:50")
			t.present = 4
			t.want(t.check("2026-12-28 10:51"), "показали QR")
		})
	}
}

func TestPulseLate(tt *testing.T) {
	t := newPulseTest(tt)
	t.lessons, t.present = []fakeLesson{{id: "p", start: "2026-12-28 10:40"}}, 3
	t.nothing(t.check("2026-12-28 11:30")) // бот включили посреди пары
	t.present = 2                          // отметку сняли
	t.nothing(t.check("2026-12-28 11:31"))
	t.present = 3
	t.want(t.check("2026-12-28 11:32"), "показали QR")

	t = newPulseTest(tt) // чужие отметки не видны, своей нет
	t.lessons, t.present, t.private = []fakeLesson{{id: "p", start: "2026-12-28 10:40"}}, 3, true
	t.nothing(t.check("2026-12-28 10:41"))
}

func TestPulseOpen(tt *testing.T) {
	t := newPulseTest(tt)
	t.lessons = []fakeLesson{{id: "p-1", start: "2026-12-28 10:40"}, {id: "p-0", start: "2026-12-25 09:00", open: true, until: "2026-12-29 18:00"}}
	got := t.check("2026-12-28 10:30") // старосты нет — пишем владельцу
	t.want(got, fmt.Sprintf("sendMessage|%d|", adminID), "Открыли отметку группы", "25.12", "29.12 18:00", "/lessons/scheduled/p-0", "староста не выбран")
	if strings.Count(got, "sendMessage") != 1 {
		t.Errorf("лишнее: %s", got)
	}

	t.post(adminID, "settings", `{"who":10,"role":"head"}`, 200)
	t.lessons[0].open, t.lessons[0].until = true, "2026-12-28 12:10"
	got = t.check("2026-12-28 10:41")
	if t.want(got, "sendMessage|10|", "до <b>12:10</b>", "/lessons/scheduled/p-1", "p:off:open"); strings.Count(got, "sendMessage") != 1 || strings.Contains(got, "не выбран") || strings.Contains(got, "25.12") {
		t.Errorf("старосте: %s", got)
	}
	t.nothing(t.check("2026-12-28 10:42"))
	t.lessons[0].open = false
	t.nothing(t.check("2026-12-28 10:43"))
	t.lessons[0].open = true // открыли снова
	t.want(t.check("2026-12-28 10:44"), "sendMessage|10|")
	t.nothing(t.check("2026-12-28 12:30")) // срок вышел

	// Сразу несколько пар — одно сообщение.
	t.lessons = nil
	for i := range 12 {
		t.lessons = append(t.lessons, fakeLesson{id: fmt.Sprint("<", i), start: "2026-12-28 18:00", open: true})
	}
	got = t.check("2026-12-28 17:00")
	if t.want(got, "И ещё пар: 2."); strings.Count(got, "sendMessage") != 1 || strings.Contains(got, "scheduled") {
		t.Errorf("много пар: %s", got)
	}

	t.press(10, "p:off:open")
	t.lessons = []fakeLesson{{id: "n", start: "2026-12-28 18:00", open: true}}
	t.nothing(t.check("2026-12-28 17:10"))
}

func TestPulseButtons(tt *testing.T) {
	t := newPulseTest(tt)
	t.post(adminID, "settings", `{"who":10,"role":"head"}`, 200)
	got := t.msg(11, tgbotapi.Message{Text: "/notify"})
	if t.want(got, "✅ QR на паре", "p:t:qr"); strings.Contains(got, "p:t:open") {
		t.Errorf("доступ касается только старосты: %s", got)
	}
	t.want(t.msg(10, tgbotapi.Message{Text: "/notify"}), "p:t:qr", "p:t:open")
	t.press(11, "p:t:qr")
	if t.b.pulseWants(11, pulseQR) || !t.b.pulseWants(10, pulseQR) {
		t.Error("переключатель")
	}
	t.want(t.press(12, "p:t:qr"), notMember)
	t.want(t.press(12, "p:off:qr"), "Больше не присылаю") // выключить можно и после выхода из группы
	t.b.store.View(func(s *storage.State) {
		if s.PulseMute[pulseQR][12] {
			t.Error("запомнил выбор постороннего")
		}
	})
	t.press(11, "p:off:чужое")
	t.want(t.press(11, "p:all"), "только для владельца")
	t.want(t.press(11, "p:now"), "только для владельца")

	r := t.post(11, "notify", `{"pulse":"qr","set":true}`, 200)
	if list := r["pulse"].([]any); len(list) != 1 || list[0].(map[string]any)["on"] != true || r["on"] != false {
		t.Errorf("приложение: %v", r)
	}
	t.post(11, "notify", `{"pulse":"open","set":false}`, 400)
	t.post(12, "notify", `{"pulse":"qr","set":false}`, 403)
	if r := t.post(10, "notify", `{"pulse":"open","set":false}`, 200); len(r["pulse"].([]any)) != 2 || t.b.pulseWants(10, pulseOpen) {
		t.Errorf("староста: %v", r)
	}

	// Владелец выключает всё разом: Пульс больше не спрашиваем.
	t.want(t.press(adminID, "p:all"), "выключены для всех")
	t.lessons, t.present, t.calls = []fakeLesson{{id: "p", start: "2026-12-28 10:40"}}, 3, 0
	if t.nothing(t.check("2026-12-28 10:41")); t.calls != 0 {
		t.Error("Пульс выключен, а запросы идут")
	}
	if got := t.msg(11, tgbotapi.Message{Text: "/notify"}); strings.Contains(got, "p:t:") {
		t.Errorf("переключатель без Пульса: %s", got)
	}
}

func TestPulseReach(tt *testing.T) {
	t := newPulseTest(tt)
	t.b.store.Update(func(s *storage.State) { clear(s.Reach) })
	t.msg(11, tgbotapi.Message{Text: "/help"})
	t.want(t.msg(12, tgbotapi.Message{Text: "/help"}), "getChatMember") // не из группы
	if got := t.msg(12, tgbotapi.Message{Text: "/help"}); strings.Contains(got, "getChatMember") {
		t.Error("постороннего проверяем на каждое сообщение")
	}
	t.msg(14, tgbotapi.Message{Text: "/help", Chat: &tgbotapi.Chat{ID: groupID, Type: "supergroup"}})
	t.b.store.View(func(s *storage.State) {
		if len(s.Reach) != 1 || !s.Reach[11] {
			t.Errorf("запомнил: %v", s.Reach)
		}
	})
}

func TestPulseErrors(tt *testing.T) {
	t := newPulseTest(tt)
	t.lessons = []fakeLesson{{id: "p", start: "2026-12-28 10:40"}}
	t.code = "13"
	t.at("2026-12-28 10:41")
	ctx := context.Background()
	if a, b := t.b.checkPulse(ctx), t.b.checkPulse(ctx); a >= b || b > pulseIdle {
		t.Errorf("пауза не растёт: %v, %v", a, b)
	}
	t.code = ""
	if d := t.b.checkPulse(ctx); d != pulseEvery || t.b.watch.fails != 0 {
		t.Errorf("прошло: %v", d)
	}
	t.b.store.View(func(s *storage.State) {
		if s.LastErrors[pulseKey] != "" {
			t.Error("ошибка осталась")
		}
	})
	t.at("2026-12-28 03:00")
	t.calls = 0
	if t.b.checkPulse(ctx); t.calls != 0 {
		t.Error("ночью пар нет")
	}
	t.at("2026-12-28 11:00")
	t.present = 2
	t.want(t.b.pulseCheckup(ctx), "Вход работает", "ГР-1", "студент", "Пар сегодня: 1", "были 2 из 5")
	t.private = true
	t.want(t.b.pulseCheckup(ctx), "видна только твоя отметка")
	t.lessons = nil
	t.want(t.b.pulseCheckup(ctx), "проверить не на чем")
	t.take()
	if got := t.msg(11, tgbotapi.Message{Text: "/pulse"}); !strings.Contains(got, "Личные уведомления") {
		t.Errorf("не владельцу: %s", got)
	}
}
