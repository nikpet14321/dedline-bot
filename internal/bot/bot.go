// Package bot — Telegram-бот: команды, рассылка и периодические проверки СДО и расписания.
package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/ai"
	"dedline-bot/internal/config"
	"dedline-bot/internal/pulse"
	"dedline-bot/internal/schedule"
	"dedline-bot/internal/sdo"
	"dedline-bot/internal/storage"
)

const cookieHelp = `Как обновить сессию:
1. Открой https://online-edu.mirea.ru в браузере и войди (через SSO и 2FA).
2. Нажми F12 → вкладка «Console» (Консоль), вставь и нажми Enter:
<code>document.cookie.match(/MoodleSession=([^;]+)/)[1]</code>
3. Скопируй получившуюся строку и пришли мне в личку:
<code>/cookie строка</code>

Не нажимай «Выход» в СДО в этом браузере — это завершит и мою сессию.

Чтобы не делать это вручную, подключи автоперезаход: /sso`

const ssoHelp = `<b>Автоперезаход в СДО через SSO</b>
С cookie SSO я сам захожу в СДО заново, когда её сессия истекает, — без пароля и 2FA.

1. Открой окно инкогнито (Cmd+Shift+N) и войди в https://online-edu.mirea.ru. На странице входа МИРЭА поставь галочку <b>«Запомнить меня»</b> — так сессия SSO живёт дольше.
2. В этой же вкладке открой https://sso.mirea.ru/realms/mirea/account (страница может написать об ошибке — это нормально).
3. Нажми F12 → вкладка «Application» (Приложение) → слева Cookies → https://sso.mirea.ru.
4. Найди строку <code>KEYCLOAK_IDENTITY</code>, скопируй её значение (Value) и пришли мне в личку:
<code>/sso значение</code>
5. Закрой окно инкогнито, <b>не нажимая «Выход»</b>.

⚠️ Эта cookie открывает вход во все сервисы МИРЭА через SSO, пока сессия жива. Никому её не показывай.`

type Bot struct {
	cfg      *config.Config
	api      *tgbotapi.BotAPI
	store    *storage.Store
	sdo      *sdo.Client
	sched    *schedule.Client
	checkNow chan struct{}

	teachers teacherCache // расписания преподавателей для приложения

	webPace, chatPace, filePace pace // см. limits.go
	heavy                       heavyGate

	members memberCache      // кто точно состоит в чате группы
	naming  map[int64]naming // кто сейчас вписывает предмет для файла; только для цикла обновлений

	pulse *pulse.Client // отметка на парах, см. pulse.go; nil — выключена в .env
	watch pulseWatch
	asked askedCache

	ai interface { // поддержка; nil — ИИ не настроен
		Answer(ctx context.Context, msgs []ai.Message) (string, error)
	}
	albums   map[int64]asking // последний альбом со скриншотами; только для цикла обновлений
	polls    pollTimers
	fileBase string // только для тестов: откуда скачивать файлы Telegram

	guesses guesses          // дедлайны из обычного текста, которые ждут подтверждения
	asking  map[int64]asking // от кого бот ждёт вопрос, идею или ответ; только для цикла обновлений

	from  topicRef     // из какой темы пришло сообщение, на которое отвечаем; только для цикла обновлений
	moved atomic.Int64 // новый ID группы, если она стала супергруппой

	settingsMu sync.Mutex                       // настройки из приложения меняем по одной: проверка и запись не должны разойтись
	settings   atomic.Pointer[storage.Settings] // копия из состояния: права и тихие часы спрашивают и под его блокировкой

	pinMu sync.Mutex // закреплённое сообщение правим по одному

	reloginMu   sync.Mutex // перезаход через SSO — по одному и не чаще раза в reloginEvery
	lastRelogin time.Time

	clock   func() time.Time // только для тестов: подмена текущего времени
	started time.Time        // когда запущен (для аптайма в /status)

	out func(chatID int64, text string, kb *tgbotapi.InlineKeyboardMarkup) // только для тестов: перехват отправки
}

