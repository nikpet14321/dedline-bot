package bot

// Новый семестр: владелец одной кнопкой убирает файлы и прошедшие дедлайны в архив. Ничего не удаляется:
// из архива файлы можно скачать, а весь семестр — вернуть обратно. Личные и будущие дедлайны остаются на месте.

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"dedline-bot/internal/storage"
	"dedline-bot/internal/webapp"
)

const maxSemesterTitle = 60

// archivedFiles — файлы прошлых семестров.
func (b *Bot) archivedFiles() (list []storage.HomeworkFile) {
	b.store.View(func(s *storage.State) {
		for _, x := range s.Semesters {
			list = append(list, x.Files...)
		}
	})
	return list
}

// archivedSet — как fileSet, но в архиве.
func (b *Bot) archivedSet(id int) (set []storage.HomeworkFile) {
	files := b.archivedFiles()
	i := slices.IndexFunc(files, func(f storage.HomeworkFile) bool { return f.ID == id })
	if i < 0 {
		return nil
	}
	for _, f := range files {
		if sameSet(f, files[i]) {
			set = append(set, f)
		}
	}
	return set
}

// semesterTitle — к какому семестру относится дата: с сентября по январь осенний, дальше весенний.
func semesterTitle(t time.Time) string {
	name, year := "Весенний", t.Year()-1
	switch m := t.Month(); {
	case m >= time.September:
		name, year = "Осенний", t.Year()
	case m == time.January:
		name = "Осенний"
	}
	return fmt.Sprintf("%s семестр %d/%02d", name, year, (year+1)%100)
}

// oldStuff — что уйдёт в архив: файлы с предметом и прошедшие дедлайны. Вызывать под блокировкой состояния.
func oldStuff(s *storage.State, now time.Time) (files []storage.HomeworkFile, past []storage.Deadline) {
	for _, f := range s.Files {
		if f.Subject != "" { // незаконченные загрузки не трогаем
			files = append(files, f)
		}
	}
	past = slices.Clone(s.Past)
	for _, d := range s.Deadlines {
		if d.Time > now.Unix() {
			continue
		}
		// СДО отдаёт прошедшие до конца месяца: он мог уже попасть в архив.
		same := func(x storage.Deadline) bool { return x.ID == d.ID && x.Time == d.Time }
		if slices.ContainsFunc(past, same) || slices.ContainsFunc(s.Semesters, func(x storage.Semester) bool { return slices.ContainsFunc(x.Deadlines, same) }) {
			continue
		}
		c := *d
		c.Sent = nil
		past = append(past, c)
	}
	slices.SortFunc(past, func(a, b storage.Deadline) int { return cmp.Or(cmp.Compare(a.Time, b.Time), cmp.Compare(a.ID, b.ID)) })
	return files, past
}

type pastDTO struct {
	Name   string `json:"name"`
	Course string `json:"course"`
	Time   int64  `json:"time"`
	URL    string `json:"url,omitempty"`
}

type semesterDTO struct {
	ID        int       `json:"id"`
	Title     string    `json:"title"`
	At        int64     `json:"at"`
	Files     []fileDTO `json:"files"`
	Deadlines []pastDTO `json:"deadlines"`
}

// apiSemesters отдаёт архив, а владельцу ещё и то, что уйдёт туда сейчас.
func (b *Bot) apiSemesters(_ context.Context, _ *http.Request, u webapp.User) (any, error) {
	list := []semesterDTO{}
	out := map[string]any{}
	now := b.now()
	b.store.View(func(s *storage.State) {
		for _, x := range slices.Backward(s.Semesters) {
			d := semesterDTO{ID: x.ID, Title: x.Title, At: x.At.Unix(), Files: []fileDTO{}, Deadlines: []pastDTO{}}
			for _, f := range slices.Backward(x.Files) {
				d.Files = append(d.Files, newFileDTO(f, false))
			}
			for _, p := range x.Deadlines {
				d.Deadlines = append(d.Deadlines, pastDTO{p.Name, p.Course, p.Time, p.URL})
			}
			list = append(list, d)
		}
		if !b.isAdminID(u.ID) {
			return
		}
		files, past := oldStuff(s, now)
		last := time.Time{} // семестр называем по самому свежему из того, что уходит
		if len(files) > 0 {
			last = files[len(files)-1].At
		}
		if len(past) > 0 {
			if t := time.Unix(past[len(past)-1].Time, 0); t.After(last) {
				last = t
			}
		}
		if last.IsZero() {
			last = now
		}
		out["next"] = map[string]any{"title": semesterTitle(last.In(b.cfg.Location)), "files": len(files), "deadlines": len(past)}
	})
	out["list"] = list
	return out, nil
}

func (b *Bot) apiNewSemester(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	var in struct {
		Title string `json:"title"`
	}
	if err := readJSON(r, &in); err != nil {
		return nil, err
	}
	title := clean(in.Title)
	switch {
	case title == "":
		return nil, apiErr{http.StatusBadRequest, "Напиши, как назвать семестр в архиве."}
	case utf8.RuneCountInString(title) > maxSemesterTitle:
		return nil, apiErr{http.StatusBadRequest, fmt.Sprintf("Слишком длинное название: можно до %d символов.", maxSemesterTitle)}
	}
	now, nothing := b.now(), false
	err := b.store.Update(func(s *storage.State) {
		files, past := oldStuff(s, now)
		if nothing = len(files)+len(past) == 0; nothing {
			return
		}
		s.SemesterSeq++
		s.Semesters = append(s.Semesters, storage.Semester{ID: s.SemesterSeq, Title: title, At: now, Files: files, Deadlines: past})
		s.Files = slices.DeleteFunc(slices.Clone(s.Files), func(f storage.HomeworkFile) bool { return f.Subject != "" })
		s.Past = nil
		for k, d := range s.Deadlines {
			if d.Time <= now.Unix() {
				delete(s.Deadlines, k)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if nothing {
		return nil, apiErr{http.StatusConflict, "Пока нечего убирать: нет ни файлов, ни прошедших дедлайнов."}
	}
	return b.apiSemesters(ctx, r, u)
}

// apiReturnSemester возвращает файлы и прошедшие дедлайны из архива туда, где они были.
func (b *Bot) apiReturnSemester(ctx context.Context, r *http.Request, u webapp.User) (any, error) {
	id, _ := strconv.Atoi(r.PathValue("id"))
	found := false
	err := b.store.Update(func(s *storage.State) {
		i := slices.IndexFunc(s.Semesters, func(x storage.Semester) bool { return x.ID == id })
		if found = i >= 0; !found {
			return
		}
		x := s.Semesters[i]
		s.Semesters = slices.Delete(slices.Clone(s.Semesters), i, i+1)
		s.Files = append(slices.Clone(s.Files), x.Files...)
		slices.SortStableFunc(s.Files, func(a, b storage.HomeworkFile) int { return cmp.Compare(a.ID, b.ID) })
		for _, d := range x.Deadlines {
			s.KeepPast(d)
		}
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, apiErr{http.StatusNotFound, "Этого семестра уже нет в архиве."}
	}
	return b.apiSemesters(ctx, r, u)
}
