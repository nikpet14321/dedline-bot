package bot

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"dedline-bot/internal/schedule"
	"dedline-bot/internal/storage"
)

// Начало пар в МИРЭА → номер пары.
var pairStarts = map[string]int{
	"09:00": 1, "10:40": 2, "12:40": 3, "14:20": 4, "16:20": 5, "18:00": 6, "19:40": 7,
}

// minGap — с какого перерыва между парами считаем его окном. Обычные перерывы короче.
const minGap = time.Hour

type lessonType struct {
	emoji string
	name  string
}

// Типы занятий из поля CATEGORIES (и начала названия) в iCal МИРЭА.
var lessonTypes = map[string]lessonType{
	"ЛК":   {"📖", "лекция"},
	"ПР":   {"✏️", "практика"},
	"ЛАБ":  {"🔬", "лабораторная"},
	"СР":   {"📚", "самостоятельная работа"},
	"ДОП":  {"🧩", "доп. занятие"},
	"Конс": {"💬", "консультация"},
	"ЗАЧ":  {"✅", "зачёт"},
	"ЗД":   {"✅", "дифф. зачёт"},
	"Э":    {"🎓", "экзамен"},
	"КР":   {"📝", "курсовая работа"},
	"КП":   {"📝", "курсовой проект"},
}

// splitType делит «ЛК Интерфейсы ...» на тип и название.
func splitType(l storage.Lesson) (lessonType, string) {
	code := l.Category
	title := l.Summary
	if code == "" { // старые записи без CATEGORIES — берём первое слово названия
		if first, _, ok := strings.Cut(title, " "); ok {
			if _, known := lessonTypes[first]; known {
				code = first
			}
		}
	}
	if code != "" {
		title = strings.TrimSpace(strings.TrimPrefix(title, code+" "))
	}
	t, ok := lessonTypes[code]
	if !ok {
		t = lessonType{"📌", strings.ToLower(code)}
	}
	return t, title
}