func New(cfg *config.Config, store *storage.Store) (*Bot, error) {
	api, err := newTelegram(cfg.TelegramToken)
	if err != nil {
		return nil, fmt.Errorf("Telegram: %w", err)
	}
	client, err := sdo.New(cfg.SDOURL)
	if err != nil {
		return nil, err
	}

	session, fromEnv := pickSession(store, cfg.MoodleSession)
	if fromEnv {
		log.Printf("в .env новая cookie MoodleSession — беру её вместо сохранённой в %s", cfg.StateFile)
	}
	if session != "" {
		client.SetSession(session)
	}
	if err := client.SetSSOURL(cfg.SSOURL); err != nil {
		return nil, fmt.Errorf("SSO_URL: %w", err)
	}
	var ssoID string
	store.View(func(s *storage.State) { ssoID = s.SSOIdentity })
	if ssoID != "" {
		client.SetSSO(ssoID)
	}

	b := &Bot{
		cfg:      cfg,
		api:      api,
		store:    store,
		sdo:      client,
		sched:    schedule.New(cfg.ScheduleURL, cfg.Location),
		checkNow: make(chan struct{}, 1),
	}
	if cfg.AIURL != "" {
		b.ai = ai.New(cfg.AIURL, cfg.AIKey, cfg.AIModel)
	}
	if err := b.initPulse(); err != nil {
		return nil, fmt.Errorf("PULSE_URL: %w", err)
	}
	b.loadMove()
	b.loadSettings()
	store.Derive(derivePlaces)
	return b, nil
}

func (b *Bot) Run(ctx context.Context) {
	log.Printf("бот @%s запущен", b.api.Self.UserName)
	if b.cfg.AdminID == 0 {
		log.Printf("ВНИМАНИЕ: ADMIN_ID не задан — напиши боту /myid и впиши число в .env")
	}
	if b.groupID() == 0 {
		log.Printf("ВНИМАНИЕ: GROUP_CHAT_ID не задан — добавь бота в чат группы, напиши там /chatid и впиши число в .env")
	}
	b.setCommands()
	b.started = b.now()
	b.touchAlive(ctx) // если бот долго не работал — скажем об этом

	b.findGroup()
	b.recoverTickets(ctx)

	go b.checksLoop(ctx)
	go b.pulseLoop(ctx)
	b.startWebApp(ctx)

	updates := b.updates(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case upd := <-updates:
			if b.tooFast(upd.Update) {
				continue
			}
			switch {
			case upd.Message != nil:
				b.from = upd.topic
				b.handleMessage(ctx, upd.Message)
			case upd.CallbackQuery != nil:
				b.handleCallback(ctx, upd.CallbackQuery)
			}
		}
	}
}

func (b *Bot) setCommands() {
	cmds := tgbotapi.NewSetMyCommands(
		tgbotapi.BotCommand{Command: "deadlines", Description: "Ближайшие дедлайны из СДО"},
		tgbotapi.BotCommand{Command: "today", Description: "Пары сегодня"},
		tgbotapi.BotCommand{Command: "tomorrow", Description: "Пары завтра"},
		tgbotapi.BotCommand{Command: "week", Description: "Расписание на неделю"},
		tgbotapi.BotCommand{Command: "nextweek", Description: "Расписание на следующую неделю"},
		tgbotapi.BotCommand{Command: "exams", Description: "Зачёты, экзамены и сколько до сессии"},
		tgbotapi.BotCommand{Command: "add", Description: "Добавить личный дедлайн"},
		tgbotapi.BotCommand{Command: "manual", Description: "Свои дедлайны"},
		tgbotapi.BotCommand{Command: "notify", Description: "Что присылать мне в личку"},
		tgbotapi.BotCommand{Command: "files", Description: "Домашка и материалы к экзаменам"},
		tgbotapi.BotCommand{Command: "rules", Description: "Что сдавать лично, а что из дома"},
		tgbotapi.BotCommand{Command: "support", Description: "Задать вопрос о боте"},
		tgbotapi.BotCommand{Command: "idea", Description: "Предложить идею для бота"},
		tgbotapi.BotCommand{Command: "help", Description: "Что умеет бот"},
	)
	if b.appEnabled() {
		cmds.Commands = append([]tgbotapi.BotCommand{{Command: "app", Description: "Открыть приложение"}}, cmds.Commands...)
	}
	if _, err := b.api.Request(cmds); err != nil {
		log.Printf("не удалось задать меню команд: %v", err)
	}
}

