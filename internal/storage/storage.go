// Package storage хранит состояние бота в JSON-файле: что уже видели и какие напоминания отправили.
package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Deadline — дедлайн из календаря СДО.
type Deadline struct {
	ID     int64           `json:"id"`
	Name   string          `json:"name"`   // название задания/теста
	Kind   string          `json:"kind"`   // due (срок сдачи) или close (закрытие теста)
	Course string          `json:"course"` // короткое название дисциплины
	URL    string          `json:"url"`
	Time   int64           `json:"time"` // unix-время дедлайна
	Sent   map[string]bool `json:"sent"` // какие напоминания уже отправлены: "7d", "3d", ...

	AddedBy string `json:"added_by,omitempty"` // общий дедлайн не из СДО (Kind "manual"): кто добавил
	OwnerID int64  `json:"owner_id,omitempty"` // личный дедлайн (Kind "personal"): Telegram ID того, кто его видит

	// Как сдавать: campus, home, both или пусто, если неизвестно. В файл не пишем: бот выводит это из Rules (см. Derive).
	Place     string `json:"-"`
	PlaceNote string `json:"-"`
}

// Rule — как преподаватель принимает работы: лично в вузе или из дома.
type Rule struct {
	ID      int       `json:"id"`
	Subject string    `json:"subject"`
	Work    string    `json:"work,omitempty"` // practice, control, lab, test, self; пусто — весь предмет, кроме онлайн-тестов
	Item    string    `json:"item,omitempty"` // только одно задание
	Place   string    `json:"place"`          // campus — лично, home — из дома, both — загрузить в СДО и защитить лично
	Note    string    `json:"note,omitempty"` // уточнение: «только на консультации»
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at"`
	Batch   int       `json:"batch,omitempty"` // сохранённое одной кнопкой и отменяется вместе
	Old     *Rule     `json:"old,omitempty"`   // что было до последнего изменения
}

// Activity — элемент курса (файл, задание, тест, форум...).
type Activity struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Section string `json:"section"`
	URL     string `json:"url"`
}

type Course struct {
	ID         int64               `json:"id"`
	Name       string              `json:"name"`
	URL        string              `json:"url"`
	Activities map[string]Activity `json:"activities"`
}

// Lesson — пара из iCal-расписания (одна запись может повторяться по RRULE).
type Lesson struct {
	UID      string   `json:"uid"`
	Category string   `json:"category,omitempty"` // ЛК, ПР, СР, ЛАБ, ЗАЧ, Э...
	Summary  string   `json:"summary"`
	Location string   `json:"location"`
	Teacher  string   `json:"teacher"`
	Start    string   `json:"start"` // локальное время "20060102T150405"
	End      string   `json:"end"`
	AllDay   bool     `json:"all_day,omitempty"`
	RRule    string   `json:"rrule,omitempty"`
	ExDates  []string `json:"exdates,omitempty"`

	Groups []string `json:"-"` // какие группы на паре; нужно только в расписании преподавателя, в файл не пишем
}

// WeekMark — служебная отметка расписания: «12 неделя», «Сессия». Даты "20060102", End не включается.
type WeekMark struct {
	Title string `json:"title"`
	Start string `json:"start"`
	End   string `json:"end"`
}

// WeekStats — счётчики для еженедельного отчёта владельцу.
type WeekStats struct {
	Since           time.Time      `json:"since"`
	NewDeadlines    int            `json:"new_deadlines"`
	Moved           int            `json:"moved"`
	Removed         int            `json:"removed"`
	Reminders       int            `json:"reminders"`
	CourseChanges   int            `json:"course_changes"`
	ScheduleChanges int            `json:"schedule_changes"`
	NewGrades       int            `json:"new_grades"`
	Downtimes       int            `json:"downtimes"`    // сколько раз бот не работал дольше 30 минут
	DowntimeSec     int64          `json:"downtime_sec"` // сколько всего секунд
	Notifications   int            `json:"notifications"`
	Relogins        int            `json:"relogins"`     // сам зашёл в СДО через SSO
	SessionLost     int            `json:"session_lost"` // сессия СДО терялась и пришлось просить cookie
	Checks          map[string]int `json:"checks"`       // успешные проверки по видам
	Errors          map[string]int `json:"errors"`       // неудачные проверки по видам
}

