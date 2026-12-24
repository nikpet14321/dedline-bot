package bot

// Если работу сдают лично, важен не срок в СДО, а последняя пара до него. Накануне такой пары бот пишет в группу,
// а если пар до срока уже не осталось, предупреждает заранее.

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"dedline-bot/internal/schedule"
	"dedline-bot/internal/storage"
)

const (
	classEveHour  = 17                  // со скольких часов накануне напоминаем о последней паре
	classNoneWarn = 14 * 24 * time.Hour // за сколько до срока предупреждаем, что пар не осталось
	classNone     = "-"
)

// chance — последняя пара по предмету до срока. sub — номер подгруппы, пусто — пара у всей группы. other — это не
// практика (для лабораторных — не лабораторная), например лекция.
type chance struct {
	schedule.Occurrence
	sub   string
	other bool
}

type chanceDTO struct {
	Day   string `json:"day"`
	Clock string `json:"clock"`
	Room  string `json:"room,omitempty"`
	Type  string `json:"type"`
	Sub   string `json:"sub,omitempty"`
}

func (c chance) dto() chanceDTO {
	t, _ := splitType(c.Lesson)
	return chanceDTO{Day: c.Start.Format(dateKey), Clock: c.Start.Format("15:04"), Room: c.Lesson.Location, Type: t.name, Sub: c.sub}
}

func subgroupOf(l storage.Lesson) string {
	if m := subgroupRe.FindStringSubmatch(l.Summary); m != nil {
		return m[1]
	}
	return ""
}

// lastChances ищет последнюю пару по предмету до срока, для каждой подгруппы свою. Лабораторные сдают на лабораторных,
// остальное на практиках; если таких пар до срока нет, подойдёт любая. none — предмет в расписании есть, но пар до срока
// больше не осталось. Если предмета в расписании нет вовсе, судить не о чем.
func lastChances(lessons map[string]storage.Lesson, d *storage.Deadline, now time.Time, loc *time.Location) (list []chance, none bool) {
	due, key := time.Unix(d.Time, 0).In(loc), newSubjectKey(d.Course)
	own := map[string]storage.Lesson{}
	for id, l := range lessons {
		t, title := splitType(l)
		if !l.AllDay && !isControl(l) && t.name != "самостоятельная работа" && newSubjectKey(title).same(key) {
			own[id] = l
		}
	}
	if len(own) == 0 {
		return nil, false
	}
	want := "практика"
	if workOf(d) == "lab" {
		want = "лабораторная"
	}
	var all, best []chance
	for day, i := startOfDay(now), 0; !day.After(due) && i < examsHorizon; day, i = day.AddDate(0, 0, 1), i+1 {
		for _, o := range schedule.LessonsOn(own, day, loc) {
			if !o.Start.After(now) || !o.Start.Before(due) {
				continue
			}
			t, _ := splitType(o.Lesson)
			c := chance{o, subgroupOf(o.Lesson), t.name != want}
			all = append(all, c)
			if !c.other {
				best = append(best, c)
			}
		}
	}
	if len(best) == 0 {
		best = all
	}
	if len(best) == 0 {
		return nil, true
	}
	last := map[string]chance{} // дни идут по порядку, поэтому остаётся самая поздняя
	for _, c := range best {
		last[c.sub] = c
	}
	if common, ok := last[""]; ok { // пара у всей группы — шанс и для каждой подгруппы
		for sub, c := range last {
			if !c.Start.After(common.Start) {
				delete(last, sub)
			}
		}
		last[""] = common
	}
	return slices.SortedFunc(maps.Values(last), func(x, y chance) int {
		if n := x.Start.Compare(y.Start); n != 0 {
			return n
		}
		return strings.Compare(x.sub, y.sub)
	}), false
}

