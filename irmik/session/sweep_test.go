package session

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"
)

// Visitors who never come back used to stay in memory for good.
func TestMemoryStoreDropsExpiredSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewMemory().(*memoryStore)
		save := func(id string) {
			t.Helper()
			if err := s.Save(t.Context(), id, Data{ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 100 {
			save(strconv.Itoa(i))
		}
		time.Sleep(2 * time.Hour)
		save("new")
		if len(s.data) != 1 {
			t.Fatalf("%d sessions kept, want 1", len(s.data))
		}
	})
}