// GradeItem — строка «Отчёта по пользователю» в курсе.
type GradeItem struct {
	Name  string `json:"name"`
	Grade string `json:"grade"`
	Range string `json:"range,omitempty"`
	URL   string `json:"url,omitempty"`
	Total bool   `json:"total,omitempty"`
}

// HomeworkFile — файл с домашкой или материал к экзамену, присланный боту в личку. Сам файл хранит Telegram.
type HomeworkFile struct {
	ID        int       `json:"id"`
	FileID    string    `json:"file_id"`             // по нему бот пересылает файл
	UniqueID  string    `json:"unique_id,omitempty"` // одинаковый у одинаковых файлов
	Title     string    `json:"title"`
	Subject   string    `json:"subject,omitempty"` // пусто — предмет ещё не выбрали, файл никому не виден
	Size      int64     `json:"size,omitempty"`
	UserID    int64     `json:"user_id"`
	Author    string    `json:"author"`
	At        time.Time `json:"at"`
	Album     string    `json:"album,omitempty"` // общий у файлов из одного сообщения
	Announced bool      `json:"announced,omitempty"`
	Type      string    `json:"type,omitempty"`  // word, slides или photo; пусто — PDF
	Photo     bool      `json:"photo,omitempty"` // прислали как фото, а не файлом: Telegram отправляет их по-разному
	Exam      string    `json:"exam,omitempty"`  // материал к экзамену: q — вопросы, t — билеты, n — конспект; пусто — домашка
}

// Semester — архив прошлого семестра: файлы и прошедшие дедлайны.
type Semester struct {
	ID        int            `json:"id"`
	Title     string         `json:"title"`
	At        time.Time      `json:"at"` // когда убрали в архив
	Files     []HomeworkFile `json:"files,omitempty"`
	Deadlines []Deadline     `json:"deadlines,omitempty"`
}

// Ticket — вопрос в поддержку или идея в предложку вместе с перепиской.
type Ticket struct {
	ID     int    `json:"id"`               // один счёт на все обращения, человеку не показываем
	Num    int    `json:"num"`              // номер для человека: у вопросов и у идей свой счёт
	Kind   string `json:"kind"`             // support или idea
	UserID int64  `json:"user_id"`          // кому отвечать; у анонимной идеи владельцу не показываем
	Author string `json:"author,omitempty"` // пусто — идея анонимная
	Status string `json:"status,omitempty"` // вопрос: closed; идея: new, plan, done, no
	Wait   bool   `json:"wait,omitempty"`   // ждёт владельца
	Human  bool   `json:"human,omitempty"`  // вопрос передан владельцу, ИИ больше не отвечает
	Unread bool   `json:"unread,omitempty"` // автор ещё не видел ответ
	// Архив есть только у владельца. Удалённое автором обращение исчезает у автора и остаётся в архиве.
	Archived bool        `json:"archived,omitempty"`
	Deleted  bool        `json:"deleted,omitempty"`
	Updated  time.Time   `json:"updated"`
	Msgs     []TicketMsg `json:"msgs"`
	Poll     *Poll       `json:"poll,omitempty"` // идею вынесли на голосование группы
}

// Poll — голосование группы за идею. Text видят все, имени автора в нём нет.
type Poll struct {
	Text   string  `json:"text"`
	Votes  []int64 `json:"votes,omitempty"` // кто проголосовал
	ChatID int64   `json:"chat_id,omitempty"`
	MsgID  int     `json:"msg_id,omitempty"` // сообщение в группе; 0 — ещё не отправлено или номер неизвестен
}

type TicketMsg struct {
	From string    `json:"from"` // user, ai или owner
	Text string    `json:"text"` // обычный текст, не HTML
	At   time.Time `json:"at"`
	// Скриншот: file_id в Telegram. Текста вместе с ним может не быть.
	Photo   string   `json:"photo,omitempty"`
	Sticker *Sticker `json:"sticker,omitempty"`
}

