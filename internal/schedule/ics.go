package schedule

import (
	"regexp"
	"strings"
	"time"

	"dedline-bot/internal/storage"
)

const localLayout = "20060102T150405"

type icsProp struct {
	name   string
	params map[string]string
	value  string
}

// unfoldLines склеивает перенесённые строки iCal (продолжение начинается с пробела или таба).
func unfoldLines(data string) []string {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	data = strings.ReplaceAll(data, "\r", "\n")
	var out []string
	for _, line := range strings.Split(data, "\n") {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(out) > 0 {
			out[len(out)-1] += line[1:]
			continue
		}
		out = append(out, line)
	}
	return out
}

func parseProp(line string) (icsProp, bool) {
	head, value, ok := strings.Cut(line, ":")
	if !ok {
		return icsProp{}, false
	}
	parts := strings.Split(head, ";")
	p := icsProp{name: strings.ToUpper(parts[0]), params: map[string]string{}, value: value}
	for _, kv := range parts[1:] {
		k, v, _ := strings.Cut(kv, "=")
		p.params[strings.ToUpper(k)] = strings.Trim(v, `"`)
	}
	return p, true
}

func unescapeText(s string) string {
	r := strings.NewReplacer(`\n`, "\n", `\N`, "\n", `\,`, ",", `\;`, ";", `\\`, `\`)
	return r.Replace(s)
}

// parseTime приводит значение DTSTART/DTEND/EXDATE к локальному виду "20060102T150405".
func parseTime(value string, params map[string]string, loc *time.Location) (string, bool) {
	value = strings.TrimSpace(value)
	if params["VALUE"] == "DATE" || len(value) == 8 {
		return value, true
	}
	if strings.HasSuffix(value, "Z") {
		t, err := time.Parse(localLayout+"Z", value)
		if err != nil {
			return value, false
		}
		return t.In(loc).Format(localLayout), false
	}
	if tz := params["TZID"]; tz != "" {
		if l, err := time.LoadLocation(tz); err == nil && l.String() != loc.String() {
			if t, err := time.ParseInLocation(localLayout, value, l); err == nil {
				return t.In(loc).Format(localLayout), false
			}
		}
	}
	return value, false
}

// ParseICS разбирает iCal расписания МИРЭА в набор пар. Служебные события
// (номера недель, «Сессия») помечены TRANSP:TRANSPARENT и в пары не попадают.
func ParseICS(data string, loc *time.Location) map[string]storage.Lesson {
	lessons, _ := parseCalendar(data, loc)
	return lessons
}

// ParseWeeks возвращает служебные отметки: «1 неделя», «Сессия» и т.п.
func ParseWeeks(data string, loc *time.Location) []storage.WeekMark {
	_, weeks := parseCalendar(data, loc)
	return weeks
}

func parseCalendar(data string, loc *time.Location) (map[string]storage.Lesson, []storage.WeekMark) {
	lessons := map[string]storage.Lesson{}
	var weeks []storage.WeekMark
	var cur *storage.Lesson
	var transparent bool
	depth := 0 // вложенность внутри VEVENT (например, VALARM)

	for _, line := range unfoldLines(data) {
		if line == "" {
			continue
		}
		p, ok := parseProp(line)
		if !ok {
			continue
		}
		switch {
		case p.name == "BEGIN" && strings.EqualFold(p.value, "VEVENT"):
			cur = &storage.Lesson{}
			transparent = false
			depth = 0
			continue
		case p.name == "BEGIN" && cur != nil:
			depth++
			continue
		case p.name == "END" && cur != nil && depth > 0:
			depth--
			continue
		case p.name == "END" && strings.EqualFold(p.value, "VEVENT"):
			switch {
			case cur == nil:
			case transparent && cur.AllDay && cur.Summary != "":
				weeks = append(weeks, storage.WeekMark{Title: cur.Summary, Start: cur.Start, End: cur.End})
			case !transparent && cur.UID != "":
				lessons[cur.UID] = *cur
			}
			cur = nil
			continue
		}
		if cur == nil || depth > 0 {
			continue
		}

		switch p.name {
		case "UID":
			cur.UID = p.value
		case "CATEGORIES":
			cur.Category = strings.TrimSpace(strings.Split(unescapeText(p.value), ",")[0])
		case "SUMMARY":
			cur.Summary = strings.TrimSpace(unescapeText(p.value))
		case "LOCATION":
			cur.Location = strings.TrimSpace(unescapeText(p.value))
		case "DESCRIPTION":
			var teachers []string
			teachers, cur.Groups = parseDescription(unescapeText(p.value))
			cur.Teacher = strings.Join(teachers, ", ")
		case "DTSTART":
			cur.Start, cur.AllDay = parseTime(p.value, p.params, loc)
		case "DTEND":
			cur.End, _ = parseTime(p.value, p.params, loc)
		case "RRULE":
			cur.RRule = p.value
		case "EXDATE":
			for _, v := range strings.Split(p.value, ",") {
				t, _ := parseTime(v, p.params, loc)
				cur.ExDates = append(cur.ExDates, t)
			}
		case "TRANSP":
			transparent = strings.EqualFold(p.value, "TRANSPARENT")
		}
	}
	return lessons, weeks
}

var groupRe = regexp.MustCompile(`^\p{Lu}{2,6}-\d{2}-\d{2}`)

// parseDescription достаёт из описания пары преподавателей и группы. Сайт пишет их по-разному:
// «Преподаватель: Имя», «Преподаватели:» и имена с новой строки, «Группа: …», «Группы:» и список,
// а в календаре преподавателя группы часто идут вообще без заголовка.
func parseDescription(desc string) (teachers, groups []string) {
	var list *[]string // куда складываем строки под заголовком
	for _, line := range strings.Split(desc, "\n") {
		line = strings.TrimSpace(line)
		head, value, ok := strings.Cut(line, ":")
		switch {
		case line == "":
			list = nil
			continue
		case ok && strings.HasPrefix(head, "Преподавател"):
			list, line = &teachers, strings.TrimSpace(value)
		case ok && strings.HasPrefix(head, "Групп"):
			list, line = &groups, strings.TrimSpace(value)
		case list == nil && groupRe.MatchString(line):
			groups = append(groups, line)
			continue
		}
		if list != nil && line != "" {
			*list = append(*list, line)
		}
	}
	return teachers, groups
}
