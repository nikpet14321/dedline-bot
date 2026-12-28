package bot

// Telegram Mini App: HTTP-сервер, кнопки для открытия приложения и лента событий.
// Приложение включается настройкой WEBAPP_URL; без неё бот работает как раньше.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

const (
	appButtonText = "📱 Открыть приложение"
	feedKeep      = 60 // сколько последних сообщений хранить для ленты
)

func (b *Bot) appEnabled() bool { return b.cfg.WebAppURL != "" }

// appLink — ссылка на приложение для группы: кнопки web_app Telegram разрешает только в личке.
// Без WEBAPP_LINK ведёт в личку с ботом, где кнопка уже есть.
func (b *Bot) appLink() string {
	switch {
	case !b.appEnabled():
		return ""
	case b.cfg.WebAppLink != "":
		return b.cfg.WebAppLink
	case b.api == nil || b.api.Self.UserName == "":
		return ""
	}
	return "https://t.me/" + b.api.Self.UserName + "?start=app"
}

// ---------- кнопки ----------

type webAppInfo struct {
	URL string `json:"url"`
}

type webAppButton struct {
	Text   string     `json:"text"`
	WebApp webAppInfo `json:"web_app"`
}

type anyKeyboard struct {
	Rows [][]any `json:"inline_keyboard"`
}

// withAppButton добавляет к кнопкам первую строку «Открыть приложение» (если оно включено).
func (b *Bot) withAppButton(kb *tgbotapi.InlineKeyboardMarkup, private bool) any {
	var out anyKeyboard
	if b.appEnabled() {
		if private {
			out.Rows = append(out.Rows, []any{webAppButton{appButtonText, webAppInfo{b.cfg.WebAppURL}}})
		} else if link := b.appLink(); link != "" {
			out.Rows = append(out.Rows, []any{tgbotapi.NewInlineKeyboardButtonURL(appButtonText, link)})
		}
	}
	if kb != nil {
		for _, r := range kb.InlineKeyboard {
			var line []any
			for _, x := range r {
				line = append(line, x)
			}
			out.Rows = append(out.Rows, line)
		}
	}
	if len(out.Rows) == 0 {
		return nil
	}
	return out
}

func (b *Bot) cmdApp(m *tgbotapi.Message) {
	if !b.appEnabled() {
		b.reply(m, "Приложение не настроено: владельцу бота нужно задать WEBAPP_URL в .env.")
		return
	}
	b.replyMarkup(m, "📱 <b>Расписание и дедлайны</b> в одном приложении.", b.withAppButton(nil, m.Chat.IsPrivate()))
}

// editWithApp заменяет сообщение экраном меню с кнопкой приложения. Возвращает текст ответа на нажатие.
func (b *Bot) editWithApp(m *tgbotapi.Message, sc screen) string {
	p := tgbotapi.Params{"text": sc.text, "parse_mode": tgbotapi.ModeHTML, "disable_web_page_preview": "true"}
	p.AddNonZero64("chat_id", m.Chat.ID)
	p.AddNonZero("message_id", m.MessageID)
	if err := p.AddInterface("reply_markup", b.withAppButton(sc.kb, m.Chat.IsPrivate())); err != nil {
		log.Printf("кнопки меню: %v", err)
	}
	if _, err := b.api.MakeRequest("editMessageText", p); err != nil {
		if strings.Contains(err.Error(), "message is not modified") {
			return "Уже актуально 👌"
		}
		log.Printf("редактирование сообщения: %v", err)
		return "Не получилось обновить, попробуй ещё раз"
	}
	return ""
}

// setMenuButton ставит кнопку приложения слева от поля ввода в личке с ботом.
// Если приложение выключили, возвращает обычную кнопку — но только если раньше ставили свою.
func (b *Bot) setMenuButton() {
	var cur string
	b.store.View(func(s *storage.State) { cur = s.MenuButtonURL })
	if cur == b.cfg.WebAppURL {
		return
	}
	var button any = map[string]string{"type": "default"}
	if b.appEnabled() {
		button = map[string]any{"type": "web_app", "text": "Открыть", "web_app": webAppInfo{b.cfg.WebAppURL}}
	}
	p := tgbotapi.Params{}
	if err := p.AddInterface("menu_button", button); err != nil {
		log.Printf("кнопка приложения: %v", err)
		return
	}
	if _, err := b.api.MakeRequest("setChatMenuButton", p); err != nil {
		log.Printf("не удалось задать кнопку приложения: %v", err)
		return
	}
	b.store.Update(func(s *storage.State) { s.MenuButtonURL = b.cfg.WebAppURL })
}