// Sticker — стикер в переписке. Сам он хранится в Telegram.
type Sticker struct {
	File  string `json:"file"`            // file_id
	Pic   string `json:"pic,omitempty"`   // file_id картинки для приложения; пусто — показать нечего
	Emoji string `json:"emoji,omitempty"` // какому эмодзи соответствует
}

// Settings — то, что владелец поменял в приложении. Пустое поле — берём значение из .env.
type Settings struct {
	Editors *[]Editor       `json:"editors,omitempty"`
	Quiet   *[2]int         `json:"quiet,omitempty"` // минуты от полуночи: с какого и до какого; одинаковые — выключены
	Muted   map[string]bool `json:"muted,omitempty"` // вид сообщений → не слать; здесь только то, что отличается от обычного

	// За сколько напоминать в группе. Здесь только то, что отличается от обычного: отметка → включена.
	Marks       map[string]bool `json:"marks,omitempty"`        // дедлайны: "7d", "3h"…
	ExamMarks   map[int]bool    `json:"exam_marks,omitempty"`   // зачёты и экзамены, в днях
	NightSilent bool            `json:"night_silent,omitempty"` // в тихие часы не слать в группу даже срочные напоминания

	// 0 — обычное значение.
	ExamHour     int `json:"exam_hour,omitempty"`     // с какого часа напоминать о зачётах и экзаменах
	ScheduleDays int `json:"schedule_days,omitempty"` // на сколько дней вперёд писать об изменениях расписания

	AIOff      bool `json:"ai_off,omitempty"`
	AskLimit   int  `json:"ask_limit,omitempty"`   // вопросов ИИ на человека в день
	ParseLimit int  `json:"parse_limit,omitempty"` // дедлайнов обычным текстом на человека в день
	AILimit    int  `json:"ai_limit,omitempty"`    // обращений к ИИ на всю группу в день
	// Столько обращений каждого вида в день у владельца, старосты и зама, если у остальных меньше.
	EditorLimit int `json:"editor_limit,omitempty"`

	PulseOff bool `json:"pulse_off,omitempty"` // не слать никому сообщения об отметке на парах

	Donate string `json:"donate,omitempty"` // страница автора на Boosty; пусто — кнопки «Поддержать автора» нет
}

// Notify — кому и о каких общих дедлайнах напоминать в личку.
type Notify struct {
	On       bool            `json:"on"`
	Marks    map[string]bool `json:"marks"`              // за сколько: "7d", "3d", "1d", "3h", "1h"
	Some     bool            `json:"some,omitempty"`     // только выбранные предметы, а не все
	Subjects []string        `json:"subjects,omitempty"` // выбранные предметы
	// О чём уже напомнили: "<ключ дедлайна>|<срок>" → номер последней отметки, считая с 1.
	Sent map[string]int `json:"sent,omitempty"`
}

// Editor — староста или зам. Права у всех одинаковые, роль говорит, кто есть кто и кому слать опрос.
type Editor struct {
	ID   int64  `json:"id"`
	Name string `json:"name,omitempty"`
	Role string `json:"role,omitempty"` // head, deputy или deputy2; пусто — не выбрали
}

// QueuedMsg — сообщение в группу, отложенное до конца тихих часов.
type QueuedMsg struct {
	Text string          `json:"text"`
	KB   json.RawMessage `json:"kb,omitempty"` // инлайн-кнопки (tgbotapi.InlineKeyboardMarkup)
	At   time.Time       `json:"at"`
}

// FeedItem — сообщение бота для ленты событий в приложении (HTML в разметке Telegram).
type FeedItem struct {
	At    time.Time `json:"at"`
	Text  string    `json:"text"`
	Admin bool      `json:"admin,omitempty"` // ушло владельцу в личку, а не в группу
}