// shortName: «Алпатов Алексей Николаевич» → «Алпатов А. Н.».
func shortName(full string) string {
	var out []string
	for _, person := range strings.Split(full, ",") {
		parts := strings.Fields(person)
		if len(parts) < 2 {
			out = append(out, strings.TrimSpace(person))
			continue
		}
		s := parts[0]
		for _, p := range parts[1:] {
			s += " " + string([]rune(p)[:1]) + "."
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func plural(n int, one, few, many string) string {
	n10, n100 := n%10, n%100
	switch {
	case n10 == 1 && n100 != 11:
		return one
	case n10 >= 2 && n10 <= 4 && (n100 < 12 || n100 > 14):
		return few
	}
	return many
}

// block — одна или несколько пар подряд с одним и тем же занятием,
// либо несколько занятий в одно время (подгруппы).
type block struct {
	from, to   int // номера пар (0 — нестандартное время)
	start, end time.Time
	lessons    []storage.Lesson
}

func (b block) pairsLabel(short bool) string {
	switch {
	case b.from == 0:
		return ""
	case b.from == b.to && short:
		return fmt.Sprint(b.from)
	case b.from == b.to:
		return fmt.Sprintf("%d пара", b.from)
	case short:
		return fmt.Sprintf("%d–%d", b.from, b.to)
	}
	return fmt.Sprintf("%d–%d пары", b.from, b.to)
}

func (b block) count() int {
	if b.from == 0 {
		return 1
	}
	return b.to - b.from + 1
}

func sameLesson(a, b storage.Lesson) bool {
	return a.Summary == b.Summary && a.Location == b.Location && a.Teacher == b.Teacher &&
		slices.Equal(a.Groups, b.Groups)
}

// buildBlocks группирует пары дня: одно время → один блок, одинаковые пары подряд → один блок.
func buildBlocks(occ []schedule.Occurrence) []block {
	var blocks []block
	for _, o := range occ {
		n := pairStarts[o.Start.Format("15:04")]
		if len(blocks) > 0 {
			last := &blocks[len(blocks)-1]
			if o.Start.Equal(last.start) && last.from == last.to { // подгруппы в одно время
				last.lessons = append(last.lessons, o.Lesson)
				if o.End.After(last.end) {
					last.end = o.End
				}
				continue
			}
			if len(last.lessons) == 1 && sameLesson(last.lessons[0], o.Lesson) &&
				o.Start.Sub(last.end) <= 40*time.Minute && n != 0 && last.to != 0 && n == last.to+1 {
				last.to = n
				last.end = o.End
				continue
			}
		}
		blocks = append(blocks, block{from: n, to: n, start: o.Start, end: o.End, lessons: []storage.Lesson{o.Lesson}})
	}
	return blocks
}

// isControl — зачёт, экзамен, курсовая или консультация перед ними.
func isControl(l storage.Lesson) bool {
	t, _ := splitType(l)
	switch t.name {
	case "зачёт", "дифф. зачёт", "экзамен", "курсовая работа", "курсовой проект", "консультация":
		return true
	}
	return false
}

func relDay(day, now time.Time) string {
	d := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location())
	n := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch int(d.Sub(n).Hours() / 24) {
	case 0:
		return "сегодня"
	case 1:
		return "завтра"
	}
	return ""
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// dayView — подробное расписание на день (/today, /tomorrow).
func dayView(occ []schedule.Occurrence, day, now time.Time, weekTitle string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "🗓 <b>%s</b>", capitalize(dayTitle(day)))
	if rel := relDay(day, now); rel != "" {
		sb.WriteString(" · " + rel)
	}
	if weekTitle != "" {
		sb.WriteString("\n<i>" + esc(weekTitle) + "</i>")
	}
	if len(occ) == 0 {
		sb.WriteString("\n\n😴 Пар нет — можно отдыхать")
		return sb.String()
	}

	isToday := relDay(day, now) == "сегодня"
	blocks := buildBlocks(occ)
	nextShown := false
	total := 0
	for i, b := range blocks {
		total += b.count()
		if i > 0 {
			if gap := b.start.Sub(blocks[i-1].end); gap >= minGap {
				fmt.Fprintf(&sb, "\n\n☕ <i>окно %s–%s</i>", blocks[i-1].end.Format("15:04"), b.start.Format("15:04"))
			}
		}

		head := b.start.Format("15:04") + "–" + b.end.Format("15:04")
		if label := b.pairsLabel(false); label != "" {
			head = "<b>" + label + "</b> · " + head
		}
		switch {
		case isToday && !now.Before(b.start) && now.Before(b.end):
			head += "  ▶️ <b>идёт сейчас</b>"
		case isToday && now.Before(b.start) && !nextShown:
			head += "  ⏭ через " + humanLeft(b.start.Sub(now))
			nextShown = true
		case isToday && !now.Before(b.end):
			head = "<s>" + stripTags(head) + "</s>"
		}
		sb.WriteString("\n\n" + head)

		for _, l := range b.lessons {
			t, title := splitType(l)
			fmt.Fprintf(&sb, "\n%s <b>%s</b>", t.emoji, esc(title))
			details := []string{"<i>" + esc(t.name) + "</i>"}
			if l.Location != "" {
				details = append(details, "📍 "+esc(l.Location))
			}
			if l.Teacher != "" {
				details = append(details, "👤 "+esc(l.Teacher)) // полное ФИО
			}
			sb.WriteString("\n" + strings.Join(details, " · "))
		}
	}
	fmt.Fprintf(&sb, "\n\n<i>%d %s · %s–%s</i>", total, plural(total, "пара", "пары", "пар"),
		blocks[0].start.Format("15:04"), blocks[len(blocks)-1].end.Format("15:04"))
	return sb.String()
}

func stripTags(s string) string {
	for _, t := range []string{"<b>", "</b>", "<i>", "</i>"} {
		s = strings.ReplaceAll(s, t, "")
	}
	return s
}

// packed — плотный день: пары и дедлайны совпали. Дедлайн весит как две пары: 4 пары и дедлайн или 2 пары и два дедлайна.
// То же правило в app.js (packed).
func packed(pairs, due int) bool { return pairs > 0 && due > 0 && pairs+2*due >= 6 }

// weekView — компактное расписание на неделю (/week, /nextweek). ds — дедлайны, чтобы показать их рядом с парами.
func weekView(lessons map[string]storage.Lesson, weeks []storage.WeekMark, monday, now time.Time, loc *time.Location, ds []*storage.Deadline) string {
	sunday := monday.AddDate(0, 0, 6)
	var sb strings.Builder
	if monday.Month() == sunday.Month() {
		fmt.Fprintf(&sb, "📅 <b>Неделя %d–%d %s</b>", monday.Day(), sunday.Day(), monthGen[sunday.Month()])
	} else {
		fmt.Fprintf(&sb, "📅 <b>Неделя %d %s – %d %s</b>", monday.Day(), monthGen[monday.Month()], sunday.Day(), monthGen[sunday.Month()])
	}
	if wt := schedule.WeekTitle(weeks, monday); wt != "" {
		sb.WriteString("\n<i>" + esc(wt) + "</i>")
	}

	due := map[string]int{}
	for _, d := range ds {
		due[time.Unix(d.Time, 0).In(loc).Format(dateKey)]++
	}
	total, gaps, gapTime := 0, 0, time.Duration(0)
	for i := 0; i < 7; i++ {
		day := monday.AddDate(0, 0, i)
		occ := schedule.LessonsOn(lessons, day, loc)
		n := due[day.Format(dateKey)]
		if n == 0 && len(occ) == 0 && (day.Weekday() == time.Saturday || day.Weekday() == time.Sunday) {
			continue
		}
		fmt.Fprintf(&sb, "\n\n<b>%s, %s</b>", capitalize(weekdayShort[day.Weekday()]), day.Format("02.01"))
		if rel := relDay(day, now); rel == "сегодня" {
			sb.WriteString(" · сегодня")
		}
		blocks, pairs := buildBlocks(occ), 0
		for _, b := range blocks {
			pairs += b.count()
		}
		total += pairs
		if packed(pairs, n) {
			sb.WriteString(" · 🔥 плотный день")
		}
		if n > 0 {
			fmt.Fprintf(&sb, "\n📌 сдать: %d %s", n, plural(n, "дедлайн", "дедлайна", "дедлайнов"))
		}
		if len(occ) == 0 {
			sb.WriteString("\n😴 пар нет")
			continue
		}
		for i, b := range blocks {
			if i > 0 {
				if gap := b.start.Sub(blocks[i-1].end); gap >= minGap {
					gaps++
					gapTime += gap
					fmt.Fprintf(&sb, "\n☕ <i>окно %s–%s</i>", blocks[i-1].end.Format("15:04"), b.start.Format("15:04"))
				}
			}
			for _, l := range b.lessons {
				t, title := splitType(l)
				num := b.pairsLabel(true)
				if num == "" {
					num = "•"
				}
				name := esc(title)
				if isControl(l) { // зачёты, экзамены и т.п. подписываем явно — их легко пропустить
					name = "<b>" + esc(capitalize(t.name)) + ":</b> " + name
				}
				line := fmt.Sprintf("\n<code>%s</code> %s %s %s", num, b.start.Format("15:04"), t.emoji, name)
				if l.Location != "" {
					line += " · " + esc(l.Location)
				}
				sb.WriteString(line)
			}
		}
	}
	if total == 0 {
		sb.WriteString("\n\n😴 На этой неделе пар нет")
	} else {
		fmt.Fprintf(&sb, "\n\n<i>Всего %d %s", total, plural(total, "пара", "пары", "пар"))
		if gaps > 0 {
			fmt.Fprintf(&sb, ", %d %s (%s)", gaps, plural(gaps, "окно", "окна", "окон"), humanLeft(gapTime))
		}
		sb.WriteString("</i>")
	}
	return sb.String()
}
