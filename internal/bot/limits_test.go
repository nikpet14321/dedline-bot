package bot

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/ai"
	"dedline-bot/internal/storage"
)

func TestPace(t *testing.T) {
	var p pace
	r, now := rate{3, time.Second}, time.Now()
	count := func(id int64, at time.Time) (n int) {
		for range 10 {
			if p.allow(id, r, at) {
				n++
			}
		}
		return n
	}
	if a, b := count(1, now), count(2, now); a != 3 || b != 3 {
		t.Errorf("сразу: %d и %d", a, b)
	}
	if n := count(1, now.Add(2*time.Second)); n != 2 {
		t.Errorf("через две секунды: %d", n)
	}
	if n := count(1, now.Add(time.Hour)); n != 3 {
		t.Errorf("через час: %d", n)
	}
	for i := range int64(1500) {
		p.allow(100+i, r, now)
	}
	p.allow(1, r, now.Add(2*time.Hour))
	if len(p.next) > 10 {
		t.Errorf("помнит лишних: %d", len(p.next))
	}
}

func TestTooFast(tt *testing.T) {
	t := newFilesTest(tt)
	upd := func(from int64, chat, text string) tgbotapi.Update {
		m := &tgbotapi.Message{From: &tgbotapi.User{ID: from}, Chat: &tgbotapi.Chat{ID: 1, Type: chat}, Text: text}
		if text[0] == '/' {
			m.Entities = []tgbotapi.MessageEntity{{Type: "bot_command", Length: len(text)}}
		}
		return tgbotapi.Update{Message: m}
	}
	press := tgbotapi.Update{CallbackQuery: &tgbotapi.CallbackQuery{From: &tgbotapi.User{ID: 13}}}
	for name, c := range map[string]struct {
		u    tgbotapi.Update
		want bool
	}{
		"личка":           {upd(11, "private", "привет"), true},
		"команда в чате":  {upd(12, "supergroup", "/week"), true},
		"кнопка":          {press, true},
		"болтовня в чате": {upd(14, "supergroup", "привет"), false},
		"староста":        {upd(10, "private", "привет"), false},
	} {
		got := false
		for range chatRate.burst + 5 {
			got = t.b.tooFast(c.u)
		}
		if got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestWebRate(tt *testing.T) {
	t := newFilesTest(tt)
	last := 0
	for range webRate.burst + 5 {
		last, _ = t.c.do(999, "GET", "/api/feed", "")
	}
	if last != 429 {
		t.Errorf("частые запросы: %d", last)
	}
	if code, _ := t.c.do(11, "GET", "/api/feed", ""); code != 200 {
		t.Errorf("другому человеку мешает чужой счёт: %d", code)
	}
}

// lazyBody считает, сколько из него прочитали.
type lazyBody struct {
	io.Reader
	n atomic.Int64
}

func (l *lazyBody) Read(p []byte) (int, error) {
	n, err := l.Reader.Read(p)
	l.n.Add(int64(n))
	return n, err
}

func TestBigRequests(tt *testing.T) {
	t := newFilesTest(tt)
	t.c.do(11, "POST", "/api/tickets", `{"kind":"support","text":"вопрос"}`)
	send := func(id int64, path string) (int, int64) {
		body := &lazyBody{Reader: strings.NewReader(`{"photo":"` + strings.Repeat("A", maxPhotoBody-100) + `"}`)}
		r := httptest.NewRequest("POST", "/api/tickets"+path, body)
		r.Header.Set("Authorization", "tma "+signInit(id, "x", time.Now()))
		w := httptest.NewRecorder()
		t.c.h.ServeHTTP(w, r)
		return w.Code, body.n.Load()
	}
	for _, c := range []struct {
		id   int64
		path string
	}{{999, "/1/reply"}, {999, "/77/reply"}, {999, ""}, {10, "/1/reply"}} {
		if code, n := send(c.id, c.path); code != 404 && code != 403 || n != 0 {
			t.Errorf("%d %s: код %d, прочитано %d", c.id, c.path, code, n)
		}
	}
	if code, n := send(11, "/1/status"); code != 400 || n > 2*maxBody {
		t.Errorf("большой запрос не к картинке: код %d, прочитано %d", code, n)
	}

	// Больше maxHeavy сразу не пускает, от одного человека — по одному.
	var g heavyGate
	short, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	leave, err := g.enter(short, 1)
	if err != nil || g.take(1) {
		t.Fatal("второй запрос того же человека прошёл")
	}
	for id := range int64(maxHeavy - 1) {
		g.take(id + 2)
	}
	if _, err := g.enter(short, 50); err != errBusy {
		t.Errorf("сверх общего: %v", err)
	}
	leave()
	if !g.take(50) {
		t.Error("место не освободилось")
	}
}

type clientFunc func(*http.Request) (*http.Response, error)

func (f clientFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

// Ошибка сети повторяет адрес запроса, а в нём токен: ни в журнал, ни в чат он попасть не должен.
func TestTokenHidden(tt *testing.T) {
	t := newFilesTest(tt)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(tt.Output())
	next, broken := t.b.api.Client, true
	t.b.api.Client = quietClient{clientFunc(func(r *http.Request) (*http.Response, error) {
		if broken && strings.HasSuffix(r.URL.Path, "/sendMessage") {
			broken = false
			return nil, &url.Error{Op: "Post", URL: r.URL.String(), Err: errors.New("обрыв")}
		}
		return next.Do(r)
	}), "TOKEN"}
	t.b.from = topicRef{ID: 7, Name: "Дедлайны"}
	got := t.msg(adminID, tgbotapi.Message{Text: "/topic", Chat: &tgbotapi.Chat{ID: groupID, Type: "supergroup"}})
	t.want(got, "обрыв")
	broken = true
	t.msg(11, tgbotapi.Message{Text: "/myid"})
	if s := logs.String(); !strings.Contains(s, "обрыв") || strings.Contains(s+got, "TOKEN") {
		t.Errorf("токен виден:\n%s\n%s", s, got)
	}
	if err := hideToken(errors.New("parse https://x/botTOKEN/getMe"), "TOKEN"); strings.Contains(err.Error(), "TOKEN") {
		t.Error(err)
	}
}

// slowAI отвечает не сразу, чтобы запросы шли одновременно.
type slowAI struct {
	n     atomic.Int64
	reply string
}

func (f *slowAI) Answer(context.Context, []ai.Message) (string, error) {
	f.n.Add(1)
	time.Sleep(50 * time.Millisecond)
	return f.reply, nil
}

func TestSupportAILimit(tt *testing.T) {
	for _, reply := range []string{"ответ", needHumanToken} { // «не знаю» тоже стоит денег
		t := newFilesTest(tt)
		f := &slowAI{reply: reply}
		t.b.ai, t.b.cfg.AIDailyLimit = f, 3
		t.b.rememberMember(11)
		var wg sync.WaitGroup
		for i := range 10 {
			wg.Go(func() {
				x, err := t.b.openTicket(context.Background(), kindSupport, &tgbotapi.User{ID: 11}, false, said{text: fmt.Sprintf("вопрос %d", i)})
				if err == nil {
					_, err = t.b.answerTicket(context.Background(), x.ID)
				}
				if err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if n := f.n.Load(); n != 3 {
			t.Errorf("%s: обращений к ИИ %d", reply, n)
		}
	}
}

// Старые обращения стираются, но лимит от этого не обнуляется.
func TestLimitSurvivesTrim(tt *testing.T) {
	t := newFilesTest(tt)
	f := &slowAI{reply: "ответ"}
	t.b.ai, t.b.cfg.AIDailyLimit = f, 5
	t.b.store.Update(func(s *storage.State) {
		for range ticketKeep - 1 {
			s.TicketSeq++
			s.Tickets = append(s.Tickets, &storage.Ticket{ID: s.TicketSeq, Num: 1, Kind: kindIdea, Status: "new", Wait: true, UserID: 99, Msgs: []storage.TicketMsg{{From: fromUser, Text: "идея"}}})
		}
	})
	ok := 0
	for range maxUserPerDay + 5 {
		if code, _ := t.c.do(11, "POST", "/api/tickets", `{"kind":"support","text":"вопрос"}`); code == 200 {
			ok++
		}
	}
	if ok != maxUserPerDay || f.n.Load() != 5 {
		t.Errorf("принято %d, обращений к ИИ %d", ok, f.n.Load())
	}
}

func TestOwnerNotFlooded(tt *testing.T) {
	t := newFilesTest(tt)
	owner := fmt.Sprintf("sendMessage|%d", adminID)
	t.c.do(11, "POST", "/api/tickets", `{"kind":"support","text":"вопрос"}`)
	for range 40 { // закрыть и снова позвать
		t.c.do(11, "POST", "/api/tickets/1/status", `{"status":"closed"}`)
		t.c.do(11, "POST", "/api/tickets/1/human", `{}`)
	}
	if n := strings.Count(t.take(), owner); n != maxUserPerDay {
		t.Errorf("сообщений владельцу: %d", n)
	}
	if code, r := t.c.do(11, "POST", "/api/tickets/1/human", `{}`); code != 429 {
		t.Errorf("сверх лимита: %d %v", code, r)
	}

	// Картинка не загружается, если сообщение не примут.
	png := base64.StdEncoding.EncodeToString(testPNG)
	t.c.do(11, "POST", "/api/tickets/1/reply", `{"photo":"`+png+`"}`) // лимит
	t.b.store.Update(func(s *storage.State) {
		s.Contacts = nil
		for len(s.Tickets[0].Msgs) < maxTicketMsgs {
			s.Tickets[0].Msgs = append(s.Tickets[0].Msgs, storage.TicketMsg{From: fromOwner, Text: "x"})
		}
	})
	t.c.do(11, "POST", "/api/tickets/1/reply", `{"photo":"`+png+`"}`) // переписка заполнена
	t.c.do(11, "POST", "/api/tickets", `{"kind":"что-то","photo":"`+png+`"}`)
	if got := t.take(); strings.Contains(got, "фото загружено") {
		t.Errorf("загрузил зря:\n%s", got)
	}
}

func TestFileFlood(tt *testing.T) {
	t := newFilesTest(tt)
	t.pdf(10, "a", "Физика", "")
	n := 0
	for range fileRate.burst + 10 {
		if code, _ := t.c.do(11, "POST", "/api/files/1/send", `{}`); code == 200 {
			n++
		}
	}
	if n < fileRate.burst || n > fileRate.burst+1 {
		t.Errorf("отправлено %d", n)
	}
}

// Telegram просит подождать: команды остальных не стоят, а сообщение приходит позже, все части по порядку.
func TestRetryInBackground(tt *testing.T) {
	t := newFilesTest(tt)
	var mu sync.Mutex
	var got []string
	limited := true
	t.b.api.Client = clientFunc(func(r *http.Request) (*http.Response, error) {
		r.ParseForm()
		mu.Lock()
		defer mu.Unlock()
		body := `{"ok":true,"result":{"message_id":5}}`
		if limited {
			limited, body = false, `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":1}}`
		} else {
			got = append(got, r.Form.Get("text")[:1])
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	start := time.Now()
	t.b.send(context.Background(), 11, strings.Repeat("a", 3990)+"\n"+strings.Repeat("b", 3990))
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("ждал %s", d)
	}
	for range 60 {
		mu.Lock()
		s := strings.Join(got, "")
		mu.Unlock()
		if s == "ab" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("не дослал: %v", got)
}

// Имена тех, кто добавил дедлайн или файл, видят только участники группы.
func TestNamesHidden(tt *testing.T) {
	t := newFilesTest(tt)
	who := &tgbotapi.User{ID: 10, FirstName: "Аня (староста)", LastName: "<К>"}
	d, _ := t.b.saveManual(t.b.now().Add(72*time.Hour), "Физика", "Реферат (часть 1)", who, true)
	ctx, n := context.Background(), int(-d.ID)
	t.b.announceManual(ctx, &d)
	t.b.editManual(ctx, n, t.b.now().Add(96*time.Hour), "", "", who, 10, true)
	t.pdf(10, "a", "Физика", "")
	t.b.store.Update(func(s *storage.State) { s.Files[0].Author = userName(who) })
	t.b.announceFiles(ctx, 1)
	see := func(id int64) string {
		_, st := t.c.do(id, "GET", "/api/state", "")
		_, feed := t.c.do(id, "GET", "/api/feed", "")
		t.take()
		return fmt.Sprint(st["deadlines"], feed) + t.msg(id, tgbotapi.Message{Text: "/manual"}) +
			t.msg(id, tgbotapi.Message{Text: "/manual", Chat: &tgbotapi.Chat{ID: -999, Type: "group"}}) // чужая группа
	}
	if got := see(999); strings.Contains(got, "Аня") || strings.Contains(got, "староста)") || !strings.Contains(got, "Реферат (часть 1)") || !strings.Contains(got, "Домашка: Физика") || !strings.Contains(got, "Дедлайн изменён") {
		t.Errorf("посторонний видит:\n%s", got)
	}
	got := see(11)
	t.want(got, "addedBy:Аня (староста)", "(добавил(а) Аня", "(изменил(а) Аня", "Прислал(а) Аня", "добавил(а): Аня")
	t.b.removeManual(ctx, n, who, 10, true)
	if got := see(999); strings.Contains(got, "Аня") || !strings.Contains(got, "Дедлайн отменён") {
		t.Errorf("после удаления:\n%s", got)
	}
}

// Telegram завис: приложение всё равно открывается, только без имён.
func TestStateWithoutTelegram(tt *testing.T) {
	t := newFilesTest(tt)
	t.b.saveManual(t.b.now().Add(72*time.Hour), "Физика", "Реферат", &tgbotapi.User{ID: 10, FirstName: "Аня"}, true)
	stop := make(chan struct{})
	defer close(stop)
	t.b.api.Client = clientFunc(func(*http.Request) (*http.Response, error) {
		<-stop
		return nil, errors.New("обрыв")
	})
	start := time.Now()
	code, st := t.c.do(999, "GET", "/api/state", "")
	if got := fmt.Sprint(st["deadlines"]); code != 200 || !strings.Contains(got, "Реферат") || strings.Contains(got, "Аня") {
		t.Errorf("%d %s", code, got)
	}
	if d := time.Since(start); d > namesWait+time.Second {
		t.Errorf("ждал %s", d)
	}
}