type State struct {
	MoodleSession string `json:"moodle_session"`
	SessionDead   bool   `json:"session_dead"` // о протухшей сессии уже предупредили
	// Отпечаток (sha256) cookie из .env, которую бот видел последней: если в .env
	// появилась другая — значит, её только что вписали, и она свежее той, что в state.json.
	EnvSessionHash string `json:"env_session_hash,omitempty"`

	// Cookie KEYCLOAK_IDENTITY сессии SSO МИРЭА: по ней бот сам перезаходит в СДО.
	SSOIdentity  string    `json:"sso_identity,omitempty"`
	SSODead      bool      `json:"sso_dead,omitempty"`   // о протухшей SSO уже предупредили
	SSOWarned    bool      `json:"sso_warned,omitempty"` // предупредили, что SSO скоро закончится
	LastSSOCheck time.Time `json:"last_sso_check,omitempty"`
	LastRelogin  time.Time `json:"last_relogin,omitempty"` // когда бот последний раз сам зашёл в СДО через SSO

	DeadlinesInit bool                 `json:"deadlines_init"`
	Deadlines     map[string]*Deadline `json:"deadlines"`

	CoursesInit bool               `json:"courses_init"`
	Courses     map[string]*Course `json:"courses"`

	ScheduleGroupID   int               `json:"schedule_group_id"`
	ScheduleGroupName string            `json:"schedule_group_name"`
	ScheduleInit      bool              `json:"schedule_init"`
	Lessons           map[string]Lesson `json:"lessons"`
	ScheduleWeeks     []WeekMark        `json:"schedule_weeks"`

	LastDeadlineCheck time.Time `json:"last_deadline_check"`
	LastCoursesCheck  time.Time `json:"last_courses_check"`
	LastScheduleCheck time.Time `json:"last_schedule_check"`
	// Группа стала супергруппой: ID из .env и новый.
	GroupFrom int64 `json:"group_from,omitempty"`
	GroupTo   int64 `json:"group_to,omitempty"`
	// Тема группы, в которую пишет бот (/topic). Номер действует только в этом чате.
	TopicChat int64  `json:"topic_chat,omitempty"`
	TopicID   int    `json:"topic_id,omitempty"`
	TopicName string `json:"topic_name,omitempty"`

	// Закреплённое в группе сообщение со списком дедлайнов.
	PinnedChat int64  `json:"pinned_chat,omitempty"`
	PinnedID   int    `json:"pinned_id,omitempty"`
	PinnedSig  string `json:"pinned_sig,omitempty"` // что в нём сейчас (чтобы не править без нужды)
	PinWarned  bool   `json:"pin_warned,omitempty"` // уже просили дать право закреплять

	// Сообщения в группу, отложенные на время тихих часов.
	Queued []QueuedMsg `json:"queued,omitempty"`

	// Оценки: id курса → id элемента → строка отчёта. Курс, которого нет в карте, ещё не видели.
	Grades          map[string]map[string]GradeItem `json:"grades,omitempty"`
	LastGradesCheck time.Time                       `json:"last_grades_check,omitempty"`
	// Уведомления СДО: id последнего увиденного (0 — ещё не смотрели).
	NotifSeen int64 `json:"notif_seen,omitempty"`
	// Личные дедлайны всех участников. Лежат отдельно от Deadlines, чтобы не попасть в чат группы,
	// закреп или отчёт. Номера общие с ManualSeq.
	Personal map[string]*Deadline `json:"personal,omitempty"`
	// Личные уведомления об общих дедлайнах: Telegram ID → что выбрал человек.
	Notify map[int64]*Notify `json:"notify,omitempty"`
	// Что человек закрыл у себя раньше срока: Telegram ID → ID дедлайна → срок. Для остальных дедлайн остаётся.
	Closed map[int64]map[int64]int64 `json:"closed,omitempty"`
	// Номер последнего своего дедлайна (/add). Ключ в Deadlines и Personal — "m<номер>", ID — минус номер.
	ManualSeq int `json:"manual_seq,omitempty"`

	// Файлы с домашкой, от старых к новым, и номер последнего.
	Files   []HomeworkFile `json:"files,omitempty"`
	FileSeq int            `json:"file_seq,omitempty"`

	// Прошедшие дедлайны этого семестра (без личных) и архив прошлых семестров, от старых к новым.
	Past        []Deadline `json:"past,omitempty"`
	Semesters   []Semester `json:"semesters,omitempty"`
	SemesterSeq int        `json:"semester_seq,omitempty"`

	// Как сдавать работы, номер последнего правила (он же — последней пачки) и семестр, в котором уже отправили опрос.
	Rules     []Rule `json:"rules,omitempty"`
	RuleSeq   int    `json:"rule_seq,omitempty"`
	SurveyFor string `json:"survey_for,omitempty"`
	// О какой последней паре перед сроком уже напомнили: "<ID дедлайна>|<срок>|<подгруппа>" → день пары, "-" — пар не осталось.
	ClassSent map[string]string `json:"class_sent,omitempty"`

	// Отметка на парах (Пульс). Кому бот может написать в личку; кто от чего отказался: qr или open → Telegram ID;
	// о чём уже написал: "qr|<пара>" и "open|<пара>" → начало пары.
	Reach     map[int64]bool            `json:"reach,omitempty"`
	PulseMute map[string]map[int64]bool `json:"pulse_mute,omitempty"`
	PulseSent map[string]int64          `json:"pulse_sent,omitempty"`

	// Поддержка и предложка, от старых к новым, последний ID и последние номера вопросов и идей.
	Tickets    []*Ticket      `json:"tickets,omitempty"`
	TicketSeq  int            `json:"ticket_seq,omitempty"`
	TicketNums map[string]int `json:"ticket_nums,omitempty"`

	Settings Settings `json:"settings,omitzero"`
	// О каких зачётах и экзаменах уже напомнили: "20261225|экзамен|Физика" → за сколько дней.
	ExamSent map[string]int `json:"exam_sent,omitempty"`
	// Сколько раз человек обращался к ИИ за день: "20261224|<ID>" — дедлайны обычным текстом, "20261224|<ID>|ask" — вопросы
	// о расписании, "20261224|<ID>|rule" — фразы о том, как сдавать, "20261224|<ID>|support" — поддержка.
	AIParsed map[string]int `json:"ai_parsed,omitempty"`
	// Сколько раз человек писал в поддержку и предложку или звал владельца: "20261224|<ID>" → раз.
	Contacts map[string]int `json:"contacts,omitempty"`

	// Последние сообщения бота — для ленты в приложении.
	Feed []FeedItem `json:"feed,omitempty"`
	// Адрес приложения, на который сейчас настроена кнопка меню бота.
	MenuButtonURL string `json:"menu_button_url,omitempty"`

	// Аптайм: когда бот последний раз был жив и последний перерыв в работе.
	LastAlive    time.Time `json:"last_alive,omitempty"`
	LastDownFrom time.Time `json:"last_down_from,omitempty"`
	LastDownTo   time.Time `json:"last_down_to,omitempty"`

	Week             WeekStats `json:"week"`
	LastWeeklyReport time.Time `json:"last_weekly_report,omitempty"`

	LastErrors  map[string]string `json:"last_errors"`
	ErrorStreak map[string]int    `json:"error_streak"` // сколько проверок подряд падает с ошибкой
}

