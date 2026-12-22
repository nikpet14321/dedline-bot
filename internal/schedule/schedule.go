// Package schedule работает с открытым API расписания МИРЭА (schedule-of.mirea.ru).
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"dedline-bot/internal/storage"
)

type Client struct {
	base string
	http *http.Client
	loc  *time.Location
}

func New(base string, loc *time.Location) *Client {
	return &Client{base: base, http: &http.Client{Timeout: 40 * time.Second}, loc: loc}
}

type searchResp struct {
	Data []struct {
		ID             int    `json:"id"`
		TargetTitle    string `json:"targetTitle"`
		FullTitle      string `json:"fullTitle"`
		ScheduleTarget int    `json:"scheduleTarget"`
	} `json:"data"`
}

// Чьё расписание: так их нумерует API МИРЭА.
const (
	targetGroup   = 1
	targetTeacher = 2
)

// ErrNotFound — такого расписания на сайте нет.
var ErrNotFound = errors.New("расписание: не найдено")

func (c *Client) search(ctx context.Context, match string) (*searchResp, error) {
	body, err := c.get(ctx, c.base+"/schedule/api/search?limit=50&match="+url.QueryEscape(match))
	if err != nil {
		return nil, err
	}
	var r searchResp
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("поиск в расписании: %w", err)
	}
	return &r, nil
}

// Teacher — преподаватель в API расписания.
type Teacher struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// FindTeachers ищет преподавателей по части имени.
func (c *Client) FindTeachers(ctx context.Context, match string) ([]Teacher, error) {
	r, err := c.search(ctx, match)
	if err != nil {
		return nil, err
	}
	out := []Teacher{}
	for _, d := range r.Data {
		if d.ScheduleTarget != targetTeacher {
			continue
		}
		name := d.FullTitle
		if name == "" {
			name = d.TargetTitle
		}
		out = append(out, Teacher{d.ID, name})
	}
	return out, nil
}

// FindGroup ищет группу по точному названию и возвращает её id в API расписания.
func (c *Client) FindGroup(ctx context.Context, name string) (int, string, error) {
	r, err := c.search(ctx, name)
	if err != nil {
		return 0, "", err
	}
	for _, d := range r.Data {
		if d.ScheduleTarget == targetGroup && (strings.EqualFold(d.TargetTitle, name) || strings.EqualFold(d.FullTitle, name)) {
			return d.ID, d.TargetTitle, nil
		}
	}
	return 0, "", fmt.Errorf("группа %q не найдена в расписании", name)
}

// Calendar — расписание группы или преподавателя: пары и служебные отметки недель.
type Calendar struct {
	Lessons map[string]storage.Lesson
	Weeks   []storage.WeekMark
}

// Fetch скачивает iCal группы и разбирает его.
func (c *Client) Fetch(ctx context.Context, groupID int) (*Calendar, error) {
	return c.fetch(ctx, targetGroup, groupID)
}

// FetchTeacher скачивает расписание преподавателя.
func (c *Client) FetchTeacher(ctx context.Context, id int) (*Calendar, error) {
	return c.fetch(ctx, targetTeacher, id)
}

func (c *Client) fetch(ctx context.Context, target, id int) (*Calendar, error) {
	body, err := c.get(ctx, fmt.Sprintf("%s/schedule/api/ical/%d/%d", c.base, target, id))
	if err != nil {
		return nil, err
	}
	if !strings.Contains(string(body), "BEGIN:VCALENDAR") {
		return nil, fmt.Errorf("расписание: ответ не похож на iCal")
	}
	lessons, weeks := parseCalendar(string(body), c.loc)
	return &Calendar{Lessons: lessons, Weeks: weeks}, nil
}

// WeekTitle — отметки, действующие в день day: «16 неделя», «18 неделя · Сессия».
func WeekTitle(weeks []storage.WeekMark, day time.Time) string {
	d := day.Format("20060102")
	var titles []string
	for _, w := range weeks {
		if w.Start <= d && d < w.End {
			titles = append(titles, w.Title)
		}
	}
	return strings.Join(titles, " · ")
}

func (c *Client) get(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; mirea-deadline-bot)")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("расписание: HTTP %d", resp.StatusCode)
	}
	return body, nil
}

// ---------- повторения и пары на конкретный день ----------

type rrule struct {
	freq     string
	interval int
	until    time.Time
	byDay    map[time.Weekday]bool
}

var dayCodes = map[string]time.Weekday{"MO": time.Monday, "TU": time.Tuesday, "WE": time.Wednesday,
	"TH": time.Thursday, "FR": time.Friday, "SA": time.Saturday, "SU": time.Sunday}