// checksLoop — все проверки идут по очереди в одной горутине.
// Интервалы не ровные: каждый раз берётся случайное значение в пределах ±Jitter,
// чтобы запросы к сайтам не шли строго по часам.
func (b *Bot) checksLoop(ctx context.Context) {
	runAll := func() {
		b.checkDeadlines(ctx)
		b.checkNotifications(ctx)
		b.checkSchedule(ctx)
		b.checkCourses(ctx)
		b.checkGrades(ctx)
		b.checkSSO(ctx)
	}
	runAll()

	dl := time.NewTimer(b.jitter(b.cfg.DeadlineInterval))
	cr := time.NewTimer(b.jitter(b.cfg.CoursesInterval))
	sc := time.NewTimer(b.jitter(b.cfg.ScheduleInterval))
	ss := time.NewTimer(b.jitter(b.cfg.SSOInterval))
	gr := time.NewTimer(b.jitter(b.cfg.GradesInterval))
	defer gr.Stop()
	defer dl.Stop()
	defer cr.Stop()
	defer sc.Stop()
	defer ss.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-dl.C:
			b.checkDeadlines(ctx)
			b.checkNotifications(ctx)
			dl.Reset(b.jitter(b.cfg.DeadlineInterval))
		case <-cr.C:
			b.checkCourses(ctx)
			cr.Reset(b.jitter(b.cfg.CoursesInterval))
		case <-sc.C:
			b.checkSchedule(ctx)
			sc.Reset(b.jitter(b.cfg.ScheduleInterval))
		case <-gr.C:
			b.checkGrades(ctx)
			gr.Reset(b.jitter(b.cfg.GradesInterval))
		case <-ss.C:
			b.checkSSO(ctx)
			ss.Reset(b.jitter(b.cfg.SSOInterval))
		case <-b.checkNow:
			runAll()
		}
	}
}

// jitter возвращает d плюс-минус случайную долю cfg.Jitter (0.3 → от 0.7·d до 1.3·d).
func (b *Bot) jitter(d time.Duration) time.Duration {
	return jitterDur(d, b.cfg.Jitter)
}

func jitterDur(d time.Duration, frac float64) time.Duration {
	if frac <= 0 || d <= 0 {
		return d
	}
	if frac > 0.9 {
		frac = 0.9
	}
	k := 1 + frac*(2*rand.Float64()-1)
	return time.Duration(float64(d) * k)
}

func (b *Bot) triggerCheck() {
	select {
	case b.checkNow <- struct{}{}:
	default:
	}
}

// ---------- отправка ----------

func (b *Bot) send(ctx context.Context, chatID int64, text string) {
	b.sendKB(ctx, chatID, text, nil)
}

// sendKB отправляет сообщение с инлайн-кнопками (кнопки — под последней частью длинного текста).
// Если Telegram просит подождать, ждёт в фоне: команды остальных людей из-за этого стоять не должны.
func (b *Bot) sendKB(ctx context.Context, chatID int64, text string, kb *tgbotapi.InlineKeyboardMarkup) {
	if chatID == 0 {
		return
	}
	if b.out != nil {
		b.out(chatID, text, kb)
		return
	}
	parts := splitMessage(text, 4000)
	msgs := make([]tgbotapi.MessageConfig, len(parts))
	for i, part := range parts {
		msgs[i] = tgbotapi.NewMessage(chatID, part)
		msgs[i].ParseMode = tgbotapi.ModeHTML
		msgs[i].DisableWebPagePreview = true
	}
	if kb != nil {
		msgs[len(msgs)-1].ReplyMarkup = *kb
	}
	for i := range msgs {
		if wait := b.sendOnce(ctx, msgs[i]); wait > 0 {
			go b.sendLater(ctx, msgs[i:], wait)
			return
		}
	}
}

