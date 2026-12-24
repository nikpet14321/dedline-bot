package storage

import (
	"os"
	"path/filepath"
	"testing"
)

// У обращений, созданных с общим счётом, номера расставляются заново, отдельно для вопросов и идей.
func TestTicketNums(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	old := `{"ticket_seq":3,"tickets":[{"id":1,"kind":"support"},{"id":2,"kind":"idea"},{"id":3,"kind":"support"}]}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 { // повторное открытие ничего не меняет
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Update(func(s *State) {
			if a, b, c := s.Tickets[0].Num, s.Tickets[1].Num, s.Tickets[2].Num; a != 1 || b != 1 || c != 2 {
				t.Errorf("номера: %d %d %d", a, b, c)
			}
			if s.TicketNums["support"] != 2 || s.TicketNums["idea"] != 1 {
				t.Errorf("счёт: %v", s.TicketNums)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
}