// ---------- лента событий ----------

func (b *Bot) addFeed(text string, admin bool) {
	b.store.Update(func(s *storage.State) {
		s.Feed = append(s.Feed, storage.FeedItem{At: b.now(), Text: text, Admin: admin})
		if n := len(s.Feed) - feedKeep; n > 0 {
			s.Feed = append([]storage.FeedItem(nil), s.Feed[n:]...)
		}
	})
}

// ---------- сервер ----------

// startWebApp запускает сервер приложения в фоне. Ошибка сервера не останавливает бота.
func (b *Bot) startWebApp(ctx context.Context) {
	b.setMenuButton()
	if !b.appEnabled() {
		return
	}
	ln, err := net.Listen("tcp", b.cfg.WebAppListen)
	if err != nil {
		log.Printf("приложение: не удалось занять %s: %v", b.cfg.WebAppListen, err)
		b.sendAdmin(ctx, "⚠️ Приложение не запустилось: адрес <code>"+esc(b.cfg.WebAppListen)+"</code> недоступен.\n<code>"+esc(err.Error())+
			"</code>\nСам бот работает. Проверь WEBAPP_LISTEN в .env.")
		return
	}
	srv := &http.Server{
		Handler:           b.webHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      6 * time.Minute, // проверка cookie и перезаход через SSO могут идти долго
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	go func() {
		log.Printf("приложение: слушаю %s, снаружи %s", ln.Addr(), b.cfg.WebAppURL)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("приложение: сервер остановился: %v", err)
		}
	}()
}

type access int

const (
	forAll    access = iota // любой, кто открыл приложение через бота (как и команды бота)
	forMember               // участники чата группы
	forAdmin                // только владелец
)

// apiErr — ошибка, текст которой можно показать пользователю.
type apiErr struct {
	code int
	msg  string
}

func (e apiErr) Error() string { return e.msg }

const (
	initDataMaxAge = 24 * time.Hour
	maxBody        = 16 << 10
)

type apiFunc func(ctx context.Context, r *http.Request, u webapp.User) (any, error)

func (b *Bot) webHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", webapp.Static())
	for pattern, h := range map[string]http.HandlerFunc{
		"GET /api/state":                  b.guard(forAll, b.apiState),
		"GET /api/schedule":               b.guard(forAll, b.apiSchedule),
		"GET /api/subjects":               b.guard(forAll, b.apiSubjects),
		"GET /api/subject":                b.guard(forAll, b.apiSubject),
		"GET /api/teachers":               b.guard(forAll, b.apiTeachers),
		"GET /api/teacher/{id}":           b.guard(forAll, b.apiTeacher),
		"GET /api/feed":                   b.guard(forAll, b.apiFeed),
		"GET /api/releases":               b.guard(forAll, b.apiReleases),
		"GET /api/files":                  b.guard(forAll, b.apiFiles), // участников группы проверяют сами обработчики
		"POST /api/files/{id}/send":       b.guard(forAll, b.apiSendFile),
		"POST /api/files/{id}/delete":     b.guard(forAll, b.apiDeleteFile),
		"POST /api/files/{id}/exam":       b.guard(forAll, b.apiFileExam),
		"GET /api/semesters":              b.guard(forMember, b.apiSemesters),
		"POST /api/semesters":             b.guard(forAdmin, b.apiNewSemester),
		"POST /api/semesters/{id}/return": b.guard(forAdmin, b.apiReturnSemester),
		"GET /api/tickets":                b.guard(forAll, b.apiTickets),
		"POST /api/tickets":               b.guard(forMember, b.apiOpenTicket, maxPhotoBody),
		"POST /api/tickets/{id}/{do}":     b.guard(forAll, b.apiTicketDo, maxPhotoBody), // чьё обращение, проверяет сам обработчик
		"GET /api/tickets/{id}/photo/{i}": b.guard(forAll, b.apiTicketPhoto),
		"GET /api/polls":                  b.guard(forMember, b.apiPolls),
		"POST /api/polls/{id}/vote":       b.guard(forMember, b.apiVote),
		"POST /api/deadlines":             b.guard(forMember, b.apiAddDeadline),
		"POST /api/deadlines/parse":       b.guard(forMember, b.apiParseDeadline),
		"POST /api/deadlines/close":       b.guard(forAll, b.apiCloseDeadline), // общие закрывают только участники, проверяет сам обработчик
		"POST /api/deadlines/{n}":         b.guard(forAll, b.apiEditDeadline),  // чей дедлайн, проверяет сам обработчик
		"POST /api/deadlines/{n}/delete":  b.guard(forAll, b.apiDeleteDeadline),
		"GET /api/rules":                  b.guard(forMember, b.apiRules),
		"POST /api/rules":                 b.guard(forMember, b.apiSaveRule), // менять может не каждый, проверяют сами обработчики
		"POST /api/rules/parse":           b.guard(forMember, b.apiParseRules),
		"POST /api/rules/confirm":         b.guard(forMember, b.apiConfirmRules),
		"POST /api/ask":                   b.guard(forMember, b.apiAsk),
		"GET /api/notify":                 b.guard(forMember, b.apiNotify),
		"POST /api/notify":                b.guard(forMember, b.apiSaveNotify),
		"GET /api/grades":                 b.guard(forAdmin, b.apiGrades),
		"GET /api/courses":                b.guard(forAdmin, b.apiCourses),
		"GET /api/notifications":          b.guard(forAdmin, b.apiNotifications),
		"GET /api/status":                 b.guard(forAdmin, b.apiStatus),
		"GET /api/settings":               b.guard(forAdmin, b.apiSettings),
		"POST /api/settings":              b.guard(forAdmin, b.apiSaveSettings),
		"GET /api/report":                 b.guard(forAdmin, b.apiReport),
		"POST /api/check":                 b.guard(forAdmin, b.apiCheck),
		"POST /api/pin":                   b.guard(forAdmin, b.apiPin),
		"POST /api/cookie":                b.guard(forAdmin, b.apiCookie),
		"POST /api/sso":                   b.guard(forAdmin, b.apiSSO),
	} {
		mux.HandleFunc(pattern, h)
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Нет такого запроса"})
	})
	return mux
}