// sendOnce отправляет одно сообщение. wait — сколько Telegram просит подождать; 0 — отправлено или повторять незачем.
func (b *Bot) sendOnce(ctx context.Context, msg tgbotapi.MessageConfig) (wait time.Duration) {
	_, err := b.sendMessage(msg)
	if err == nil {
		return 0
	}
	var tgErr *tgbotapi.Error
	if errors.As(err, &tgErr) && tgErr.RetryAfter > 0 {
		return time.Duration(tgErr.RetryAfter) * time.Second
	}
	if tgErr != nil && tgErr.Code == http.StatusForbidden && msg.ChatID > 0 {
		b.unmeet(msg.ChatID) // человек остановил бота; вернётся — запомним снова
	}
	log.Printf("не удалось отправить сообщение в %d: %v", msg.ChatID, err)
	if topicGone(err) { // чтобы ничего не потерялось
		b.sendKB(ctx, b.cfg.AdminID, "⚠️ Не могу писать в тему группы: её закрыли или удалили. Напиши /topic в другой теме. Сообщение было такое:\n\n"+msg.Text, nil)
	}
	return 0
}

// sendLater досылает сообщения по порядку, выдерживая паузы, о которых просит Telegram. Каждое пробует ещё дважды.
func (b *Bot) sendLater(ctx context.Context, msgs []tgbotapi.MessageConfig, wait time.Duration) {
	for _, msg := range msgs {
		for range 2 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if wait = b.sendOnce(ctx, msg); wait == 0 {
				break
			}
		}
		if wait > 0 {
			log.Printf("не удалось отправить сообщение в %d: Telegram просит подождать ещё %s", msg.ChatID, wait)
		}
	}
}

func (b *Bot) sendAdmin(ctx context.Context, text string) {
	b.sendAdminKB(ctx, text, nil)
}

func (b *Bot) sendAdminKB(ctx context.Context, text string, kb *tgbotapi.InlineKeyboardMarkup) {
	if b.cfg.AdminID == 0 {
		log.Printf("[для админа] %s", text)
		return
	}
	b.addFeed(text, true)
	b.sendKB(ctx, b.cfg.AdminID, text, kb)
}

// noticeOwner пишет владельцу то, что он может выключить в настройках. Выключенное остаётся в ленте приложения.
func (b *Bot) noticeOwner(ctx context.Context, kind, text string, kb *tgbotapi.InlineKeyboardMarkup) {
	if b.muted(kind) {
		b.addFeed(text, true)
		return
	}
	b.sendAdminKB(ctx, text, kb)
}

// sendGroup пишет в общий чат. Пока чат не настроен — пишет админу, чтобы ничего не терялось.
func (b *Bot) sendGroup(ctx context.Context, text string) {
	b.sendGroupKB(ctx, text, nil)
}

func (b *Bot) sendGroupKB(ctx context.Context, text string, kb *tgbotapi.InlineKeyboardMarkup) {
	if b.groupID() == 0 {
		b.sendAdminKB(ctx, "(GROUP_CHAT_ID не задан, это сообщение ушло бы в чат группы)\n\n"+text, kb)
		return
	}
	b.addFeed(text, false)
	b.sendKB(ctx, b.groupID(), text, kb)
}

func (b *Bot) reply(m *tgbotapi.Message, text string) {
	b.replyKB(m, text, nil)
}

// replyKB отвечает на команду; в группе — ответом на сообщение с командой. Если бот пишет только в одну тему,
// на команды из остальных отвечает человеку в личку.
func (b *Bot) replyKB(m *tgbotapi.Message, text string, kb *tgbotapi.InlineKeyboardMarkup) {
	if kb == nil {
		b.replyMarkup(m, text, nil)
		return
	}
	b.replyMarkup(m, text, *kb)
}

