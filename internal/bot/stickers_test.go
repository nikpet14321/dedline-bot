package bot

import (
	"fmt"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestStickerUpdate(t *testing.T) {
	ups, err := parseUpdates([]byte(`[
		{"update_id":1,"message":{"message_id":1,"chat":{"id":5,"type":"private"},"sticker":{"file_id":"a","emoji":"😀","is_animated":false,"is_video":false,"thumbnail":{"file_id":"ta"}}}},
		{"update_id":2,"message":{"message_id":2,"chat":{"id":5,"type":"private"},"sticker":{"file_id":"b","is_animated":true,"is_video":false,"thumbnail":{"file_id":"tb"}}}},
		{"update_id":3,"message":{"message_id":3,"chat":{"id":5,"type":"private"},"sticker":{"file_id":"c","is_animated":false,"is_video":true,"thumbnail":{"file_id":"tc"}}}},
		{"update_id":4,"message":{"message_id":4,"chat":{"id":5,"type":"private"},"sticker":{"file_id":"d","is_animated":false,"is_video":true}}}]`))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"a a 😀", "b tb ", "c tc ", "d  "} { // движущиеся — неподвижной картинкой
		s := readSticker(ups[i].Message.Sticker)
		if got := s.File + " " + s.Pic + " " + s.Emoji; got != want {
			t.Errorf("стикер %d: %q вместо %q", i, got, want)
		}
	}
}

func TestStickers(tt *testing.T) {
	t := newFilesTest(tt)
	ai := &fakeAI{reply: "ответ"}
	t.b.ai, t.b.cfg.AIDailyLimit = ai, 10
	smile := func(id string) *tgbotapi.Sticker { return &tgbotapi.Sticker{FileID: id, Emoji: "😀"} }
	bot := &tgbotapi.User{ID: 1, IsBot: true}
	owner := fmt.Sprintf("|%d|", adminID)

	// Без вопроса бот объясняет, куда прислать стикер.
	t.want(t.msg(11, tgbotapi.Message{Sticker: smile("s")}), "/support")

	// Вопрос стикером: ИИ молчит, владелец видит и стикер, и сообщение с кнопками.
	t.msg(11, tgbotapi.Message{Text: "/support"})
	t.want(t.msg(11, tgbotapi.Message{Sticker: smile("s1")}), "sendSticker"+owner, "стикер s1", "sendMessage"+owner, "😀 Стикер", "Передал владельцу")
	q, err := t.b.ticket(1)
	if err != nil || ai.calls != 0 || !q.Human || !q.Wait || q.Msgs[0].Sticker == nil {
		tt.Fatalf("вопрос: %+v, %v, ИИ %d", q, err, ai.calls)
	}

	// Владелец отвечает стикером на сам стикер, автор — на стикер владельца.
	onSticker := func(from int64, s *tgbotapi.Sticker) string {
		return t.msg(from, tgbotapi.Message{Sticker: s, ReplyToMessage: &tgbotapi.Message{From: bot, Sticker: smile("x"), ReplyMarkup: keyboard(row(btn("💬 Вопрос №1", ticketData("r", 1))))}})
	}
	t.want(onSticker(adminID, smile("s2")), "sendSticker|11|", "стикер s2", "t:r:1", "sendMessage|11", "ответ владельца бота", "Ответ отправлен автору")
	t.want(onSticker(11, smile("s3")), "sendSticker"+owner, "стикер s3")
	if got := onSticker(10, smile("s4")); !strings.Contains(got, "Такого обращения нет") || strings.Contains(got, "sendSticker") {
		t.Errorf("чужой ответил стикером: %s", got)
	}

	// Стикер посреди разговора с ИИ тоже уходит владельцу, и ИИ на него не отвечает.
	t.post(11, "tickets", `{"kind":"support","text":"где файлы?"}`, 200)
	t.take()
	calls := ai.calls
	t.press(11, "t:r:2")
	t.want(t.msg(11, tgbotapi.Message{Sticker: smile("s5")}), "sendSticker"+owner)
	if ai.calls != calls {
		t.Error("ИИ ответил на стикер")
	}

	// Анонимную идею стикер не раскрывает.
	t.press(11, "t:i")
	t.press(11, "t:a")
	if got := t.msg(11, tgbotapi.Message{Sticker: smile("s6")}); !strings.Contains(got, "аноним") || strings.Contains(got, "Аня") {
		t.Errorf("анонимная идея: %s", got)
	}
}