// remindClasses пишет в группу накануне последней пары, на которой ещё можно сдать работу лично.
func (b *Bot) remindClasses(ctx context.Context) {
	now, loc := b.now(), b.cfg.Location
	if b.quietNow() { // утром ещё успеем: пара впереди
		return
	}
	lessons, _ := b.scheduleData()
	if len(lessons) == 0 {
		return
	}
	type item struct {
		d    *storage.Deadline
		cs   []chance
		none bool
	}
	var list []item
	for _, d := range b.futureDeadlines() {
		if inPerson(d.Place) {
			cs, none := lastChances(lessons, d, now, loc)
			list = append(list, item{d, cs, none})
		}
	}
	due := map[string][]*storage.Deadline{} // пара → что на ней сдать
	when := map[string]chance{}
	var none []*storage.Deadline
	b.store.Update(func(s *storage.State) {
		live := map[string]string{} // о прошедших и перенесённых больше не помним
		for _, x := range list {
			key := strconv.FormatInt(x.d.ID, 10) + "|" + strconv.FormatInt(x.d.Time, 10) + "|"
			told := false
			for k, v := range s.ClassSent {
				if strings.HasPrefix(k, key) {
					live[k], told = v, true
				}
			}
			for _, c := range x.cs {
				if c.other && told { // о последней практике уже напомнили, про лекцию после неё не повторяем
					continue
				}
				day := startOfDay(c.Start)
				if now.Before(day.AddDate(0, 0, -1).Add(classEveHour*time.Hour)) || live[key+c.sub] == day.Format(dateKey) {
					continue
				}
				live[key+c.sub] = day.Format(dateKey)
				at := c.Start.Format(dateKey+"1504") + "|" + c.sub + "|" + c.Lesson.Summary
				due[at], when[at] = append(due[at], x.d), c
			}
			if x.none && !told && time.Unix(x.d.Time, 0).Sub(now) <= classNoneWarn {
				live[key] = classNone
				none = append(none, x.d)
			}
		}
		s.ClassSent = live
	})
	if len(due)+len(none) == 0 || b.muted(muteClass) {
		return
	}
	text, kb := classMessage(due, when, none, loc, now)
	b.sendGroupKB(ctx, text, kb)
}

func classMessage(due map[string][]*storage.Deadline, when map[string]chance, none []*storage.Deadline, loc *time.Location, now time.Time) (string, *tgbotapi.InlineKeyboardMarkup) {
	var sb strings.Builder
	var all []*storage.Deadline
	if len(due) > 0 {
		sb.WriteString("🏫 <b>Последняя пара, чтобы сдать лично</b>\n")
	}
	last := ""
	for _, at := range slices.Sorted(maps.Keys(due)) {
		c := when[at]
		if day := c.Start.Format(dateKey); day != last {
			last = day
			fmt.Fprintf(&sb, "\n📌 <b>%s, %s</b>\n", capitalize(relDay(c.Start, now)), dayTitle(c.Start))
		}
		sb.WriteString(pairLabel(c.Occurrence) + placeTail(c.Lesson) + "\n")
		for _, d := range due[at] {
			sb.WriteString("   " + classTask(d, loc) + "\n")
			all = append(all, d)
		}
	}
	if len(none) > 0 {
		if len(due) > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString("⚠️ <b>Сдать лично, но пар до срока больше нет</b>\n\n")
		for _, d := range none {
			sb.WriteString("• <b>" + esc(d.Course) + "</b>: " + classTask(d, loc) + "\n")
			all = append(all, d)
		}
		sb.WriteString("\nДоговоритесь с преподавателем заранее.")
	}
	return strings.TrimSpace(sb.String()), notifyKeyboard(all, loc)
}

// classTask — «загрузить и защитить: Практика 3, до пт 25.12 20:59 (только в аудитории)».
func classTask(d *storage.Deadline, loc *time.Location) string {
	name, do := esc(d.Name), "сдать"
	if d.URL != "" {
		name = fmt.Sprintf(`<a href="%s">%s</a>`, esc(d.URL), name)
	}
	if d.Place == placeBoth {
		do = "загрузить в СДО и защитить"
	}
	s := fmt.Sprintf("%s: %s, срок %s", do, name, shortDate(time.Unix(d.Time, 0).In(loc)))
	if d.PlaceNote != "" {
		s += " (" + esc(d.PlaceNote) + ")"
	}
	return s
}