// replyMarkup — то же с любой разметкой: кнопок web_app в библиотеке ещё нет.
func (b *Bot) replyMarkup(m *tgbotapi.Message, text string, markup any) {
	chat, replyTo := m.Chat.ID, m.MessageID
	if m.Chat.IsPrivate() {
		replyTo = 0
	} else if chat == b.groupID() && !b.seenByGroup(m) {
		if m.From == nil || m.From.IsBot { // анонимному админу в личку не написать
			return
		}
		chat, replyTo = m.From.ID, 0
	}
	parts := splitMessage(text, 4000)
	for i, part := range parts {
		msg := tgbotapi.NewMessage(chat, part)
		msg.ParseMode = tgbotapi.ModeHTML
		msg.DisableWebPagePreview = true
		msg.ReplyToMessageID = replyTo
		if i == len(parts)-1 && markup != nil {
			msg.ReplyMarkup = markup
		}
		if _, err := b.sendMessage(msg); err != nil {
			log.Printf("ответ в %d: %v", chat, err)
			return
		}
	}
}

func (b *Bot) replyScreen(m *tgbotapi.Message, sc screen) {
	b.replyKB(m, sc.text, sc.kb)
}

// ---------- команды ----------

func (b *Bot) isAdmin(m *tgbotapi.Message) bool {
	return m.From != nil && b.isAdminID(m.From.ID)
}

func (b *Bot) isAdminID(id int64) bool {
	return b.cfg.AdminID != 0 && id == b.cfg.AdminID
}

func (b *Bot) handleMessage(ctx context.Context, m *tgbotapi.Message) {
	if m.MigrateToChatID != 0 && m.Chat.ID == b.groupID() {
		b.groupMoved(m.MigrateToChatID)
		return
	}
	if m.Chat.ID == b.groupID() && m.From != nil && (m.SenderChat == nil || m.SenderChat.ID == m.Chat.ID) {
		b.rememberMember(m.From.ID)
	}
	if m.Chat.IsPrivate() && m.From != nil {
		b.meet(m.From.ID)
	}
	if m.Chat.IsPrivate() && b.handlePrivate(ctx, m) {
		return
	}
	if !m.IsCommand() {
		return
	}
	switch m.Command() {
	case "start", "help", "menu":
		if m.Command() == "start" && b.startFiles(m) {
			return
		}
		admin := b.isAdmin(m) && m.Chat.IsPrivate()
		b.replyMarkup(m, b.helpText(admin), b.withAppButton(menuKeyboard(admin, m.Chat.IsPrivate()), m.Chat.IsPrivate()))
	case "app":
		b.cmdApp(m)
	case "myid":
		if m.From != nil {
			b.reply(m, fmt.Sprintf("Твой Telegram ID: <code>%d</code>", m.From.ID))
		}
	case "chatid":
		b.reply(m, fmt.Sprintf("ID этого чата: <code>%d</code>", m.Chat.ID))
	case "deadlines", "dl":
		b.replyScreen(m, b.deadlinesScreen(viewer(m.Chat, m.From)))
	case "add":
		b.cmdAdd(ctx, m)
	case "manual", "mine":
		b.replyScreen(m, b.manualScreen(viewer(m.Chat, m.From), b.seesNames(m)))
	case "edit":
		b.cmdEdit(ctx, m)
	case "del":
		b.cmdDel(ctx, m)
	case "notify", "remind":
		b.cmdNotify(m)
	case "pulse":
		b.cmdPulse(ctx, m)
	case "files", "hw":
		b.cmdFiles(m)
	case "rules":
		b.cmdRules(m)
	case "support", "ask":
		b.cmdAsk(ctx, m, kindSupport)
	case "idea", "ideas":
		b.cmdAsk(ctx, m, kindIdea)
	case "inbox":
		if b.isAdmin(m) && m.Chat.IsPrivate() {
			b.replyScreen(m, b.inboxScreen())
		}
	case "exams", "exam", "session":
		b.replyScreen(m, b.examsScreen())
	case "today":
		b.replyScreen(m, b.dayScreen(time.Now().In(b.cfg.Location)))
	case "tomorrow":
		b.replyScreen(m, b.dayScreen(time.Now().In(b.cfg.Location).AddDate(0, 0, 1)))
	case "week":
		shift := 0
		if strings.Contains(strings.ToLower(m.CommandArguments()), "след") || strings.Contains(m.CommandArguments(), "next") {
			shift = 1
		}
		b.replyScreen(m, b.weekScreen(b.currentWeekMonday(shift), viewer(m.Chat, m.From)))
	case "nextweek":
		b.replyScreen(m, b.weekScreen(b.currentWeekMonday(1), viewer(m.Chat, m.From)))

	case "cookie":
		b.cmdCookie(ctx, m)
	case "sso":
		b.cmdSSO(ctx, m)
	case "topic":
		b.cmdTopic(ctx, m)
	case "pin":
		b.cmdPin(ctx, m)
	case "status":
		if b.isAdmin(m) {
			b.replyScreen(m, b.statusScreen())
		}
	case "check":
		if b.isAdmin(m) {
			b.triggerCheck()
			b.reply(m, "🔄 Запустил проверку СДО и расписания.")
		}
	}
}