type Store struct {
	mu    sync.Mutex
	path  string
	s     *State
	saved []byte // что сейчас лежит в файле

	derive func(s *State)
}

// Derive задаёт, как вычислять поля, которых нет в файле. fn вызывается сейчас и после каждого изменения состояния.
func (st *Store) Derive(fn func(s *State)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.derive = fn
	fn(st.s)
}

func Open(path string) (*Store, error) {
	st := &Store{path: path, s: &State{}}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil { // файл есть, значит, это не первый запуск
		if len(bytes.TrimSpace(data)) == 0 {
			return nil, fmt.Errorf("файл пустой: похоже, во время записи отключилось питание. %s", st.howToRestore())
		}
		if err := json.Unmarshal(data, st.s); err != nil {
			return nil, fmt.Errorf("файл повреждён (%w). %s", err, st.howToRestore())
		}
	}
	st.s.init()
	return st, nil
}

func (st *Store) howToRestore() string {
	names := st.Backups()
	if len(names) == 0 {
		return "Резервных копий рядом нет. Чтобы начать с нуля, убери этот файл"
	}
	return fmt.Sprintf("Верни последнюю резервную копию: cp %s %s", filepath.Join(st.BackupDir(), names[len(names)-1]), st.path)
}

func (s *State) init() {
	if s.Deadlines == nil {
		s.Deadlines = map[string]*Deadline{}
	}
	if s.Personal == nil {
		s.Personal = map[string]*Deadline{}
	}
	if s.Courses == nil {
		s.Courses = map[string]*Course{}
	}
	if s.Lessons == nil {
		s.Lessons = map[string]Lesson{}
	}
	if s.LastErrors == nil {
		s.LastErrors = map[string]string{}
	}
	if s.ErrorStreak == nil {
		s.ErrorStreak = map[string]int{}
	}
	if s.Grades == nil {
		s.Grades = map[string]map[string]GradeItem{}
	}
	if s.Week.Checks == nil {
		s.Week.Checks = map[string]int{}
	}
	if s.Week.Errors == nil {
		s.Week.Errors = map[string]int{}
	}
	if s.Notify == nil {
		s.Notify = map[int64]*Notify{}
	}
	if s.Closed == nil {
		s.Closed = map[int64]map[int64]int64{}
	}
	if s.ExamSent == nil {
		s.ExamSent = map[string]int{}
	}
	if s.AIParsed == nil {
		s.AIParsed = map[string]int{}
	}
	if s.Contacts == nil {
		s.Contacts = map[string]int{}
	}
	if s.ClassSent == nil {
		s.ClassSent = map[string]string{}
	}
	if s.TicketNums == nil {
		s.TicketNums = map[string]int{}
	}
	if s.PulseMute == nil {
		s.PulseMute = map[string]map[int64]bool{}
	}
	if s.PulseSent == nil {
		s.PulseSent = map[string]int64{}
	}
	if s.Reach == nil { // раньше бот этого не запоминал: берём тех, кто точно с ним переписывался
		s.Reach = map[int64]bool{}
		for id := range s.Notify {
			s.Reach[id] = true
		}
		for _, d := range s.Personal {
			s.Reach[d.OwnerID] = true
		}
		for _, t := range s.Tickets {
			s.Reach[t.UserID] = true
		}
		delete(s.Reach, 0)
	}
	for _, t := range s.Tickets {
		if t.Num == 0 { // раньше счёт был общий
			t.Num = s.NextTicketNum(t.Kind)
		}
	}
	for _, m := range []map[string]*Deadline{s.Deadlines, s.Personal} {
		for _, d := range m {
			if d.Sent == nil {
				d.Sent = map[string]bool{}
			}
		}
	}
}

