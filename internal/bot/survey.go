package bot

// Опрос старосте: как преподаватели принимают практические, контрольные и лабораторные. Бот сам присылает
// его, когда закончилась вторая учебная неделя, а владелец может отправить в любой момент. Ответ сразу становится
// правилом (см. rules.go). Что уже спросили, нигде не хранится: вопросы без ответа видно по правилам.

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/storage"
)

const (
	surveyAfter = 2                   // после какой учебной недели
	surveyHour  = 10                  // раньше не пишем
	surveyLate  = 21 * 24 * time.Hour // если бот не работал или его обновили позже, опрос уже не шлём сам
)

type question struct {
	subject, work string
	example       string        // одно из таких заданий
	rule          *storage.Rule // что указано сейчас, может быть и с прошлого семестра
	done          bool          // ответили в этом семестре
}

// weekStart — начало последней наступившей недели с номером n.
func weekStart(weeks []storage.WeekMark, n int, now time.Time) (start time.Time) {
	for _, w := range weeks {
		num, _, _ := strings.Cut(w.Title, " ")
		if num != strconv.Itoa(n) || !strings.Contains(strings.ToLower(w.Title), "недел") {
			continue
		}
		if t, err := time.ParseInLocation(dateKey, w.Start, now.Location()); err == nil && !t.After(now) && t.After(start) {
			start = t
		}
	}
	return start
}

// questions — все вопросы опроса: предметы из расписания, по которым в СДО есть такие работы.
func (b *Bot) questions() (list []question) {
	subjects := b.ruleSubjects()
	keys := make([]subjectKey, len(subjects))
	for i, s := range subjects {
		keys[i] = newSubjectKey(s)
	}
	asked := func(work string) bool { i := workOrder(work); return i > 0 && works[i-1].ask }
	now := b.now()
	b.store.View(func(s *storage.State) {
		add := func(course subjectKey, work, name string) {
			i := slices.IndexFunc(keys, course.same)
			if i < 0 || !asked(work) {
				return
			}
			at := slices.IndexFunc(list, func(q question) bool { return q.subject == subjects[i] && q.work == work })
			if at < 0 {
				list = append(list, question{subject: subjects[i], work: work, example: name})
			} else if name < list[at].example {
				list[at].example = name
			}
		}
		for _, c := range s.Courses {
			course := newSubjectKey(c.Name)
			for _, a := range c.Activities {
				if a.Type == "assign" {
					add(course, workByName(a.Name), a.Name)
				}
			}
		}
		for _, d := range s.Deadlines {
			add(newSubjectKey(d.Course), workOf(d), d.Name)
		}
		since := semesterStart(s.ScheduleWeeks, now)
		for i := range list {
			q, best := &list[i], 0
			for _, r := range s.Rules {
				if n := ruleLevel(&r, q.work, false); n > 0 && n >= best && newSubjectKey(r.Subject).same(newSubjectKey(q.subject)) {
					best, q.rule, q.done = n, &r, !r.At.Before(since)
				}
			}
		}
	})
	slices.SortFunc(list, func(x, y question) int {
		return cmp.Or(cmp.Compare(x.subject, y.subject), cmp.Compare(workOrder(x.work), workOrder(y.work)))
	})
	return list
}

// key — «хеш предмета:вид работ», так вопрос записан в кнопках.
func (q question) key() string { return subjectHash(q.subject) + ":" + q.work }

// splitAbout делит «хеш:вид:всё» на вопрос и режим: all — идём по всем вопросам, а не только по тем, где нет ответа.
func splitAbout(about string) (key string, all bool) {
	key, all = strings.CutSuffix(about, ":all")
	return key, all
}

func (b *Bot) questionOf(about string) *question {
	key, _ := splitAbout(about)
	list := b.questions()
	if i := slices.IndexFunc(list, func(q question) bool { return q.key() == key }); i >= 0 {
		return &list[i]
	}
	return nil
}