func (b *Bot) helpText(admin bool) string {
	appHelp := ""
	if b.appEnabled() {
		appHelp = "\n/app — открыть приложение: всё то же, но нагляднее"
	}
	qr := ""
	if b.pulseOn() {
		qr = " и сообщение, когда на паре показывают QR"
	}
	free, ask := "", ""
	if b.aiOn() {
		free = ". Можно без команды: напиши мне в личку «в пятницу реферат по физике», и ИИ заполнит дедлайн сам (текст уйдёт внешнему сервису)"
		ask = "\n\nО расписании и дедлайнах можно спросить обычным сообщением в личку: «Когда следующая физика?», «Что сдать на этой неделе?». Ответит ИИ, вопрос и расписание уйдут внешнему сервису."
	}
	t := `🤖 Бот дедлайнов РТУ МИРЭА

/deadlines — ближайшие дедлайны из СДО. В личке сданное можно закрыть у себя
/today — пары сегодня
/tomorrow — пары завтра
/week — расписание на неделю
/nextweek — на следующую неделю
/exams — зачёты, экзамены и сколько до сессии
/add — добавить личный дедлайн: увидишь его только ты` + free + `
/manual — свои дедлайны
/notify — что присылать тебе в личку: напоминания о дедлайнах` + qr + `
/files — домашка и материалы к экзаменам
/rules — что сдавать лично, а что из дома
/support — задать вопрос о боте
/idea — предложить идею, можно анонимно
/chatid — ID этого чата
/myid — твой Telegram ID` + appHelp + `

` + b.groupHelp() + `Домашку и материалы к экзаменам от старосты и зама скачивай через /files.` + ask + `

Или просто жми кнопки 👇`
	if admin {
		t += `

<b>Команды владельца</b> (только в личке):
/cookie &lt;значение&gt; — обновить сессию СДО
/sso &lt;значение&gt; — подключить автоперезаход в СДО через SSO
/pulse — отметка на парах: что видно в «Пульсе» и кому пишу
/inbox — вопросы и идеи, которые ждут ответа
/status — состояние бота
/pin — заново закрепить список дедлайнов в группе
/topic — напиши в теме группы, и я буду писать только в неё
/check — проверить всё прямо сейчас`
	}
	return t
}

func (b *Bot) cmdCookie(ctx context.Context, m *tgbotapi.Message) {
	if !b.isAdmin(m) {
		return
	}
	// Сообщение с cookie сразу удаляем, чтобы оно не висело в переписке.
	if _, err := b.api.Request(tgbotapi.NewDeleteMessage(m.Chat.ID, m.MessageID)); err != nil {
		log.Printf("не удалось удалить сообщение с cookie: %v", err)
	}
	if !m.Chat.IsPrivate() {
		b.send(ctx, b.cfg.AdminID, "⚠️ Cookie нельзя присылать в общий чат! Я попытался удалить сообщение. Выйди из СДО, войди заново и пришли новую cookie сюда, в личку.")
		return
	}
	value := normSession(m.CommandArguments())
	if value == "" {
		b.reply(m, cookieHelp)
		return
	}
	if problem := b.applyCookie(ctx, value); problem != "" {
		b.reply(m, problem)
		return
	}
	b.reply(m, "✅ Сессия СДО работает. Сообщение с cookie удалено. Запускаю проверку.")
}