func TestStickersInApp(tt *testing.T) {
	t := newFilesTest(tt)
	t.post(11, "tickets", `{"kind":"support","text":"вопрос"}`, 200)
	t.press(11, "t:r:1")
	t.msg(11, tgbotapi.Message{Sticker: &tgbotapi.Sticker{FileID: "s1", Emoji: "😀"}})
	t.press(11, "t:r:1")
	t.msg(11, tgbotapi.Message{Sticker: &tgbotapi.Sticker{FileID: "s2", IsAnimated: true}}) // без картинки
	_, r := t.c.do(11, "GET", "/api/tickets", "")
	msgs := r["mine"].([]any)[0].(map[string]any)["msgs"].([]any)
	one, two := msgs[1].(map[string]any), msgs[2].(map[string]any)
	if one["sticker"] != true || one["emoji"] != "😀" || one["photo"] != true || two["sticker"] != true || two["photo"] != nil {
		t.Errorf("в приложении: %v %v", one, two)
	}
	if s := fmt.Sprint(r); strings.Contains(s, "s1") {
		t.Error("приложению незачем знать file_id")
	}
	for path, want := range map[string]int{"1": 200, "2": 404} {
		if w := t.raw(11, "/api/tickets/1/photo/"+path); w.Code != want {
			t.Errorf("картинка %s: %d", path, w.Code)
		}
	}
	if w := t.raw(10, "/api/tickets/1/photo/1"); w.Code != 404 {
		t.Errorf("чужой стикер: %d", w.Code)
	}

	// Кнопка «Стикер»: бот просит ответить на его сообщение, и ответ попадает в то же обращение.
	t.take()
	t.post(10, "tickets/1/sticker", `{}`, 404)
	t.post(11, "tickets/1/sticker", `{}`, 200)
	t.want(t.take(), "sendMessage|11", "✍️ Вопрос №1: ответь", "force_reply")
	t.want(t.msg(11, tgbotapi.Message{Sticker: &tgbotapi.Sticker{FileID: "s3"}, ReplyToMessage: &tgbotapi.Message{Text: "✍️ Вопрос №1: ответь на это сообщение стикером.", From: &tgbotapi.User{ID: 1, IsBot: true}}}), "стикер s3")
	t.post(adminID, "tickets/1/sticker", `{"owner":true}`, 200)
	t.fail["sendMessage 11"] = `{"ok":false,"error_code":403,"description":"Forbidden: bot can't initiate conversation with a user"}`
	t.post(11, "tickets/1/sticker", `{}`, 502)
	delete(t.fail, "sendMessage 11")
	t.post(11, "tickets/1/delete", `{}`, 200)
	t.post(adminID, "tickets/1/sticker", `{"owner":true}`, 409)
}

func TestBoostyLink(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "  ": "", "boosty.to/nik": "https://boosty.to/nik", " https://www.Boosty.to/nik/donate/?utm=1#x ": "https://boosty.to/nik/donate",
		"http://boosty.to/nik.k_1-a": "https://boosty.to/nik.k_1-a",
	} {
		if got, ok := boostyLink(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"boosty.to", "https://boosty.to/", "https://boosty.to.evil.ru/nik", "https://evil.ru/boosty.to/nik", "https://boosty.to@evil.ru/nik", "https://boosty.to:8443/nik",
		"https://user@boosty.to/nik", "javascript://boosty.to/%0aalert(1)", "tg://boosty.to/nik", "https://boosty.to/../nik", "https://boosty.to/a b", "nik", "https://boosty.to/" + strings.Repeat("a", 300)} {
		if got, ok := boostyLink(in); ok {
			t.Errorf("принял %q: %q", in, got)
		}
	}
}

func TestDonate(tt *testing.T) {
	t := newFilesTest(tt)
	link := func(id int64) any { _, r := t.c.do(id, "GET", "/api/state", ""); return r["donate"] }
	if link(11) != "" {
		t.Error("кнопка есть без ссылки")
	}
	t.post(11, "settings", `{"donate":"boosty.to/nik"}`, 403)
	t.post(10, "settings", `{"donate":"boosty.to/nik"}`, 403)
	t.post(adminID, "settings", `{"donate":"evil.ru/nik"}`, 400)
	if r := t.post(adminID, "settings", `{"donate":"boosty.to/nik"}`, 200); r["donate"] != "https://boosty.to/nik" {
		t.Errorf("настройки: %v", r["donate"])
	}
	if link(11) != "https://boosty.to/nik" {
		t.Errorf("приложению: %v", link(11))
	}
	t.b.loadSettings() // как после перезапуска
	if link(11) != "https://boosty.to/nik" {
		t.Error("ссылка не сохранилась")
	}
	t.post(adminID, "settings", `{"donate":""}`, 200)
	if link(11) != "" {
		t.Error("кнопка не убралась")
	}
}