func parseRRule(s string) rrule {
	r := rrule{interval: 1}
	for _, part := range strings.Split(s, ";") {
		k, v, _ := strings.Cut(part, "=")
		switch strings.ToUpper(k) {
		case "FREQ":
			r.freq = strings.ToUpper(v)
		case "INTERVAL":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				r.interval = n
			}
		case "UNTIL":
			if t, err := time.Parse(localLayout+"Z", v); err == nil {
				r.until = t
			} else if t, err := time.Parse("20060102", v); err == nil {
				r.until = t.Add(24*time.Hour - time.Second)
			}
		case "BYDAY":
			r.byDay = map[time.Weekday]bool{}
			for _, d := range strings.Split(v, ",") {
				d = strings.TrimLeft(d, "+-0123456789")
				if wd, ok := dayCodes[strings.ToUpper(d)]; ok {
					r.byDay[wd] = true
				}
			}
		}
	}
	return r
}

// dayNumber — номер календарного дня, не зависящий от перехода на летнее время.
func dayNumber(t time.Time) int {
	return int(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// mondayNumber — номер дня понедельника недели, в которую попадает t.
func mondayNumber(t time.Time) int {
	return dayNumber(t) - (int(t.Weekday())+6)%7
}

// Occurrence — конкретная пара в конкретный день.
type Occurrence struct {
	Lesson storage.Lesson
	Start  time.Time
	End    time.Time
}

// occursOn проверяет, есть ли пара в день day, и возвращает её время.
func occursOn(l storage.Lesson, day time.Time, loc *time.Location) (Occurrence, bool) {
	if l.AllDay {
		return Occurrence{}, false
	}
	start, err := time.ParseInLocation(localLayout, l.Start, loc)
	if err != nil {
		return Occurrence{}, false
	}
	end, err := time.ParseInLocation(localLayout, l.End, loc)
	if err != nil {
		end = start.Add(90 * time.Minute)
	}
	dur := end.Sub(start)
	day = day.In(loc)
	occStart := time.Date(day.Year(), day.Month(), day.Day(), start.Hour(), start.Minute(), start.Second(), 0, loc)
	occ := Occurrence{Lesson: l, Start: occStart, End: occStart.Add(dur)}

	if l.RRule == "" {
		return occ, dayNumber(start) == dayNumber(day)
	}
	r := parseRRule(l.RRule)
	if dayNumber(day) < dayNumber(start) {
		return Occurrence{}, false
	}
	if !r.until.IsZero() && occStart.After(r.until) {
		return Occurrence{}, false
	}
	switch r.freq {
	case "DAILY":
		if (dayNumber(day)-dayNumber(start))%r.interval != 0 {
			return Occurrence{}, false
		}
	case "WEEKLY":
		if r.byDay != nil {
			if !r.byDay[day.Weekday()] {
				return Occurrence{}, false
			}
		} else if day.Weekday() != start.Weekday() {
			return Occurrence{}, false
		}
		if ((mondayNumber(day)-mondayNumber(start))/7)%r.interval != 0 {
			return Occurrence{}, false
		}
	default:
		return Occurrence{}, false // другие виды повторений в расписании МИРЭА не встречаются
	}
	key := occStart.Format(localLayout)
	date := occStart.Format("20060102")
	for _, ex := range l.ExDates {
		if ex == key || ex == date {
			return Occurrence{}, false
		}
	}
	return occ, true
}

// LessonsOn возвращает пары на указанный день, отсортированные по времени.
func LessonsOn(lessons map[string]storage.Lesson, day time.Time, loc *time.Location) []Occurrence {
	var out []Occurrence
	for _, l := range lessons {
		if o, ok := occursOn(l, day, loc); ok {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].Lesson.Summary < out[j].Lesson.Summary
	})
	return out
}

// ---------- сравнение версий расписания ----------

var weekdayRu = [...]string{"вс", "пн", "вт", "ср", "чт", "пт", "сб"}

// timing — человекочитаемое время пары: «пн 09:00–10:30, раз в 2 недели (14.09–30.12)».
func timing(l storage.Lesson, loc *time.Location) string {
	start, err := time.ParseInLocation(localLayout, l.Start, loc)
	if err != nil {
		if d, err := time.ParseInLocation("20060102", l.Start, loc); err == nil {
			return d.Format("02.01.2006")
		}
		return l.Start
	}
	s := weekdayRu[start.Weekday()] + " " + start.Format("15:04")
	if end, err := time.ParseInLocation(localLayout, l.End, loc); err == nil {
		s += "–" + end.Format("15:04")
	}
	if l.RRule == "" {
		return s + ", " + start.Format("02.01")
	}
	r := parseRRule(l.RRule)
	switch {
	case r.freq == "WEEKLY" && r.interval == 1:
		s += ", каждую неделю"
	case r.freq == "WEEKLY":
		s += fmt.Sprintf(", раз в %d недели", r.interval)
	case r.freq == "DAILY":
		s += ", каждый день"
	}
	s += " (с " + start.Format("02.01")
	if !r.until.IsZero() {
		s += " по " + r.until.In(loc).Format("02.01")
	}
	return s + ")"
}

// Describe — полное описание пары в HTML для Telegram.
func Describe(l storage.Lesson, loc *time.Location) string {
	parts := []string{timing(l, loc)}
	if l.Location != "" {
		parts = append(parts, l.Location)
	}
	if l.Teacher != "" {
		parts = append(parts, l.Teacher)
	}
	return "<b>" + html.EscapeString(l.Summary) + "</b>\n" + html.EscapeString(strings.Join(parts, " · "))
}

func formatExDate(s string, loc *time.Location) string {
	if t, err := time.ParseInLocation(localLayout, s, loc); err == nil {
		return t.Format("02.01")
	}
	if t, err := time.ParseInLocation("20060102", s, loc); err == nil {
		return t.Format("02.01")
	}
	return s
}

func setDiff(a, b []string) []string {
	m := map[string]bool{}
	for _, x := range b {
		m[x] = true
	}
	var out []string
	for _, x := range a {
		if !m[x] {
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

func changeLines(o, n storage.Lesson, loc *time.Location) []string {
	var ch []string
	field := func(name, a, b string) {
		if a != b {
			ch = append(ch, fmt.Sprintf("%s: %s → %s", name, html.EscapeString(orDash(a)), html.EscapeString(orDash(b))))
		}
	}
	field("название", o.Summary, n.Summary)
	field("время", timing(o, loc), timing(n, loc))
	field("аудитория", o.Location, n.Location)
	field("преподаватель", o.Teacher, n.Teacher)

	if added := setDiff(n.ExDates, o.ExDates); len(added) > 0 {
		var ds []string
		for _, d := range added {
			ds = append(ds, formatExDate(d, loc))
		}
		ch = append(ch, "отменена: "+strings.Join(ds, ", "))
	}
	if removed := setDiff(o.ExDates, n.ExDates); len(removed) > 0 {
		var ds []string
		for _, d := range removed {
			ds = append(ds, formatExDate(d, loc))
		}
		ch = append(ch, "снова стоит: "+strings.Join(ds, ", "))
	}
	return ch
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// Diff сравнивает старое и новое расписание и возвращает список изменений (HTML).
func Diff(old, cur map[string]storage.Lesson, loc *time.Location) []string {
	var added, removed []storage.Lesson
	var out []string

	for uid, n := range cur {
		o, ok := old[uid]
		if !ok {
			added = append(added, n)
			continue
		}
		if ch := changeLines(o, n, loc); len(ch) > 0 {
			out = append(out, "✏️ "+Describe(n, loc)+"\n"+strings.Join(ch, "\n"))
		}
	}
	for uid, o := range old {
		if _, ok := cur[uid]; !ok {
			removed = append(removed, o)
		}
	}

	// Если у пары сменился UID, она выглядит как «удалили + добавили».
	// Пытаемся сопоставить такие пары по названию и дню недели, чтобы показать как изменение.
	sortLessons(added)
	sortLessons(removed)
	usedRemoved := map[int]bool{}
	for _, n := range added {
		match := -1
		for _, strict := range []bool{true, false} { // сначала тот же день и время, потом просто тот же день
			for i, o := range removed {
				if !usedRemoved[i] && o.Summary == n.Summary && sameSlot(o, n, loc, strict) {
					match = i
					break
				}
			}
			if match >= 0 {
				break
			}
		}
		if match < 0 {
			out = append(out, "➕ Новая пара: "+Describe(n, loc))
			continue
		}
		usedRemoved[match] = true
		if ch := changeLines(removed[match], n, loc); len(ch) > 0 {
			out = append(out, "✏️ "+Describe(n, loc)+"\n"+strings.Join(ch, "\n"))
		}
	}
	for i, o := range removed {
		if !usedRemoved[i] {
			out = append(out, "➖ Пара убрана: "+Describe(o, loc))
		}
	}
	sort.Strings(out)
	return out
}

func sameSlot(a, b storage.Lesson, loc *time.Location, withTime bool) bool {
	ta, err1 := time.ParseInLocation(localLayout, a.Start, loc)
	tb, err2 := time.ParseInLocation(localLayout, b.Start, loc)
	if err1 != nil || err2 != nil {
		return a.Start == b.Start
	}
	if ta.Weekday() != tb.Weekday() {
		return false
	}
	return !withTime || ta.Format("1504") == tb.Format("1504")
}

func sortLessons(ls []storage.Lesson) {
	sort.Slice(ls, func(i, j int) bool {
		if ls[i].Summary != ls[j].Summary {
			return ls[i].Summary < ls[j].Summary
		}
		return ls[i].Start < ls[j].Start
	})
}