// applyCookie проверяет и сохраняет cookie СДО, потом запускает проверку.
// Пустая строка — всё хорошо, иначе — что ответить пользователю.
func (b *Bot) applyCookie(ctx context.Context, value string) (problem string) {
	old := b.sdo.Session()
	b.sdo.SetSession(value)
	checkCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := b.sdo.Check(checkCtx); err != nil {
		if old != "" {
			b.sdo.SetSession(old)
		}
		if errors.Is(err, sdo.ErrSessionExpired) {
			return "❌ С этой cookie СДО не пускает. Проверь, что скопировал значение целиком и что в браузере ты вошёл в СДО."
		}
		return "❌ Не удалось проверить cookie: " + esc(err.Error())
	}
	b.store.Update(func(s *storage.State) {
		s.MoodleSession = b.sdo.Session()
		s.SessionDead = false
	})
	b.triggerCheck()
	return ""
}

// deadlinesText — общие дедлайны и личные того, кто смотрит (0 — только общие).
func (b *Bot) deadlinesText(who int64) string { return b.deadlinesList(who, nil) }

// deadlinesList — то же, но без тех общих дедлайнов, для которых hide вернул true.
func (b *Bot) deadlinesList(who int64, hide func(d *storage.Deadline) bool) string {
	loc := b.cfg.Location
	now := time.Now().In(loc)
	var list []*storage.Deadline
	var dead bool
	var last time.Time
	b.store.View(func(s *storage.State) {
		dead = s.SessionDead
		last = s.LastDeadlineCheck
		for _, d := range s.Deadlines {
			if d.Time > now.Unix() && (hide == nil || !hide(d)) {
				c := *d
				list = append(list, &c)
			}
		}
	})
	list = append(list, b.personalDeadlines(who)...)
	total := len(list)
	list = b.withoutClosed(list, who)
	t := deadlinesByDay(list, loc, now)
	if n := total - len(list); n > 0 {
		if len(list) == 0 {
			t = "📋 <b>Дедлайны</b>\n\n🎉 Всё закрыто."
		}
		t = strings.TrimRight(t, "\n") + fmt.Sprintf("\n\n☑️ Закрыто у тебя: %d\n", n)
	}
	if dead {
		t += "\n⚠️ Нет доступа к СДО, список может быть неполным"
		if !last.IsZero() {
			t += " (обновлён " + last.In(loc).Format("02.01 15:04") + ")"
		}
		t += ". Владельцу бота нужно обновить сессию: /cookie или /sso в личке."
	}
	return t
}

// scheduleData копирует пары и отметки недель из состояния.
func (b *Bot) scheduleData() (map[string]storage.Lesson, []storage.WeekMark) {
	var lessons map[string]storage.Lesson
	var weeks []storage.WeekMark
	b.store.View(func(s *storage.State) {
		lessons = make(map[string]storage.Lesson, len(s.Lessons))
		for k, v := range s.Lessons {
			v.Groups = nil // в расписании своей группы не нужны и только мешали бы объединять пары подряд
			lessons[k] = v
		}
		weeks = append(weeks, s.ScheduleWeeks...)
	})
	return lessons, weeks
}

const noSchedule = "Расписание ещё не загружено (проверь SCHEDULE_GROUP в .env)."

func (b *Bot) lessonsText(day time.Time) string {
	lessons, weeks := b.scheduleData()
	if len(lessons) == 0 {
		return noSchedule
	}
	loc := b.cfg.Location
	return dayView(schedule.LessonsOn(lessons, day, loc), day, time.Now().In(loc), schedule.WeekTitle(weeks, day))
}