// guard проверяет подпись Telegram, частоту запросов и права, вызывает fn и отдаёт JSON. limit — размер запроса,
// если обычного мало; такие большие запросы бот принимает по очереди.
func (b *Bot) guard(need access, fn apiFunc, limit ...int64) http.HandlerFunc {
	size := int64(maxBody)
	if len(limit) > 0 {
		size = limit[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "tma ")
		u, err := webapp.Validate(raw, b.cfg.TelegramToken, time.Now(), initDataMaxAge)
		if err != nil {
			msg := "Открой приложение кнопкой в личке с ботом."
			if errors.Is(err, webapp.ErrExpired) {
				msg = "Приложение открыто слишком давно. Закрой его и открой заново."
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
			return
		}
		if !b.webPace.allow(u.ID, webRate, time.Now()) {
			writeJSON(w, errTooOften.code, map[string]string{"error": errTooOften.msg})
			return
		}
		if need == forAdmin && !b.isAdminID(u.ID) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Это доступно только владельцу бота."})
			return
		}
		if need == forMember {
			if problem := b.memberProblem(u.ID); problem != "" {
				writeJSON(w, map[string]int{notMember: http.StatusForbidden, memberUnknown: http.StatusBadGateway}[problem], map[string]string{"error": problem})
				return
			}
		}
		b.meet(u.ID)
		if size > maxBody && (r.ContentLength < 0 || r.ContentLength > maxBody) {
			leave, err := b.heavy.enter(r.Context(), u.ID)
			if err != nil {
				writeJSON(w, errBusy.code, map[string]string{"error": errBusy.msg})
				return
			}
			defer leave()
		}
		r.Body = http.MaxBytesReader(w, r.Body, size)
		ctx := r.Context()
		if r.Method != http.MethodGet {
			ctx = context.WithoutCancel(ctx) // начатое действие доводим до конца, даже если приложение закрыли
		}
		data, err := fn(ctx, r, u)
		if err != nil {
			var ae apiErr
			if !errors.As(err, &ae) {
				log.Printf("приложение: %s %s: %v", r.Method, r.URL.Path, err)
				ae = apiErr{http.StatusInternalServerError, "Что-то сломалось на стороне бота. Попробуй ещё раз."}
			}
			writeJSON(w, ae.code, map[string]string{"error": ae.msg})
			return
		}
		if f, ok := data.(rawFile); ok {
			h := w.Header()
			h.Set("Content-Type", f.ctype)
			h.Set("Cache-Control", "no-store")
			h.Set("X-Content-Type-Options", "nosniff")
			w.Write(f.data)
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return apiErr{http.StatusBadRequest, "Не понял запрос приложения."}
	}
	return nil
}