// NextTicketNum выдаёт следующий номер вопроса или идеи.
func (s *State) NextTicketNum(kind string) int {
	s.TicketNums[kind]++
	return s.TicketNums[kind]
}

const maxPast = 1000 // защита от бесконечного роста state.json

// KeepPast запоминает прошедший дедлайн, чтобы потом убрать его в архив семестра. СДО отдаёт прошедшие
// до конца месяца, поэтому один и тот же может прийти сюда ещё раз.
func (s *State) KeepPast(d Deadline) {
	same := func(x Deadline) bool { return x.ID == d.ID && x.Time == d.Time }
	if slices.ContainsFunc(s.Past, same) {
		return
	}
	for _, x := range s.Semesters {
		if slices.ContainsFunc(x.Deadlines, same) {
			return
		}
	}
	d.Sent = nil
	s.Past = append(s.Past, d)
	if n := len(s.Past) - maxPast; n > 0 {
		s.Past = slices.Delete(s.Past, 0, n)
	}
}

// View даёт прочитать состояние под блокировкой (ничего не сохраняет).
func (st *Store) View(fn func(s *State)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	fn(st.s)
}

// Update меняет состояние под блокировкой и сохраняет его на диск.
func (st *Store) Update(fn func(s *State)) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	fn(st.s)
	st.s.init()
	if st.derive != nil {
		st.derive(st.s)
	}
	return st.save()
}

func (st *Store) save() error {
	data, err := json.MarshalIndent(st.s, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(st.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if bytes.Equal(data, st.saved) { // ничего не поменялось, диск не трогаем
		return nil
	}
	if err := writeFile(st.path, data); err != nil {
		return err
	}
	st.saved = data
	return nil
}

// writeFile заменяет файл целиком. Сначала дожидается, пока новые данные окажутся на диске: иначе после отключения
// питания на месте файла мог бы остаться пустой.
func writeFile(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil { // запоминаем и саму замену; не все системы это умеют
		dir.Sync()
		dir.Close()
	}
	return nil
}