// weekText — расписание на неделю; shift=0 текущая, 1 следующая. В воскресенье «текущая» — уже следующая.
func (b *Bot) weekText(shift int) string { return b.weekScreen(b.currentWeekMonday(shift), 0).text }

func (b *Bot) statusText() string {
	loc := b.cfg.Location
	var sb strings.Builder
	b.store.View(func(s *storage.State) {
		ago := func(t time.Time) string {
			if t.IsZero() {
				return "ещё не было"
			}
			return t.In(loc).Format("02.01 15:04:05")
		}
		future := 0
		for _, d := range s.Deadlines {
			if d.Time > time.Now().Unix() {
				future++
			}
		}
		acts := 0
		for _, c := range s.Courses {
			acts += len(c.Activities)
		}
		sess := "✅ работает"
		if b.sdo.Session() == "" {
			sess = "❌ не задана (пришли /cookie)"
		} else if s.SessionDead {
			sess = "❌ истекла (пришли /cookie)"
		}
		fmt.Fprintf(&sb, "📊 <b>Состояние</b>\n\nСессия СДО: %s\n", sess)
		fmt.Fprintf(&sb, "Автоперезаход (SSO): %s\n", b.ssoStatus(s))
		fmt.Fprintf(&sb, "Дедлайнов впереди: %d (проверка: %s)\n", future, ago(s.LastDeadlineCheck))
		fmt.Fprintf(&sb, "Курсов: %d, элементов: %d (проверка: %s)\n", len(s.Courses), acts, ago(s.LastCoursesCheck))
		fmt.Fprintf(&sb, "Оценки: курсов %d (проверка: %s)\n", len(s.Grades), ago(s.LastGradesCheck))
		fmt.Fprintf(&sb, "Расписание %s: пар %d (проверка: %s)\n", esc(s.ScheduleGroupName), len(s.Lessons), ago(s.LastScheduleCheck))
		fmt.Fprintf(&sb, "Чат группы: %d\n", b.groupID())
		if s.TopicID != 0 && s.TopicChat == b.groupID() {
			fmt.Fprintf(&sb, "Тема: %s\n", topicRef{s.TopicID, s.TopicName}.label())
		}
		sb.WriteString(b.uptimeLines(s))
		if bk := b.store.Backups(); len(bk) > 0 {
			fmt.Fprintf(&sb, "Резервных копий: %d (последняя %s)\n", len(bk), backupDate(bk[len(bk)-1]))
		}
		for k, v := range s.LastErrors {
			fmt.Fprintf(&sb, "\n⚠️ %s: <code>%s</code>", esc(k), esc(v))
		}
	})
	return sb.String()
}

func normSession(v string) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(v), "MoodleSession="), `"' ;`)
}

func sessionHash(v string) string {
	h := sha256.Sum256([]byte(normSession(v)))
	return hex.EncodeToString(h[:])
}

// pickSession выбирает cookie СДО при запуске.
//
// Обычно главная — cookie из state.json: её мог прислать /cookie или обновить перезаход через SSO,
// и она свежее той, что когда-то вписали в .env. Но если в .env теперь другая cookie, чем
// при прошлом запуске, значит её только что поменяли руками — тогда берём её.
// fromEnv — cookie взята из .env вместо сохранённой.
func pickSession(store *storage.Store, envValue string) (session string, fromEnv bool) {
	env := normSession(envValue)
	store.Update(func(s *storage.State) {
		session = s.MoodleSession
		if env == "" {
			return
		}
		h := sessionHash(env)
		changed := h != s.EnvSessionHash
		// Раньше отпечаток не запоминался: тогда доверяем .env, только если сохранённая cookie уже не работает.
		if s.EnvSessionHash == "" && !s.SessionDead && s.MoodleSession != "" {
			changed = false
		}
		s.EnvSessionHash = h
		if session == "" || (changed && env != normSession(s.MoodleSession)) {
			fromEnv = session != ""
			session = env
			s.MoodleSession = env
			s.SessionDead = false // новую cookie надо проверить, а не считать мёртвой заранее
		}
	})
	return session, fromEnv
}
