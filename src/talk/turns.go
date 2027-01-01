package talk

import "sync"

// Turns sends to each person one round at a time, so that things arrive in
// order, without making anyone wait for somebody else. A friend whose box is off
// takes many seconds to give up on; before, everybody's messages waited for that.
type Turns struct {
	mu    sync.Mutex
	again map[PersonID]bool // who is being sent to, and whether more came meanwhile
}

// Take runs do for a person. If it runs already, that run does it once more
// afterwards, and Take returns at once.
func (t *Turns) Take(id PersonID, do func() error) error {
	t.mu.Lock()
	if _, busy := t.again[id]; busy {
		t.again[id] = true
		t.mu.Unlock()
		return nil
	}
	if t.again == nil {
		t.again = map[PersonID]bool{}
	}
	t.again[id] = false
	t.mu.Unlock()
	for {
		err := do()
		t.mu.Lock()
		if err != nil || !t.again[id] {
			delete(t.again, id)
			t.mu.Unlock()
			return err
		}
		t.again[id] = false
		t.mu.Unlock()
	}
}