func unanswered(list []question) (n int) {
	for _, q := range list {
		if !q.done {
			n++
		}
	}
	return n
}

var errNoQuestions = apiErr{http.StatusConflict, "Спрашивать пока не о чем: практических, контрольных и лабораторных в СДО ещё не видно."}

// surveyCallback — кнопки опроса: s — начать, s:all — пройти заново, q:вопрос — показать, a:вариант:вопрос — ответить,
// o:вопрос — ответить словами, f:вопрос — следующий.
func (b *Bot) surveyCallback(ctx context.Context, by *tgbotapi.User, action, arg string) (screen, string) {
	list := b.questions()
	if len(list) == 0 {
		return screen{}, errNoQuestions.msg
	}
	if action == "s" {
		return b.nextQuestion(list, -1, arg == "all"), ""
	}
	mode := ""
	if action == "a" {
		mode, arg, _ = strings.Cut(arg, ":")
	}
	key, all := splitAbout(arg)
	i := slices.IndexFunc(list, func(q question) bool { return q.key() == key })
	if i < 0 {
		return screen{}, "Этого вопроса уже нет. Открой /rules"
	}
	q := list[i]
	switch action {
	case "q":
		return b.questionScreen(list, i, all), ""
	case "f":
		return b.nextQuestion(list, i, all), ""
	case "a":
		p := placeOf(mode)
		if p.id == "" {
			return screen{}, ""
		}
		if _, err := b.saveRules(ctx, by, []storage.Rule{{Subject: q.subject, Work: q.work, Place: p.id}}); err != nil {
			return screen{}, ruleErr(err)
		}
		return b.nextQuestion(b.questions(), i, all), "✅ " + courseAbbr(q.subject) + ": " + p.title
	case "o":
		if !b.aiOn() {
			return screen{}, errRuleNoAI.msg
		}
		b.setAsking(by.ID, asking{kind: kindRule, about: arg})
		return screen{fmt.Sprintf("✍️ <b>%s</b>, %s\n\nНапиши одним сообщением, как преподаватель их принимает. Например: «присылаем в СДО, потом отвечаем на консультации».\n\n<i>Текст разберёт ИИ, это внешний сервис.</i>", esc(q.subject), workTitle(q.work)),
			keyboard(row(btn("◀️ Назад", "r:q:"+arg)))}, ""
	}
	return screen{}, ""
}

// nextQuestion показывает следующий вопрос после i, а если их больше нет — итог.
func (b *Bot) nextQuestion(list []question, i int, all bool) screen {
	for i++; i < len(list); i++ {
		if all || !list[i].done {
			return b.questionScreen(list, i, all)
		}
	}
	home := row(btn("🏫 Как сдавать", "r:home"))
	if n := unanswered(list); n > 0 {
		return screen{fmt.Sprintf("📋 <b>Вопросы закончились</b>\n\nБез ответа: %d из %d. К ним можно вернуться когда угодно.", n, len(list)),
			keyboard(row(btn("↩️ К вопросам без ответа", "r:s")), home)}
	}
	return screen{fmt.Sprintf("✅ <b>Готово, спасибо!</b>\n\nВопросов: %d, ответ есть на каждый. Метки уже стоят у дедлайнов. О сроках очных работ бот больше не напоминает.", len(list)),
		keyboard(row(btn("🔁 Пройти заново", "r:s:all")), home)}
}

