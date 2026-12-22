package bot

// Поиск в приложении: предметы группы и расписание любого преподавателя МИРЭА.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"dedline-bot/internal/schedule"
	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

// ---------- предметы группы ----------

type subjectDTO struct {
	Title    string   `json:"title"`
	Teachers []string `json:"teachers"`
	Count    int      `json:"count"` // сколько занятий впереди
	Next     nextDTO  `json:"next"`
}

type nextDTO struct {
	Day  string `json:"day"`
	From string `json:"from"`
	To   string `json:"to"`
	lessonDTO
}

// eachUpcoming перебирает ещё не закончившиеся пары по дням, до examsHorizon дней вперёд.
func (b *Bot) eachUpcoming(lessons map[string]storage.Lesson, fn func(day time.Time, occ []schedule.Occurrence)) {
	now := b.now()
	today := startOfDay(now)
	for i := 0; i < examsHorizon; i++ {
		day := today.AddDate(0, 0, i)
		var occ []schedule.Occurrence
		for _, o := range schedule.LessonsOn(lessons, day, b.cfg.Location) {
			if o.End.After(now) {
				occ = append(occ, o)
			}
		}
		if len(occ) > 0 {
			fn(day, occ)
		}
	}
}

func (b *Bot) apiSubjects(context.Context, *http.Request, webapp.User) (any, error) {
	lessons, _ := b.scheduleData()
	list := []*subjectDTO{}
	byTitle := map[string]*subjectDTO{}
	b.eachUpcoming(lessons, func(day time.Time, occ []schedule.Occurrence) {
		for _, o := range occ {
			l := newLessonDTO(o.Lesson)
			s := byTitle[l.Title]
			if s == nil { // дни идут по порядку, значит, это ближайшее занятие
				s = &subjectDTO{Title: l.Title, Teachers: []string{}, Next: nextDTO{Day: day.Format(dateKey),
					From: o.Start.Format("15:04"), To: o.End.Format("15:04"), lessonDTO: l}}
				byTitle[l.Title] = s
				list = append(list, s)
			}
			s.Count++
			for _, name := range strings.Split(l.Teacher, ", ") {
				if name != "" && !slices.Contains(s.Teachers, name) {
					s.Teachers = append(s.Teachers, name)
				}
			}
		}
	})
	sort.SliceStable(list, func(i, j int) bool { return list[i].Title < list[j].Title })
	return map[string]any{"loaded": len(lessons) > 0, "subjects": list}, nil
}

// apiSubject — все будущие занятия по предмету.
func (b *Bot) apiSubject(_ context.Context, r *http.Request, _ webapp.User) (any, error) {
	title := r.URL.Query().Get("title")
	lessons, weeks := b.scheduleData()
	days := []dayDTO{}
	b.eachUpcoming(lessons, func(day time.Time, occ []schedule.Occurrence) {
		var own []schedule.Occurrence
		for _, o := range occ {
			if _, t := splitType(o.Lesson); t == title {
				own = append(own, o)
			}
		}
		if len(own) > 0 {
			days = append(days, newDayDTO(day, weeks, own))
		}
	})
	return map[string]any{"days": days}, nil
}

// ---------- преподаватели ----------

const (
	teacherTTL     = time.Hour // столько же бот ждёт между проверками расписания группы
	teacherMax     = 100       // сколько ответов помнить
	teacherTimeout = 25 * time.Second
	minTeacherName = 3
	maxTeacherName = 100
	teacherPerMin  = 30 // запросов к сайту МИРЭА в минуту от одного человека
)

// teacherCache помнит ответы сайта, чтобы не ходить туда на каждое перелистывание недели.
type teacherCache struct {
	mu    sync.Mutex
	cals  map[int]cachedCal
	found map[string]cachedNames
	used  map[int64][]time.Time // когда человек обращался к сайту за последнюю минуту
}

type cachedCal struct {
	cal *schedule.Calendar
	at  time.Time
}

type cachedNames struct {
	list []schedule.Teacher
	at   time.Time
}

// allow не даёт одному человеку завалить сайт МИРЭА запросами с адреса бота.
func (c *teacherCache) allow(id int64, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	var recent []time.Time
	for _, t := range c.used[id] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	ok := len(recent) < teacherPerMin
	if ok {
		recent = append(recent, now)
	}
	if c.used == nil || len(c.used) > 1000 {
		c.used = map[int64][]time.Time{}
	}
	c.used[id] = recent
	return ok
}

var (
	errTooOften  = apiErr{http.StatusTooManyRequests, "Слишком много запросов. Подожди минуту."}
	errSiteDown  = apiErr{http.StatusBadGateway, "Сайт расписания МИРЭА не ответил. Попробуй чуть позже."}
	errNoTeacher = apiErr{http.StatusNotFound, "Такого преподавателя нет в расписании."}
)

func (b *Bot) apiTeachers(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	q := strings.ToLower(clean(r.URL.Query().Get("q")))
	if n := utf8.RuneCountInString(q); n < minTeacherName || n > maxTeacherName {
		return nil, apiErr{http.StatusBadRequest, "Введи хотя бы три буквы фамилии."}
	}
	c, now := &b.teachers, time.Now()
	c.mu.Lock()
	old, ok := c.found[q]
	c.mu.Unlock()
	if !ok || now.Sub(old.at) > teacherTTL {
		if !c.allow(u.ID, now) {
			return nil, errTooOften
		}
		ctx, cancel := context.WithTimeout(ctx, teacherTimeout)
		defer cancel()
		list, err := b.sched.FindTeachers(ctx, q)
		if err != nil {
			log.Printf("приложение: поиск преподавателя: %v", err)
			return nil, errSiteDown
		}
		old = cachedNames{list, now}
		c.mu.Lock()
		if c.found == nil || len(c.found) >= teacherMax {
			c.found = map[string]cachedNames{}
		}
		c.found[q] = old
		c.mu.Unlock()
	}
	return map[string]any{"teachers": old.list}, nil
}

func (b *Bot) apiTeacher(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		return nil, errNoTeacher
	}
	from, n, err := b.dayRange(r)
	if err != nil {
		return nil, err
	}
	cal, err := b.teacherCalendar(ctx, id, u.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"loaded": len(cal.Lessons) > 0, "days": scheduleDays(cal.Lessons, cal.Weeks, from, n, b.cfg.Location)}, nil
}

func (b *Bot) teacherCalendar(ctx context.Context, id int, user int64) (*schedule.Calendar, error) {
	c, now := &b.teachers, time.Now()
	c.mu.Lock()
	old, ok := c.cals[id]
	c.mu.Unlock()
	if ok && now.Sub(old.at) < teacherTTL {
		return old.cal, nil
	}
	if !c.allow(user, now) {
		return nil, errTooOften
	}
	ctx, cancel := context.WithTimeout(ctx, teacherTimeout)
	defer cancel()
	cal, err := b.sched.FetchTeacher(ctx, id)
	switch {
	case errors.Is(err, schedule.ErrNotFound):
		return nil, errNoTeacher
	case err != nil && ok: // сайт молчит — лучше показать прошлый ответ, чем ошибку
		return old.cal, nil
	case err != nil:
		log.Printf("приложение: расписание преподавателя %d: %v", id, err)
		return nil, errSiteDown
	}
	c.mu.Lock()
	if c.cals == nil || len(c.cals) >= teacherMax {
		c.cals = map[int]cachedCal{}
	}
	c.cals[id] = cachedCal{cal, now}
	c.mu.Unlock()
	return cal, nil
}