func (b *Bot) questionScreen(list []question, i int, all bool) screen {
	q := list[i]
	about := q.key()
	if all {
		about += ":all"
	}
	text := fmt.Sprintf("📋 <b>Как сдаём</b> · вопрос %d из %d\n\n<b>%s</b>\n%s, например «%s»", i+1, len(list), esc(q.subject), capitalize(workTitle(q.work)), esc(q.example))
	if q.rule != nil {
		p := placeOf(q.rule.Place)
		text += "\n\nСейчас указано: " + p.icon + " " + p.title
		if q.rule.Note != "" {
			text += " (" + esc(q.rule.Note) + ")"
		}
		if !q.done {
			text += ". Это с прошлого семестра, проверь."
		}
	}
	rows := [][]tgbotapi.InlineKeyboardButton{}
	for _, p := range places {
		rows = append(rows, row(btn(p.button, "r:a:"+p.id+":"+about)))
	}
	if b.aiOn() {
		rows = append(rows, row(btn("✍️ Другое, напишу словами", "r:o:"+about)))
	}
	rows = append(rows, row(btn("⏭ Пропустить", "r:f:"+about), btn("Закончить", "r:home")))
	return screen{text + "\n\nКак преподаватель их принимает? Если выбрать «Очно», бот не будет напоминать об их сроках.", keyboard(rows...)}
}

// ---------- отправка ----------

func surveyInvite(n int) screen {
	return screen{fmt.Sprintf("📋 <b>Как сдаём работы в этом семестре?</b>\n\nОтметь, какие практические, контрольные и лабораторные преподаватели принимают лично, а какие можно сдать из дома. Вопросов: %d, на каждый одна кнопка. Замы тоже могут ответить: у них есть команда /rules.\n\nОнлайн-тесты СДО бот и так считает заочными.", n),
		keyboard(row(btn("▶️ Начать", "r:s")))}
}

// sendSurvey отправляет опрос старосте в личку и говорит, кому он ушёл. Если старосты нет или бот не может ему написать,
// опрос приходит владельцу с подсказкой.
func (b *Bot) sendSurvey(ctx context.Context, n int) string {
	sc := surveyInvite(n)
	e, ok := b.head()
	why, fix := "Староста не выбран", "Выбери его: «Ещё» → «Настройки бота» → «Староста и замы»."
	if ok {
		name, member := b.memberName(e.ID)
		if member && b.canWriteTo(e.ID) {
			b.sendKB(ctx, e.ID, sc.text, sc.kb)
			return "Опрос отправлен старосте: " + name + "."
		}
		if why = "Старосте опрос не дошёл"; member {
			fix = "Нужно, чтобы " + name + " открыл(а) личку с ботом и нажал(а) «Старт»."
		} else {
			fix = "Не нашёл старосту в чате группы. Проверь роли: «Ещё» → «Настройки бота» → «Староста и замы»."
		}
	}
	b.sendAdminKB(ctx, sc.text+"\n\n⚠️ "+esc(why+", поэтому опрос пришёл тебе. "+fix), sc.kb)
	return why + ", поэтому опрос пришёл тебе в личку. " + fix
}

// surveyNow — владелец отправляет опрос сам.
func (b *Bot) surveyNow(ctx context.Context) (string, error) {
	n := len(b.questions())
	if n == 0 {
		return "", errNoQuestions
	}
	return b.sendSurvey(ctx, n), nil
}

// maybeSurvey раз в семестр присылает опрос, когда закончилась вторая учебная неделя.
func (b *Bot) maybeSurvey(ctx context.Context) {
	now := b.now()
	if b.quietNow() || now.Hour() < surveyHour {
		return
	}
	var due bool
	var semester string
	b.store.View(func(s *storage.State) {
		first := semesterStart(s.ScheduleWeeks, now)
		last := weekStart(s.ScheduleWeeks, surveyAfter, now)
		if first.IsZero() || last.Before(first) {
			return
		}
		semester = first.Format(dateKey)
		end := mondayOf(last).AddDate(0, 0, 7)
		due = s.SurveyFor != semester && !now.Before(end) && now.Sub(end) < surveyLate
	})
	if !due {
		return
	}
	n := unanswered(b.questions())
	if n == 0 { // СДО ещё не проверили или уже всё указали
		return
	}
	if err := b.store.Update(func(s *storage.State) { s.SurveyFor = semester }); err != nil { // иначе опрос приходил бы снова и снова
		log.Printf("опрос: %v", err)
		return
	}
	b.sendSurvey(ctx, n)
}
